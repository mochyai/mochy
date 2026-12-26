package userskills

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

type fakeFile struct {
	token filesdomain.EntryToken
	body  string
	// openErr fails the read; bodyErr fails it partway through the body.
	openErr, bodyErr error
}

type fakeSpace struct {
	mu    sync.RWMutex
	files map[kernel.OwnerID]map[string]fakeFile
	reads atomic.Int64
}

func newFakeSpace() *fakeSpace {
	return &fakeSpace{files: make(map[kernel.OwnerID]map[string]fakeFile)}
}

func (f *fakeSpace) put(owner kernel.OwnerID, relPath string, tok filesdomain.EntryToken, body string) {
	f.set(owner, relPath, fakeFile{token: tok, body: body})
}

func (f *fakeSpace) set(owner kernel.OwnerID, relPath string, ff fakeFile) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files[owner] == nil {
		f.files[owner] = make(map[string]fakeFile)
	}
	f.files[owner][relPath] = ff
}

func (f *fakeSpace) del(owner kernel.OwnerID, relPath string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files[owner], relPath)
}

func (f *fakeSpace) skills(cap int) *Skills {
	return &Skills{
		listFn: func(_ context.Context, a filesdomain.Actor, _ filesdomain.Path, _ string, _ int) (filesapp.Listing, error) {
			f.mu.RLock()
			defer f.mu.RUnlock()
			var paths []string
			for p := range f.files[a.Owner] {
				paths = append(paths, p)
			}
			slices.Sort(paths)
			var entries []filesdomain.EntryView
			for _, raw := range paths {
				p, err := filesdomain.ParsePath(raw)
				if err != nil {
					return filesapp.Listing{}, err
				}
				entries = append(entries, filesdomain.EntryView{
					Owner: a.Owner,
					Path:  p,
					Token: f.files[a.Owner][raw].token,
				})
			}
			return filesapp.Listing{Entries: entries}, nil
		},
		readFn: func(ctx context.Context, a filesdomain.Actor, p filesdomain.Path, _, _ int64) (filesdomain.EntryView, io.ReadCloser, error) {
			f.reads.Add(1)
			if err := ctx.Err(); err != nil {
				return filesdomain.EntryView{}, nil, err
			}
			f.mu.RLock()
			ff, ok := f.files[a.Owner][p.String()]
			f.mu.RUnlock()
			if !ok {
				return filesdomain.EntryView{}, nil, filesdomain.ErrNotFound
			}
			if ff.openErr != nil {
				return filesdomain.EntryView{}, nil, ff.openErr
			}
			ev := filesdomain.EntryView{Owner: a.Owner, Path: p, Token: ff.token}
			var r io.Reader = strings.NewReader(ff.body)
			if ff.bodyErr != nil {
				r = io.MultiReader(r, iotest.ErrReader(ff.bodyErr))
			}
			return ev, io.NopCloser(r), nil
		},
		cache:    make(map[cacheKey]cachedManifest),
		cacheCap: cap,
	}
}

func skillMD(name, desc, body string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n%s", name, desc, body)
}

