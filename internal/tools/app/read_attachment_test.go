//go:build darwin || linux

package app_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/app/apptest"
)

// fileConv is a conversation whose one attachment is a file.
type fileConv struct{}

func (fileConv) ResolveAttachment(context.Context, kernel.OwnerID, kernel.BranchID, kernel.NodeID, int) (wire.Image, error) {
	return wire.Image{}, convapp.ErrAttachmentNotImage
}

func (fileConv) ResolveStoredAttachment(context.Context, kernel.OwnerID, kernel.BranchID, kernel.NodeID, int) (convapp.StoredAttachment, error) {
	return convapp.StoredAttachment{Key: "u/o1/report.pdf", Name: "report.pdf", Mime: "application/pdf"}, nil
}

// readCatalog is Read and generate_image over blobs and conv.
func readCatalog(t *testing.T, blobs *fakeImageBlobs, conv app.ConversationImages) *app.Catalog {
	t.Helper()
	tools := append(app.GeneralTools(app.GeneralDeps{Images: blobs, Conversation: conv}),
		app.ImageTools(app.ImageDeps{Images: blobs, Conversation: conv, Models: fakeImageCatalog{entries: testImageModels()}, Runner: &fakeImageRunner{}})...)
	cat, err := app.RegisterTools(context.Background(), app.Deps{}, tools)
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func readCall(owner kernel.OwnerID, branch kernel.BranchID, sel tool.Selection, path string) toolrt.Invocation {
	return toolrt.Invocation{
		Scope: toolrt.Scope{Owner: owner, Branch: branch, Selection: sel},
		Name:  app.ToolReadFile,
		Args:  `{"file_path":"` + path + `"}`,
	}
}

// Read is the one reader of history images: an agent whose main model sees
// images, or that generates them, gets it without the file tools; a
// text-only agent with neither does not; inspect_image is gone.
func TestReadIsTheAttachmentReader(t *testing.T) {
	t.Parallel()
	cat := readCatalog(t, newFakeImageBlobs(), &fakeConvImages{})
	for _, tc := range []struct {
		name string
		sel  tool.Selection
		want []string
	}{
		{"vision agent", tool.Selection{Mode: "agent", MainAcceptsImages: true}, []string{"Read", "TaskStop", "write_stdin"}},
		{"image agent", tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}}, []string{"Read", "generate_image", "TaskStop", "write_stdin"}},
		{"text-only agent", tool.Selection{Mode: "agent"}, []string{"TaskStop", "write_stdin"}},
	} {
		if got := snapNames(first(cat.Select("alice", tc.sel))); !slices.Equal(got, tc.want) {
			t.Errorf("%s: Select = %v, want %v", tc.name, got, tc.want)
		}
	}
	if _, ok := cat.Snapshot("inspect_image"); ok {
		t.Fatal("inspect_image is still registered")
	}
	if got := cat.Groups(); slices.Contains(got, "vision") {
		t.Fatalf("Groups = %v, want no vision group", got)
	}
	read, _ := cat.Snapshot(app.ToolReadFile)
	if !strings.Contains(read.Desc, "attachment:/<node_id>/<n>") || !strings.Contains(string(read.ParamsJSON), "attachment:/<node_id>/<n> reference from conversation history") {
		t.Fatalf("Read declaration does not name attachment references: %s %s", read.Desc, read.ParamsJSON)
	}
}

