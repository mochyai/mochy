//go:build darwin || linux

package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func TestPathPolicyEnforcedAcrossFileAndCloudTools(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := newMemSpace()
	sp.seed(".agents/memories/global/summary.md", "hello memory\n")
	sp.seed("notes/todo.txt", "buy milk\n")

	worldDir := t.TempDir()
	w, err := execenv.NewRootWorld(worldDir)
	if err != nil {
		t.Fatal(err)
	}
	memTarget, err := w.FS().Resolve(ctx, "mem/card.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.FS().Write(ctx, memTarget, []byte("local mem\n"), execenv.CreateIfAbsent()); err != nil {
		t.Fatal(err)
	}
	otherTarget, err := w.FS().Resolve(ctx, "other/note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.FS().Write(ctx, otherTarget, []byte("other\n"), execenv.CreateIfAbsent()); err != nil {
		t.Fatal(err)
	}

	clk := wallclock.Clock{}
	tools := app.GeneralTools(app.GeneralDeps{CloudSpace: sp, Clock: clk, MaxFileSize: 1 << 20})
	cat, err := app.RegisterTools(ctx, app.Deps{Clock: clk}, tools)
	if err != nil {
		t.Fatal(err)
	}
	sel := tool.Selection{Mode: "agent", Groups: []string{"fs", domain.GroupS3}}

	call := func(policy *toolrt.PathPolicy, files *tool.FileContext, name string, args map[string]any) toolrt.Outcome {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		o, err := cat.Execute(ctx, toolrt.Invocation{
			Scope: toolrt.Scope{
				Owner: owner, Run: "r1", Selection: sel, World: w,
				Files: files, PathPolicy: policy,
			},
			Name: name, Args: string(raw),
		})
		if err != nil {
			t.Fatalf("%s: execute error %v", name, err)
		}
		return o
	}

	// 1. Librarian jail: AllowOnly on cloud .agents/memories and world mem/
	// covers reads, writes, edits, deletes, and both endpoints of cloud_push/cloud_pull.
	jail := toolrt.AllowOnlyPaths(
		toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"},
		toolrt.PathRule{Space: toolrt.PathSpaceWorld, Prefix: worldDir + "/mem"},
	)

	// Reads outside the jail are denied; reads inside succeed.
	for _, name := range []string{domain.ToolFileDownloadLink, domain.ToolFileInfo} {
		if o := call(jail, nil, name, map[string]any{"path": "space:/notes/todo.txt"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
			t.Fatalf("%s outside root = %+v, want ErrPathDenied", name, o)
		}
		if o := call(jail, nil, name, map[string]any{"path": "space:/.agents/memories/global/summary.md"}); o.IsError {
			t.Fatalf("%s inside root = %+v", name, o)
		}
	}
	if o := call(jail, nil, app.ToolReadFile, map[string]any{"file_path": "space:/notes/todo.txt"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed cloud Read outside root = %+v, want ErrPathDenied", o)
	}
	if o := call(jail, nil, app.ToolReadFile, map[string]any{"file_path": worldDir + "/other/note.txt"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed world Read outside root = %+v, want ErrPathDenied", o)
	}
	if o := call(jail, nil, app.ToolReadFile, map[string]any{"file_path": "space:/.agents/memories/global/summary.md"}); o.IsError {
		t.Fatalf("jailed cloud Read inside root failed: %v", o.Err)
	}
	if o := call(jail, nil, app.ToolGlob, map[string]any{"path": "space:/notes", "pattern": "**/*"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed cloud Glob outside root = %+v, want ErrPathDenied", o)
	}
	if o := call(jail, nil, app.ToolGlob, map[string]any{"path": "space:/.agents/memories", "pattern": "**/*.md"}); o.IsError {
		t.Fatalf("jailed cloud Glob inside root = %+v", o)
	} else {
		wantText(t, o, false, "summary.md")
	}
	if o := call(jail, nil, app.ToolGlob, map[string]any{"path": worldDir + "/other", "pattern": "**/*"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed world Glob outside root = %+v, want ErrPathDenied", o)
	}
	if o := call(jail, nil, app.ToolGrep, map[string]any{"path": worldDir + "/other", "pattern": "other"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed world Grep outside root = %+v, want ErrPathDenied", o)
	}

	// Write outside cloud and world roots is denied; Write inside succeeds.
	if o := call(jail, nil, app.ToolWriteFile, map[string]any{"file_path": "space:/notes/new.txt", "content": "x"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed cloud Write outside root = %+v, want ErrPathDenied", o)
	}
	if o := call(jail, nil, app.ToolWriteFile, map[string]any{"file_path": worldDir + "/other/new.txt", "content": "x"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed world Write outside root = %+v, want ErrPathDenied", o)
	}
	if o := call(jail, nil, app.ToolWriteFile, map[string]any{"file_path": "space:/.agents/memories/global/new.md", "content": "ok"}); o.IsError {
		t.Fatalf("jailed cloud Write inside root failed: %v", o.Err)
	}
	if o := call(jail, nil, app.ToolWriteFile, map[string]any{"file_path": worldDir + "/mem/new.md", "content": "ok"}); o.IsError {
		t.Fatalf("jailed world Write inside root failed: %v", o.Err)
	}

	// Edit outside cloud and world roots is denied even when file state is already read.
	outsideCloudRead := call(nil, nil, app.ToolReadFile, map[string]any{"file_path": "space:/notes/todo.txt"})
	outsideWorldRead := call(nil, nil, app.ToolReadFile, map[string]any{"file_path": worldDir + "/other/note.txt"})
	if outsideCloudRead.IsError || outsideWorldRead.IsError {
		t.Fatalf("unrestricted precondition reads failed: cloud=%v world=%v", outsideCloudRead.Err, outsideWorldRead.Err)
	}
	fc := tool.Collect([]tool.FileResult{
		{CallID: "c-cloud", State: outsideCloudRead.File},
		{CallID: "c-world", State: outsideWorldRead.File},
	})
	if o := call(jail, fc, app.ToolEditFile, map[string]any{
		"file_path": "space:/notes/todo.txt", "old_string": "buy", "new_string": "skip",
	}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed cloud Edit outside root = %+v, want ErrPathDenied", o)
	}
	if o := call(jail, fc, app.ToolEditFile, map[string]any{
		"file_path": worldDir + "/other/note.txt", "old_string": "other", "new_string": "changed",
	}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed world Edit outside root = %+v, want ErrPathDenied", o)
	}

	// Delete outside cloud root is denied.
	if o := call(jail, fc, app.ToolDeleteFile, map[string]any{"file_path": "space:/notes/todo.txt"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed Delete outside root = %+v, want ErrPathDenied", o)
	}

	// Copy (World -> space:/): directional single-bad-endpoint checks (both source and dest enforced).
	if o := call(jail, nil, domain.ToolCopy, map[string]any{"source": worldDir + "/mem/card.md", "dest": "space:/notes/pushed.md"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed Copy valid world -> outside cloud = %+v, want ErrPathDenied", o)
	}
	if o := call(jail, nil, domain.ToolCopy, map[string]any{"source": worldDir + "/other/note.txt", "dest": "space:/.agents/memories/global/pushed.md"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed Copy outside world -> valid cloud = %+v, want ErrPathDenied", o)
	}

	// Copy (space:/ -> World): directional single-bad-endpoint checks (both source and dest enforced).
	if o := call(jail, nil, domain.ToolCopy, map[string]any{"source": "space:/.agents/memories/global/summary.md", "dest": worldDir + "/other/"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed Copy valid cloud -> outside world = %+v, want ErrPathDenied", o)
	}
	if o := call(jail, nil, domain.ToolCopy, map[string]any{"source": "space:/notes/todo.txt", "dest": worldDir + "/mem/"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("jailed Copy outside cloud -> valid world = %+v, want ErrPathDenied", o)
	}

	// 2. A commit check that refuses: the write is reported as refused by the
	// policy, not as a file changed since read, and nothing lands.
	refused := toolrt.AllowOnlyPaths(
		toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"},
		toolrt.PathRule{Space: toolrt.PathSpaceWorld, Prefix: worldDir + "/mem"},
	)
	refused.Commit = func(context.Context, store.Tx, toolrt.WriteCommit, func() error) error {
		return fmt.Errorf("%w: slot lost", toolrt.ErrPathDenied)
	}
	if o := call(refused, nil, app.ToolWriteFile, map[string]any{"file_path": "space:/.agents/memories/global/late.md", "content": "x"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("refused cloud Write = %+v, want ErrPathDenied", o)
	}
	if _, ok := sp.contentOf(".agents/memories/global/late.md"); ok {
		t.Fatal("a refused cloud write landed")
	}
	if o := call(refused, nil, app.ToolWriteFile, map[string]any{"file_path": worldDir + "/mem/late.md", "content": "x"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
		t.Fatalf("refused world Write = %+v, want ErrPathDenied", o)
	}
	if _, err := os.Stat(worldDir + "/mem/late.md"); !os.IsNotExist(err) {
		t.Fatalf("a refused world write landed: %v", err)
	}

	// 3. Declarative DenyWrite (single-segment wildcard + FoldCase) rejects
	// summary writes across Write, Edit, and cloud_push on both Cloud and World,
	// while keeping summary reads and card writes open.
	denyPol := toolrt.AllowOnlyPaths(
		toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"},
		toolrt.PathRule{Space: toolrt.PathSpaceWorld, Prefix: worldDir + "/mem"},
	)
	denyPol.DenyWrite = []toolrt.PathRule{
		{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories/global/summary.md", FoldCase: true},
		{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories/sections/*/summary.md", FoldCase: true},
		{Space: toolrt.PathSpaceWorld, Prefix: worldDir + "/mem/global/summary.md", FoldCase: true},
		{Space: toolrt.PathSpaceWorld, Prefix: worldDir + "/mem/sections/*/summary.md", FoldCase: true},
	}
	for _, p := range []string{
		"space:/.agents/memories/global/summary.md",
		"space:/.agents/memories/Global/Summary.md",
		"space:/.agents/memories/sections/new/summary.md",
		"space:/.agents/memories/sections/global/summary.md",
	} {
		if o := call(denyPol, nil, app.ToolWriteFile, map[string]any{"file_path": p, "content": "x"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
			t.Fatalf("DenyWrite cloud Write %s = %+v, want ErrPathDenied", p, o)
		}
		if o := call(denyPol, nil, app.ToolEditFile, map[string]any{"file_path": p, "old_string": "a", "new_string": "b"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
			t.Fatalf("DenyWrite cloud Edit %s = %+v, want ErrPathDenied", p, o)
		}
	}
	for _, p := range []string{
		worldDir + "/mem/global/summary.md",
		worldDir + "/mem/Global/Summary.md",
		worldDir + "/mem/sections/new/summary.md",
	} {
		if o := call(denyPol, nil, app.ToolWriteFile, map[string]any{"file_path": p, "content": "x"}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
			t.Fatalf("DenyWrite world Write %s = %+v, want ErrPathDenied", p, o)
		}
	}
	// Copy targeting a denied summary path is also blocked.
	if err := os.WriteFile(worldDir+"/mem/src.md", []byte("push"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dest := range []string{
		"space:/.agents/memories/global/summary.md",
		"space:/.agents/memories/Global/Summary.md",
		"space:/.agents/memories/sections/new/summary.md",
	} {
		if o := call(denyPol, nil, domain.ToolCopy, map[string]any{"source": worldDir + "/mem/src.md", "dest": dest}); !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) {
			t.Fatalf("DenyWrite Copy -> %s = %+v, want ErrPathDenied", dest, o)
		}
	}
	// Reading denied summary and writing a card remain permitted.
	if o := call(denyPol, nil, app.ToolReadFile, map[string]any{"file_path": "space:/.agents/memories/global/summary.md"}); o.IsError {
		t.Fatalf("DenyWrite blocked summary read: %+v", o)
	}
	if o := call(denyPol, nil, app.ToolWriteFile, map[string]any{"file_path": "space:/.agents/memories/sections/new/cards/ok.md", "content": "ok"}); o.IsError {
		t.Fatalf("DenyWrite blocked card write: %+v", o)
	}

	// 4. OnRead & WriteCommit hooks: OnRead fires ONLY on non-empty delivered
	// reads (excluding empty files, past-EOF, RepeatRead, errors, Glob/Grep),
	// and WriteCommit fires across Write, Edit, Copy, and Delete.
	sp.seed(".agents/memories/global/cards/empty.md", "")
	sp.seed(".agents/memories/global/cards/card.md", "hello card\n")
	var readHits []string
	var commitHits []toolrt.WriteCommit
	obsPol := &toolrt.PathPolicy{
		OnRead: func(_ context.Context, ev toolrt.ReadEvent) {
			readHits = append(readHits, ev.Target)
		},
		Commit: func(_ context.Context, _ store.Tx, ev toolrt.WriteCommit, publish func() error) error {
			commitHits = append(commitHits, ev)
			if publish != nil {
				return publish()
			}
			return nil
		},
	}
	// Empty file -> delivered=false -> finish NOT called.
	if o := call(obsPol, nil, app.ToolReadFile, map[string]any{"file_path": "space:/.agents/memories/global/cards/empty.md"}); o.IsError {
		t.Fatalf("empty cloud Read failed: %+v", o)
	}
	// Past-EOF -> delivered=false -> finish NOT called.
	if o := call(obsPol, nil, app.ToolReadFile, map[string]any{"file_path": "space:/.agents/memories/global/cards/card.md", "offset": 99}); o.IsError {
		t.Fatalf("past-EOF cloud Read failed: %+v", o)
	}
	if len(readHits) != 0 {
		t.Fatalf("empty/past-EOF reads wrongly fired OnRead: %v", readHits)
	}
	// Non-empty card read -> OnRead called once; RepeatRead -> NOT called again.
	firstCardRead := call(obsPol, nil, app.ToolReadFile, map[string]any{"file_path": "space:/.agents/memories/global/cards/card.md"})
	if firstCardRead.IsError {
		t.Fatalf("card Read failed: %+v", firstCardRead)
	}
	fcCard := tool.Collect([]tool.FileResult{{CallID: "c1", State: firstCardRead.File}})
	if o := call(obsPol, fcCard, app.ToolReadFile, map[string]any{"file_path": "space:/.agents/memories/global/cards/card.md"}); o.IsError {
		t.Fatalf("repeat card Read failed: %+v", o)
	}
	// Glob/Grep never trigger OnRead.
	if o := call(obsPol, nil, app.ToolGlob, map[string]any{"path": "space:/.agents/memories", "pattern": "**/*.md"}); o.IsError {
		t.Fatalf("Glob failed: %+v", o)
	}
	if len(readHits) != 1 || readHits[0] != ".agents/memories/global/cards/card.md" {
		t.Fatalf("OnRead hits = %v, want single card.md hit", readHits)
	}
	// Copy, Delete, Write, and Edit all invoke WriteCommit with
	// exact Space and Target across both Cloud and World.
	if o := call(obsPol, nil, domain.ToolCopy, map[string]any{"source": worldDir + "/mem/src.md", "dest": "space:/.agents/memories/global/cards/pushed.md"}); o.IsError {
		t.Fatalf("Copy push failed: %+v", o)
	}
	rPushed := call(obsPol, nil, app.ToolReadFile, map[string]any{"file_path": "space:/.agents/memories/global/cards/pushed.md"})
	if rPushed.IsError {
		t.Fatalf("Read pushed failed: %+v", rPushed)
	}
	fcPushed := tool.Collect([]tool.FileResult{{CallID: "rp", State: rPushed.File}})
	if o := call(obsPol, fcPushed, app.ToolDeleteFile, map[string]any{"file_path": "space:/.agents/memories/global/cards/pushed.md"}); o.IsError {
		t.Fatalf("Delete pushed failed: %+v", o)
	}
	if o := call(obsPol, nil, app.ToolWriteFile, map[string]any{"file_path": "space:/.agents/memories/global/cards/cloud-w.md", "content": "alpha\n"}); o.IsError {
		t.Fatalf("cloud Write failed: %+v", o)
	}
	rCloudW := call(obsPol, nil, app.ToolReadFile, map[string]any{"file_path": "space:/.agents/memories/global/cards/cloud-w.md"})
	if rCloudW.IsError {
		t.Fatalf("cloud Read for Edit failed: %+v", rCloudW)
	}
	fcCloudW := tool.Collect([]tool.FileResult{{CallID: "cw", State: rCloudW.File}})
	if o := call(obsPol, fcCloudW, app.ToolEditFile, map[string]any{"file_path": "space:/.agents/memories/global/cards/cloud-w.md", "old_string": "alpha", "new_string": "beta"}); o.IsError {
		t.Fatalf("cloud Edit failed: %+v", o)
	}
	worldCardPath := worldDir + "/mem/global/cards/world-w.md"
	if o := call(obsPol, nil, app.ToolWriteFile, map[string]any{"file_path": worldCardPath, "content": "one\n"}); o.IsError {
		t.Fatalf("world Write failed: %+v", o)
	}
	rWorldW := call(obsPol, nil, app.ToolReadFile, map[string]any{"file_path": worldCardPath})
	if rWorldW.IsError {
		t.Fatalf("world Read for Edit failed: %+v", rWorldW)
	}
	fcWorldW := tool.Collect([]tool.FileResult{{CallID: "ww", State: rWorldW.File}})
	editWorldW := call(obsPol, fcWorldW, app.ToolEditFile, map[string]any{"file_path": worldCardPath, "old_string": "one", "new_string": "two"})
	if editWorldW.IsError {
		t.Fatalf("world Edit failed: %+v", editWorldW)
	}
	fcWorldAfterEdit := tool.Collect([]tool.FileResult{{CallID: "we", State: editWorldW.File}})
	wantCommits := []struct {
		space  toolrt.PathSpace
		target string
	}{
		{toolrt.PathSpaceCloud, ".agents/memories/global/cards/pushed.md"},
		{toolrt.PathSpaceCloud, ".agents/memories/global/cards/pushed.md"},
		{toolrt.PathSpaceCloud, ".agents/memories/global/cards/cloud-w.md"},
		{toolrt.PathSpaceCloud, ".agents/memories/global/cards/cloud-w.md"},
		{toolrt.PathSpaceWorld, worldCardPath},
		{toolrt.PathSpaceWorld, worldCardPath},
	}
	if len(commitHits) != len(wantCommits) {
		t.Fatalf("WriteCommit hits count = %d (%+v), want %d", len(commitHits), commitHits, len(wantCommits))
	}
	for i, w := range wantCommits {
		if commitHits[i].Space != w.space || commitHits[i].Target != w.target {
			t.Fatalf("WriteCommit[%d] = (%v, %q), want (%v, %q)", i, commitHits[i].Space, commitHits[i].Target, w.space, w.target)
		}
	}

	// 5. OnRead MUST run strictly after lockFile is released:
	// writing to the exact same path inside OnRead must succeed without deadlock.
	reentrantDone := make(chan error, 1)
	reentrantPol := &toolrt.PathPolicy{
		OnRead: func(_ context.Context, _ toolrt.ReadEvent) {
			go func() {
				o := call(&toolrt.PathPolicy{}, fcWorldAfterEdit, app.ToolWriteFile, map[string]any{
					"file_path": worldCardPath,
					"content":   "updated-inside-onread\n",
				})
				if o.IsError {
					reentrantDone <- fmt.Errorf("write inside OnRead failed: %+v", o)
					return
				}
				reentrantDone <- nil
			}()
			select {
			case err := <-reentrantDone:
				if err != nil {
					t.Errorf("reentrant write inside OnRead: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Errorf("deadlock: OnRead ran while lockFile was still held")
			}
		},
	}
	if o := call(reentrantPol, nil, app.ToolReadFile, map[string]any{"file_path": worldCardPath}); o.IsError {
		t.Fatalf("world Read with reentrant finish failed: %+v", o)
	}
}

func TestPathPolicyValidateWriteCloudAndWorld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := newMemSpace()
	worldDir := t.TempDir()
	w, err := execenv.NewRootWorld(worldDir)
	if err != nil {
		t.Fatal(err)
	}
	clk := wallclock.Clock{}
	cat, err := app.RegisterTools(ctx, app.Deps{Clock: clk}, app.GeneralTools(app.GeneralDeps{CloudSpace: sp, Clock: clk}))
	if err != nil {
		t.Fatal(err)
	}
	sel := tool.Selection{Mode: "agent", Groups: []string{"fs"}}

	call := func(policy *toolrt.PathPolicy, files *tool.FileContext, name string, args map[string]any) toolrt.Outcome {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		o, err := cat.Execute(ctx, toolrt.Invocation{
			Scope: toolrt.Scope{
				Owner: owner, Run: "r1", Selection: sel, World: w,
				Files: files, PathPolicy: policy,
			},
			Name: name, Args: string(raw),
		})
		if err != nil {
			t.Fatalf("%s: execute error %v", name, err)
		}
		return o
	}

	// Nil ValidateWrite is a no-op across both Cloud and World Write/Edit.
	emptyPol := &toolrt.PathPolicy{}
	if o := call(emptyPol, nil, app.ToolWriteFile, map[string]any{"file_path": "space:/plain/cloud.txt", "content": "one\n"}); o.IsError {
		t.Fatalf("cloud Write with nil ValidateWrite failed: %+v", o)
	} else {
		wantText(t, o, false, "File created successfully at:")
		fc := tool.Collect([]tool.FileResult{{CallID: "nc1", State: o.File}})
		if eo := call(emptyPol, fc, app.ToolEditFile, map[string]any{"file_path": "space:/plain/cloud.txt", "old_string": "one", "new_string": "two"}); eo.IsError {
			t.Fatalf("cloud Edit with nil ValidateWrite failed: %+v", eo)
		}
	}
	plainWorld := worldDir + "/plain/world.txt"
	if o := call(emptyPol, nil, app.ToolWriteFile, map[string]any{"file_path": plainWorld, "content": "one\n"}); o.IsError {
		t.Fatalf("world Write with nil ValidateWrite failed: %+v", o)
	} else {
		wantText(t, o, false, "File created successfully at:")
		fc := tool.Collect([]tool.FileResult{{CallID: "nw1", State: o.File}})
		if eo := call(emptyPol, fc, app.ToolEditFile, map[string]any{"file_path": plainWorld, "old_string": "one", "new_string": "two"}); eo.IsError {
			t.Fatalf("world Edit with nil ValidateWrite failed: %+v", eo)
		}
	}

	errRejected := errors.New("write rejected by content policy")
	var lastEv toolrt.WriteValidation
	var validateCalls, commitCalls int
	pol := &toolrt.PathPolicy{
		ValidateWrite: func(_ context.Context, ev toolrt.WriteValidation) (string, error) {
			validateCalls++
			lastEv = ev
			if bytes.Contains(ev.NewData, []byte("FORBIDDEN")) {
				return "", errRejected
			}
			if bytes.Contains(ev.NewData, []byte("WARN")) {
				return "content advisory: check formatting", nil
			}
			return "", nil
		},
		Commit: func(_ context.Context, _ store.Tx, _ toolrt.WriteCommit, publish func() error) error {
			commitCalls++
			if publish != nil {
				return publish()
			}
			return nil
		},
	}

	checkEv := func(label string, space toolrt.PathSpace, wantWorldPrefix, target string, oldExists bool, oldContent, newContent string) {
		t.Helper()
		if lastEv.Space != space || lastEv.Target != target {
			t.Fatalf("%s: ev identity = (%v, %q, %q), want (%v, prefix %q, %q)", label, lastEv.Space, lastEv.WorldKey, lastEv.Target, space, wantWorldPrefix, target)
		}
		if wantWorldPrefix != "" && !strings.HasPrefix(lastEv.WorldKey, wantWorldPrefix) {
			t.Fatalf("%s: WorldKey = %q, want prefix %q", label, lastEv.WorldKey, wantWorldPrefix)
		}
		if lastEv.OldExists != oldExists {
			t.Fatalf("%s: OldExists = %v, want %v", label, lastEv.OldExists, oldExists)
		}
		if oldExists {
			if lastEv.OldSize != int64(len(oldContent)) || string(lastEv.OldData) != oldContent {
				t.Fatalf("%s: old = (%d, %q), want (%d, %q)", label, lastEv.OldSize, string(lastEv.OldData), len(oldContent), oldContent)
			}
		} else if lastEv.OldSize != 0 || lastEv.OldData != nil {
			t.Fatalf("%s: old = (%d, %v), want (0, nil)", label, lastEv.OldSize, lastEv.OldData)
		}
		if string(lastEv.NewData) != newContent {
			t.Fatalf("%s: NewData = %q, want %q", label, string(lastEv.NewData), newContent)
		}
	}

	checkWarn := func(label string, o toolrt.Outcome, wantSub string) {
		t.Helper()
		wantText(t, o, false, wantSub)
		if !strings.HasSuffix(text(o), "\ncontent advisory: check formatting") {
			t.Fatalf("%s: warning not appended to end of output: %q", label, text(o))
		}
	}

	// --- Cloud Write: create & update ---
	cloudWritePath := "space:/docs/write.txt"
	commitCalls = 0
	if o := call(pol, nil, app.ToolWriteFile, map[string]any{"file_path": cloudWritePath, "content": "FORBIDDEN\n"}); !o.IsError || !errors.Is(o.Err, errRejected) {
		t.Fatalf("cloud Write create refusal = %+v, want errRejected", o)
	} else if o.File != nil {
		t.Fatalf("cloud Write create refusal returned FileState %+v, want nil", o.File)
	}
	checkEv("cloud write create refusal", toolrt.PathSpaceCloud, "space:", "docs/write.txt", false, "", "FORBIDDEN\n")
	if _, ok := sp.contentOf("docs/write.txt"); ok || commitCalls != 0 {
		t.Fatalf("refused cloud Write create mutated state (exists=%v, commits=%d)", ok, commitCalls)
	}

	cwCreate := call(pol, nil, app.ToolWriteFile, map[string]any{"file_path": cloudWritePath, "content": "WARN initial\n"})
	if cwCreate.IsError {
		t.Fatalf("cloud Write create warning failed: %+v", cwCreate)
	}
	checkWarn("cloud write create", cwCreate, "File created successfully at:")
	checkEv("cloud write create warn", toolrt.PathSpaceCloud, "space:", "docs/write.txt", false, "", "WARN initial\n")

	// No-op write must not invoke ValidateWrite.
	fcCW := tool.Collect([]tool.FileResult{{CallID: "cw1", State: cwCreate.File}})
	beforeNoop := validateCalls
	if o := call(pol, fcCW, app.ToolWriteFile, map[string]any{"file_path": cloudWritePath, "content": "WARN initial\n"}); o.IsError {
		t.Fatalf("cloud Write no-op failed: %+v", o)
	} else if validateCalls != beforeNoop {
		t.Fatalf("cloud Write no-op called ValidateWrite (%d -> %d)", beforeNoop, validateCalls)
	}

	// Refused update blocks mutation and preserves Witness so immediate retry succeeds without re-reading.
	commitCalls = 0
	cwRefuse := call(pol, fcCW, app.ToolWriteFile, map[string]any{"file_path": cloudWritePath, "content": "FORBIDDEN update\n"})
	if !cwRefuse.IsError || !errors.Is(cwRefuse.Err, errRejected) || cwRefuse.File != nil {
		t.Fatalf("cloud Write update refusal = %+v, want errRejected with nil File", cwRefuse)
	}
	checkEv("cloud write update refusal", toolrt.PathSpaceCloud, "space:", "docs/write.txt", true, "WARN initial\n", "FORBIDDEN update\n")
	if got, _ := sp.contentOf("docs/write.txt"); got != "WARN initial\n" || commitCalls != 0 {
		t.Fatalf("refused cloud Write update mutated state (content=%q, commits=%d)", got, commitCalls)
	}
	fcCWAfterRefuse := tool.Collect([]tool.FileResult{
		{CallID: "cw1", State: cwCreate.File},
		{CallID: "cw2", State: cwRefuse.File},
	})
	cwRetry := call(pol, fcCWAfterRefuse, app.ToolWriteFile, map[string]any{"file_path": cloudWritePath, "content": "WARN updated\n"})
	if cwRetry.IsError {
		t.Fatalf("cloud Write retry after refusal failed without re-read: %+v", cwRetry)
	}
	checkWarn("cloud write retry", cwRetry, "has been updated successfully.")
	if got, _ := sp.contentOf("docs/write.txt"); got != "WARN updated\n" {
		t.Fatalf("cloud Write retry content = %q, want %q", got, "WARN updated\n")
	}

	// --- Cloud Edit: create & update ---
	cloudEditPath := "space:/docs/edit.txt"
	commitCalls = 0
	if o := call(pol, nil, app.ToolEditFile, map[string]any{"file_path": cloudEditPath, "old_string": "", "new_string": "FORBIDDEN\n"}); !o.IsError || !errors.Is(o.Err, errRejected) || o.File != nil {
		t.Fatalf("cloud Edit create refusal = %+v, want errRejected with nil File", o)
	}
	checkEv("cloud edit create refusal", toolrt.PathSpaceCloud, "space:", "docs/edit.txt", false, "", "FORBIDDEN\n")
	if _, ok := sp.contentOf("docs/edit.txt"); ok || commitCalls != 0 {
		t.Fatalf("refused cloud Edit create mutated state (exists=%v, commits=%d)", ok, commitCalls)
	}

	ceCreate := call(pol, nil, app.ToolEditFile, map[string]any{"file_path": cloudEditPath, "old_string": "", "new_string": "WARN alpha\n"})
	if ceCreate.IsError {
		t.Fatalf("cloud Edit create warning failed: %+v", ceCreate)
	}
	checkWarn("cloud edit create", ceCreate, "has been updated successfully.")

	fcCE := tool.Collect([]tool.FileResult{{CallID: "ce1", State: ceCreate.File}})
	commitCalls = 0
	ceRefuse := call(pol, fcCE, app.ToolEditFile, map[string]any{"file_path": cloudEditPath, "old_string": "alpha", "new_string": "FORBIDDEN"})
	if !ceRefuse.IsError || !errors.Is(ceRefuse.Err, errRejected) || ceRefuse.File != nil {
		t.Fatalf("cloud Edit update refusal = %+v, want errRejected with nil File", ceRefuse)
	}
	checkEv("cloud edit update refusal", toolrt.PathSpaceCloud, "space:", "docs/edit.txt", true, "WARN alpha\n", "WARN FORBIDDEN\n")
	if got, _ := sp.contentOf("docs/edit.txt"); got != "WARN alpha\n" || commitCalls != 0 {
		t.Fatalf("refused cloud Edit update mutated state (content=%q, commits=%d)", got, commitCalls)
	}
	fcCEAfterRefuse := tool.Collect([]tool.FileResult{
		{CallID: "ce1", State: ceCreate.File},
		{CallID: "ce2", State: ceRefuse.File},
	})
	ceRetry := call(pol, fcCEAfterRefuse, app.ToolEditFile, map[string]any{"file_path": cloudEditPath, "old_string": "alpha", "new_string": "beta"})
	if ceRetry.IsError {
		t.Fatalf("cloud Edit retry after refusal failed without re-read: %+v", ceRetry)
	}
	checkWarn("cloud edit retry", ceRetry, "has been updated successfully.")
	if got, _ := sp.contentOf("docs/edit.txt"); got != "WARN beta\n" {
		t.Fatalf("cloud Edit retry content = %q, want %q", got, "WARN beta\n")
	}

	// --- World Write: create & update ---
	worldWritePath := worldDir + "/docs/write.txt"
	resolvedWW, err := w.FS().Resolve(ctx, worldWritePath)
	if err != nil {
		t.Fatal(err)
	}
	commitCalls = 0
	if o := call(pol, nil, app.ToolWriteFile, map[string]any{"file_path": worldWritePath, "content": "FORBIDDEN\n"}); !o.IsError || !errors.Is(o.Err, errRejected) || o.File != nil {
		t.Fatalf("world Write create refusal = %+v, want errRejected with nil File", o)
	}
	checkEv("world write create refusal", toolrt.PathSpaceWorld, "", resolvedWW.Path, false, "", "FORBIDDEN\n")
	if _, err := os.Stat(worldWritePath); !os.IsNotExist(err) || commitCalls != 0 {
		t.Fatalf("refused world Write create mutated disk (stat err=%v, commits=%d)", err, commitCalls)
	}

	wwCreate := call(pol, nil, app.ToolWriteFile, map[string]any{"file_path": worldWritePath, "content": "WARN initial\n"})
	if wwCreate.IsError {
		t.Fatalf("world Write create warning failed: %+v", wwCreate)
	}
	checkWarn("world write create", wwCreate, "File created successfully at:")

	fcWW := tool.Collect([]tool.FileResult{{CallID: "ww1", State: wwCreate.File}})
	beforeNoop = validateCalls
	if o := call(pol, fcWW, app.ToolWriteFile, map[string]any{"file_path": worldWritePath, "content": "WARN initial\n"}); o.IsError {
		t.Fatalf("world Write no-op failed: %+v", o)
	} else if validateCalls != beforeNoop {
		t.Fatalf("world Write no-op called ValidateWrite (%d -> %d)", beforeNoop, validateCalls)
	}

	commitCalls = 0
	wwRefuse := call(pol, fcWW, app.ToolWriteFile, map[string]any{"file_path": worldWritePath, "content": "FORBIDDEN update\n"})
	if !wwRefuse.IsError || !errors.Is(wwRefuse.Err, errRejected) || wwRefuse.File != nil {
		t.Fatalf("world Write update refusal = %+v, want errRejected with nil File", wwRefuse)
	}
	checkEv("world write update refusal", toolrt.PathSpaceWorld, "", resolvedWW.Path, true, "WARN initial\n", "FORBIDDEN update\n")
	if raw, err := os.ReadFile(worldWritePath); err != nil || string(raw) != "WARN initial\n" || commitCalls != 0 {
		t.Fatalf("refused world Write update mutated disk (content=%q, err=%v, commits=%d)", string(raw), err, commitCalls)
	}
	fcWWAfterRefuse := tool.Collect([]tool.FileResult{
		{CallID: "ww1", State: wwCreate.File},
		{CallID: "ww2", State: wwRefuse.File},
	})
	wwRetry := call(pol, fcWWAfterRefuse, app.ToolWriteFile, map[string]any{"file_path": worldWritePath, "content": "WARN updated\n"})
	if wwRetry.IsError {
		t.Fatalf("world Write retry after refusal failed without re-read: %+v", wwRetry)
	}
	checkWarn("world write retry", wwRetry, "has been updated successfully.")
	if raw, err := os.ReadFile(worldWritePath); err != nil || string(raw) != "WARN updated\n" {
		t.Fatalf("world Write retry content = (%q, %v), want %q", string(raw), err, "WARN updated\n")
	}

	// --- World Edit: create & update ---
	worldEditPath := worldDir + "/docs/edit.txt"
	resolvedWE, err := w.FS().Resolve(ctx, worldEditPath)
	if err != nil {
		t.Fatal(err)
	}
	commitCalls = 0
	if o := call(pol, nil, app.ToolEditFile, map[string]any{"file_path": worldEditPath, "old_string": "", "new_string": "FORBIDDEN\n"}); !o.IsError || !errors.Is(o.Err, errRejected) || o.File != nil {
		t.Fatalf("world Edit create refusal = %+v, want errRejected with nil File", o)
	}
	checkEv("world edit create refusal", toolrt.PathSpaceWorld, "", resolvedWE.Path, false, "", "FORBIDDEN\n")
	if _, err := os.Stat(worldEditPath); !os.IsNotExist(err) || commitCalls != 0 {
		t.Fatalf("refused world Edit create mutated disk (stat err=%v, commits=%d)", err, commitCalls)
	}

	weCreate := call(pol, nil, app.ToolEditFile, map[string]any{"file_path": worldEditPath, "old_string": "", "new_string": "WARN alpha\n"})
	if weCreate.IsError {
		t.Fatalf("world Edit create warning failed: %+v", weCreate)
	}
	checkWarn("world edit create", weCreate, "has been updated successfully.")

	fcWE := tool.Collect([]tool.FileResult{{CallID: "we1", State: weCreate.File}})
	commitCalls = 0
	weRefuse := call(pol, fcWE, app.ToolEditFile, map[string]any{"file_path": worldEditPath, "old_string": "alpha", "new_string": "FORBIDDEN"})
	if !weRefuse.IsError || !errors.Is(weRefuse.Err, errRejected) || weRefuse.File != nil {
		t.Fatalf("world Edit update refusal = %+v, want errRejected with nil File", weRefuse)
	}
	checkEv("world edit update refusal", toolrt.PathSpaceWorld, "", resolvedWE.Path, true, "WARN alpha\n", "WARN FORBIDDEN\n")
	if raw, err := os.ReadFile(worldEditPath); err != nil || string(raw) != "WARN alpha\n" || commitCalls != 0 {
		t.Fatalf("refused world Edit update mutated disk (content=%q, err=%v, commits=%d)", string(raw), err, commitCalls)
	}
	fcWEAfterRefuse := tool.Collect([]tool.FileResult{
		{CallID: "we1", State: weCreate.File},
		{CallID: "we2", State: weRefuse.File},
	})
	weRetry := call(pol, fcWEAfterRefuse, app.ToolEditFile, map[string]any{"file_path": worldEditPath, "old_string": "alpha", "new_string": "beta"})
	if weRetry.IsError {
		t.Fatalf("world Edit retry after refusal failed without re-read: %+v", weRetry)
	}
	checkWarn("world edit retry", weRetry, "has been updated successfully.")
	if raw, err := os.ReadFile(worldEditPath); err != nil || string(raw) != "WARN beta\n" {
		t.Fatalf("world Edit retry content = (%q, %v), want %q", string(raw), err, "WARN beta\n")
	}
}
