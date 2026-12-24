//go:build darwin || linux

package app_test

import (
	"testing"

	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func TestDeleteCloudFile(t *testing.T) {
	t.Parallel()
	space := newMemSpace()
	p, err := filesdomain.ParsePath(".agents/memories/global/cards/old.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := space.Put(t.Context(), owner, p, []byte("hello"), "text/markdown", nil); err != nil {
		t.Fatal(err)
	}

	s := newCloudSession(t, space)
	ref := "space:/.agents/memories/global/cards/old.md"

	// Without prior Read/Write witness, Delete must refuse.
	wantText(t, s.callNoWorld(t, app.ToolDeleteFile, args("file_path", ref)), true, "read")

	// Read establishes the witness.
	readOut := s.callNoWorld(t, app.ToolReadFile, args("file_path", ref))
	if readOut.IsError || readOut.File == nil {
		t.Fatalf("Read failed: %+v", readOut)
	}

	// External modification after Read causes Delete to fail with conflict and keep the file.
	if _, err := space.Put(t.Context(), owner, p, []byte("updated externally"), "text/markdown", nil); err != nil {
		t.Fatal(err)
	}
	wantText(t, s.callNoWorld(t, app.ToolDeleteFile, args("file_path", ref)), true, domain.ErrModifiedSinceRead.Error())
	if _, err := space.Stat(t.Context(), owner, p); err != nil {
		t.Fatalf("file must remain after conflict: %v", err)
	}

	// Re-read refreshes the witness; Delete then succeeds and returns Invalid state.
	readOut = s.callNoWorld(t, app.ToolReadFile, args("file_path", ref))
	if readOut.IsError || readOut.File == nil {
		t.Fatalf("re-Read failed: %+v", readOut)
	}

	delOut := s.callNoWorld(t, app.ToolDeleteFile, args("file_path", ref))
	if delOut.IsError {
		t.Fatalf("Delete failed: %+v", delOut)
	}
	if delOut.File == nil || !delOut.File.Invalid {
		t.Fatalf("Delete must return Invalid FileState to clear witness, got %+v", delOut.File)
	}
	if _, err := space.Stat(t.Context(), owner, p); err == nil {
		t.Fatal("file still exists after Delete")
	}

	// Deleting a missing file fails cleanly.
	wantText(t, s.callNoWorld(t, app.ToolDeleteFile, args("file_path", ref)), true, "File does not exist")
	// Deleting a directory or attachment:/ fails cleanly.
	wantText(t, s.callNoWorld(t, app.ToolDeleteFile, args("file_path", "space:/.agents/memories/")), true, "directory")
	wantText(t, s.callNoWorld(t, app.ToolDeleteFile, args("file_path", "attachment:/n1/0")), true, "attachment:/")
}

func TestDeletePathPolicyEnforced(t *testing.T) {
	t.Parallel()
	space := newMemSpace()
	sumPath, _ := filesdomain.ParsePath(".agents/memories/global/summary.md")
	_, _ = space.Put(t.Context(), owner, sumPath, []byte("## Active Cards\n"), "text/markdown", nil)

	policy := &toolrt.PathPolicy{
		AllowOnly: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"}},
		DenyWrite: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories/global/summary.md"}},
	}
	e := newEnv(t, generalTools(app.GeneralDeps{CloudSpace: space}))
	ref := "space:/.agents/memories/global/summary.md"

	invRead := e.inv(app.ToolReadFile, jsonArgs(args("file_path", ref)))
	invRead.World = nil
	invRead.PathPolicy = policy
	readOut := e.exec(t, invRead)
	if readOut.IsError || readOut.File == nil {
		t.Fatalf("Read summary failed: %+v", readOut)
	}

	invDel := e.inv(app.ToolDeleteFile, jsonArgs(args("file_path", ref)))
	invDel.World = nil
	invDel.PathPolicy = policy
	invDel.Files = tool.Collect([]tool.FileResult{{CallID: string(invRead.Exec), State: readOut.File}})
	delOut := e.exec(t, invDel)
	if !delOut.IsError {
		t.Fatalf("expected DenyWrite to block Delete of summary.md, got %+v", delOut)
	}
	if _, err := space.Stat(t.Context(), owner, sumPath); err != nil {
		t.Fatalf("summary.md was deleted despite DenyWrite: %v", err)
	}
}
