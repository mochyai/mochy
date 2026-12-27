//go:build darwin || linux || windows

package execenv_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// A machine world searches on the machine through fs.grep, never its
// shell: the result is rg's output whatever the OS, and a search that
// cannot run is an error with its own reason.
func TestGrepOnMachine(t *testing.T) {
	matrix.Run(t, []store.Migrations{machinesql.Migrations()}, func(t *testing.T, db store.DB) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s := newSubject(t, db)
		key, spec := s.NewWorld("grep")
		ref, err := s.Driver.Provisioner.Ensure(ctx, key, spec)
		if err != nil {
			t.Fatal(err)
		}
		w, err := s.Driver.Provisioner.Open(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{"a.go": "package a\nfunc Hello() {}\n", "b/b.txt": "one\nHello again\n"} {
			tg, err := w.FS().Resolve(ctx, name)
			if err == nil {
				_, err = w.FS().Write(ctx, tg, []byte(body), execenv.Any())
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		ext, err := w.FS().Extensions(ctx)
		if err != nil || ext.Searcher == nil {
			t.Fatalf("a machine world's FS.Extensions = (%+v, %v), want Searcher", ext, err)
		}
		search := ext.Searcher
		res, err := search.Grep(ctx, execenv.GrepQuery{Path: "b", Pattern: "again", Mode: execenv.GrepContent, LineNumbers: true})
		if err != nil || res.Output != "b/b.txt:2:Hello again\n" || res.Truncated {
			t.Fatalf("content = %+v, %v", res, err)
		}
		res, err = search.Grep(ctx, execenv.GrepQuery{Path: ".", Pattern: "Hello", Mode: execenv.GrepFiles, Globs: []string{"*.go"}})
		if err != nil || res.Output != "a.go\n" {
			t.Fatalf("files = %+v, %v", res, err)
		}
		_, err = search.Grep(ctx, execenv.GrepQuery{Path: "nope", Pattern: "x", Mode: execenv.GrepFiles})
		if err == nil || !strings.Contains(err.Error(), "nope") || errors.Is(err, execenv.ErrUnsupported) {
			t.Fatalf("missing path: %v", err)
		}
	})
}
