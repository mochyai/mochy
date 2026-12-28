//go:build darwin || linux

package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func unmarshalToolDisplay[T any](t *testing.T, raw json.RawMessage, key string) T {
	t.Helper()
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("expected JSON object display in %s (err=%v)", raw, err)
	}
	if _, hasLegacy := env["tool_display"]; hasLegacy {
		t.Fatalf("unexpected legacy tool_display wrapper in %s", raw)
	}
	val, ok := env[key]
	if !ok || len(val) == 0 || string(val) == "null" {
		t.Fatalf("expected %q display in %s", key, raw)
	}
	var out T
	if err := json.Unmarshal(val, &out); err != nil {
		t.Fatalf("unmarshal %q display from %s: %v", key, raw, err)
	}
	return out
}

func TestReadDisplayBothRepeatReadPathsAndEOF(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "local.txt", "one\ntwo\nthree\n")
	s.put(t, "empty.txt", "")

	// Full world read reaches EOF -> TotalLines == 3.
	o := s.call(t, app.ToolReadFile, args("file_path", "local.txt"))
	if o.IsError {
		t.Fatalf("Read local.txt error: %s", text(o))
	}
	rd := unmarshalToolDisplay[domain.ReadDisplay](t, o.Display, domain.DisplayKeyRead)
	if rd.Target != "local.txt" || rd.StartLine != 1 || rd.NumLines != 3 || rd.TotalLines != 3 || rd.Unchanged {
		t.Fatalf("full read display = %+v", rd)
	}

	// Repeat world read fast path (readWorldFile) -> Unchanged=true.
	oRepeat := s.call(t, app.ToolReadFile, args("file_path", "local.txt"))
	rdRepeat := unmarshalToolDisplay[domain.ReadDisplay](t, oRepeat.Display, domain.DisplayKeyRead)
	if !rdRepeat.Unchanged || rdRepeat.Target != "local.txt" {
		t.Fatalf("repeat world read display = %+v, want Unchanged=true", rdRepeat)
	}

	// Ranged read hitting limit before EOF -> TotalLines omitted (0).
	oRange := s.call(t, app.ToolReadFile, args("file_path", "local.txt", "offset", 1, "limit", 2))
	rdRange := unmarshalToolDisplay[domain.ReadDisplay](t, oRange.Display, domain.DisplayKeyRead)
	if rdRange.StartLine != 1 || rdRange.NumLines != 2 || rdRange.TotalLines != 0 {
		t.Fatalf("ranged read display = %+v, want StartLine=1 NumLines=2 TotalLines=0", rdRange)
	}

	// Empty file -> NumLines == 0.
	oEmpty := s.call(t, app.ToolReadFile, args("file_path", "empty.txt"))
	rdEmpty := unmarshalToolDisplay[domain.ReadDisplay](t, oEmpty.Display, domain.DisplayKeyRead)
	if rdEmpty.NumLines != 0 || rdEmpty.TotalLines != 0 || rdEmpty.Unchanged {
		t.Fatalf("empty read display = %+v", rdEmpty)
	}

	// PastEnd read -> NumLines == 0 and TotalLines == 3.
	oPast := s.call(t, app.ToolReadFile, args("file_path", "local.txt", "offset", 10))
	rdPast := unmarshalToolDisplay[domain.ReadDisplay](t, oPast.Display, domain.DisplayKeyRead)
	if rdPast.NumLines != 0 || rdPast.TotalLines != 3 || rdPast.StartLine != 10 {
		t.Fatalf("past-end read display = %+v, want StartLine=10 NumLines=0 TotalLines=3", rdPast)
	}

	// Cloud read + repeat cloud read fast path (readOpened) -> Unchanged=true.
	sp := newMemSpace()
	sp.seed("notes.txt", "alpha\nbeta\ngamma\n")
	cs := newCloudSession(t, sp)
	oCloud := cs.callNoWorld(t, app.ToolReadFile, args("file_path", "space:/notes.txt"))
	if oCloud.IsError {
		t.Fatalf("Read cloud error: %s", text(oCloud))
	}
	rdCloud := unmarshalToolDisplay[domain.ReadDisplay](t, oCloud.Display, domain.DisplayKeyRead)
	if rdCloud.Target != "space:/notes.txt" || rdCloud.NumLines != 3 || rdCloud.TotalLines != 3 || rdCloud.Unchanged {
		t.Fatalf("cloud read display = %+v", rdCloud)
	}
	oCloudRepeat := cs.callNoWorld(t, app.ToolReadFile, args("file_path", "space:/notes.txt"))
	rdCloudRepeat := unmarshalToolDisplay[domain.ReadDisplay](t, oCloudRepeat.Display, domain.DisplayKeyRead)
	if !rdCloudRepeat.Unchanged || rdCloudRepeat.Target != "space:/notes.txt" {
		t.Fatalf("repeat cloud read display = %+v, want Unchanged=true", rdCloudRepeat)
	}
}

