//go:build darwin || linux

package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	execfake "github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
)

func TestPathPolicyValidateWriteCloudAndWorld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := newMemSpace()
	worldDir := t.TempDir()
	prov := execfake.NewBackend(t.TempDir()).New()
	ref, err := prov.Ensure(ctx, "validate-write", execenv.Spec{Owner: owner, Root: worldDir})
	if err != nil {
		t.Fatal(err)
	}
	w, err := prov.Open(ctx, ref)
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
		Commit: func(_ context.Context, _ store.Tx, _ toolrt.WriteCommit) error {
			commitCalls++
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
	if commitCalls != 1 {
		t.Fatalf("cloud Write commitCalls = %d, want 1", commitCalls)
	}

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
	if o := call(pol, nil, app.ToolWriteFile, map[string]any{"file_path": worldWritePath, "content": "FORBIDDEN\n"}); !o.IsError || !errors.Is(o.Err, errRejected) || o.File != nil {
		t.Fatalf("world Write create refusal = %+v, want errRejected with nil File", o)
	}
	checkEv("world write create refusal", toolrt.PathSpaceWorld, "", resolvedWW.Path, false, "", "FORBIDDEN\n")
	if _, err := os.Stat(worldWritePath); !os.IsNotExist(err) {
		t.Fatalf("refused world Write create mutated disk (stat err=%v)", err)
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

	wwRefuse := call(pol, fcWW, app.ToolWriteFile, map[string]any{"file_path": worldWritePath, "content": "FORBIDDEN update\n"})
	if !wwRefuse.IsError || !errors.Is(wwRefuse.Err, errRejected) || wwRefuse.File != nil {
		t.Fatalf("world Write update refusal = %+v, want errRejected with nil File", wwRefuse)
	}
	checkEv("world write update refusal", toolrt.PathSpaceWorld, "", resolvedWW.Path, true, "WARN initial\n", "FORBIDDEN update\n")
	if raw, err := os.ReadFile(worldWritePath); err != nil || string(raw) != "WARN initial\n" {
		t.Fatalf("refused world Write update mutated disk (content=%q, err=%v)", string(raw), err)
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
	if o := call(pol, nil, app.ToolEditFile, map[string]any{"file_path": worldEditPath, "old_string": "", "new_string": "FORBIDDEN\n"}); !o.IsError || !errors.Is(o.Err, errRejected) || o.File != nil {
		t.Fatalf("world Edit create refusal = %+v, want errRejected with nil File", o)
	}
	checkEv("world edit create refusal", toolrt.PathSpaceWorld, "", resolvedWE.Path, false, "", "FORBIDDEN\n")
	if _, err := os.Stat(worldEditPath); !os.IsNotExist(err) {
		t.Fatalf("refused world Edit create mutated disk (stat err=%v)", err)
	}

	weCreate := call(pol, nil, app.ToolEditFile, map[string]any{"file_path": worldEditPath, "old_string": "", "new_string": "WARN alpha\n"})
	if weCreate.IsError {
		t.Fatalf("world Edit create warning failed: %+v", weCreate)
	}
	checkWarn("world edit create", weCreate, "has been updated successfully.")

	fcWE := tool.Collect([]tool.FileResult{{CallID: "we1", State: weCreate.File}})
	weRefuse := call(pol, fcWE, app.ToolEditFile, map[string]any{"file_path": worldEditPath, "old_string": "alpha", "new_string": "FORBIDDEN"})
	if !weRefuse.IsError || !errors.Is(weRefuse.Err, errRejected) || weRefuse.File != nil {
		t.Fatalf("world Edit update refusal = %+v, want errRejected with nil File", weRefuse)
	}
	checkEv("world edit update refusal", toolrt.PathSpaceWorld, "", resolvedWE.Path, true, "WARN alpha\n", "WARN FORBIDDEN\n")
	if raw, err := os.ReadFile(worldEditPath); err != nil || string(raw) != "WARN alpha\n" {
		t.Fatalf("refused world Edit update mutated disk (content=%q, err=%v)", string(raw), err)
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
