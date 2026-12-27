package archtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// guardFixture is a throwaway repository laid out like this one: a root with
// commit hooks that hand over to the nested module mochy/, which carries the
// real guard scripts and hooks with small configs of its own. The fake
// gitleaks on PATH passes; secrets are gitleaks' job, not these scripts'.
type guardFixture struct {
	t    *testing.T
	root string // the repository
	mod  string // root/mochy
	env  []string
}

// home is a path of the shape the home-path rule looks for, built here so
// this file does not carry one.
var home = "/" + "Users" + "/someone/"

func newGuardFixture(t *testing.T) *guardFixture {
	t.Helper()
	real, err := filepath.Abs(moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	f := &guardFixture{t: t, root: filepath.Join(dir, "repo")}
	f.mod = filepath.Join(f.root, "mochy")
	f.env = append(cleanGitEnv(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "HOME="+dir)
	f.write(filepath.Join(bin, "gitleaks"), "#!/bin/sh\nexit 0\n", 0o755)
	for _, s := range []string{"shape.sh", "ratchet.sh", "hygiene.sh", "commitmsg.sh"} {
		b, err := os.ReadFile(filepath.Join(real, "scripts", "guard", s))
		if err != nil {
			t.Fatal(err)
		}
		f.write(filepath.Join(f.mod, "scripts", "guard", s), string(b), 0o755)
	}
	for _, h := range []string{"pre-commit", "commit-msg"} {
		b, err := os.ReadFile(filepath.Join(real, ".githooks", h))
		if err != nil {
			t.Fatal(err)
		}
		f.write(filepath.Join(f.mod, ".githooks", h), string(b), 0o755)
		f.write(filepath.Join(f.root, ".githooks", h),
			"#!/usr/bin/env bash\nset -euo pipefail\nroot=$(cd \"$(dirname \"$0\")/..\" && pwd)\n\"$root/mochy/.githooks/"+h+"\" \"$@\"\n", 0o755)
	}
	f.write(filepath.Join(f.mod, "scripts", "guard", "shape.conf"), `SHAPE_ROOT=../..
SHAPE_INCLUDE='\.go$'
SHAPE_EXCLUDE='^third_party/'
SHAPE_TEST='_test\.go$'
FILE_SOFT=8
FILE_REVIEW=10
TEST_REVIEW=20
DIR_WARN=2
DIR_REVIEW=3
`, 0o644)
	f.write(filepath.Join(f.mod, "scripts", "guard", "ratchet.conf"), `RATCHET_ROOT=../..
RATCHET_RULES="marks broken"
RATCHET_QUICK="marks"
hint_marks="remove the mark"
rule_marks() { git grep -c -E 'MARK' -- '*.go' | awk -F: '{ print $1, $2 }' || true; }
rule_broken() { [ -z "${BREAK:-}" ] || exit 3; }
`, 0o644)
	f.write(filepath.Join(f.mod, "scripts", "guard", "hygiene-allow.txt"), "home-path ^allowed/\n", 0o644)
	for _, r := range []string{"marks", "broken"} {
		f.write(filepath.Join(f.mod, "scripts", "guard", "ratchet", r+".txt"), "# counts\n", 0o644)
	}
	f.write(filepath.Join(f.mod, "go.mod"), "module example.com/m\n\ngo 1.26.0\n", 0o644)
	f.write(filepath.Join(f.mod, "a.go"), "package m\n", 0o644)
	f.write(filepath.Join(f.root, "README"), "root\n", 0o644)
	f.git("init", "-q", "-b", "main")
	f.git("config", "user.name", "t")
	f.git("config", "user.email", "t@example.com")
	f.git("config", "maintenance.auto", "false")
	f.git("add", "-A")
	f.git("commit", "-q", "-m", "chore(fixture): start")
	return f
}

// cleanGitEnv is the environment less any GIT_ variable a calling hook set.
func cleanGitEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			out = append(out, kv)
		}
	}
	return out
}

func (f *guardFixture) write(path, body string, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		f.t.Fatal(err)
	}
}

// run runs name in dir and returns its combined output and exit code.
func (f *guardFixture) run(dir string, env []string, name string, args ...string) (string, int) {
	f.t.Helper()
	return f.runWith(f.t, dir, env, name, args...)
}

// runWith runs name in dir using t for failure reporting so parallel subtests
// sharing a read-only fixture never call methods on the parent's *testing.T.
func (f *guardFixture) runWith(t *testing.T, dir string, env []string, name string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, f.env...), env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		return out.String(), ee.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), 0
}

