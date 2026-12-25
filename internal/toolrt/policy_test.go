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
		if err := p.Check(toolrt.PathSpaceCloud, toolrt.PathRead, ".agents/memories/a.md"); err != nil {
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

func TestPathPolicyAllowOnlyCloudJail(t *testing.T) {
	p := toolrt.AllowOnlyPaths(toolrt.PathRule{
		Space:  toolrt.PathSpaceCloud,
		Prefix: ".agents/memories",
	})

	allow := []string{
		".agents/memories",
		".agents/memories/",
		"/.agents/memories/global/summary.md",
		".agents/memories/sections/work/cards/c1.md",
		".agents/memories/sections/../global/summary.md",
	}
	for _, path := range allow {
		for _, op := range []toolrt.PathOp{toolrt.PathRead, toolrt.PathWrite} {
			if err := p.Check(toolrt.PathSpaceCloud, op, path); err != nil {
				t.Errorf("op=%d path=%q denied unexpectedly: %v", op, path, err)
			}
		}
	}

	deny := []string{
		"",
		".",
		"/",
		".agents",
		".agents/memories-backup/summary.md",
		".agents/memories/../secret.md",
		"../.agents/memories/a.md",
		".agents/memories/../../etc/passwd",
		`.agents\memories\a.md`,
		".agents/memories/a\x00b.md",
	}
	for _, path := range deny {
		for _, op := range []toolrt.PathOp{toolrt.PathRead, toolrt.PathWrite} {
			err := p.Check(toolrt.PathSpaceCloud, op, path)
			if !errors.Is(err, toolrt.ErrPathDenied) {
				t.Errorf("op=%d path=%q err=%v, want ErrPathDenied", op, path, err)
			}
		}
	}

	// A cloud-only jail must deny world paths (cross-space isolation).
	for _, op := range []toolrt.PathOp{toolrt.PathRead, toolrt.PathWrite} {
		if err := p.Check(toolrt.PathSpaceWorld, op, "/workspace/.agents/memories/a.md"); !errors.Is(err, toolrt.ErrPathDenied) {
			t.Errorf("world op=%d err=%v, want ErrPathDenied", op, err)
		}
	}
}

func TestPathPolicyAllowOnlyWorldJail(t *testing.T) {
	p := toolrt.AllowOnlyPaths(toolrt.PathRule{
		Space:  toolrt.PathSpaceWorld,
		Prefix: "/srv/data/memories",
	})

	for _, okPath := range []string{
		"/srv/data/memories",
		"/srv/data/memories/global/summary.md",
		"/srv/data/memories/a/../b.md",
	} {
		if err := p.Check(toolrt.PathSpaceWorld, toolrt.PathRead, okPath); err != nil {
			t.Errorf("read %q: %v", okPath, err)
		}
		if err := p.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, okPath); err != nil {
			t.Errorf("write %q: %v", okPath, err)
		}
	}

	for _, badPath := range []string{
		"",
		"/srv/data/memories2/a.md",
		"/srv/data/memories/../secret.md",
		"/etc/passwd",
		"relative/file.md",
		"/srv/data/memories/a\x00b",
	} {
		if err := p.Check(toolrt.PathSpaceWorld, toolrt.PathRead, badPath); !errors.Is(err, toolrt.ErrPathDenied) {
			t.Errorf("read %q err=%v, want ErrPathDenied", badPath, err)
		}
	}

	// A world-only jail must deny cloud paths.
	if err := p.Check(toolrt.PathSpaceCloud, toolrt.PathRead, ".agents/memories/global/summary.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Errorf("cloud read err=%v, want ErrPathDenied", err)
	}
}

