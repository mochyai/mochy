package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// attachmentFixture is the setup every case below reads:
//
//	b1 (owner o): u1 [text, image 0, file 1, image 2]; a1 [reasoning, text,
//	  image 0, call]; tr1 [result, copy of a1/0 as image 0]; u_inline
//	  [inline-only image]
//	b2 (owner o): forked from b1 at u1, then a2 [text, image 0]
//	b_other (owner other): u_other [image 0]
func attachmentFixture(t *testing.T) (*fake, *Service) {
	t.Helper()
	ctx := context.Background()
	f := newFake()
	openRoot(t, f, "t1", "b1")
	l1 := acquire(t, f, "b1")

	// Root branch b1:
	//   u1: text + image(0) + file(1) + image(2)
	//   a1: reasoning + text + image(0) + tool_call
	//   tr1: tool_result + image(0)
	//   u_inline: inline-only image (no blob key)
	//   a_after: assistant node AFTER fork point u1 (must NOT be visible on child b2)
	_, err := appendAs(f, "b1", 1, &l1,
		wire.Node{
			ID:   "u1",
			Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Text{Text: "look"},
				wire.Image{Key: "u/o/img-u0", Mime: "image/png"},
				wire.File{Key: "u/o/doc", Name: "a.pdf", Mime: "application/pdf"},
				wire.Image{Key: "u/o/img-u1", Mime: "image/webp"},
			},
		},
		wire.Node{
			ID:   "a1",
			Role: wire.RoleAssistant,
			Parts: wire.Parts{
				wire.Reasoning{Text: "thinking", Signature: "sig"},
				wire.Text{Text: "here"},
				wire.Image{Key: "u/o/img-a0", Mime: "image/jpeg"},
				wire.ToolCall{CallID: "c1", Name: "generate_image", Args: `{}`},
			},
		},
		wire.Node{
			ID:   "tr1",
			Role: wire.RoleTool,
			Parts: wire.Parts{
				wire.ToolResult{CallID: "c1", Name: "inspect_image", Status: wire.ToolOK, Content: "done"},
				wire.Image{Key: "u/o/img-t0", Mime: "image/webp", SourceRef: resourceuri.AttachmentRef{Node: "a1", Index: 0}},
			},
		},
		wire.Node{
			ID:   "u_inline",
			Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Image{Mime: "image/png", Data: "aGk="},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	// Fork b2 from b1 at u1 (so a1 and tr1 are on b1 AFTER the fork point).
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "b1", At: "u1", Kind: wire.BranchUser, Child: "b2"}); err != nil {
		t.Fatal(err)
	}
	l2 := acquire(t, f, "b2")
	if _, err := appendAs(f, "b2", 1, &l2, wire.Node{
		ID:   "a2",
		Role: wire.RoleAssistant,
		Parts: wire.Parts{
			wire.Text{Text: "sibling"},
			wire.Image{Key: "u/o/img-b2", Mime: "image/png"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Separate tree owned by another user "other".
	if err := f.Do(ctx, func(r Repos) error {
		return NewOpenRoot().Do(ctx, r, "other", "t2", "b_other", t0)
	}); err != nil {
		t.Fatal(err)
	}
	lo := acquire(t, f, "b_other")
	if _, err := appendAs(f, "b_other", 1, &lo, wire.Node{
		ID:   "u_other",
		Role: wire.RoleUser,
		Parts: wire.Parts{
			wire.Image{Key: "u/other/secret", Mime: "image/png"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	return f, NewService(f.deps(logicalclock.New(t0)).Bind, fakeViewer{f})
}

func ref(node kernel.NodeID, idx int) resourceuri.AttachmentRef {
	return resourceuri.AttachmentRef{Node: node, Index: idx}
}

// A reference counts images and files together, and resolves on the
// branch's own path and its ancestors' up to the fork, to the stored image.
func TestResolveAttachment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, svc := attachmentFixture(t)
	for _, tc := range []struct {
		name   string
		branch kernel.BranchID
		ref    resourceuri.AttachmentRef
		want   wire.Image
	}{
		{"image 0 after text", "b1", ref("u1", 0), wire.Image{Key: "u/o/img-u0", Mime: "image/png"}},
		{"an image after a file is numbered after it", "b1", ref("u1", 2), wire.Image{Key: "u/o/img-u1", Mime: "image/webp"}},
		{"assistant image after reasoning and text", "b1", ref("a1", 0), wire.Image{Key: "u/o/img-a0", Mime: "image/jpeg"}},
		{"a copy names its original", "b1", ref("tr1", 0),
			wire.Image{Key: "u/o/img-t0", Mime: "image/webp", SourceRef: ref("a1", 0)}},
		{"a fork sees its ancestor's node", "b2", ref("u1", 2), wire.Image{Key: "u/o/img-u1", Mime: "image/webp"}},
		{"a fork sees its own node", "b2", ref("a2", 0), wire.Image{Key: "u/o/img-b2", Mime: "image/png"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := svc.ResolveAttachment(ctx, "o", tc.branch, tc.ref.Node, tc.ref.Index)
			if err != nil || got != tc.want {
				t.Fatalf("ResolveAttachment = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

// What a branch cannot reach is not found, whatever the reason; a branch
// that is not the caller's, or is deleted, fails as such.
func TestResolveAttachmentRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, svc := attachmentFixture(t)
	for _, tc := range []struct {
		name    string
		branch  kernel.BranchID
		ref     resourceuri.AttachmentRef
		wantErr error
	}{
		{"a fork does not see its parent past the fork", "b2", ref("a1", 0), ErrImageNotFound},
		{"nor a parent tool node past the fork", "b2", ref("tr1", 0), ErrImageNotFound},
		{"a parent does not see its fork", "b1", ref("a2", 0), ErrImageNotFound},
		{"another owner's branch", "b_other", ref("u_other", 0), domain.ErrForbidden},
		{"another owner's node through one's own branch", "b1", ref("u_other", 0), ErrImageNotFound},
		{"a file is not an image", "b1", ref("u1", 1), ErrAttachmentNotImage},
		{"a negative index", "b1", ref("u1", -1), ErrImageNotFound},
		{"an index past the end", "b1", ref("u1", 3), ErrImageNotFound},
		{"an unknown node", "b1", ref("missing", 0), ErrImageNotFound},
		{"a node id no reference can carry", "b1", ref("a:b", 0), ErrImageNotFound},
		{"an inline-only image", "b1", ref("u_inline", 0), ErrImageNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := svc.ResolveAttachment(ctx, "o", tc.branch, tc.ref.Node, tc.ref.Index)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ResolveAttachment = %+v, %v; want %v", got, err, tc.wantErr)
			}
		})
	}
	if _, err := svc.ResolveAttachment(ctx, "o", "b1", "u1", 1); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("a file = %v, want it to read as not found to image-only callers too", err)
	}
	if _, err := svc.ResolveAttachment(ctx, "o", "b1", "u1", 2); errors.Is(err, ErrAttachmentNotImage) {
		t.Fatalf("an image = %v, want no file error", err)
	}
	if _, err := deleteIn(f, nil, "o", "b2"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResolveAttachment(ctx, "o", "b2", "a2", 0); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Fatalf("deleted branch = %v, want %v", err, domain.ErrBranchDeleted)
	}
}

// quotes is ResolveQuotes in a fresh snapshot of svc.
func quotes(svc *Service, owner kernel.OwnerID, b kernel.BranchID, at kernel.NodeID, refs ...resourceuri.AttachmentRef) ([]Quote, error) {
	var out []Quote
	err := svc.View(context.Background(), func(ctx context.Context, r Reads) error {
		var err error
		out, err = ResolveQuotes(ctx, r, owner, b, at, refs)
		return err
	})
	return out, err
}

// A quote stands for the stored original it names on the branch's path: a
// scaled copy for the image it was made from, a quote for what it quoted,
// each named by the attachment that holds the picture first. A fork that
// does not exist yet sees its parent's path cut at the fork node: the node
// itself and what is before it, never what follows.
func TestResolveQuotes(t *testing.T) {
	t.Parallel()
	f, svc := attachmentFixture(t)
	a0 := wire.Image{Key: "u/o/img-a0", Mime: "image/jpeg"}
	for _, tc := range []struct {
		name    string
		parent  kernel.BranchID
		at      kernel.NodeID
		ref     resourceuri.AttachmentRef
		want    Quote
		wantErr error
	}{
		{"an image on the branch", "b1", "", ref("u1", 2), Quote{wire.Image{Key: "u/o/img-u1", Mime: "image/webp"}, ref("u1", 2)}, nil},
		{"a copy stands for its original", "b1", "", ref("tr1", 0), Quote{a0, ref("a1", 0)}, nil},
		{"the fork node itself", "b1", "u1", ref("u1", 2), Quote{wire.Image{Key: "u/o/img-u1", Mime: "image/webp"}, ref("u1", 2)}, nil},
		{"a node before the fork node", "b1", "tr1", ref("a1", 0), Quote{a0, ref("a1", 0)}, nil},
		{"the copy at the fork node", "b1", "tr1", ref("tr1", 0), Quote{a0, ref("a1", 0)}, nil},
		{"a node after the fork node", "b1", "u1", ref("a1", 0), Quote{}, ErrImageNotFound},
		{"a copy whose original is past the cut", "b2", "", ref("tr1", 0), Quote{}, ErrImageNotFound},
		{"a fork of a fork sees the ancestor", "b2", "a2", ref("u1", 0), Quote{wire.Image{Key: "u/o/img-u0", Mime: "image/png"}, ref("u1", 0)}, nil},
		{"a file", "b1", "", ref("u1", 1), Quote{}, ErrAttachmentNotImage},
		{"an inline-only image", "b1", "", ref("u_inline", 0), Quote{}, ErrImageNotFound},
		{"a fork node off the parent's path", "b2", "a1", ref("u1", 0), Quote{}, ErrImageNotFound},
		{"an unknown fork node", "b1", "missing", ref("u1", 0), Quote{}, ErrImageNotFound},
		{"another owner's parent", "b_other", "u_other", ref("u_other", 0), Quote{}, domain.ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := quotes(svc, "o", tc.parent, tc.at, tc.ref)
			if !errors.Is(err, tc.wantErr) || tc.wantErr == nil && (len(got) != 1 || got[0] != tc.want) {
				t.Fatalf("ResolveQuotes = %+v, %v; want %+v, %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
	got, err := quotes(svc, "o", "b1", "", ref("tr1", 0), ref("u1", 0), ref("a1", 0))
	if err != nil || len(got) != 3 || got[0].Root != ref("a1", 0) || got[1].Root != ref("u1", 0) || got[2].Root != ref("a1", 0) {
		t.Fatalf("several quotes = %+v, %v; want each in order", got, err)
	}
	if _, err := deleteIn(f, nil, "o", "b2"); err != nil {
		t.Fatal(err)
	}
	if _, err := quotes(svc, "o", "b2", "a2", ref("u1", 0)); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Fatalf("deleted parent = %v, want %v", err, domain.ErrBranchDeleted)
	}
}

// A batch resolves what it can, in order, leaves out what it cannot, and
// names each image's origin: a copy merges with its original.
func TestResolveAttachments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, svc := attachmentFixture(t)
	refs := []resourceuri.AttachmentRef{ref("tr1", 0), ref("missing", 0), ref("u1", 2), ref("u1", 1),
		ref("u_inline", 0), ref("a2", 0), ref("a1", 0), ref("u1", 2)}
	got, err := svc.ResolveAttachments(ctx, "o", "b1", refs)
	if err != nil {
		t.Fatal(err)
	}
	want := []ResolvedAttachment{
		{Ref: ref("tr1", 0), SourceBranch: "b1", Image: wire.Image{Key: "u/o/img-t0", Mime: "image/webp", SourceRef: ref("a1", 0)}, OriginKey: "key:u/o/img-a0"},
		{Ref: ref("u1", 2), SourceBranch: "b1", Image: wire.Image{Key: "u/o/img-u1", Mime: "image/webp"}, OriginKey: "key:u/o/img-u1"},
		{Ref: ref("u1", 1), SourceBranch: "b1", IsFile: true, File: wire.File{Key: "u/o/doc", Name: "a.pdf", Mime: "application/pdf"}},
		{Ref: ref("a1", 0), SourceBranch: "b1", Image: wire.Image{Key: "u/o/img-a0", Mime: "image/jpeg"}, OriginKey: "key:u/o/img-a0"},
		{Ref: ref("u1", 2), SourceBranch: "b1", Image: wire.Image{Key: "u/o/img-u1", Mime: "image/webp"}, OriginKey: "key:u/o/img-u1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ResolveAttachments =\n%+v\nwant\n%+v", got, want)
	}
	if got, err := svc.ResolveAttachments(ctx, "o", "b1", nil); err != nil || len(got) != 0 {
		t.Fatalf("no refs = %+v, %v", got, err)
	}
	if _, err := svc.ResolveAttachments(ctx, "o", "b_other", refs); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("another owner's branch = %v", err)
	}
	if _, err := deleteIn(f, nil, "o", "b2"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResolveAttachments(ctx, "o", "b2", refs); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Fatalf("deleted branch = %v", err)
	}
}

// row is a visible message numbered no under parent.
func row(no, parent int64, n wire.Node) domain.Row {
	return domain.Row{No: no, ParentNo: parent, Node: n}
}

func assistantText(id kernel.NodeID, text string) wire.Node {
	return wire.Node{ID: id, Role: wire.RoleAssistant, Parts: wire.Parts{wire.Reasoning{Text: "attachment:/s1/0"}, wire.Text{Text: text}}}
}

// An assistant message's references reach the stored images on its own
// path: itself and the rows its ParentNo chain passes, a node the branches
// share included, never a sibling branch's or a later row's. Only its text
// is read, never its reasoning, and a user message resolves nothing. A
// copy's origin is looked up on the same path; a file and an inline-only
// image resolve to nothing. The order the rows come in does not matter.
func TestRowAttachments(t *testing.T) {
	t.Parallel()
	img := func(key string) wire.Image { return wire.Image{Key: key, Mime: "image/png"} }
	u1 := wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "attachment:/u1/0"},
		img("k-u1"), wire.File{Key: "k-doc", Name: "a.pdf", Mime: "application/pdf"}, wire.Image{Mime: "image/png", Data: "aGk="}}}
	t2 := wire.Node{ID: "t2", Role: wire.RoleTool, Parts: wire.Parts{wire.Image{Key: "k-copy", Mime: "image/jpeg", SourceRef: ref("u1", 0)}}}
	all := "attachment:/u1/0 attachment:/u1/1 attachment:/u1/2 attachment:/t2/0 attachment:/s1/0 attachment:/a4/0 attachment:/x9/0"
	rows := []domain.Row{
		row(5, 3, assistantText("a5", all)), // the sibling's turn: s1 is its own
		row(1, 0, u1),
		row(2, 1, t2),
		row(3, 2, wire.Node{ID: "u3", Role: wire.RoleUser}),
		row(4, 3, wire.Node{ID: "a4", Role: wire.RoleAssistant, Parts: wire.Parts{img("k-a4"), wire.Text{Text: all}}}),
		row(6, 3, wire.Node{ID: "s1", Role: wire.RoleUser, Parts: wire.Parts{img("k-s1")}}),
		row(7, 6, assistantText("a7", all)),
	}
	got := RowAttachments(rows)
	u10 := ResolvedAttachment{Ref: ref("u1", 0), Image: img("k-u1"), OriginKey: "key:k-u1"}
	scaled := ResolvedAttachment{Ref: ref("t2", 0), Image: t2.Parts[0].(wire.Image), OriginKey: "key:k-u1"}
	want := [][]ResolvedAttachment{
		{u10, scaled},
		nil, nil, nil,
		{u10, scaled, {Ref: ref("a4", 0), Image: img("k-a4"), OriginKey: "key:k-a4"}},
		nil,
		{u10, scaled, {Ref: ref("s1", 0), Image: img("k-s1"), OriginKey: "key:k-s1"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RowAttachments =\n%+v\nwant\n%+v", got, want)
	}
}

// A long conversation whose every reply names its first image resolves
// each reply to it, from rows of a branch's path or of a tree alike.
func TestRowAttachmentsLongPath(t *testing.T) {
	t.Parallel()
	const n = 20000
	first := wire.Image{Key: "k-first", Mime: "image/png"}
	rows := []domain.Row{row(1, 0, wire.Node{ID: "u0", Role: wire.RoleUser, Parts: wire.Parts{first}})}
	for i := int64(2); i <= n; i++ {
		rows = append(rows, row(i, i-1, assistantText(kernel.NodeID(fmt.Sprintf("a%d", i)), "again attachment:/u0/0")))
	}
	got := RowAttachments(rows)
	for i, r := range got[1:] {
		if len(r) != 1 || r[0].Image != first {
			t.Fatalf("row %d = %+v, want the first image", i+1, r)
		}
	}
}

func TestResolveStoredAttachment(t *testing.T) {
	t.Parallel()
	_, svc := attachmentFixture(t)
	ctx := context.Background()

	// Stored image resolves directly.
	img, err := svc.ResolveStoredAttachment(ctx, "o", "b1", "u1", 0)
	if err != nil || img.Key != "u/o/img-u0" || img.Mime != "image/png" {
		t.Fatalf("ResolveStoredAttachment(image) = (%+v, %v)", img, err)
	}

	// Stored file resolves with Name and Mime intact.
	file, err := svc.ResolveStoredAttachment(ctx, "o", "b1", "u1", 1)
	if err != nil || file.Key != "u/o/doc" || file.Name != "a.pdf" || file.Mime != "application/pdf" {
		t.Fatalf("ResolveStoredAttachment(file) = (%+v, %v)", file, err)
	}

	// Scaled tool copy traces SourceRef one hop back to root original a1/0.
	orig, err := svc.ResolveStoredAttachment(ctx, "o", "b1", "tr1", 0)
	if err != nil || orig.Key != "u/o/img-a0" || orig.Mime != "image/jpeg" {
		t.Fatalf("ResolveStoredAttachment(SourceRef copy) = (%+v, %v), want root a1/0", orig, err)
	}

	// Inline-only image has no stored blob key -> ErrImageNotFound.
	if _, err := svc.ResolveStoredAttachment(ctx, "o", "b1", "u_inline", 0); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("ResolveStoredAttachment(inline) = %v, want ErrImageNotFound", err)
	}

	// Sibling branch node and foreign owner are rejected.
	if _, err := svc.ResolveStoredAttachment(ctx, "o", "b2", "a1", 0); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("ResolveStoredAttachment(after fork) = %v, want ErrImageNotFound", err)
	}
	if _, err := svc.ResolveStoredAttachment(ctx, "other", "b1", "u1", 0); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("ResolveStoredAttachment(foreign) = %v, want ErrForbidden", err)
	}
}
