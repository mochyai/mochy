package app

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func foldedTexts(t *testing.T, f *fake, b kernel.BranchID) []string {
	t.Helper()
	pv, err := NewFoldBranch(f.read().Branches()).Do(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, n := range pv.Entries {
		for _, p := range n.Entry.(wire.Node).Parts {
			if x, ok := p.(wire.Text); ok {
				out = append(out, x.Text)
			}
		}
	}
	return out
}

// An imported node holding NUL is accepted and stored with U+FFFD.
func TestImportReplacesNUL(t *testing.T) {
	t.Parallel()
	f := newFake()
	raw, err := wire.Encode(user("s0", "a\x00b"))
	if err != nil {
		t.Fatal(err)
	}
	r := importOne(t, importer(f, newHolds()), kernel.Principal{Owner: "o"}, item("k", "", []wire.RawEntry{raw}))
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if got := foldedTexts(t, f, r.Branch); len(got) != 1 || got[0] != "a�b" {
		t.Fatalf("stored texts %q", got)
	}
}