// git runs git at the repository root and fails the test if it fails.
func (f *guardFixture) git(args ...string) string {
	f.t.Helper()
	out, code := f.run(f.root, nil, "git", args...)
	if code != 0 {
		f.t.Fatalf("git %v: exit %d\n%s", args, code, out)
	}
	return out
}

// guard runs one of the module's guard scripts.
func (f *guardFixture) guard(env []string, script string, args ...string) (string, int) {
	f.t.Helper()
	return f.run(f.mod, env, "bash", append([]string{filepath.Join("scripts", "guard", script)}, args...)...)
}

// lines is the number of lines of out that start with prefix.
func lines(out, prefix string) int {
	n := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

// TestGuardScripts runs the guard scripts and hooks on planted samples
// (docs/verification.md 6.5: the gates are tested too). Each case says what
// must be reported or let through.
func TestGuardScripts(t *testing.T) {
	t.Parallel()
	lines10 := strings.Repeat("// x\n", 9)
	t.Run("shape highlights only files above the review threshold", func(t *testing.T) {
		t.Parallel()
		f := newGuardFixture(t)
		f.write(filepath.Join(f.mod, "long.go"), "package m\n"+lines10+"// x\n", 0o644)
		f.write(filepath.Join(f.mod, "at.go"), "package m\n"+lines10, 0o644)
		f.git("add", "-A")
		out, code := f.guard(nil, "shape.sh", "--all")
		if code != 0 || lines(out, "review ") != 1 || !strings.Contains(out, "review long.go: 11 lines, reference 10") {
			t.Fatalf("exit %d, want success and one review for long.go:\n%s", code, out)
		}
		if !strings.Contains(out, "note at.go: 10 lines, reference 8") {
			t.Fatalf("missing early notice at review threshold:\n%s", out)
		}
	})
	t.Run("shape reports a directory above its file count reference", func(t *testing.T) {
		t.Parallel()
		f := newGuardFixture(t)
		for _, n := range []string{"a", "b", "c", "d"} {
			f.write(filepath.Join(f.mod, "d", n+".go"), "package d\n", 0o644)
		}
		f.git("add", "-A")
		out, code := f.guard(nil, "shape.sh")
		if code != 0 || lines(out, "review ") != 1 || !strings.Contains(out, "review d/: 4 files, reference 3") {
			t.Fatalf("exit %d, want success and one review for d/:\n%s", code, out)
		}
	})
	t.Run("ratchet reports a new hit, a grown count and a stale entry", func(t *testing.T) {
		t.Parallel()
		f := newGuardFixture(t)
		f.write(filepath.Join(f.mod, "new.go"), "package m // MARK\n", 0o644)
		f.write(filepath.Join(f.mod, "grown.go"), "package m // MARK\n// MARK\n", 0o644)
		f.write(filepath.Join(f.mod, "scripts", "guard", "ratchet", "marks.txt"),
			"# counts\ngrown.go 1\ngone.go 1\n", 0o644)
		f.git("add", "-A")
		out, code := f.guard(nil, "ratchet.sh", "marks")
		for _, want := range []string{"FAIL [marks] new.go: 1 hit(s). remove the mark", "FAIL [marks] grown.go: 2 hit(s), recorded 1",
			"FAIL [marks] gone.go: no hits left"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q", want)
			}
		}
		if code != 1 || lines(out, "FAIL ") != 3 {
			t.Fatalf("exit %d, want 1 and three FAILs:\n%s", code, out)
		}
	})
	t.Run("ratchet fails a rule whose command fails, and checks only the rules named", func(t *testing.T) {
		t.Parallel()
		f := newGuardFixture(t)
		if out, code := f.guard([]string{"BREAK=1"}, "ratchet.sh"); code != 1 || !strings.Contains(out, "1 rule(s) failed") {
			t.Fatalf("broken rule: exit %d, want 1:\n%s", code, out)
		}
		if out, code := f.guard([]string{"BREAK=1"}, "ratchet.sh", "--quick"); code != 0 || !strings.Contains(out, "ratchet: ok (marks)") {
			t.Fatalf("--quick runs only marks: exit %d:\n%s", code, out)
		}
		if out, code := f.guard(nil, "ratchet.sh", "nosuch"); code != 2 {
			t.Fatalf("unknown rule: exit %d, want 2:\n%s", code, out)
		}
	})
	t.Run("hygiene reports a staged home path once, not a marked line", func(t *testing.T) {
		t.Parallel()
		f := newGuardFixture(t)
		f.write(filepath.Join(f.mod, "leak.txt"), "see "+home+"x\n", 0o644)
		f.write(filepath.Join(f.mod, "marked.txt"), "see "+home+"x # hygiene:allow\n", 0o644)
		f.write(filepath.Join(f.root, "outside.txt"), "see "+home+"x\n", 0o644)
		f.git("add", "-A")
		out, code := f.guard(nil, "hygiene.sh", "--staged")
		if code != 1 || lines(out, "FAIL ") != 1 || !strings.Contains(out, "FAIL mochy/leak.txt:1 [home-path]") {
			t.Fatalf("exit %d, want 1 and one FAIL for leak.txt:\n%s", code, out)
		}
	})
	t.Run("hygiene checks the commits of a range", func(t *testing.T) {
		t.Parallel()
		f := newGuardFixture(t)
		f.write(filepath.Join(f.mod, "leak.txt"), "see "+home+"x\n", 0o644)
		f.git("add", "-A")
		f.git("commit", "-q", "-m", "chore(fixture): leak")
		out, code := f.guard(nil, "hygiene.sh", "--range", "HEAD~1..HEAD")
		if code != 1 || lines(out, "FAIL ") != 1 {
			t.Fatalf("exit %d, want 1 and one FAIL:\n%s", code, out)
		}
		if out, code := f.guard(nil, "hygiene.sh", "--range", "HEAD~1..HEAD~1"); code != 0 {
			t.Fatalf("empty range: exit %d:\n%s", code, out)
		}
	})
	t.Run("hygiene catches violations in a renamed file for both backend and web scripts", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			source string
		}{
			{name: "root", source: filepath.Join("scripts", "guard", "hygiene.sh")},
			{name: "web", source: filepath.Join("web", "scripts", "guard", "hygiene.sh")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newGuardFixture(t)
				b, err := os.ReadFile(filepath.Join(moduleRoot, tc.source))
				if err != nil {
					t.Fatal(err)
				}
				f.write(filepath.Join(f.mod, "scripts", "guard", "hygiene.sh"), string(b), 0o755)
				// Twenty unchanged lines keep similarity above git's rename threshold
				// when a single violating line is added during a rename.
				baseBody := strings.Repeat("clean line\n", 20)
				f.write(filepath.Join(f.mod, "clean.txt"), baseBody, 0o644)
				f.git("add", "-A")
				f.git("commit", "-q", "-m", "chore(fixture): add clean file")

				f.git("mv", "mochy/clean.txt", "mochy/renamed.txt")
				f.write(filepath.Join(f.mod, "renamed.txt"), baseBody+"see "+home+"secret\n", 0o644)
				f.git("add", "-A")

				out, code := f.guard(nil, "hygiene.sh", "--staged")
				if code != 1 || lines(out, "FAIL ") != 1 || !strings.Contains(out, "FAIL mochy/renamed.txt:21 [home-path]") {
					t.Fatalf("staged rename: exit %d, want 1 and FAIL on mochy/renamed.txt:21:\n%s", code, out)
				}

				f.git("commit", "-q", "-m", "chore(fixture): rename with leak")
				out, code = f.guard(nil, "hygiene.sh", "--range", "HEAD~1..HEAD")
				if code != 1 || lines(out, "FAIL ") != 1 || !strings.Contains(out, "FAIL mochy/renamed.txt:21 [home-path]") {
					t.Fatalf("range rename: exit %d, want 1 and FAIL on mochy/renamed.txt:21:\n%s", code, out)
				}
			})
		}
	})
	t.Run("commitmsg reports a bad subject in the module, not a merge or a commit outside it", func(t *testing.T) {
		t.Parallel()
		f := newGuardFixture(t)
		base := strings.TrimSpace(f.git("rev-parse", "HEAD"))
		f.git("checkout", "-q", "-b", "side")
		f.write(filepath.Join(f.mod, "b.go"), "package m\n", 0o644)
		f.git("add", "-A")
		f.git("commit", "-q", "-m", "feat(m): b exists")
		f.git("checkout", "-q", "main")
		f.write(filepath.Join(f.mod, "c.go"), "package m\n", 0o644)
		f.git("add", "-A")
		f.git("commit", "-q", "-m", "mochy m: c in the old style")
		f.write(filepath.Join(f.root, "README"), "changed\n", 0o644)
		f.git("commit", "-q", "-am", "root readme, any style")
		f.git("merge", "-q", "--no-ff", "--no-edit", "side")
		out, code := f.guard(nil, "commitmsg.sh", "--range", base+"..HEAD")
		if code != 1 || lines(out, "FAIL ") != 1 || !strings.Contains(out, `"mochy m: c in the old style"`) {
			t.Fatalf("exit %d, want 1 and one FAIL for the old-style subject:\n%s", code, out)
		}
	})
	t.Run("hooks in a linked worktree keep the allow list and refuse a leak and a bad subject", func(t *testing.T) {
		t.Parallel()
		f := newGuardFixture(t)
		f.git("config", "core.hooksPath", ".githooks")
		wt := filepath.Join(filepath.Dir(f.root), "wt")
		f.git("worktree", "add", "-q", "-b", "wt", wt)
		commit := func(path, body, msg string) (string, int) {
			f.write(filepath.Join(wt, path), body, 0o644)
			if out, code := f.run(wt, nil, "git", "add", "-A"); code != 0 {
				t.Fatalf("git add: %s", out)
			}
			return f.run(wt, nil, "git", "commit", "-q", "-m", msg)
		}
		if out, code := commit("mochy/allowed/x.txt", "see "+home+"x\n", "test(m): an allowed fixture path"); code != 0 {
			t.Fatalf("allowed path refused (exit %d):\n%s", code, out)
		}
		// drop takes a refused commit's file back out of the index and the tree.
		drop := func(path string) {
			f.run(wt, nil, "git", "reset", "-q", "HEAD", "--", path)
			if err := os.Remove(filepath.Join(wt, path)); err != nil {
				t.Fatal(err)
			}
		}
		if out, code := commit("mochy/leak.txt", "see "+home+"x\n", "test(m): a leak"); code == 0 || !strings.Contains(out, "[home-path]") {
			t.Fatalf("leak committed (exit %d):\n%s", code, out)
		}
		drop("mochy/leak.txt")
		if out, code := commit("mochy/e.go", "package m\n", "mochy m: old style"); code == 0 || !strings.Contains(out, "commit-msg:") {
			t.Fatalf("bad subject committed (exit %d):\n%s", code, out)
		}
		drop("mochy/e.go")
		if out, code := commit("notes.txt", "x\n", "notes outside the module"); code != 0 {
			t.Fatalf("a commit outside the module was held to its format (exit %d):\n%s", code, out)
		}
	})
}

