package app

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// a: n1 n2 seg(n1..n1) n3; b forks a at n2: m1 m2; c forks b at m1: k1 k2.
func pathFixture(t *testing.T) *fake {
	f := newFake()
	openRoot(t, f, "t", "a")
	la := acquire(t, f, "a")
	s := wire.Segment{UpTo: wire.NodeRef{Branch: "a", Seq: 2}, Summary: "s"}
	if _, err := appendAs(f, "a", 1, &la, user("n1", "1"), user("n2", "2"), s, user("n3", "3")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "n2", Kind: wire.BranchUser, Child: "b"}); err != nil {
		t.Fatal(err)
	}
	lb := acquire(t, f, "b")
	if _, err := appendAs(f, "b", 1, &lb, user("m1", "1"), user("m2", "2")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "b", At: "m1", Kind: wire.BranchUser, Child: "c"}); err != nil {
		t.Fatal(err)
	}
	lc := acquire(t, f, "c")
	if _, err := appendAs(f, "c", 1, &lc, user("k1", "1"), user("k2", "2")); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestReadHistory(t *testing.T) {
	t.Parallel()
	f := pathFixture(t)
	h := NewReadHistory(f.read().Branches())
	ctx := context.Background()
	var got []wire.NodeRef
	before := wire.NodeRef{}
	for range 10 {
		page, next, err := h.Do(ctx, "o", "c", before, 2)
		if err != nil {
			t.Fatal(err)
		}
		got = append(page2refs(page), got...)
		if next == nil {
			break
		}
		before = *next
	}
	ref := func(b kernel.BranchID, s kernel.Seq) wire.NodeRef { return wire.NodeRef{Branch: b, Seq: s} }
	want := []wire.NodeRef{ref("a", 2), ref("a", 3), ref("b", 2), ref("c", 2), ref("c", 3)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
	if _, _, err := h.Do(ctx, "x", "c", wire.NodeRef{}, 2); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Errorf("other owner: %v", err)
	}
	if _, _, err := h.Do(ctx, "o", "c", ref("a", 4), 2); !errors.Is(err, ErrBadCursor) {
		t.Errorf("cursor off path: %v", err)
	}
	// The root's raw history keeps the segment.
	page, _, _ := h.Do(ctx, "o", "a", wire.NodeRef{}, 10)
	if len(page) != 4 {
		t.Errorf("root history = %d entries", len(page))
	}
	if _, ok := page[2].Entry.(wire.Segment); !ok {
		t.Errorf("entry 3 = %T, want the segment", page[2].Entry)
	}
}

func page2refs(p []wire.PathEntry) []wire.NodeRef {
	out := make([]wire.NodeRef, len(p))
	for i, e := range p {
		out[i] = e.Ref
	}
	return out
}

func TestHistoryCursorResolvesPathOnce(t *testing.T) {
	t.Parallel()
	f := pathFixture(t)
	cursor, err := NewReadHistory(f.read().Branches()).From(t.Context(), "o", "c", wire.NodeRef{Branch: "b", Seq: 2})
	if err != nil {
		t.Fatal(err)
	}
	views := f.views
	for i, want := range []wire.NodeRef{{Branch: "b", Seq: 2}, {Branch: "a", Seq: 3}, {Branch: "a", Seq: 2}} {
		page, next, err := cursor.Read(t.Context(), 1)
		if err != nil || len(page) != 1 || page[0].Ref != want || (next == nil) != (i == 2) {
			t.Fatalf("page %d: %+v, next %v, err %v", i, page, next, err)
		}
	}
	if f.views != views {
		t.Fatalf("paging reloaded the branch path %d times", f.views-views)
	}
}
