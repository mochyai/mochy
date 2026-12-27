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

func TestPathPolicyAllowOnlySubtreeAndIntersection(t *testing.T) {
	jail := &toolrt.PathPolicy{
		AllowOnly: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"}},
		DenyWrite: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories/sections/*/summary.md", FoldCase: true}},
		DenySubtreeWrite: []toolrt.PathRule{
			{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"},
		},
	}
	if !jail.AllowsSpace(toolrt.PathSpaceCloud) {
		t.Fatal("expected cloud space allowed")
	}
	if jail.AllowsSpace(toolrt.PathSpaceWorld) || jail.AllowsSpace(toolrt.PathSpaceAttachment) {
		t.Fatal("expected world and attachment spaces disallowed")
	}
	if err := jail.Check(toolrt.PathSpaceCloud, toolrt.PathRead, ".agents/memories/global/summary.md"); err != nil {
		t.Fatalf("allowed read failed: %v", err)
	}
	if err := jail.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/global/cards/a.md"); err != nil {
		t.Fatalf("allowed card write failed: %v", err)
	}
	if err := jail.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "docs/secret.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("outside read err = %v, want ErrPathDenied", err)
	}
	if err := jail.Check(toolrt.PathSpaceAttachment, toolrt.PathRead, "u/o/k"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("attachment read err = %v, want ErrPathDenied", err)
	}
	// Bidirectional subtree write checks: target under prefix AND prefix under target.
	for _, target := range []string{".agents", ".agents/memories", ".agents/memories/global", ".agents/memories/global/cards"} {
		if err := jail.CheckSubtreeWrite(toolrt.PathSpaceCloud, target); !errors.Is(err, toolrt.ErrPathDenied) {
			t.Errorf("CheckSubtreeWrite(%q) err = %v, want ErrPathDenied", target, err)
		}
	}
	if err := jail.CheckSubtreeWrite(toolrt.PathSpaceCloud, "docs/sandbox"); err != nil {
		t.Errorf("CheckSubtreeWrite unrelated path denied: %v", err)
	}

	// Intersecting two disjoint non-empty AllowOnly policies MUST fail closed (DenyAll),
	// never collapse to an empty allow-all slice.
	disjoint := toolrt.IntersectPathPolicies(
		&toolrt.PathPolicy{AllowOnly: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: "docs"}}},
		&toolrt.PathPolicy{AllowOnly: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"}}},
	)
	if !disjoint.DenyAll {
		t.Fatal("disjoint AllowOnly intersection did not set DenyAll")
	}
	if disjoint.AllowsSpace(toolrt.PathSpaceCloud) {
		t.Fatal("disjoint AllowOnly allowed cloud space")
	}
	if err := disjoint.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "docs/a.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("disjoint AllowOnly read err = %v, want ErrPathDenied", err)
	}

	// Ordering: outer BeginWrite / Commit always execute before inner's.
	var order []string
	type ctxKey struct{}
	outer := &toolrt.PathPolicy{
		BeginWrite: func(ctx context.Context, _ toolrt.WriteValidation) (context.Context, toolrt.WriteFenceToken, error) {
			order = append(order, "begin-outer")
			return context.WithValue(ctx, ctxKey{}, "outer"), toolrt.WriteFenceToken{Valid: true, Epoch: 1}, nil
		},
		Commit: func(context.Context, store.Tx, toolrt.WriteCommit) error {
			order = append(order, "commit-outer")
			return nil
		},
		ValidateWrite: func(context.Context, toolrt.WriteValidation) (string, error) {
			return "warn-outer", nil
		},
	}
	inner := &toolrt.PathPolicy{
		BeginWrite: func(ctx context.Context, _ toolrt.WriteValidation) (context.Context, toolrt.WriteFenceToken, error) {
			if ctx.Value(ctxKey{}) != "outer" {
				t.Error("inner BeginWrite did not observe outer ctx value")
			}
			order = append(order, "begin-inner")
			return ctx, toolrt.WriteFenceToken{Valid: true, Epoch: 2, SlotHolder: "run-1"}, nil
		},
		Commit: func(context.Context, store.Tx, toolrt.WriteCommit) error {
			order = append(order, "commit-inner")
			return nil
		},
		ValidateWrite: func(context.Context, toolrt.WriteValidation) (string, error) {
			return "warn-inner", nil
		},
	}
	merged := toolrt.IntersectPathPolicies(outer, inner)
	if _, tok, err := merged.BeginWriteFence(t.Context(), toolrt.WriteValidation{}); err != nil || !tok.Valid || tok.Epoch != 2 || tok.SlotHolder != "run-1" {
		t.Fatalf("BeginWriteFence = (%+v, %v)", tok, err)
	}
	if err := merged.CheckCommitFunc(toolrt.WriteCommit{})(t.Context(), nil); err != nil {
		t.Fatalf("CheckCommitFunc: %v", err)
	}
	if warn, err := merged.CheckWriteContent(t.Context(), toolrt.WriteValidation{}); err != nil || warn != "warn-outer\nwarn-inner" {
		t.Fatalf("CheckWriteContent = (%q, %v)", warn, err)
	}
	wantOrder := []string{"begin-outer", "begin-inner", "commit-outer", "commit-inner"}
	for i := range wantOrder {
		if i >= len(order) || order[i] != wantOrder[i] {
			t.Fatalf("order = %v, want %v", order, wantOrder)
		}
	}

	// RelUnderRoot with case folding.
	rel, ok := toolrt.RelUnderRoot(toolrt.PathSpaceWorld, `/tmp/A/.Agents/Memories/global/cards/x.md`, `/tmp/a/.agents/memories`, true)
	if !ok || rel != "global/cards/x.md" {
		t.Fatalf("RelUnderRoot = (%q, %v), want (global/cards/x.md, true)", rel, ok)
	}
}
