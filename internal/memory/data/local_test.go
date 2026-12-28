package data_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// LocalTree satisfies the app.FileTree contract over localroot.Root: lazy root
// creation, identical SHA-256 tokens across List and ReadMeta, CAS
// create/update/delete, empty parent pruning, hidden/traversal/symlink
// defenses, and single-winner concurrent creation.
func TestLocalStorageContract(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		ctx := context.Background()
		owner := kernel.OwnerID("local-owner")
		fence := app.WriteFence{ScopeID: domain.DefaultScopeID, ExpectedEpoch: 0}

		if _, err := localroot.Open("", "", nil); err == nil {
			t.Fatal("localroot.Open(\"\") = nil, want error")
		}
		if _, err := localroot.Open("   ", "", nil); err == nil {
			t.Fatal("localroot.Open(blank) = nil, want error")
		}

		rootDir := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, rootDir)
		if local.Root().DisplayRoot != rootDir || !local.Root().FoldCase {
			t.Fatalf("Root() = %+v, want DisplayRoot=%q FoldCase=true", local.Root(), rootDir)
		}

		// Missing root: empty list, ErrNotExist on read/delete, root stays absent.
		listed, err := local.List(ctx, owner)
		if err != nil || len(listed) != 0 {
			t.Fatalf("List missing root = (%v, %v), want empty", listed, err)
		}
		if _, _, err := local.Read(ctx, owner, domain.SummaryFile); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Read missing root = %v, want fs.ErrNotExist", err)
		}
		if err := local.Delete(ctx, owner, domain.SummaryFile, "tok", fence); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Delete missing root = %v, want fs.ErrNotExist", err)
		}

		// Create, read, list token parity, and conflict on duplicate create.
		tok1, err := local.Write(ctx, owner, domain.SummaryFile, []byte("hello"), "", fence)
		must(t, "create summary", err)
		res1, err := local.ReadMeta(ctx, owner, domain.SummaryFile)
		if err != nil || string(res1.Data) != "hello" || res1.Token != tok1 || res1.NodeID == "" {
			t.Fatalf("ReadMeta = (%+v, %v), want token %q and non-empty NodeID", res1, err, tok1)
		}
		listed, err = local.List(ctx, owner)
		if err != nil || listed[domain.SummaryFile].Token != tok1 || listed[domain.SummaryFile].NodeID != res1.NodeID {
			t.Fatalf("List entry = %+v (all=%v, err=%v), want token %q", listed[domain.SummaryFile], listed, err, tok1)
		}
		if _, err := local.Write(ctx, owner, domain.SummaryFile, []byte("dup"), "", fence); !errors.Is(err, app.ErrConflict) {
			t.Fatalf("duplicate create = %v, want ErrConflict", err)
		}

		// Stale token update conflicts; matching token replaces atomically.
		if _, err := local.Write(ctx, owner, domain.SummaryFile, []byte("v2"), "wrong-token", fence); !errors.Is(err, app.ErrConflict) {
			t.Fatalf("stale update = %v, want ErrConflict", err)
		}
		tok2, err := local.Write(ctx, owner, domain.SummaryFile, []byte("hello v2"), tok1, fence)
		must(t, "update summary", err)
		body2, readTok2, err := local.Read(ctx, owner, domain.SummaryFile)
		if err != nil || string(body2) != "hello v2" || readTok2 != tok2 || tok2 == tok1 {
			t.Fatalf("Read after update = (%q, %q, %v)", body2, readTok2, err)
		}

		// Nested file create, CAS delete prunes empty parents.
		notePath := domain.NotesDir + "/2026-11-01T12-00-00-tabs.md"
		noteTok, err := local.Write(ctx, owner, notePath, []byte("prefer tabs"), "", fence)
		must(t, "create note", err)
		if err := local.Delete(ctx, owner, notePath, "wrong", fence); !errors.Is(err, app.ErrConflict) {
			t.Fatalf("Delete with wrong token = %v, want ErrConflict", err)
		}
		must(t, "delete note", local.Delete(ctx, owner, notePath, noteTok, fence))
		if _, err := os.Stat(filepath.Join(rootDir, "extensions")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("empty parent dir extensions still exists after delete: %v", err)
		}

		// Hidden files and directories are invisible to List and refused.
		must(t, "mkdir .git", os.MkdirAll(filepath.Join(rootDir, ".git"), 0o700))
		must(t, "write .git/HEAD", os.WriteFile(filepath.Join(rootDir, ".git", "HEAD"), []byte("ref: main"), 0o600))
		listed, err = local.List(ctx, owner)
		if err != nil || len(listed) != 1 || listed[domain.SummaryFile].Token != tok2 {
			t.Fatalf("List leaked hidden entries: %v, err=%v", listed, err)
		}
		for _, hidden := range []string{".git/HEAD", "sub/.hidden.md"} {
			if _, _, err := local.Read(ctx, owner, hidden); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Read(%q) = %v, want fs.ErrNotExist", hidden, err)
			}
			if _, err := local.Write(ctx, owner, hidden, []byte("x"), "", fence); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Write(%q) = %v, want fs.ErrNotExist", hidden, err)
			}
		}

		// Invalid / traversal paths are refused.
		for _, bad := range []string{"", "/", "/etc/passwd", "../outside.md", "a/../../outside.md", `a\b.md`, "bad\x00name.md"} {
			if _, _, err := local.Read(ctx, owner, bad); err == nil {
				t.Errorf("Read(%q) = nil, want error", bad)
			}
			if _, err := local.Write(ctx, owner, bad, []byte("x"), "", fence); err == nil {
				t.Errorf("Write(%q) = nil, want error", bad)
			}
			if err := local.Delete(ctx, owner, bad, "tok", fence); err == nil {
				t.Errorf("Delete(%q) = nil, want error", bad)
			}
		}

		// Symlinks inside the root are ignored and never traversed.
		if runtime.GOOS != "windows" {
			outside := filepath.Join(t.TempDir(), "secret.md")
			must(t, "write outside", os.WriteFile(outside, []byte("secret"), 0o600))
			must(t, "symlink outside file", os.Symlink(outside, filepath.Join(rootDir, "leak.md")))
			must(t, "symlink outside dir", os.Symlink(filepath.Dir(outside), filepath.Join(rootDir, "outlink")))
			listed, err = local.List(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"leak.md", "outlink/secret.md"} {
				if _, ok := listed[forbidden]; ok {
					t.Errorf("List exposed symlinked path %q", forbidden)
				}
				if _, err := local.Write(ctx, owner, forbidden, []byte("pwn"), "", fence); err == nil {
					t.Errorf("Write(%q) succeeded through symlink", forbidden)
				}
			}
		}

		// Concurrent create race: exactly one winner, all others see ErrConflict.
		const racers = 12
		var wins, conflicts atomic.Int32
		goStart := make(chan struct{})
		var wg sync.WaitGroup
		for i := range racers {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				<-goStart
				_, werr := local.Write(ctx, owner, "race/note.md", []byte(fmt.Sprintf("winner-%d", id)), "", fence)
				switch {
				case werr == nil:
					wins.Add(1)
				case errors.Is(werr, app.ErrConflict):
					conflicts.Add(1)
				default:
					t.Errorf("racer %d unexpected err: %v", id, werr)
				}
			}(i)
		}
		close(goStart)
		wg.Wait()
		if wins.Load() != 1 || conflicts.Load() != racers-1 {
			t.Fatalf("concurrent create: wins=%d conflicts=%d, want 1 and %d", wins.Load(), conflicts.Load(), racers-1)
		}
		_ = memorydata.LocalTree{}
	})
}