// Read of attachment:/ works without the file tools: the image the branch
// sees is fitted, stored as a new copy and names its root original, also
// when the reference is itself a copy.
func TestReadAttachment(t *testing.T) {
	blobs := newFakeImageBlobs()
	blobs.seed("u/alice/images/orig", "image/png", makePNGBytes(t, 2400, 1200))
	blobs.seed("u/alice/images/copy", "image/png", makePNGBytes(t, 64, 64))
	root := resourceuri.AttachmentRef{Node: "n1", Index: 1}
	conv := &fakeConvImages{entries: map[string]fakeConvEntry{
		"alice|b1|n1|1":     {key: "u/alice/images/orig", mime: "image/png"},
		"alice|b1|n_copy|0": {key: "u/alice/images/copy", mime: "image/png", sourceRef: root},
	}}
	cat := readCatalog(t, blobs, conv)
	vision := tool.Selection{Mode: "agent", MainAcceptsImages: true}

	out, err := cat.Execute(context.Background(), readCall("alice", "b1", vision, "attachment:/n1/1"))
	if err != nil || out.IsError || len(out.Result.Parts) != 2 {
		t.Fatalf("Read attachment = (%+v, %v)", out, err)
	}
	if got := msg.ToolSourceRef(out.Result.Parts[1]); got != root {
		t.Fatalf("source = %+v, want %+v", got, root)
	}
	key, ok := msg.ToolBlobKey(out.Result.Parts[1])
	if !ok || key == "u/alice/images/orig" {
		t.Fatalf("copy key = %q, %v; want a new stored copy", key, ok)
	}
	if text := out.Result.Parts[0].Text; !strings.Contains(text, "Read image: attachment:/n1/1 (2400x1200") ||
		!strings.Contains(text, "original 2400x1200, displayed at 2000x1000") {
		t.Fatalf("summary = %q", text)
	}

	chained, err := cat.Execute(context.Background(), readCall("alice", "b1", vision, "attachment:/n_copy/0"))
	if err != nil || chained.IsError {
		t.Fatalf("Read of a copy = (%+v, %v)", chained, err)
	}
	if got := msg.ToolSourceRef(chained.Result.Parts[1]); got != root {
		t.Fatalf("copy of a copy names %+v, want the root %+v", got, root)
	}
}

// Read reads a stored image up to 32 MiB (files/domain.MaxFitSourceBytes):
// it asks the store for that bound, and the store enforces it.
func TestReadAttachmentReadsUpTo32MiB(t *testing.T) {
	t.Parallel()
	blobs := newFakeImageBlobs()
	blobs.seed("u/alice/images/big", "image/png", makePNGBytes(t, 64, 64))
	blobs.sizes["u/alice/images/big"] = 25 << 20
	conv := &fakeConvImages{entries: map[string]fakeConvEntry{"alice|b1|nbig|0": {key: "u/alice/images/big", mime: "image/png"}}}
	cat := readCatalog(t, blobs, conv)
	o, err := cat.Execute(context.Background(), readCall("alice", "b1", tool.Selection{Mode: "agent", MainAcceptsImages: true}, "attachment:/nbig/0"))
	if err != nil || o.IsError {
		t.Fatalf("Read of a 25 MiB attachment = (%+v, %v), want it read", o, err)
	}
	if !slices.Equal(blobs.reads, []int64{32 << 20}) {
		t.Fatalf("store asked with limits %v, want one read bounded at 32 MiB", blobs.reads)
	}
}

