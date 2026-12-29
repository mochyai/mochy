package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

var t0 = time.Unix(1000, 0)

func user(id, s string) wire.Node {
	return wire.Node{ID: kernel.NodeID(id), Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: s}}}
}

func openRoot(t *testing.T, f *fake, tree kernel.TreeID, root kernel.BranchID) {
	t.Helper()
	if err := f.Do(context.Background(), func(r Repos) error {
		return NewOpenRoot().Do(context.Background(), r, "o", tree, root, t0)
	}); err != nil {
		t.Fatal(err)
	}
}

func acquire(t *testing.T, f *fake, b kernel.BranchID) kernel.LeaseRef {
	t.Helper()
	var ref kernel.LeaseRef
	if err := f.Do(context.Background(), func(r Repos) (err error) {
		ref, err = r.Leases().Acquire(context.Background(), kernel.WriterKey(b))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return ref
}

func appendAs(f *fake, b kernel.BranchID, expected kernel.Seq, lease *kernel.LeaseRef, es ...wire.Entry) (kernel.Seq, error) {
	var head kernel.Seq
	err := f.Do(context.Background(), func(r Repos) (err error) {
		_, head, err = NewAppendEntries().Do(context.Background(), r, b, expected, lease, es)
		return err
	})
	return head, err
}

func fork(f *fake, in ForkInput) (wire.BranchForked, bool, error) {
	var fact wire.BranchForked
	var replayed bool
	err := f.Do(context.Background(), func(r Repos) (err error) {
		fact, replayed, err = NewForkBranch().Do(context.Background(), r, in)
		return err
	})
	return fact, replayed, err
}

func TestAppendEntries(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	l := acquire(t, f, "a")
	if head, err := appendAs(f, "a", 1, &l, user("n1", "hi")); err != nil || head != 2 {
		t.Fatalf("append: head %d, %v", head, err)
	}
	stale := l
	stale.Gen--
	cases := []struct {
		name     string
		expected kernel.Seq
		lease    *kernel.LeaseRef
		want     error
	}{
		{"stale expected seq", 1, &l, domain.ErrSeqConflict},
		{"no lease", 2, nil, domain.ErrLeaseRequired},
		{"zombie writer", 2, &stale, errLeaseLost},
	}
	for _, c := range cases {
		if _, err := appendAs(f, "a", c.expected, c.lease, user("x", "x")); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := appendAs(f, "missing", 1, &l, user("x", "x")); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("missing branch: %v", err)
	}
	var mc []wire.MessageCommitted
	for _, fact := range f.facts() {
		if m, ok := fact.(wire.MessageCommitted); ok {
			mc = append(mc, m)
		}
	}
	if len(mc) != 1 || mc[0].From != 2 || mc[0].Nodes[0].Preview != "hi" {
		t.Errorf("message facts = %+v", mc)
	}
}

// S6: two branches of one tree append concurrently without contention.
func TestTwoBranchesAppendIndependently(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	la := acquire(t, f, "a")
	if _, err := appendAs(f, "a", 1, &la, user("n1", "q")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "n1", Kind: wire.BranchUser, Child: "b", Time: t0}); err != nil {
		t.Fatal(err)
	}
	lb := acquire(t, f, "b")
	for i := range 5 {
		if _, err := appendAs(f, "a", kernel.Seq(2+i), &la, user("a"+string(rune('0'+i)), "x")); err != nil {
			t.Fatalf("a %d: %v", i, err)
		}
		if _, err := appendAs(f, "b", kernel.Seq(1+i), &lb, user("b"+string(rune('0'+i)), "y")); err != nil {
			t.Fatalf("b %d: %v", i, err)
		}
	}
	if _, err := appendAs(f, "b", 6, &la, user("z", "z")); !errors.Is(err, domain.ErrLeaseMismatch) {
		t.Errorf("a's lease on b: %v", err)
	}
	pa, _ := NewFoldBranch(f.read().Branches()).Do(context.Background(), "a")
	pb, _ := NewFoldBranch(f.read().Branches()).Do(context.Background(), "b")
	if pa.Head != 7 || len(pa.Entries) != 6 || pb.Head != 6 || len(pb.Entries) != 6 {
		t.Errorf("a head %d nodes %d, b head %d nodes %d", pa.Head, len(pa.Entries), pb.Head, len(pb.Entries))
	}
	if pb.Entries[0].Entry.(wire.Node).ID != "n1" || pb.Entries[1].Entry.(wire.Node).ID != "b0" {
		t.Errorf("b path = %v, %v", pb.Entries[0].Entry.(wire.Node).ID, pb.Entries[1].Entry.(wire.Node).ID)
	}
}

func TestForkBranch(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	l := acquire(t, f, "a")
	if _, err := appendAs(f, "a", 1, &l, user("n1", "1"), user("n2", "2"), user("n3", "3")); err != nil {
		t.Fatal(err)
	}
	s := wire.Segment{UpTo: wire.NodeRef{Branch: "a", Seq: 3}, Summary: "s"}
	if _, err := appendAs(f, "a", 4, &l, s, user("n4", "4")); err != nil {
		t.Fatal(err)
	}
	if err := NewSetTitle(f.deps(logicalclock.New(t0))).Do(context.Background(), "o", "a", domain.Title{Text: "T", Source: wire.TitleUser}); err != nil {
		t.Fatal(err)
	}
	in := ForkInput{Owner: "o", Parent: "a", At: "n2", Kind: wire.BranchUser, Child: "b", Run: "r1", Time: t0}
	fact, replayed, err := fork(f, in)
	if err != nil || replayed || fact.At != (wire.NodeRef{Branch: "a", Seq: 3}) {
		t.Fatalf("fork: %+v %v %v", fact, replayed, err)
	}
	if _, replayed, err := fork(f, in); err != nil || !replayed {
		t.Errorf("replayed fork: %v %v", replayed, err)
	}
	// A fork takes no segment of its parent (old TestCompactionBranchKeepsOwnPath).
	if pv, _ := NewFoldBranch(f.read().Branches()).Do(context.Background(), "b"); pv.Segment != nil {
		t.Errorf("folded segment = %+v", pv.Segment)
	}
	if pv, _ := NewFoldBranch(f.read().Branches()).Do(context.Background(), "a"); pv.Segment == nil || pv.Segment.Segment != s {
		t.Errorf("parent segment = %+v", pv.Segment)
	}
	if m := f.st.metas["b"]; m.Title == nil || m.Title.Text != "T" || f.st.branches["a"].epoch != 1 {
		t.Errorf("child title %+v, parent epoch %d", m.Title, f.st.branches["a"].epoch)
	}
	if _, _, err := fork(f, ForkInput{Owner: "x", Parent: "a", At: "n2", Kind: wire.BranchUser, Child: "c"}); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Errorf("other owner: %v", err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "zz", Kind: wire.BranchUser, Child: "c"}); !errors.Is(err, domain.ErrForkPointInvalid) {
		t.Errorf("unknown node: %v", err)
	}
}