func TestPathPolicyDenyWriteWildcardAndFoldCase(t *testing.T) {
	cloudDeny := []toolrt.PathRule{
		{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories/global/summary.md", FoldCase: true},
		{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories/_global/summary.md", FoldCase: true},
		{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories/sections/*/summary.md", FoldCase: true},
	}
	cloudPolicy := toolrt.AllowOnlyPaths(toolrt.PathRule{
		Space:  toolrt.PathSpaceCloud,
		Prefix: ".agents/memories",
	})
	cloudPolicy.DenyWrite = cloudDeny

	// Reading summaries stays allowed; writing summaries is denied; writing cards stays allowed.
	for _, readOK := range []string{
		".agents/memories/global/summary.md",
		".agents/memories/sections/work/summary.md",
		".agents/memories/global/cards/a.md",
	} {
		if err := cloudPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, readOK); err != nil {
			t.Errorf("cloud read %q denied: %v", readOK, err)
		}
	}
	for _, writeDeny := range []string{
		".agents/memories/global/summary.md",
		"/.agents/memories/global/summary.md",
		".agents/memories/global/Summary.md",
		".agents/memories/GLOBAL/SUMMARY.MD",
		".agents/memories/_global/summary.md",
		".agents/memories/sections/work/summary.md",
		".agents/memories/sections/new/summary.md",
		".agents/memories/sections/global/summary.md",
		".agents/memories/sections/Work/Summary.MD",
		".agents/memories/sections/proj/../work/summary.md",
	} {
		if err := cloudPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, writeDeny); !errors.Is(err, toolrt.ErrPathDenied) {
			t.Errorf("cloud write %q err=%v, want ErrPathDenied", writeDeny, err)
		}
	}
	for _, writeOK := range []string{
		".agents/memories/global/cards/a.md",
		".agents/memories/sections/work/cards/b.md",
		".agents/memories/sections/work/cards/summary.md",
		".agents/memories/sections/summary.md",
	} {
		if err := cloudPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, writeOK); err != nil {
			t.Errorf("cloud write %q denied: %v", writeOK, err)
		}
	}

	worldPolicy := toolrt.AllowOnlyPaths(toolrt.PathRule{
		Space:  toolrt.PathSpaceWorld,
		Prefix: "/srv/data/memories",
	})
	worldPolicy.DenyWrite = []toolrt.PathRule{
		{Space: toolrt.PathSpaceWorld, Prefix: "/srv/data/memories/global/summary.md", FoldCase: true},
		{Space: toolrt.PathSpaceWorld, Prefix: "/srv/data/memories/_global/summary.md", FoldCase: true},
		{Space: toolrt.PathSpaceWorld, Prefix: "/srv/data/memories/sections/*/summary.md", FoldCase: true},
	}
	if err := worldPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathRead, "/srv/data/memories/global/summary.md"); err != nil {
		t.Errorf("world summary read denied: %v", err)
	}
	for _, writeDeny := range []string{
		"/srv/data/memories/global/summary.md",
		"/srv/data/memories/global/Summary.md",
		"/srv/data/memories/Global/SUMMARY.md",
		"/srv/data/memories/sections/ops/summary.md",
		"/srv/data/memories/sections/new/summary.md",
		"/srv/data/memories/sections/ops/Summary.md",
	} {
		if err := worldPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, writeDeny); !errors.Is(err, toolrt.ErrPathDenied) {
			t.Errorf("world write %q err=%v, want ErrPathDenied", writeDeny, err)
		}
	}
	if err := worldPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, "/srv/data/memories/global/cards/a.md"); err != nil {
		t.Errorf("world card write denied: %v", err)
	}

	// DenyWrite-only policy (empty AllowOnly) permits all reads and non-matching writes.
	denyOnly := &toolrt.PathPolicy{DenyWrite: cloudDeny}
	if err := denyOnly.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "anything/anywhere.txt"); err != nil {
		t.Errorf("deny-only policy denied read: %v", err)
	}
	if err := denyOnly.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "notes/free.md"); err != nil {
		t.Errorf("deny-only policy denied unrelated write: %v", err)
	}
	if err := denyOnly.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/global/summary.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Errorf("deny-only policy write err=%v, want ErrPathDenied", err)
	}
	// Valid cloud paths containing literal backslashes outside denied roots must remain allowed.
	if err := denyOnly.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, `notes/literal\backslash.txt`); err != nil {
		t.Errorf("deny-only policy rejected valid cloud path with literal backslash: %v", err)
	}
	// FoldCase uses Unicode simple case folding (e.g. Kelvin sign '\u212a' folds
	// to 'k', and long s '\u017f' folds to 's' which strings.ToLower misses).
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

func TestPathPolicyAllowsSpace(t *testing.T) {
	var nilPolicy *toolrt.PathPolicy
	if !nilPolicy.AllowsSpace(toolrt.PathSpaceWorld) || !nilPolicy.AllowsSpace(toolrt.PathSpaceCloud) {
		t.Fatal("nil policy must allow all spaces")
	}
	denyOnly := &toolrt.PathPolicy{DenyWrite: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: "a/b"}}}
	if !denyOnly.AllowsSpace(toolrt.PathSpaceWorld) || !denyOnly.AllowsSpace(toolrt.PathSpaceCloud) {
		t.Fatal("policy without AllowOnly must allow all spaces")
	}
	cloudOnly := toolrt.AllowOnlyPaths(toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"})
	if cloudOnly.AllowsSpace(toolrt.PathSpaceWorld) {
		t.Fatal("cloud-only jail must not allow world space")
	}
	if !cloudOnly.AllowsSpace(toolrt.PathSpaceCloud) {
		t.Fatal("cloud-only jail must allow cloud space")
	}
	worldOnly := toolrt.AllowOnlyPaths(toolrt.PathRule{Space: toolrt.PathSpaceWorld, Prefix: "/data/memories"})
	if !worldOnly.AllowsSpace(toolrt.PathSpaceWorld) {
		t.Fatal("world-only jail must allow world space")
	}
	if worldOnly.AllowsSpace(toolrt.PathSpaceCloud) {
		t.Fatal("world-only jail must not allow cloud space")
	}
}