// What the branch cannot reach, an image over 32 MiB and a malformed reference
// are tool errors that say why, an oversized image is refused before its bytes
// are read, and a binary file attachment returns metadata rather than raw bytes.
func TestReadAttachmentRefusals(t *testing.T) {
	t.Parallel()
	blobs := newFakeImageBlobs()
	blobs.seed("u/alice/images/orig", "image/png", makePNGBytes(t, 8, 8))
	blobs.seed("u/o1/report.pdf", "application/pdf", []byte("%PDF-1.7\x00\x01"))
	blobs.seedMetaOnly("u/alice/images/huge", "image/png", 32<<20+1)
	conv := &fakeConvImages{entries: map[string]fakeConvEntry{
		"alice|b1|n1|0":   {key: "u/alice/images/orig", mime: "image/png"},
		"alice|b1|nbig|0": {key: "u/alice/images/huge", mime: "image/png"},
	}}
	vision := tool.Selection{Mode: "agent", MainAcceptsImages: true}
	for _, tc := range []struct {
		name   string
		conv   app.ConversationImages
		owner  kernel.OwnerID
		branch kernel.BranchID
		path   string
		want   string
	}{
		{"sibling branch", conv, "alice", "b2", "attachment:/n1/0", "not a stored attachment on this conversation branch"},
		{"another owner", conv, "bob", "b1", "attachment:/n1/0", "not a stored attachment on this conversation branch"},
		{"over 32 MiB", conv, "alice", "b1", "attachment:/nbig/0", "maximum readable size of 32.0MB"},
		{"leading zero", conv, "alice", "b1", "attachment:/n1/01", "malformed"},
		{"old image scheme", conv, "alice", "b1", "image://n1/0", "attachment:/n1/0"},
		{"no conversation", nil, "alice", "b1", "attachment:/n1/0", "cannot be read here"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat := readCatalog(t, blobs, tc.conv)
			o, err := cat.Execute(context.Background(), readCall(tc.owner, tc.branch, vision, tc.path))
			if err != nil || !o.IsError || !strings.Contains(o.Result.Parts[0].Text, tc.want) {
				t.Fatalf("got (%+v, %v), want a tool error saying %q", o, err, tc.want)
			}
		})
	}
	t.Run("a binary file attachment returns metadata", func(t *testing.T) {
		cat := readCatalog(t, blobs, fileConv{})
		o, err := cat.Execute(context.Background(), readCall("alice", "b1", vision, "attachment:/n1/0"))
		if err != nil || o.IsError || !strings.Contains(o.Result.Parts[0].Text, "Binary attachment: report.pdf") {
			t.Fatalf("got (%+v, %v), want binary attachment metadata", o, err)
		}
	})
	blobs.mu.Lock()
	defer blobs.mu.Unlock()
	if n := blobs.openCount["u/alice/images/huge"]; n != 0 {
		t.Fatalf("oversized image read %d time(s), want refused from its size", n)
	}
}

// Without the file tools Read refuses environment paths and space:/
// references; a web run may still page through the very file a web result
// the model sees was saved to, and nothing else: not another call's saved
// result, though it sits in the same place, nor one a non-web tool saved.
func TestReadNeedsFileToolsForPaths(t *testing.T) {
	t.Parallel()
	e := newEnv(t, append(generalTools(app.GeneralDeps{CloudSpace: newMemSpace()}), apptest.WebTools(fakeSearcher{}, fakeFetcher{})...))
	dir := t.TempDir()
	saved := func(name string) string {
		p := filepath.Join(dir, name+".txt")
		if err := os.WriteFile(p, []byte("saved\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	own, foreign, byExec := saved("own"), saved("foreign"), saved("exec")
	seen := tool.Collect([]tool.FileResult{
		{CallID: "n1", Tool: app.ToolWebFetch, Saved: own},
		{CallID: "n2", Tool: "exec_command", Saved: byExec},
	})
	notes := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notes, []byte("notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	vision := tool.Selection{Mode: "agent", MainAcceptsImages: true}
	web := tool.Selection{Mode: "agent", Groups: []string{app.GroupWeb}}
	for _, tc := range []struct {
		name string
		sel  tool.Selection
		path string
		ok   bool
	}{
		{"vision agent, environment path", vision, notes, false},
		{"vision agent, space reference", vision, "space:/notes.txt", false},
		{"vision agent, its saved web result", vision, own, false},
		{"web run, its saved web result", web, own, true},
		{"web run, another call's saved result", web, foreign, false},
		{"web run, a result exec_command saved", web, byExec, false},
		{"web run, environment path", web, notes, false},
		{"web run, space reference", web, "space:/notes.txt", false},
		{"file tools, environment path", allGroups, notes, true},
		{"file tools, another call's saved result", allGroups, foreign, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := e.inv(app.ToolReadFile, `{"file_path":"`+tc.path+`"}`)
			inv.Selection, inv.Files = tc.sel, seen
			o := e.exec(t, inv)
			if tc.ok && o.IsError {
				t.Fatalf("Read %s = %q, want it read", tc.path, o.Result.Parts[0].Text)
			}
			if !tc.ok && (!o.IsError || !strings.Contains(o.Result.Parts[0].Text, "file tools")) {
				t.Fatalf("Read %s = %+v, want refused for lack of the file tools", tc.path, o.Result)
			}
		})
	}
}