func TestDeleteDisplayFileEmptyDirAndNonEmptyDir(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "single.txt", "x\n")
	// Read single.txt first to satisfy witness requirement.
	if o := s.call(t, app.ToolReadFile, args("file_path", "single.txt")); o.IsError {
		t.Fatalf("Read single.txt: %s", text(o))
	}
	oFile := s.call(t, app.ToolDeleteFile, args("file_path", "single.txt"))
	if oFile.IsError {
		t.Fatalf("Delete single.txt: %s", text(oFile))
	}
	ddFile := unmarshalToolDisplay[domain.DeleteDisplay](t, oFile.Display, domain.DisplayKeyDelete)
	if ddFile.IsDir || ddFile.DeletedCount == nil || *ddFile.DeletedCount != 1 {
		t.Fatalf("file delete display = %+v", ddFile)
	}

	// Recursive directory deletes in Cloud Space emit is_dir=true and exact deleted_count.
	sp := newMemSpace()
	sp.seed("dir/a.txt", "a\n")
	sp.seed("dir/b.txt", "b\n")
	cs := newCloudSession(t, sp)

	// Non-empty directory delete emits DeletedCount=2.
	oDir := cs.callNoWorld(t, app.ToolDeleteFile, args("file_path", "space:/dir", "recursive", true))
	if oDir.IsError {
		t.Fatalf("Delete dir: %s", text(oDir))
	}
	ddDir := unmarshalToolDisplay[domain.DeleteDisplay](t, oDir.Display, domain.DisplayKeyDelete)
	if !ddDir.IsDir || ddDir.DeletedCount == nil || *ddDir.DeletedCount != 2 {
		t.Fatalf("non-empty dir delete display = %+v, want is_dir=true deleted_count=2", ddDir)
	}

	// Empty directory delete via NewDeleteDisplay distinguishes count=0 from nil.
	ddZero := domain.NewDeleteDisplay("space:/empty", true, 0)
	if !ddZero.IsDir || ddZero.DeletedCount == nil || *ddZero.DeletedCount != 0 {
		t.Fatalf("empty dir DeleteDisplay = %+v, want is_dir=true deleted_count=0", ddZero)
	}
}