func TestTokenCacheZeroBlobReadsAndRefreshOnNewToken(t *testing.T) {
	ctx := t.Context()
	fs := newFakeSpace()
	fs.put("alice", ".agents/skills/pdf/SKILL.md", "tok-pdf-1", skillMD("pdf", "PDF v1", "body v1"))
	fs.put("alice", ".agents/skills/pdf/scripts/run.sh", "tok-res-1", "echo hi")
	fs.put("alice", ".agents/skills/sql/SKILL.md", "tok-sql-1", skillMD("sql", "SQL v1", "sql body"))
	fs.put("alice", ".agents/skills/empty/scripts/only.sh", "tok-empty-1", "no manifest")
	fs.put("bob", ".agents/skills/pdf/SKILL.md", "tok-pdf-1", skillMD("pdf", "Bob PDF", "bob body"))

	u := fs.skills(defaultCacheCap)

	// First List reads each existing SKILL.md once (skips empty/ with no SKILL.md).
	got, err := u.List(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if fs.reads.Load() != 2 {
		t.Fatalf("initial reads = %d, want 2", fs.reads.Load())
	}
	if len(got) != 2 || got[0].Name != "pdf" || got[0].Parsed == nil || got[0].Parsed.Description != "PDF v1" ||
		got[0].BasePath != "space:/.agents/skills/pdf" || !reflect.DeepEqual(got[0].Resources, []string{"scripts/run.sh"}) {
		t.Fatalf("first List = %+v", got)
	}

	// Second List with unchanged EntryView.Tokens performs 0 ReadEntry/blob reads.
	got2, err := u.List(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if fs.reads.Load() != 2 {
		t.Fatalf("unchanged second List reads = %d, want 2 (0 new reads)", fs.reads.Load())
	}
	if len(got2) != 2 || got2[0].Parsed.Description != "PDF v1" || got2[1].Parsed.Description != "SQL v1" {
		t.Fatalf("second List = %+v", got2)
	}

	// Overwrite pdf with a new Token: only pdf is re-read (1 new read), sql stays cached.
	fs.put("alice", ".agents/skills/pdf/SKILL.md", "tok-pdf-2", skillMD("pdf", "PDF v2", "body v2"))
	got3, err := u.List(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if fs.reads.Load() != 3 {
		t.Fatalf("after overwrite reads = %d, want 3 (1 new read)", fs.reads.Load())
	}
	if got3[0].Parsed == nil || got3[0].Parsed.Description != "PDF v2" || got3[0].Parsed.Body != "body v2" {
		t.Fatalf("updated pdf = %+v", got3[0].Parsed)
	}

	// Subsequent List does 0 new reads again.
	if _, err := u.List(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if fs.reads.Load() != 3 {
		t.Fatalf("unchanged third List reads = %d, want 3", fs.reads.Load())
	}

	// Another owner with the same synthetic token string is isolated and reads its own content.
	bobList, err := u.List(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if fs.reads.Load() != 4 || len(bobList) != 1 || bobList[0].Parsed.Description != "Bob PDF" {
		t.Fatalf("bob List = %+v, reads = %d", bobList, fs.reads.Load())
	}
}

func TestCacheBoundedEvictionAndSpecialCases(t *testing.T) {
	ctx := t.Context()
	fs := newFakeSpace()
	fs.put("alice", ".agents/skills/s1/SKILL.md", "t1", skillMD("s1", "d1", "b1"))
	fs.put("alice", ".agents/skills/s2/SKILL.md", "t2", skillMD("s2", "d2", "b2"))
	fs.put("alice", ".agents/skills/s3/SKILL.md", "t3", skillMD("s3", "d3", "b3"))

	u := fs.skills(2) // capacity 2 -> s1 evicted when s3 is cached
	if _, err := u.List(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if fs.reads.Load() != 3 {
		t.Fatalf("initial reads = %d, want 3", fs.reads.Load())
	}
	u.mu.RLock()
	size := len(u.cache)
	u.mu.RUnlock()
	if size != 2 {
		t.Fatalf("cache len = %d, want bounded at 2", size)
	}
	// s2 and s3 stayed cached (0 new reads when listing only them).
	fs.del("alice", ".agents/skills/s1/SKILL.md")
	if _, err := u.List(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if fs.reads.Load() != 3 {
		t.Fatalf("cached s2+s3 reads = %d, want 3 (0 new reads)", fs.reads.Load())
	}
	// Re-introducing s1 with its original token t1 forces a re-read because t1 was evicted.
	fs.put("alice", ".agents/skills/s1/SKILL.md", "t1", skillMD("s1", "d1", "b1"))
	fs.del("alice", ".agents/skills/s2/SKILL.md")
	fs.del("alice", ".agents/skills/s3/SKILL.md")
	if _, err := u.List(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if fs.reads.Load() != 4 {
		t.Fatalf("evicted s1 reads = %d, want 4 (1 new read)", fs.reads.Load())
	}

	// Fallback directory name and later-directory collision override.
	fs2 := newFakeSpace()
	fs2.put("alice", ".agents/skills/plain/SKILL.md", "tp", "not front matter")
	fs2.put("alice", ".agents/skills/d1/SKILL.md", "td1", skillMD("dup", "first", "b1"))
	fs2.put("alice", ".agents/skills/d2/SKILL.md", "td2", skillMD("dup", "second", "b2"))
	u2 := fs2.skills(16)
	got, err := u2.List(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[agentdomain.SkillName]agentapp.SkillFile{}
	for _, f := range got {
		byName[f.Name] = f
	}
	if len(got) != 2 || byName["plain"].Parsed != nil || byName["dup"].Parsed == nil || byName["dup"].Parsed.Description != "second" {
		t.Fatalf("special cases = %+v", got)
	}
}

func TestTokenCacheConcurrent(t *testing.T) {
	ctx := t.Context()
	fs := newFakeSpace()
	fs.put("alice", ".agents/skills/a/SKILL.md", "ta1", skillMD("a", "alpha", "body"))
	fs.put("alice", ".agents/skills/b/SKILL.md", "tb1", skillMD("b", "beta", "body"))
	u := fs.skills(8)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if _, err := u.List(ctx, "alice"); err != nil {
					t.Errorf("List: %v", err)
				}
			}
		}()
	}
	wg.Wait()
}

func names(files []agentapp.SkillFile) []agentdomain.SkillName {
	out := make([]agentdomain.SkillName, len(files))
	for i, f := range files {
		out[i] = f.Name
	}
	return out
}

// An unreadable SKILL.md is left out of the listing and its read error
// returned beside the owner's other skills, which are still listed; it is
// read again once readable.
func TestListReportsUnreadableManifest(t *testing.T) {
	for _, c := range []struct {
		name             string
		openErr, bodyErr error
	}{
		{"open fails", errors.New("blob unavailable"), nil},
		{"body read fails", nil, errors.New("connection reset")},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			fs := newFakeSpace()
			fs.put("alice", ".agents/skills/pdf/SKILL.md", "tok-pdf", skillMD("pdf", "PDF", "pdf body"))
			fs.set("alice", ".agents/skills/bad/SKILL.md", fakeFile{token: "tok-bad-1", body: "partial", openErr: c.openErr, bodyErr: c.bodyErr})
			fs.put("alice", ".agents/skills/sql/SKILL.md", "tok-sql", skillMD("sql", "SQL", "sql body"))
			u := fs.skills(defaultCacheCap)

			got, err := u.List(ctx, "alice")
			if readErr := cmp.Or(c.openErr, c.bodyErr); !errors.Is(err, readErr) {
				t.Fatalf("List error = %v, want the read error %v", err, readErr)
			}
			if want := []agentdomain.SkillName{"pdf", "sql"}; !reflect.DeepEqual(names(got), want) {
				t.Fatalf("List = %v, want %v", names(got), want)
			}

			// The same file, readable again under its old token, is read
			// and listed: a failed read is not remembered.
			fs.put("alice", ".agents/skills/bad/SKILL.md", "tok-bad-1", skillMD("bad", "Bad", "bad body"))
			got, err = u.List(ctx, "alice")
			if err != nil {
				t.Fatal(err)
			}
			if want := []agentdomain.SkillName{"bad", "pdf", "sql"}; !reflect.DeepEqual(names(got), want) {
				t.Fatalf("recovered List = %v, want %v", names(got), want)
			}
		})
	}
}

// A skill directory that cannot be listed fails the listing.
func TestListFailsWhenDirectoryListingFails(t *testing.T) {
	listErr := errors.New("space unavailable")
	u := &Skills{
		listFn: func(context.Context, filesdomain.Actor, filesdomain.Path, string, int) (filesapp.Listing, error) {
			return filesapp.Listing{}, listErr
		},
	}
	if got, err := u.List(t.Context(), "alice"); !errors.Is(err, listErr) || got != nil {
		t.Fatalf("List = %v, %v; want the listing error", got, err)
	}
}

// A caller that gave up gets its context error immediately with no partial
// listing, even when some skills are cached and others remain uncached.
func TestListFailsWhenContextDone(t *testing.T) {
	t.Run("already canceled with cached and uncached skills", func(t *testing.T) {
		fs := newFakeSpace()
		fs.put("alice", ".agents/skills/alpha/SKILL.md", "tok-alpha", skillMD("alpha", "Alpha", "alpha body"))
		u := fs.skills(defaultCacheCap)
		if _, err := u.List(t.Context(), "alice"); err != nil {
			t.Fatal(err)
		}
		fs.put("alice", ".agents/skills/beta/SKILL.md", "tok-beta", skillMD("beta", "Beta", "beta body"))
		fs.reads.Store(0)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		got, err := u.List(ctx, "alice")
		if !errors.Is(err, context.Canceled) || got != nil {
			t.Fatalf("List = %v, %v; want nil, context.Canceled", got, err)
		}
		if n := fs.reads.Load(); n != 0 {
			t.Fatalf("reads after cancel = %d, want 0", n)
		}
	})

	t.Run("canceled mid-loop stops before later uncached skills and drops partial results", func(t *testing.T) {
		fs := newFakeSpace()
		fs.put("alice", ".agents/skills/alpha/SKILL.md", "tok-alpha", skillMD("alpha", "Alpha", "alpha body"))
		u := fs.skills(defaultCacheCap)
		if _, err := u.List(t.Context(), "alice"); err != nil {
			t.Fatal(err)
		}
		fs.put("alice", ".agents/skills/beta/SKILL.md", "tok-beta", skillMD("beta", "Beta", "beta body"))
		fs.put("alice", ".agents/skills/gamma/SKILL.md", "tok-gamma", skillMD("gamma", "Gamma", "gamma body"))
		fs.reads.Store(0)

		ctx, cancel := context.WithCancel(t.Context())
		baseRead := u.readFn
		u.readFn = func(ctx context.Context, a filesdomain.Actor, p filesdomain.Path, off, n int64) (filesdomain.EntryView, io.ReadCloser, error) {
			if strings.Contains(p.String(), "/beta/") {
				cancel()
			}
			return baseRead(ctx, a, p, off, n)
		}
		got, err := u.List(ctx, "alice")
		if !errors.Is(err, context.Canceled) || got != nil {
			t.Fatalf("List = %v, %v; want nil, context.Canceled", got, err)
		}
		if n := fs.reads.Load(); n != 1 {
			t.Fatalf("reads = %d, want 1 (must stop before gamma)", n)
		}
	})
}

func TestListBoundsOversizedSkillManifest(t *testing.T) {
	fs := newFakeSpace()
	fs.put("alice", ".agents/skills/good/SKILL.md", "tok-good", skillMD("good", "Good skill", "body"))
	fs.put("alice", ".agents/skills/huge/SKILL.md", "tok-huge", skillMD("huge", "Huge", strings.Repeat("x", MaxSkillFileBytes+64)))
	u := fs.skills(defaultCacheCap)

	got, err := u.List(t.Context(), "alice")
	if !errors.Is(err, agentdomain.ErrSkillManifest) {
		t.Fatalf("List err = %v, want agentdomain.ErrSkillManifest", err)
	}
	if len(got) != 1 || got[0].Name != "good" {
		t.Fatalf("List returned %+v, want only good", got)
	}
}
