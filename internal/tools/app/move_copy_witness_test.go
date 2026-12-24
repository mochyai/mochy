//go:build darwin || linux

package app_test

import (
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// TestMoveAndCopyPropagateWitness verifies that single-file Move and Copy carry
// a valid read/write FileState witness to the destination (enabling immediate
// Edit or Delete without re-reading), while never fabricating a witness when
// the source was unread.
func TestMoveAndCopyPropagateWitness(t *testing.T) {
	t.Parallel()
	sp := newExtendedSpace()
	sp.seed("docs/read.txt", "hello world\n")
	sp.seed("docs/unread.txt", "secret\n")

	atts := newMockAttachmentStore()
	atts.add("n1", 0, "att/note", "note.txt", "text/plain", []byte("alpha line\n"))
	atts.add("n1", 1, "att/unread", "unread.txt", "text/plain", []byte("beta line\n"))
	sp.attBodies["att/note"] = []byte("alpha line\n")

	e := newEnv(t, generalTools(app.GeneralDeps{
		CloudSpace:   sp,
		Images:       atts,
		Conversation: atts,
		Clock:        wallClock{},
	}))

	var results []tool.FileResult
	call := func(name string, a map[string]any) toolrt.Outcome {
		t.Helper()
		inv := e.inv(name, jsonArgs(a))
		inv.Branch = "b1"
		inv.Files = tool.Collect(results)
		o := e.exec(t, inv)
		results = append(results, tool.FileResult{CallID: string(inv.Exec), State: o.File, Notices: o.Notices})
		return o
	}

	wantWitness := func(o toolrt.Outcome, wantSpace bool, wantPathSuffix string) {
		t.Helper()
		if o.File == nil || o.File.Invalid || o.File.Truncated || o.File.Version == "" {
			t.Fatalf("missing or invalid propagated FileState for %s: %+v", wantPathSuffix, o.File)
		}
		isSpace := strings.HasPrefix(o.File.World, "space:")
		if isSpace != wantSpace || !strings.HasSuffix(o.File.Path, wantPathSuffix) {
			t.Fatalf("propagated FileState = %+v, want space=%v pathSuffix=%q", o.File, wantSpace, wantPathSuffix)
		}
	}

	// 1. World: Write -> Move carries witness -> immediate Delete succeeds without re-reading.
	wantText(t, call(app.ToolWriteFile, args("file_path", "w1.txt", "content", "one\n")), false, "created")
	mvWorld := call(domain.ToolMove, args("source", "w1.txt", "dest", "w2.txt"))
	wantText(t, mvWorld, false, `"moved_files":1`)
	wantWitness(mvWorld, false, "w2.txt")
	wantText(t, call(app.ToolDeleteFile, args("file_path", "w2.txt")), false, "deleted")

	// 2. World: Write -> Copy carries witness -> immediate Delete succeeds; unread source -> Move fabricates no witness.
	wantText(t, call(app.ToolWriteFile, args("file_path", "c1.txt", "content", "foo\n")), false, "created")
	cpWorld := call(domain.ToolCopy, args("source", "c1.txt", "dest", "c2.txt"))
	wantText(t, cpWorld, false, `"new":1`)
	wantWitness(cpWorld, false, "c2.txt")
	wantText(t, call(app.ToolDeleteFile, args("file_path", "c2.txt")), false, "deleted")

	tgt, err := e.world.FS().Resolve(testCtx(t), "unread_local.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.world.FS().Write(testCtx(t), tgt, []byte("untouched\n"), execenv.Any()); err != nil {
		t.Fatal(err)
	}
	mvUnreadWorld := call(domain.ToolMove, args("source", "unread_local.txt", "dest", "unread_moved.txt"))
	wantText(t, mvUnreadWorld, false, `"moved_files":1`)
	if mvUnreadWorld.File != nil {
		t.Fatalf("Move of unread World file fabricated FileState: %+v", mvUnreadWorld.File)
	}
	wantText(t, call(app.ToolDeleteFile, args("file_path", "unread_moved.txt")), true, "not been read")

	// 3. Space: Read -> Move carries witness -> Copy carries witness -> Delete succeeds; unread Space -> Move fabricates no witness.
	wantText(t, call(app.ToolReadFile, args("file_path", "space:/docs/read.txt")), false, "hello world")
	mvSpace := call(domain.ToolMove, args("source", "space:/docs/read.txt", "dest", "space:/docs/moved.txt"))
	wantText(t, mvSpace, false, `"moved_files":1`)
	wantWitness(mvSpace, true, "docs/moved.txt")
	cpSpace := call(domain.ToolCopy, args("source", "space:/docs/moved.txt", "dest", "space:/docs/copied.txt"))
	wantText(t, cpSpace, false, `"new":1`)
	wantWitness(cpSpace, true, "docs/copied.txt")
	wantText(t, call(app.ToolDeleteFile, args("file_path", "space:/docs/moved.txt")), false, "deleted")
	wantText(t, call(app.ToolDeleteFile, args("file_path", "space:/docs/copied.txt")), false, "deleted")

	mvUnreadSpace := call(domain.ToolMove, args("source", "space:/docs/unread.txt", "dest", "space:/docs/unread_moved.txt"))
	wantText(t, mvUnreadSpace, false, `"moved_files":1`)
	if mvUnreadSpace.File != nil {
		t.Fatalf("Move of unread Space file fabricated FileState: %+v", mvUnreadSpace.File)
	}
	wantText(t, call(app.ToolDeleteFile, args("file_path", "space:/docs/unread_moved.txt")), true, "not been read")

	// 4. Cross-space and Attachment: Read attachment -> Copy to World & Space carry witness; Space <-> World carry witness.
	wantText(t, call(app.ToolReadFile, args("file_path", "attachment:/n1/0")), false, "alpha line")
	cpAttWorld := call(domain.ToolCopy, args("source", "attachment:/n1/0", "dest", "from_att.txt"))
	wantText(t, cpAttWorld, false, `"new":1`)
	wantWitness(cpAttWorld, false, "from_att.txt")
	cpAttSpace := call(domain.ToolCopy, args("source", "attachment:/n1/0", "dest", "space:/docs/from_att.txt"))
	wantText(t, cpAttSpace, false, `"new":1`)
	wantWitness(cpAttSpace, true, "docs/from_att.txt")

	cpSpaceToWorld := call(domain.ToolCopy, args("source", "space:/docs/from_att.txt", "dest", "pulled_att.txt"))
	wantText(t, cpSpaceToWorld, false, `"new":1`)
	wantWitness(cpSpaceToWorld, false, "pulled_att.txt")
	cpWorldToSpace := call(domain.ToolCopy, args("source", "pulled_att.txt", "dest", "space:/docs/pushed_att.txt"))
	wantText(t, cpWorldToSpace, false, `"new":1`)
	wantWitness(cpWorldToSpace, true, "docs/pushed_att.txt")

	wantText(t, call(app.ToolDeleteFile, args("file_path", "from_att.txt")), false, "deleted")
	wantText(t, call(app.ToolDeleteFile, args("file_path", "space:/docs/from_att.txt")), false, "deleted")
	wantText(t, call(app.ToolDeleteFile, args("file_path", "pulled_att.txt")), false, "deleted")
	wantText(t, call(app.ToolDeleteFile, args("file_path", "space:/docs/pushed_att.txt")), false, "deleted")

	// Unread attachment Copy must not fabricate a witness on the destination.
	cpUnread := call(domain.ToolCopy, args("source", "attachment:/n1/1", "dest", "unread_att.txt"))
	wantText(t, cpUnread, false, `"new":1`)
	if cpUnread.File != nil {
		t.Fatalf("Copy of unread attachment fabricated FileState: %+v", cpUnread.File)
	}
	wantText(t, call(app.ToolDeleteFile, args("file_path", "unread_att.txt")), true, "not been read")

	// Stale witness must NOT be laundered when source changed externally before Move/Copy.
	wantText(t, call(app.ToolWriteFile, args("file_path", "stale_src.txt", "content", "v1\n")), false, "created")
	staleTgt, err := e.world.FS().Resolve(testCtx(t), "stale_src.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.world.FS().Write(testCtx(t), staleTgt, []byte("external-v2\n"), execenv.Any()); err != nil {
		t.Fatal(err)
	}
	wantText(t, call(domain.ToolCopy, args("source", "stale_src.txt", "dest", "stale_copied.txt")), false, `"new":1`)
	wantText(t, call(app.ToolDeleteFile, args("file_path", "stale_copied.txt")), true, "not been read")
	wantText(t, call(domain.ToolMove, args("source", "stale_src.txt", "dest", "stale_moved.txt")), false, `"moved_files":1`)
	wantText(t, call(app.ToolDeleteFile, args("file_path", "stale_moved.txt")), true, "not been read")
}
