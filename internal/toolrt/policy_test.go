package toolrt_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
)

func TestPathPolicyNilAndEmptyAllowAll(t *testing.T) {
	var nilPolicy *toolrt.PathPolicy
	for _, p := range []*toolrt.PathPolicy{nilPolicy, {}} {
		if err := p.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "docs/a.md"); err != nil {
			t.Fatalf("cloud read: %v", err)
		}
		if err := p.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "anything/file.txt"); err != nil {
			t.Fatalf("cloud write: %v", err)
		}
		if err := p.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, "/tmp/out.txt"); err != nil {
			t.Fatalf("world write: %v", err)
		}
	}
}

func TestPathPolicyDenyWriteWildcardAndFoldCase(t *testing.T) {
	cloudDeny := []toolrt.PathRule{
		{Space: toolrt.PathSpaceCloud, Prefix: "locked/root.md", FoldCase: true},
		{Space: toolrt.PathSpaceCloud, Prefix: "sections/*/index.md", FoldCase: true},
	}
	pol := &toolrt.PathPolicy{DenyWrite: cloudDeny}

	for _, readOK := range []string{
		"locked/root.md",
		"sections/work/index.md",
		"anything/anywhere.txt",
	} {
		if err := pol.Check(toolrt.PathSpaceCloud, toolrt.PathRead, readOK); err != nil {
			t.Errorf("cloud read %q denied: %v", readOK, err)
		}
	}
	for _, writeDeny := range []string{
		"locked/root.md",
		"/locked/root.md",
		"LOCKED/ROOT.MD",
		"sections/work/index.md",
		"sections/Work/Index.MD",
		"sections/proj/../work/index.md",
	} {
		if err := pol.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, writeDeny); !errors.Is(err, toolrt.ErrPathDenied) {
			t.Errorf("cloud write %q err=%v, want ErrPathDenied", writeDeny, err)
		}
	}
	for _, writeOK := range []string{
		"notes/free.md",
		`notes/literal\backslash.txt`,
		"sections/work/cards/index.md",
	} {
		if err := pol.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, writeOK); err != nil {
			t.Errorf("cloud write %q denied: %v", writeOK, err)
		}
	}

	// Empty prefix denies all writes in the matching space (env_locked space:/ fallback).
	lockAllCloud := &toolrt.PathPolicy{
		DenyWrite: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ""}},
	}
	if err := lockAllCloud.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "any/file.txt"); err != nil {
		t.Errorf("empty-prefix DenyWrite denied read: %v", err)
	}
	if err := lockAllCloud.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "any/file.txt"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Errorf("empty-prefix DenyWrite allowed write: %v", err)
	}
	if err := lockAllCloud.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, "/tmp/ok.txt"); err != nil {
		t.Errorf("cloud DenyWrite blocked world write: %v", err)
	}

	// FoldCase uses Unicode simple case folding.
	unicodeDeny := &toolrt.PathPolicy{
		DenyWrite: []toolrt.PathRule{
			{Space: toolrt.PathSpaceCloud, Prefix: "dir/kelvin.md", FoldCase: true},
			{Space: toolrt.PathSpaceCloud, Prefix: "dir/summary.md", FoldCase: true},
		},
	}
	if err := unicodeDeny.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "dir/\u212aelvin.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Errorf("FoldCase failed to match Kelvin sign target: err=%v", err)
	}
	if err := unicodeDeny.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "dir/\u017fummary.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Errorf("FoldCase failed to match long-s Unicode fold target: err=%v", err)
	}
}

func TestPathPolicyWriteCommitHelper(t *testing.T) {
	ctx := t.Context()
	var nilPolicy *toolrt.PathPolicy
	if fn := nilPolicy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: "a.md"}); fn != nil {
		t.Fatal("nil policy CheckCommitFunc returned non-nil")
	}

	var gotCommit toolrt.WriteCommit
	pol := &toolrt.PathPolicy{
		Commit: func(_ context.Context, _ store.Tx, ev toolrt.WriteCommit) error {
			gotCommit = ev
			return nil
		},
	}
	wev := toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: "docs/a.md"}
	if err := pol.CheckCommitFunc(wev)(ctx, nil); err != nil || gotCommit != wev {
		t.Fatalf("CheckCommitFunc got (%v, %+v), want %+v", err, gotCommit, wev)
	}
}

func TestPathPolicyCheckWriteContent(t *testing.T) {
	ctx := t.Context()
	ev := toolrt.WriteValidation{
		Space:     toolrt.PathSpaceCloud,
		WorldKey:  "space:s1",
		Target:    "docs/note.md",
		OldExists: true,
		OldSize:   5,
		OldData:   []byte("hello"),
		NewData:   []byte("world"),
	}

	var nilPolicy *toolrt.PathPolicy
	for _, p := range []*toolrt.PathPolicy{nilPolicy, {}} {
		warn, err := p.CheckWriteContent(ctx, ev)
		if warn != "" || err != nil {
			t.Fatalf("nil/empty CheckWriteContent = (%q, %v), want (\"\", nil)", warn, err)
		}
	}

	var got toolrt.WriteValidation
	warnPol := &toolrt.PathPolicy{
		ValidateWrite: func(_ context.Context, in toolrt.WriteValidation) (string, error) {
			got = in
			return "advisory warning", nil
		},
	}
	warn, err := warnPol.CheckWriteContent(ctx, ev)
	if err != nil || warn != "advisory warning" {
		t.Fatalf("warn CheckWriteContent = (%q, %v), want (\"advisory warning\", nil)", warn, err)
	}
	if got.Space != ev.Space || got.WorldKey != ev.WorldKey || got.Target != ev.Target ||
		got.OldExists != ev.OldExists || got.OldSize != ev.OldSize ||
		string(got.OldData) != string(ev.OldData) || string(got.NewData) != string(ev.NewData) {
		t.Fatalf("ValidateWrite received %+v, want %+v", got, ev)
	}

	wantErr := errors.New("content rejected")
	errPol := &toolrt.PathPolicy{
		ValidateWrite: func(context.Context, toolrt.WriteValidation) (string, error) {
			return "", wantErr
		},
	}
	warn, err = errPol.CheckWriteContent(ctx, ev)
	if warn != "" || !errors.Is(err, wantErr) {
		t.Fatalf("refusal CheckWriteContent = (%q, %v), want (\"\", %v)", warn, err, wantErr)
	}
}

func TestPathPolicyWorldWindowsNormalization(t *testing.T) {
	pol := &toolrt.PathPolicy{
		DenyWrite: []toolrt.PathRule{
			{Space: toolrt.PathSpaceWorld, Prefix: `C:\Data\Alice\locked.md`, FoldCase: true},
		},
	}
	if err := pol.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, `c:/data/alice/LOCKED.md`); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Errorf("Windows DenyWrite did not block slash/case variant: %v", err)
	}
	if err := pol.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, `C:\Data\Alice\other.md`); err != nil {
		t.Errorf("Windows DenyWrite blocked unrelated file: %v", err)
	}
}