func TestGlobAndTreeDisplayLocalAndCloud(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "src/one.go", "package one")
	s.put(t, "src/two.go", "package two")

	// Local Glob
	oGlob := s.call(t, app.ToolGlob, args("pattern", "**/*.go"))
	gd := unmarshalToolDisplay[domain.GlobDisplay](t, oGlob.Display, domain.DisplayKeyGlob)
	if gd.Total != 2 || len(gd.Files) != 2 || gd.NoMatches || gd.Truncated {
		t.Fatalf("local glob display = %+v", gd)
	}

	// Local Tree with default path.
	oLocalTree := s.call(t, app.ToolTree, map[string]any{})
	tdLocal := unmarshalToolDisplay[domain.TreeDisplay](t, oLocalTree.Display, domain.DisplayKeyTree)
	if tdLocal.Target != "." || len(tdLocal.Entries) == 0 {
		t.Fatalf("local tree display = %+v", tdLocal)
	}

	sp := newMemSpace()
	sp.seed("docs/a.md", "a")
	sp.seed("docs/sub/b.md", "b")
	cs := newCloudSession(t, sp)

	// Cloud Glob
	oCloudGlob := cs.callNoWorld(t, app.ToolGlob, args("path", "space:/docs", "pattern", "**/*.md"))
	gdCloud := unmarshalToolDisplay[domain.GlobDisplay](t, oCloudGlob.Display, domain.DisplayKeyGlob)
	if gdCloud.Total != 2 || len(gdCloud.Files) != 2 || gdCloud.NoMatches {
		t.Fatalf("cloud glob display = %+v", gdCloud)
	}

	// Cloud Tree preserves space:/ target.
	oCloudTree := cs.callNoWorld(t, app.ToolTree, args("path", "space:/docs"))
	tdCloud := unmarshalToolDisplay[domain.TreeDisplay](t, oCloudTree.Display, domain.DisplayKeyTree)
	if !strings.HasPrefix(tdCloud.Target, "space:/docs") || tdCloud.Total == 0 || len(tdCloud.Entries) == 0 {
		t.Fatalf("cloud tree display = %+v", tdCloud)
	}
}

type exitOverrideWorld struct {
	execenv.World
	proc exitOverrideProcess
}

func (w exitOverrideWorld) Process() execenv.Process { return w.proc }

type exitOverrideProcess struct {
	execenv.Process
	exit execenv.Exit
}

func (p exitOverrideProcess) Read(_ context.Context, _ execenv.StartKey, off int64, _ int) (execenv.Chunk, error) {
	e := p.exit
	return execenv.Chunk{Data: []byte("tail\n"), Next: off + 5, Exit: &e}, nil
}

type exitOverrideWorlds struct {
	world execenv.World
}

func (o exitOverrideWorlds) Open(context.Context, execenv.Ref) (execenv.World, error) {
	return o.world, nil
}

// write_stdin must preserve Aborted/Lost from exit so abnormally ended sessions
// never emit exit_code: 0.
func TestWriteStdinAbortedAndLostOmitExitCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		exit execenv.Exit
	}{
		{"aborted", execenv.Exit{Aborted: true}},
		{"lost", execenv.Exit{Lost: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			se := frozenEnv(t)
			invBg, oBg := se.backgroundAt(t, "ready", "echo ready; sleep 30")
			sess := newSessions(wallClock{})
			sess.add(t, invBg, oBg)
			wrapped := exitOverrideWorld{World: se.world, proc: exitOverrideProcess{Process: se.world.Process(), exit: tc.exit}}
			cat, err := app.RegisterTools(context.Background(), app.Deps{Clock: wallClock{}},
				app.GeneralTools(app.GeneralDeps{Sessions: sess, Reads: sess, Worlds: exitOverrideWorlds{world: wrapped}, Clock: wallClock{}}))
			if err != nil {
				t.Fatal(err)
			}
			o, err := cat.Execute(context.Background(), toolrt.Invocation{
				Scope: toolrt.Scope{Owner: owner, Run: "r1", Branch: invBg.Branch, Exec: "x_stdin", Selection: tool.Selection{Mode: "agent", Groups: []string{app.GroupShell}}},
				Name:  app.ToolWriteStdin,
				Args:  jsonArgs(map[string]any{"session_id": string(invBg.Exec), "yield_time_ms": 20}),
			})
			if err != nil {
				t.Fatalf("write_stdin %s execute err: %v", tc.name, err)
			}
			cd := unmarshalToolDisplay[domain.CommandDisplay](t, o.Display, domain.DisplayKeyCommand)
			if cd.Exited || cd.ExitCode != nil || cd.Aborted != tc.exit.Aborted || cd.Lost != tc.exit.Lost {
				t.Fatalf("write_stdin %s display = %+v, want Exited=false ExitCode=nil Aborted=%v Lost=%v",
					tc.name, cd, tc.exit.Aborted, tc.exit.Lost)
			}
		})
	}
}

