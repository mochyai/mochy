package execenvtest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
)

// RunConfinedFS verifies the pure-FS contract of a confined directory-root
// World (Capabilities{FS: true, Process: false}) without invoking any shell
// or process. Host/sandbox suites continue to use Run unchanged.
func RunConfinedFS(t *testing.T, newWorld func(t *testing.T, rootDir string) execenv.World) {
	t.Helper()

	t.Run("CapabilitiesAndExtensions", func(t *testing.T) {
		w := newWorld(t, t.TempDir())
		caps := w.Capabilities()
		if !caps.FS || caps.Process {
			t.Fatalf("Capabilities = %+v, want {FS:true Process:false}", caps)
		}
		if w.Process() != nil {
			t.Fatalf("Process() = %v, want nil", w.Process())
		}
		if w.Ref() != (execenv.Ref{}) {
			t.Fatalf("Ref() = %+v, want zero", w.Ref())
		}
		ctx := testCtx(t)
		br, err := w.Browser(ctx)
		must(t, "Browser", err)
		assertNotTypedNil(t, "World.Browser", br)
		if br != nil {
			t.Fatalf("Browser() = %v, want nil", br)
		}
		ext, err := w.FS().Extensions(ctx)
		must(t, "FS.Extensions", err)
		assertNotTypedNil(t, "FSExtensions.Searcher", ext.Searcher)
		assertNotTypedNil(t, "FSExtensions.Renamer", ext.Renamer)
		assertNotTypedNil(t, "FSExtensions.Archiver", ext.Archiver)
		assertNotTypedNil(t, "FSExtensions.Extractor", ext.Extractor)
		assertNotTypedNil(t, "FSExtensions.BatchReader", ext.BatchReader)
	})

	t.Run("ContainmentAndSymlinkRejection", func(t *testing.T) {
		root := t.TempDir()
		outside := filepath.Join(t.TempDir(), "secret.txt")
		if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(root, "escape.txt")
		if err := os.Symlink(outside, linkPath); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		w := newWorld(t, root)
		ctx := testCtx(t)
		if _, err := w.FS().Resolve(ctx, "../outside.txt"); !errors.Is(err, execenv.ErrOutsideRoot) {
			t.Fatalf("Resolve(../outside.txt) err = %v, want ErrOutsideRoot", err)
		}
		if _, err := w.FS().Resolve(ctx, outside); !errors.Is(err, execenv.ErrOutsideRoot) {
			t.Fatalf("Resolve(outside abs) err = %v, want ErrOutsideRoot", err)
		}
		tgt, err := w.FS().Resolve(ctx, "escape.txt")
		must(t, "Resolve(escape.txt)", err)
		if _, err := w.FS().Stat(ctx, tgt); err == nil {
			t.Fatal("Stat on symlink succeeded, want rejection")
		}
		if _, _, err := w.FS().Read(ctx, tgt, 0, 1024); err == nil {
			t.Fatal("Read on symlink succeeded, want rejection")
		}
	})

	t.Run("CRUDGuardsAndWalk", func(t *testing.T) {
		root := t.TempDir()
		w := newWorld(t, root)
		ctx := testCtx(t)
		fsys := w.FS()

		tgt, err := fsys.Resolve(ctx, "dir/note.txt")
		must(t, "Resolve", err)
		v1, err := fsys.Write(ctx, tgt, []byte("alpha"), execenv.CreateIfAbsent())
		must(t, "Write CreateIfAbsent", err)
		if v1 == "" {
			t.Fatal("Write returned empty version")
		}
		if _, err := fsys.Write(ctx, tgt, []byte("clobber"), execenv.CreateIfAbsent()); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("second CreateIfAbsent err = %v, want ErrVersionConflict", err)
		}
		data, rv, err := fsys.Read(ctx, tgt, 0, 1024)
		must(t, "Read", err)
		if string(data) != "alpha" || rv != v1 {
			t.Fatalf("Read = (%q, %q), want (alpha, %q)", data, rv, v1)
		}
		info, err := fsys.Stat(ctx, tgt)
		must(t, "Stat", err)
		if info.Version != v1 || info.Size != 5 || info.IsDir {
			t.Fatalf("Stat = %+v", info)
		}
		if _, err := fsys.Write(ctx, tgt, []byte("stale"), execenv.IfVersion("wrong")); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("stale Write err = %v, want ErrVersionConflict", err)
		}
		v2, err := fsys.Write(ctx, tgt, []byte("beta"), execenv.IfVersion(v1))
		must(t, "Write IfVersion", err)
		if v2 == v1 {
			t.Fatalf("version did not change across write: %q", v2)
		}
		dirTgt, err := fsys.Resolve(ctx, "dir")
		must(t, "Resolve dir", err)
		ents, err := fsys.ReadDir(ctx, dirTgt)
		must(t, "ReadDir", err)
		if len(ents) != 1 || ents[0].Name != "note.txt" {
			t.Fatalf("ReadDir = %+v", ents)
		}
		walked, err := fsys.Walk(ctx, dirTgt, execenv.WalkSpec{})
		must(t, "Walk", err)
		if len(walked.Entries) != 1 || walked.Entries[0].Rel != "note.txt" {
			t.Fatalf("Walk = %+v", walked)
		}
		if err := fsys.Remove(ctx, tgt, execenv.IfVersion(v1)); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("stale Remove err = %v, want ErrVersionConflict", err)
		}
		must(t, "Remove", fsys.Remove(ctx, tgt, execenv.IfVersion(v2)))
		if _, err := fsys.Stat(ctx, tgt); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Stat after Remove err = %v, want fs.ErrNotExist", err)
		}
	})
}