func TestPathPolicyOnReadAndWriteCommitHelpers(t *testing.T) {
	ctx := t.Context()
	var nilPolicy *toolrt.PathPolicy
	nilPolicy.NotifyRead(ctx, toolrt.ReadEvent{Space: toolrt.PathSpaceCloud, Target: "a.md"})
	if fn := nilPolicy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: "a.md"}); fn != nil {
		t.Fatal("nil policy CheckCommitFunc returned non-nil")
	}
	ran := false
	if err := nilPolicy.CommitAround(ctx, toolrt.WriteCommit{}, func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("nil policy CommitAround = (%v, ran=%v)", err, ran)
	}

	var gotRead toolrt.ReadEvent
	var gotCommit toolrt.WriteCommit
	pol := &toolrt.PathPolicy{
		OnRead: func(_ context.Context, ev toolrt.ReadEvent) {
			gotRead = ev
		},
		Commit: func(_ context.Context, _ store.Tx, ev toolrt.WriteCommit, publish func() error) error {
			gotCommit = ev
			if publish != nil {
				return publish()
			}
			return nil
		},
	}
	ev := toolrt.ReadEvent{Space: toolrt.PathSpaceWorld, WorldKey: "machine:o1/m1/", Target: "/mem/global/cards/a.md"}
	pol.NotifyRead(ctx, ev)
	if gotRead != ev {
		t.Fatalf("NotifyRead got %+v, want %+v", gotRead, ev)
	}
	wev := toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: ".agents/memories/global/cards/a.md"}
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

func TestPathPolicyWorldWindowsNormalizationAndAllowOnlyFoldCase(t *testing.T) {
	// Windows paths must normalize identically even when the server runs on POSIX.
	winJail := toolrt.AllowOnlyPaths(toolrt.PathRule{
		Space:    toolrt.PathSpaceWorld,
		Prefix:   `C:\Data\Alice\memories`,
		FoldCase: true,
	})
	winJail.DenyWrite = []toolrt.PathRule{
		{Space: toolrt.PathSpaceWorld, Prefix: `C:\Data\Alice\memories\global\summary.md`, FoldCase: true},
	}

	for _, okPath := range []string{
		`C:\Data\Alice\memories\global\cards\a.md`,
		`c:/data/alice/Memories/global/cards/a.md`,
		`C:/Data/Alice\memories\sub\..\global\cards\a.md`,
	} {
		if err := winJail.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, okPath); err != nil {
			t.Errorf("Windows FoldCase AllowOnly denied %q: %v", okPath, err)
		}
	}
	for _, badPath := range []string{
		`C:\Data\Alice\memories\..\secret.txt`,
		`C:/Data/Alice/memories\..\secret.txt`,
		`D:\Data\Alice\memories\a.md`,
		`\\server\share\memories\a.md`,
	} {
		if err := winJail.Check(toolrt.PathSpaceWorld, toolrt.PathRead, badPath); !errors.Is(err, toolrt.ErrPathDenied) {
			t.Errorf("Windows traversal/outside %q err=%v, want ErrPathDenied", badPath, err)
		}
	}
	if err := winJail.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, `c:\data\alice\memories\GLOBAL\Summary.MD`); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Errorf("Windows DenyWrite did not block backslash/case variant: %v", err)
	}

	// FoldCase: false on AllowOnly stays case-sensitive.
	strictJail := toolrt.AllowOnlyPaths(toolrt.PathRule{
		Space:    toolrt.PathSpaceWorld,
		Prefix:   "/srv/Alice/memories",
		FoldCase: false,
	})
	if err := strictJail.Check(toolrt.PathSpaceWorld, toolrt.PathRead, "/srv/alice/memories/a.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Errorf("case-sensitive AllowOnly allowed wrong case: %v", err)
	}

	// FoldCase: true on POSIX AllowOnly matches case-insensitively including Unicode fold.
	foldJail := toolrt.AllowOnlyPaths(toolrt.PathRule{
		Space:    toolrt.PathSpaceWorld,
		Prefix:   "/srv/Alice/kelvin",
		FoldCase: true,
	})
	if err := foldJail.Check(toolrt.PathSpaceWorld, toolrt.PathRead, "/srv/ALICE/\u212aelvin/note.md"); err != nil {
		t.Errorf("FoldCase AllowOnly denied folded path: %v", err)
	}

	// Windows drive root prefix ("C:/") works cleanly for AllowOnly and RelUnderRoot.
	driveRoot := toolrt.AllowOnlyPaths(toolrt.PathRule{
		Space:    toolrt.PathSpaceWorld,
		Prefix:   `C:\`,
		FoldCase: true,
	})
	if err := driveRoot.Check(toolrt.PathSpaceWorld, toolrt.PathRead, `c:\work\file.txt`); err != nil {
		t.Errorf("Windows drive root AllowOnly denied c:\\work\\file.txt: %v", err)
	}
	if rel, ok := toolrt.RelUnderRoot(toolrt.PathSpaceWorld, `C:\work\file.txt`, `C:\`); !ok || rel != "work/file.txt" {
		t.Fatalf("RelUnderRoot drive root = %q, %v; want work/file.txt, true", rel, ok)
	}
}
