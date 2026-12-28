package execenvtest

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
)

var worldCases = []testCase{
	{"EnsureOwnerMismatch", testEnsureOwnerMismatch},
	{"EnsureIdempotentConcurrent", testEnsureIdempotentConcurrent},
	{"ListScopedByLabel", testListScopedByLabel},
	{"WorldRef", testWorldRef},
	{"DestroyReleasesOnlyOwned", testDestroyReleasesOnlyOwned},
	{"DestroyThenEnsureSameKey", testDestroyThenEnsureSameKey},
	{"ExtensionsNoTypedNil", testExtensionsNoTypedNil},
}

// The stranger asks for a key whose resource already belongs to the owner;
// it must be refused without creating or exposing a world.
func testEnsureOwnerMismatch(t *testing.T, s Subject) {
	ctx := testCtx(t)
	label := execenv.Label(uniq("l-"))
	key, spec := s.NewWorld(label)
	wd := ensureKey(t, s.Driver.Provisioner, key, spec)
	foreign := spec
	foreign.Owner = s.Stranger
	_, err := s.Driver.Provisioner.Ensure(ctx, key, foreign)
	wantErr(t, "Ensure by a stranger", err, execenv.ErrNotFound)
	// An empty owner is an unauthenticated caller, never a single tenant:
	// access fails closed, as for a stranger.
	anonymous := spec
	anonymous.Owner = ""
	_, err = s.Driver.Provisioner.Ensure(ctx, key, anonymous)
	wantErr(t, "Ensure with no owner", err, execenv.ErrNotFound)
	if refs, ok := list(t, s, label); ok && !slices.Equal(refs, []execenv.Ref{wd.ref}) {
		t.Fatalf("List after a refused Ensure = %v, want [%v]", refs, wd.ref)
	}
	ref, err := s.Driver.Provisioner.Ensure(ctx, key, spec)
	must(t, "Ensure by the owner again", err)
	if ref != wd.ref {
		t.Fatalf("Ensure by the owner = %v, want %v", ref, wd.ref)
	}
}

func testEnsureIdempotentConcurrent(t *testing.T, s Subject) {
	ctx := testCtx(t)
	label := execenv.Label(uniq("l-"))
	key, spec := s.NewWorld(label)
	peers := []execenv.Provisioner{s.Driver.Provisioner, s.NewPeer()}
	refs := make([]execenv.Ref, 8)
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range refs {
		wg.Go(func() { refs[i], errs[i] = peers[i%2].Ensure(ctx, key, spec) })
	}
	wg.Wait()
	for i := range refs {
		must(t, "Ensure", errs[i])
		if refs[i] != refs[0] {
			t.Fatalf("Ensure #%d = %v, want %v", i, refs[i], refs[0])
		}
	}
	ensureKey(t, s.Driver.Provisioner, key, spec) // registers cleanup
	if listed, ok := list(t, s, label); ok && !slices.Equal(listed, refs[:1]) {
		t.Fatalf("List = %v, want [%v]", listed, refs[0])
	}
}

func testListScopedByLabel(t *testing.T, s Subject) {
	ctx := testCtx(t)
	if _, ok := list(t, s, execenv.Label(uniq("l-"))); !ok {
		t.Skipf("List not applicable: %s", s.NotApplicable["List"])
	}
	var labels []execenv.Label
	var refs []execenv.Ref
	for range 2 {
		label := execenv.Label(uniq("l-"))
		key, spec := s.NewWorld(label)
		labels = append(labels, label)
		refs = append(refs, ensureKey(t, s.Driver.Provisioner, key, spec).ref)
	}
	for i, label := range labels {
		got, err := s.Driver.Provisioner.List(ctx, label)
		must(t, "List", err)
		if !slices.Equal(got, refs[i:i+1]) {
			t.Fatalf("List(%q) = %v, want [%v]", label, got, refs[i])
		}
	}
	got, err := s.Driver.Provisioner.List(ctx, execenv.Label(uniq("l-")))
	must(t, "List unused label", err)
	if len(got) != 0 {
		t.Fatalf("List(unused) = %v, want none", got)
	}
}