type fakeBinderRepos struct {
	Repos
	fn func(ctx context.Context, req filesapp.BindUploadsRequest) ([]filesapp.BoundUpload, error)
}

func (r fakeBinderRepos) bindUploads(ctx context.Context, req filesapp.BindUploadsRequest) ([]filesapp.BoundUpload, error) {
	return r.fn(ctx, req)
}

func TestBindCommittedUploadsReplacesStaleFileID(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t", "a")
	l := acquire(t, f, "a")

	node := wire.Node{
		ID:   "n1",
		Role: wire.RoleUser,
		Parts: wire.Parts{
			wire.Image{Key: "u/o/obj-snap-1", FileID: "f_stale_img", Mime: "image/png"},
			wire.File{Key: "u/o/obj-snap-2", FileID: "f_stale_file", Name: "doc.pdf", Mime: "application/pdf"},
			wire.File{Key: "u/o/obj-spoof", FileID: "f_spoof", Name: "raw.txt", Mime: "text/plain"},
		},
	}

	err := f.Do(context.Background(), func(r Repos) error {
		br := fakeBinderRepos{
			Repos: r,
			fn: func(_ context.Context, req filesapp.BindUploadsRequest) ([]filesapp.BoundUpload, error) {
				if len(req.Items) != 3 {
					t.Fatalf("bind items = %d, want 3", len(req.Items))
				}
				return []filesapp.BoundUpload{
					{PartIndex: 0, FileID: "f_rebound_img", Size: 128},
					{PartIndex: 1, FileID: "f_rebound_file", Size: 256},
					{PartIndex: 2, FileID: "", Size: 64},
				}, nil
			},
		}
		_, _, err := NewAppendEntries().Do(context.Background(), br, "a", 1, &l, []wire.Entry{node})
		return err
	})
	if err != nil {
		t.Fatalf("append with bindUploads: %v", err)
	}

	pv, err := NewFoldBranch(f.read().Branches()).Do(context.Background(), "a")
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	got := pv.Entries[0].Entry.(wire.Node)
	img := got.Parts[0].(wire.Image)
	if img.FileID != "f_rebound_img" || img.Size != 128 {
		t.Errorf("image part = %+v, want FileID=f_rebound_img Size=128", img)
	}
	file1 := got.Parts[1].(wire.File)
	if file1.FileID != "f_rebound_file" || file1.Size != 256 {
		t.Errorf("file1 part = %+v, want FileID=f_rebound_file Size=256", file1)
	}
	file2 := got.Parts[2].(wire.File)
	if file2.FileID != "" || file2.Size != 64 {
		t.Errorf("file2 part = %+v, want cleared FileID='' Size=64", file2)
	}
}