// Each case below plants one sample a guard script must report or let
// through. A script edit (a loosened regex, a dropped branch, a flipped
// comparison) that no case fails is a rule nothing holds.

// msgFile writes a commit message file and returns its path.
func msgFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "MSG")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// AGENTS.md section 7: type(scope): summary, the type from a fixed list, the
// scope lower case, one space after the colon, no blank at either end.
func TestCommitMsgHookSubjects(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	f.write(filepath.Join(f.mod, "x.go"), "package m\n", 0o644)
	f.git("add", "-A")
	cases := []struct {
		msg string // the whole message file
		ok  bool
	}{
		{"feat(run): add x\n", true},
		{"fix(model/app): keep ab\n", true},
		{"docs(a-b.c_d): text here\n", true},
		{"chore(m): ok\n", true},
		{"Merge branch 'side'\n", true},
		{"fixup! whatever\n", true},
		{"squash! whatever\n", true},
		{"amend! whatever\n", true},
		{"# a comment\n\nfeat(m): real subject\n", true},
		{"wip(run): add x\n", false},
		{"Feat(run): add x\n", false},
		{"feat: add x\n", false},
		{"feat(): add x\n", false},
		{"feat(Run): add x\n", false},
		{"feat(run):add x\n", false},
		{"feat(run):  add x\n", false},
		{"feat(run): add x \n", false},
		{"feat(run) add x\n", false},
		{"mochy run: old style\n", false},
		{"# a comment\n\nold style\n", false},
	}
	for _, c := range cases {
		t.Run(strings.TrimSpace(c.msg), func(t *testing.T) {
			t.Parallel()
			out, code := f.runWith(t, f.mod, nil, "bash", filepath.Join("scripts", "guard", "commitmsg.sh"), "--hook", msgFile(t, c.msg))
			if c.ok && code != 0 {
				t.Errorf("refused (exit %d):\n%s", code, out)
			}
			if !c.ok && (code != 1 || !strings.Contains(out, "commit-msg:")) {
				t.Errorf("exit %d, want 1 and a commit-msg: line:\n%s", code, out)
			}
		})
	}
}