func testWorldRef(t *testing.T, s Subject) {
	wd := ensure(t, s)
	if wd.w.Ref() != wd.ref {
		t.Fatalf("Open(%v).Ref() = %v", wd.ref, wd.w.Ref())
	}
	key := start(t, wd.w, "echo same-world")
	ref := wd.w.Ref()
	if ref == (execenv.Ref{}) {
		t.Fatal("Ref() is zero after a successful Start")
	}
	out, _ := readAll(t, open(t, s.NewPeer(), ref), key, 0)
	if string(out) != "same-world\n" {
		t.Fatalf("peer read %q, want %q", out, "same-world\n")
	}
}

func testDestroyReleasesOnlyOwned(t *testing.T, s Subject) {
	ctx := testCtx(t)
	wd := ensure(t, s)
	st, err := s.Driver.Provisioner.Inspect(ctx, wd.ref)
	must(t, "Inspect", err)
	if !st.Alive {
		t.Fatalf("Inspect = %+v, want Alive", st)
	}
	writeFile(t, wd.w, "keep.txt", "kept")
	key := start(t, wd.w, "echo $$ > pid; exec sleep 60")
	pid := waitFile(t, wd.w, "pid")
	must(t, "Destroy", s.Driver.Provisioner.Destroy(ctx, wd.ref))
	must(t, "Destroy again", s.Driver.Provisioner.Destroy(ctx, wd.ref))
	_, err = s.Driver.Provisioner.Open(ctx, wd.ref)
	wantErr(t, "Open after Destroy", err, execenv.ErrNotFound)
	_, err = s.Driver.Provisioner.Inspect(ctx, wd.ref)
	wantErr(t, "Inspect after Destroy", err, execenv.ErrNotFound)
	_, err = wd.w.Process().Read(ctx, key, 0, 1)
	wantErr(t, "Read after Destroy", err, execenv.ErrNotFound)
	if st.RootOwned {
		return // root and processes went with the world; nothing is left to look at
	}
	again := ensureKey(t, s.Driver.Provisioner, wd.key, wd.spec)
	if c, ok := readFile(t, again.w, "keep.txt"); !ok || c != "kept" {
		t.Fatalf("root file after Destroy = %q (present %v), want kept", c, ok)
	}
	if alive(t, again.w, pid) {
		t.Fatalf("process %s survived Destroy", pid)
	}
}

func testDestroyThenEnsureSameKey(t *testing.T, s Subject) {
	ctx := testCtx(t)
	wd := ensure(t, s)
	key := start(t, wd.w, "echo old")
	waitExit(t, wd.w, key)
	must(t, "Destroy", s.Driver.Provisioner.Destroy(ctx, wd.ref))
	again := ensureKey(t, s.Driver.Provisioner, wd.key, wd.spec)
	if again.ref == wd.ref {
		t.Fatalf("Ensure after Destroy returned the old Ref %v", wd.ref)
	}
	_, err := s.Driver.Provisioner.Open(ctx, wd.ref)
	wantErr(t, "Open old Ref", err, execenv.ErrNotFound)
	_, err = wd.w.Process().Read(ctx, key, 0, 1)
	wantErr(t, "Read old key on old Ref", err, execenv.ErrNotFound)
	_, err = again.w.Process().Read(ctx, key, 0, 1)
	wantErr(t, "Read old key on new incarnation", err, execenv.ErrNotFound)
}

// list calls List and reports false when the provider returns the seam's
// ErrUnsupported (machine, D-machine-app-22); any other error fails.
func list(t *testing.T, s Subject, label execenv.Label) ([]execenv.Ref, bool) {
	t.Helper()
	refs, err := s.Driver.Provisioner.List(testCtx(t), label)
	if !s.NotApplicable.Has(t, "List", !errors.Is(err, execenv.ErrUnsupported)) {
		return nil, false
	}
	must(t, "List", err)
	return refs, true
}