func TestExecCommandStdinAndCreatedNoteSyncDisplay(t *testing.T) {
	t.Parallel()
	se := frozenEnv(t)
	o := se.exec(t, se.inv(app.ToolExecCommand, execArgs("echo hello-display")))
	if o.IsError {
		t.Fatalf("exec_command failed: %s", text(o))
	}
	cd := unmarshalToolDisplay[domain.CommandDisplay](t, o.Display, domain.DisplayKeyCommand)
	if !cd.Exited || cd.ExitCode == nil || *cd.ExitCode != 0 || cd.HeaderLines <= 0 {
		t.Fatalf("unexpected exec display: %+v", cd)
	}
	// Verify HeaderLines slices exact stdout.
	body := text(o)
	for range cd.HeaderLines {
		nl := strings.IndexByte(body, '\n')
		if nl < 0 {
			t.Fatalf("HeaderLines=%d exceeded output lines in %q", cd.HeaderLines, text(o))
		}
		body = body[nl+1:]
	}
	if strings.TrimSpace(body) != "hello-display" {
		t.Fatalf("sliced body = %q, want hello-display", body)
	}

	// Start a background session, poll with write_stdin, and stop via TaskStop.
	invBg, oStart := se.backgroundAt(t, "ready", "echo ready; sleep 30")
	cdStart := unmarshalToolDisplay[domain.CommandDisplay](t, oStart.Display, domain.DisplayKeyCommand)
	if cdStart.Exited || cdStart.SessionID == "" {
		t.Fatalf("expected running session_id, got %+v", cdStart)
	}
	oPoll := se.stdin(t, invBg.Exec, "", "yield_time_ms", 20)
	cdPoll := unmarshalToolDisplay[domain.CommandDisplay](t, oPoll.Display, domain.DisplayKeyCommand)
	if cdPoll.Action != "poll" || cdPoll.SessionID != string(invBg.Exec) {
		t.Fatalf("unexpected write_stdin poll display: %+v", cdPoll)
	}
	se.s.stop = func(_ context.Context, id kernel.ExecID) (string, error) {
		text, _ := domain.FormatPollWithDisplay("", string(id), "", domain.Poll{Wall: time.Second, Exited: true, ExitCode: 143, Output: "stopped\n"}, 0, "", "", false, false)
		return text, nil
	}
	oStop := se.exec(t, se.inv(domain.ToolTaskStop, jsonArgs(map[string]any{"task_id": string(invBg.Exec)})))
	cdStop := unmarshalToolDisplay[domain.CommandDisplay](t, oStop.Display, domain.DisplayKeyCommand)
	if cdStop.Action != "stop" || cdStop.SessionID != string(invBg.Exec) || !cdStop.Exited || cdStop.ExitCode == nil || *cdStop.ExitCode != 143 {
		t.Fatalf("unexpected TaskStop display: %+v", cdStop)
	}
}

func TestCloudGlobScanLimitDisplayNotNoMatches(t *testing.T) {
	t.Parallel()
	sp := newMemSpace()
	// Seed > cloudGlobMaxScan (10000) files that do not match the pattern to trigger truncated=true with 0 hits.
	for i := range 10005 {
		sp.seed(fmt.Sprintf("dir/file_%05d.txt", i), "x")
	}
	s := newCloudSession(t, sp)
	o := s.callNoWorld(t, app.ToolGlob, args("path", "space:/dir", "pattern", "*.nevermatch"))
	if o.IsError {
		t.Fatalf("cloud glob scan limit failed: %s", text(o))
	}
	gd := unmarshalToolDisplay[domain.GlobDisplay](t, o.Display, domain.DisplayKeyGlob)
	if !gd.Truncated || gd.NoMatches || len(gd.Files) != 0 || gd.Total != 0 {
		t.Fatalf("scan-limited 0-hit cloud glob display = %+v, want truncated=true no_matches=false", gd)
	}
	if !slices.Equal(gd.Files, nil) {
		t.Fatalf("unexpected files: %v", gd.Files)
	}
}