// History up to CUTOFF is left as it is. The fixture has no commit with the
// script's CUTOFF hash, so the script is pointed at one of its own.
func TestCommitMsgRangeLeavesHistoryBeforeCutoff(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	base := strings.TrimSpace(f.git("rev-parse", "HEAD"))
	commit := func(name, msg string) {
		f.write(filepath.Join(f.mod, name), "package m\n", 0o644)
		f.git("add", "-A")
		f.git("commit", "-q", "-m", msg)
	}
	commit("old1.go", "old style one")
	cutoff := strings.TrimSpace(f.git("rev-parse", "HEAD"))
	commit("old2.go", "old style two")
	script := filepath.Join(f.mod, "scripts", "guard", "commitmsg.sh")
	b, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^CUTOFF=[0-9a-f]{40}$`)
	if !re.Match(b) {
		t.Fatal("commitmsg.sh has no CUTOFF line to point at the fixture")
	}
	f.write(script, string(re.ReplaceAll(b, []byte("CUTOFF="+cutoff))), 0o755)
	out, code := f.guard(nil, "commitmsg.sh", "--range", base+"..HEAD")
	if code != 1 || lines(out, "FAIL ") != 1 || !strings.Contains(out, `"old style two"`) {
		t.Fatalf("exit %d, want 1 and one FAIL for the commit after CUTOFF:\n%s", code, out)
	}
}

// A count that fell is a note to lower the record, not a failure.
func TestRatchetAFallingCountIsOnlyANote(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	f.write(filepath.Join(f.mod, "one.go"), "package m // MARK\n", 0o644)
	f.write(filepath.Join(f.mod, "scripts", "guard", "ratchet", "marks.txt"), "# counts\none.go 2\n", 0o644)
	f.git("add", "-A")
	out, code := f.guard(nil, "ratchet.sh", "marks")
	if code != 0 || lines(out, "FAIL ") != 0 || !strings.Contains(out, "note [marks] one.go: 1 hit(s); lower its count from 2") {
		t.Fatalf("exit %d, want 0 and a note:\n%s", code, out)
	}
}

// The real quick rules of ratchet.conf, on samples: a rule whose pattern was
// narrowed would only lower its recorded counts, which the ratchet reads as
// progress. Strings are split so this file is not itself a hit.
func TestRatchetQuickRulesOnPlantedSamples(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	conf, err := os.ReadFile(filepath.Join(moduleRoot, "scripts", "guard", "ratchet.conf"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(filepath.Join(f.mod, "scripts", "guard", "ratchet.conf"), string(conf), 0o644)
	rules := []string{"process_refs", "bare_discard", "test_sleep"}
	for _, r := range rules {
		f.write(filepath.Join(f.mod, "scripts", "guard", "ratchet", r+".txt"), "# counts\n", 0o644)
	}
	w := func(name, body string) { f.write(filepath.Join(f.mod, name), body, 0o644) }
	w("discard.go", "package m\n\nfunc a() {\n\t_ = remove(\"p\")\n\tn, _ := strconv.Atoi(\"3\")\n\t_ = n\n\tu, _ := url.Parse(\"https://x\")\n\tfunc() { _ = remove(\"q\") }()\n}\n")
	w("exempt.go", "package m\n\nfunc b(f *file) {\n"+
		"\t_ = remove(\"p\") // best effort: the file may be gone already\n"+
		"\t_ = f.Close()\n\t_ = enc.Encode(v)\n\t_ = tx.Rollback()\n\t_ = c.SetReadDeadline(t)\n}\n")
	w("process.go", "package m\n\n// the MP"+"-12 rule\n")
	w("sleep_test.go", "package m\n\nfunc waits() { time.Sle"+"ep(1) }\n")
	w(filepath.Join("pkg", "testdata", "s_test.go"), "package m\n\nfunc waits() { time.Sle"+"ep(1) }\n")
	f.git("add", "-A")
	out, code := f.guard(nil, "ratchet.sh", rules...)
	if code != 1 || lines(out, "FAIL ") != 3 {
		t.Fatalf("exit %d, want 1 and three FAILs:\n%s", code, out)
	}
	for _, want := range []string{"FAIL [bare_discard] discard.go: 4 hit(s)", "FAIL [process_refs] process.go: 1 hit(s)",
		"FAIL [test_sleep] sleep_test.go: 1 hit(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, not := range []string{"exempt.go", "testdata"} {
		if strings.Contains(out, not) {
			t.Errorf("output mentions %q, which a rule exempts:\n%s", not, out)
		}
	}
}

// The fixture's review thresholds: files 10, test files 20, a directory 3 files.
func TestShapeTestFilesHaveTheirOwnLimits(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	w := func(name string, n int) {
		f.write(filepath.Join(f.mod, name), "package m\n"+strings.Repeat("// x\n", n-1), 0o644)
	}
	w("mid_test.go", 15) // over the production threshold, under the test threshold
	w("top_test.go", 21)
	for _, n := range []string{"a", "b", "c"} {
		w(filepath.Join("d", n+".go"), 1)
	}
	for _, n := range []string{"1", "2", "3", "4", "5"} {
		w(filepath.Join("d", "t"+n+"_test.go"), 1) // tests do not count toward a directory
	}
	f.git("add", "-A")
	out, code := f.guard(nil, "shape.sh")
	if code != 0 || lines(out, "review ") != 1 || !strings.Contains(out, "review top_test.go: 21 lines, reference 20") {
		t.Fatalf("exit %d, want success and one review for top_test.go:\n%s", code, out)
	}
}

func TestWebShapeReportsTrackedFilesWithoutExceptions(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	for _, file := range []string{"shape.sh", "shape.conf"} {
		path := filepath.Join("web", "scripts", "guard", file)
		b, err := os.ReadFile(filepath.Join(moduleRoot, path))
		if err != nil {
			t.Fatal(err)
		}
		f.write(filepath.Join(f.mod, path), string(b), 0o644)
	}
	web := filepath.Join(f.mod, "web")
	f.write(filepath.Join(web, "src", "old view.vue"), strings.Repeat("// x\n", 1001), 0o644)
	f.git("add", "-A")
	f.git("commit", "-q", "-m", "test(web): existing file")
	for _, file := range []string{"new.ts", "ignored.d.ts", "below.test.ts"} {
		f.write(filepath.Join(web, "src", file), strings.Repeat("// x\n", 1001), 0o644)
	}
	f.git("add", "-A")
	out, code := f.run(web, []string{"GITHUB_ACTIONS="}, "bash", "scripts/guard/shape.sh")
	if code != 0 || lines(out, "review ") != 2 ||
		!strings.Contains(out, "review src/old view.vue: 1001 lines, reference 1000\n") ||
		!strings.Contains(out, "review src/new.ts: 1001 lines, reference 1000 [changed]\n") ||
		!strings.Contains(out, "必须检查项目卫生") {
		t.Fatalf("want both source files and no exceptions (exit %d):\n%s", code, out)
	}
}

func TestShapeMeasurementFailures(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	f.write(filepath.Join(f.mod, "missing.go"), "package m\n", 0o644)
	f.git("add", "-A")
	if err := os.Remove(filepath.Join(f.mod, "missing.go")); err != nil {
		t.Fatal(err)
	}
	if out, code := f.guard(nil, "shape.sh"); code == 0 || !strings.Contains(out, "missing.go") {
		t.Fatalf("missing tracked file: exit %d\n%s", code, out)
	}
	f.git("restore", "mochy/missing.go")
	conf := filepath.Join(f.mod, "scripts", "guard", "shape.conf")
	if err := os.Remove(conf); err != nil {
		t.Fatal(err)
	}
	if out, code := f.guard(nil, "shape.sh"); code == 0 {
		t.Fatalf("missing config accepted:\n%s", out)
	}
}

// A check over no files is not a pass.
func TestShapeWithNoGoFilesFails(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	f.git("rm", "-q", "mochy/a.go")
	out, code := f.guard(nil, "shape.sh")
	if code != 1 || !strings.Contains(out, "no files matched") {
		t.Fatalf("exit %d, want 1 and no files matched:\n%s", code, out)
	}
}

// Every content rule, size, executable and credential-file check fires on its
// own sample. The sample text is built in pieces so this file carries none.
func TestHygieneStagedRules(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	w := func(name, body string) { f.write(filepath.Join(f.mod, name), body, 0o644) }
	w("tmp.txt", "see /pri"+"vate/var/folders/x/T\n")
	w("tmpc.txt", "see /pri"+"vate/tmp/claude-1/x\n")
	w("session.txt", "see ~/.claude"+"/projects/-abc\n")
	w("tail.txt", "see box.ts"+".net now\n")
	w("big.txt", strings.Repeat("x", 1<<20+1)+"\n")
	w("elf.bin", "\x7fELF\x00\x00\x00")
	w(".env", "A=1\n")
	w(".env.example", "A=\n")
	w("cert.pem", "pem\n")
	f.git("add", "-A")
	out, code := f.guard(nil, "hygiene.sh", "--staged")
	want := []string{
		"FAIL mochy/tmp.txt:1 [home-path]", "FAIL mochy/tmpc.txt:1 [home-path]",
		"FAIL mochy/session.txt:1 [session-path]", "FAIL mochy/tail.txt:1 [tailnet]",
		"FAIL mochy/big.txt [size]", "FAIL mochy/elf.bin [binary]",
		"FAIL mochy/.env [secret-file]", "FAIL mochy/cert.pem [secret-file]",
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q", w)
		}
	}
	if code != 1 || lines(out, "FAIL ") != len(want) || strings.Contains(out, ".env.example") {
		t.Fatalf("exit %d, want 1 and %d FAILs, none for .env.example:\n%s", code, len(want), out)
	}
}

// An allow-list line exempts the rule it names, not every rule on that path.
func TestHygieneAllowListIsPerRule(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	f.write(filepath.Join(f.mod, "allowed", "t.txt"), "see "+home+"x\nsee box.ts"+".net now\n", 0o644)
	f.git("add", "-A")
	out, code := f.guard(nil, "hygiene.sh", "--staged")
	if code != 1 || lines(out, "FAIL ") != 1 || !strings.Contains(out, "FAIL mochy/allowed/t.txt:2 [tailnet]") {
		t.Fatalf("exit %d, want 1 and one FAIL for the tailnet line only:\n%s", code, out)
	}
}

// Secrets are gitleaks' job; with it missing the guard fails instead of passing.
func TestHygieneFailsWithoutGitleaks(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	tools := filepath.Join(t.TempDir(), "tools")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"awk", "bash", "cat", "cut", "dirname", "git", "grep", "head", "mkdir", "mktemp", "od", "rm", "sed", "sort", "tr", "wc", "xargs"} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p, filepath.Join(tools, name)); err != nil {
			t.Fatal(err)
		}
	}
	f.write(filepath.Join(f.mod, "clean.txt"), "nothing here\n", 0o644)
	f.git("add", "-A")
	out, code := f.guard([]string{"PATH=" + tools}, "hygiene.sh", "--staged")
	if code != 1 || lines(out, "FAIL ") != 1 || !strings.Contains(out, "gitleaks is not installed") {
		t.Fatalf("exit %d, want 1 and gitleaks is not installed:\n%s", code, out)
	}
}

// The pre-commit hook runs shape and ratchet as well as hygiene.
func TestPreCommitHookRunsShapeAndRatchet(t *testing.T) {
	t.Parallel()
	f := newGuardFixture(t)
	f.git("config", "core.hooksPath", ".githooks")
	commit := func(path, body string) (string, int) {
		f.write(filepath.Join(f.mod, path), body, 0o644)
		f.git("add", "-A")
		return f.run(f.root, nil, "git", "commit", "-q", "-m", "test(m): a hook case")
	}
	refused := func(path, body, want string) {
		t.Helper()
		out, code := commit(path, body)
		if code == 0 || !strings.Contains(out, want) {
			t.Fatalf("%s committed or the output lacks %q (exit %d):\n%s", path, want, code, out)
		}
		f.git("reset", "-q")
		if err := os.Remove(filepath.Join(f.mod, path)); err != nil {
			t.Fatal(err)
		}
	}
	if out, code := commit("ok.go", "package m\n"); code != 0 {
		t.Fatalf("a clean file was refused (exit %d):\n%s", code, out)
	}
	out, code := commit("long.go", "package m\n"+strings.Repeat("// x\n", 10))
	if code != 0 || !strings.Contains(out, "review long.go: 11 lines, reference 10") ||
		!strings.Contains(out, "必须检查项目卫生") {
		t.Fatalf("want a successful commit with a size reminder (exit %d):\n%s", code, out)
	}
	refused("mark.go", "package m // MARK\n", "[marks]")
}

// Neither root nor web gitleaks.toml may carry a blanket path allowlist (such
// as skipping test/ or e2e/ directories), and running gitleaks with each config
// must catch a synthetic secret placed under test/ and e2e/ paths.
func TestGitleaksHasNoBlanketPathAllowlist(t *testing.T) {
	t.Parallel()
	pathsAttr := regexp.MustCompile(`(?m)^\s*paths\s*=`)
	gitleaksBin, err := exec.LookPath("gitleaks")
	if err != nil {
		t.Fatalf("gitleaks binary required for behavioral secret scan check: %v", err)
	}
	// Construct a synthetic high-entropy token at runtime so hygiene.sh does
	// not flag this test file as a committed secret.
	syntheticSecret := "ghp_" + strings.Repeat("aB3dE5fG", 4) + "9xYz"

	for _, rel := range []string{
		filepath.Join("scripts", "guard", "gitleaks.toml"),
		filepath.Join("web", "scripts", "guard", "gitleaks.toml"),
	} {
		cfgPath := filepath.Join(moduleRoot, rel)
		b, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if pathsAttr.Match(b) {
			t.Errorf("%s sets a blanket paths allowlist; allow specific dummy values by rule/regex instead", rel)
		}

		for _, sampleRel := range []string{"test/sample.test.ts", "e2e/sample.spec.ts"} {
			dir := t.TempDir()
			p := filepath.Join(dir, filepath.FromSlash(sampleRel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			body := "export const token = \"" + syntheticSecret + "\"\n"
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			reportPath := filepath.Join(t.TempDir(), "gitleaks-report.json")
			cmd := exec.Command(
				gitleaksBin, "detect", "--no-git",
				"--config", cfgPath,
				"--source", dir,
				"--exit-code", "2",
				"--report-format", "json",
				"--report-path", reportPath,
				"--redact",
			)
			out, runErr := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 2 {
				t.Errorf("%s expected gitleaks exit code 2 (leak detected) on %s, got err=%v:\n%s", rel, sampleRel, runErr, out)
				continue
			}
			reportBytes, err := os.ReadFile(reportPath)
			if err != nil {
				t.Errorf("%s failed to read gitleaks JSON report for %s: %v", rel, sampleRel, err)
				continue
			}
			var findings []struct {
				File string `json:"File"`
			}
			if err := json.Unmarshal(reportBytes, &findings); err != nil {
				t.Errorf("%s invalid gitleaks JSON report for %s: %v\n%s", rel, sampleRel, err, reportBytes)
				continue
			}
			matched := false
			for _, f := range findings {
				if strings.HasSuffix(filepath.ToSlash(f.File), sampleRel) {
					matched = true
					break
				}
			}
			if !matched {
				t.Errorf("%s gitleaks report for %s did not list the planted file: %s", rel, sampleRel, reportBytes)
			}
		}
	}
}

// TestSupplyChainPinsAreWellFormed verifies that every external GitHub Action
// referenced under .github/ is pinned to a 40-character lowercase hex commit
// SHA with a `# v...` version comment, and every Dockerfile FROM base image is
// pinned to a 64-character lowercase hex @sha256: digest.
func TestSupplyChainPinsAreWellFormed(t *testing.T) {
	t.Parallel()
	usesLineRe := regexp.MustCompile(`^\s*(?:-\s*)?uses:\s*(\S+)(.*)$`)
	pinnedActionRe := regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_./-]+)?@[0-9a-f]{40}$`)
	versionCommentRe := regexp.MustCompile(`^\s+#\s+v[0-9][^\s]*\s*$`)

	ghDir := filepath.Join(moduleRoot, ".github")
	err := filepath.WalkDir(ghDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || (!strings.HasSuffix(path, ".yml") && !strings.HasSuffix(path, ".yaml")) {
			return nil
		}
		rel, err := filepath.Rel(moduleRoot, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			m := usesLineRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			ref, rest := m[1], m[2]
			if strings.HasPrefix(ref, "./") {
				continue
			}
			if !pinnedActionRe.MatchString(ref) || !versionCommentRe.MatchString(rest) {
				t.Errorf("%s:%d: external action must be pinned to a 40-char lowercase hex SHA with `# vX.Y.Z` comment, got %q", filepath.ToSlash(rel), i+1, trimmed)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	pinnedImageRe := regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
	for _, rel := range []string{"Dockerfile", filepath.Join("web", "Dockerfile"), filepath.Join("deploy", "sandbox", "Dockerfile")} {
		b, err := os.ReadFile(filepath.Join(moduleRoot, rel))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 || !strings.EqualFold(fields[0], "FROM") {
				continue
			}
			img := ""
			for _, f := range fields[1:] {
				if strings.HasPrefix(f, "--") {
					continue
				}
				img = f
				break
			}
			if img == "" || !pinnedImageRe.MatchString(img) {
				t.Errorf("%s:%d: FROM image must be pinned with a 64-char lowercase hex @sha256: digest, got %q", filepath.ToSlash(rel), i+1, line)
			}
		}
	}
}
