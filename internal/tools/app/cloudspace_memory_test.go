//go:build darwin || linux

package app_test

import (
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// In a cloud deployment the memory librarian has no World and is jailed to the
// memory root of the cloud space: the file tools maintain cards there through
// the space with strict entry-token CAS, everything outside the root is
// denied, and Grep, which only searches a World, is unavailable.
func TestCloudMemoryLibrarianWithoutWorld(t *testing.T) {
	const (
		card    = ".agents/memories/global/cards/topic.md"
		summary = ".agents/memories/global/summary.md"
		newCard = ".agents/memories/global/cards/fresh.md"
		outside = "notes/private.txt"
	)
	sp := newMemSpace()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sp.seedAt(summary, "# Memory\n", base)
	sp.seedAt(card, "fact: alpha\nother: beta\n", base.Add(time.Second))
	sp.seed(outside, "secret\n")
	e := newEnv(t, generalTools(app.GeneralDeps{CloudSpace: sp}))
	jail := toolrt.AllowOnlyPaths(toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"})

	var results []tool.FileResult
	call := func(name string, a map[string]any) toolrt.Outcome {
		t.Helper()
		inv := e.inv(name, jsonArgs(a))
		inv.World, inv.PathPolicy, inv.Files = nil, jail, tool.Collect(results)
		o := e.exec(t, inv)
		results = append(results, tool.FileResult{CallID: string(inv.Exec), State: o.File, Notices: o.Notices})
		return o
	}

	wantExact(t, call(app.ToolGlob, args("pattern", "**/*.md", "path", resourceuri.FormatSpace(".agents/memories"))),
		false, resourceuri.FormatSpace(card)+"\n"+resourceuri.FormatSpace(summary))

	read := call(app.ToolReadFile, args("file_path", resourceuri.FormatSpace(card)))
	wantText(t, read, false, "fact: alpha")
	if read.File == nil || read.File.World != "space:space-1" || read.File.Path != card {
		t.Fatalf("Read FileState = %+v, want bound to space-1 %s", read.File, card)
	}

	wantText(t, call(app.ToolEditFile, args("file_path", resourceuri.FormatSpace(card), "old_string", "alpha", "new_string", "gamma")),
		false, "has been updated successfully")
	if got, _ := sp.contentOf(card); got != "fact: gamma\nother: beta\n" {
		t.Fatalf("edited card = %q", got)
	}

	// Another writer moves the card on: the librarian's witness token is stale.
	sp.seed(card, "fact: from elsewhere\n")
	putsBefore := sp.puts.Load()
	wantText(t, call(app.ToolWriteFile, args("file_path", resourceuri.FormatSpace(card), "content", "fact: clobber\n")),
		true, domain.ErrModifiedSinceRead.Error())
	if got, _ := sp.contentOf(card); got != "fact: from elsewhere\n" {
		t.Fatalf("stale Write overwrote the card: %q", got)
	}
	if sp.puts.Load() != putsBefore {
		t.Fatalf("stale Write reached the space %d times", sp.puts.Load()-putsBefore)
	}

	// Creating a card commits with an empty expected token.
	created := call(app.ToolWriteFile, args("file_path", resourceuri.FormatSpace(newCard), "content", "fact: new\n"))
	wantText(t, created, false, "File created successfully")
	if got, _ := sp.contentOf(newCard); got != "fact: new\n" || created.File == nil || created.File.Version != string(sp.tokens[newCard]) {
		t.Fatalf("created card = %q state %+v", got, created.File)
	}

	// Outside the memory root every file tool is denied before touching the space.
	putsBefore, getsBefore := sp.puts.Load(), sp.gets.Load()
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{app.ToolReadFile, args("file_path", resourceuri.FormatSpace(outside))},
		{app.ToolWriteFile, args("file_path", resourceuri.FormatSpace("notes/new.txt"), "content", "x")},
		{app.ToolEditFile, args("file_path", resourceuri.FormatSpace(outside), "old_string", "secret", "new_string", "x")},
		{app.ToolGlob, args("pattern", "**/*", "path", resourceuri.FormatSpace("notes"))},
	} {
		if o := call(tc.name, tc.args); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
			t.Fatalf("%s outside the memory root = %+v, want ErrPathDenied", tc.name, o)
		}
	}
	if sp.puts.Load() != putsBefore || sp.gets.Load() != getsBefore {
		t.Fatalf("denied calls reached the space: puts=%d gets=%d", sp.puts.Load()-putsBefore, sp.gets.Load()-getsBefore)
	}
	if got, _ := sp.contentOf(outside); got != "secret\n" {
		t.Fatalf("outside file changed: %q", got)
	}

	// Grep refuses space:/ paths directly with Copy guidance and denies native
	// World paths under the cloud-only policy without reaching any World.
	oSpace := call(app.ToolGrep, args("pattern", "fact", "path", resourceuri.FormatSpace(".agents/memories")))
	wantText(t, oSpace, true, domain.ToolCopy)
	wantText(t, oSpace, true, "not File Space (space:/)")
	if oNative := call(app.ToolGrep, args("pattern", "fact", "path", ".")); !oNative.IsError || !errors.Is(oNative.Err, toolrt.ErrPathDenied) {
		t.Fatalf("Grep on native path under cloud-only policy = %+v, want ErrPathDenied", oNative)
	}
}
