package docker_test

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

func trees(t *testing.T, b box) (execenv.TreeArchiver, execenv.TreeExtractor) {
	t.Helper()
	ext, err := b.w.FS().Extensions(ctxT(t, 30*time.Second))
	if err != nil {
		t.Fatalf("FS.Extensions: %v", err)
	}
	if ext.Archiver == nil || ext.Extractor == nil {
		t.Fatalf("docker FS.Extensions = %+v, want Archiver and Extractor", ext)
	}
	return ext.Archiver, ext.Extractor
}

func target(t *testing.T, b box, p string) execenv.Target {
	t.Helper()
	tg, err := b.w.FS().Resolve(ctxT(t, 30*time.Second), p)
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

// A tree extracted into a new directory reads back through Walk with
// sizes and SHA-256, and Archive returns it rooted at the directory's
// name with a symbolic link as a link entry; a missing directory walks
// empty.
func TestTrees(t *testing.T) {
	b := newBox(t)
	arch, extr := trees(t, b)
	ctx := ctxT(t, time.Minute)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	files := map[string]string{"a.txt": "aaa", "sub/b c.md": "# b"}
	for _, name := range []string{"a.txt", "sub/b c.md"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(files[name])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	dir := target(t, b, "/tmp/trees-test/new/dir")
	if err := extr.Extract(ctx, dir, &buf); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	b.sh(t, "ln -s /etc/passwd /tmp/trees-test/new/dir/link")
	got, err := b.w.FS().Walk(ctx, dir, execenv.WalkSpec{HashUpTo: 1 << 20})
	if err != nil || got.Truncated || len(got.Entries) != 2 {
		t.Fatalf("Walk = %+v, %v", got, err)
	}
	for _, f := range got.Entries {
		sum := sha256.Sum256([]byte(files[f.Rel]))
		if f.Size != int64(len(files[f.Rel])) || !bytes.Equal(f.SHA256, sum[:]) {
			t.Errorf("walked %+v, want %q", f, files[f.Rel])
		}
	}
	rc, err := arch.Archive(ctx, dir)
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	defer rc.Close()
	var names []string
	tars := tar.NewReader(rc)
	for {
		h, err := tars.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeSymlink {
			names = append(names, "symlink:"+h.Name)
		} else if h.Typeflag == tar.TypeReg {
			names = append(names, h.Name)
		}
	}
	slices.Sort(names)
	if want := []string{"dir/a.txt", "dir/sub/b c.md", "symlink:dir/link"}; !slices.Equal(names, want) {
		t.Fatalf("archive = %v, want %v", names, want)
	}
	if _, err := b.w.FS().Walk(ctx, target(t, b, "/tmp/trees-test/missing"), execenv.WalkSpec{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing dir err = %v, want fs.ErrNotExist", err)
	}
}
