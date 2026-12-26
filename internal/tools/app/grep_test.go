//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
)

// worldHasRg reports whether the fake world finds rg: its commands run
// without a shell on this process's PATH.
func worldHasRg() bool {
	_, err := exec.LookPath("rg")
	return err == nil
}

func grepSession(t *testing.T) *session {
	s := newSession(t)
	s.put(t, "a.go", "package a\nfunc Hello() {}\n// hello world\n")
	s.put(t, "b/b.txt", "one\nHello again\nthree\n")
	s.put(t, ".git/config", "Hello vcs\n")
	return s
}

// Grep goes through the world's processes. These cases hold with rg and
// with the grep fallback a world without rg uses.
func TestGrepThroughWorld(t *testing.T) {
	t.Parallel()
	s := grepSession(t)
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"files", args("pattern", "Hello", "glob", "*.go"), "Found 1 file\na.go"},
		{"content", args("pattern", "Hello", "path", "b", "output_mode", "content"), "b/b.txt:2:Hello again"},
		{"case insensitive count", args("pattern", "hello", "-i", true, "glob", "*.go", "output_mode", "count"),
			"a.go:2\n\nFound 2 total occurrences across 1 file."},
		{"context", args("pattern", "again", "path", "b", "output_mode", "content", "-C", 1),
			"b/b.txt-1-one\nb/b.txt:2:Hello again\nb/b.txt-3-three"},
		{"none", args("pattern", "zzz"), "No files found"},
		{"vcs excluded", args("pattern", "vcs"), "No files found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantExact(t, s.call(t, app.ToolGrep, tc.args), false, tc.want)
		})
	}
	wantText(t, s.call(t, app.ToolGrep, args("pattern", "(")), true, `{"error":"search failed: `)
	wantExact(t, s.call(t, app.ToolGrep, args("path", ".")), true, errText("pattern is required"))
}

// Ports of fsearch_test.go TestGrep_* (the grep fallback): hidden files are
// searched, binaries skipped, a leading dash is a pattern, a brace glob
// matches each name, and content can go without line numbers. They hold
// with rg too; without it they run the fallback.
func TestGrepFallbackCases(t *testing.T) {
	t.Parallel()
	s := grepSession(t)
	s.put(t, ".hidden/h.txt", "Hello hidden\n")
	s.put(t, "bin.dat", "Hello\x00binary\n")
	s.put(t, "c/c.ts", "-flag here\n")
	s.put(t, "c/c.tsx", "-flag there\n")
	// The fallback lists files in the order the system grep walks them,
	// which differs between grep builds (BSD grep, ugrep); so did the old
	// fallback's. Multi-file results compare as a set of lines.
	for _, tc := range []struct {
		name      string
		args      map[string]any
		want      string
		unordered bool
	}{
		{"hidden searched", args("pattern", "hidden"), "Found 1 file\n.hidden/h.txt", false},
		{"binary skipped", args("pattern", "binary"), "No files found", false},
		{"dash pattern", args("pattern", "-flag", "path", "c", "output_mode", "count"),
			"c/c.ts:1\nc/c.tsx:1\n\nFound 2 total occurrences across 2 files.", true},
		{"brace glob", args("pattern", "flag", "glob", "*.{ts,tsx}", "output_mode", "count"),
			"c/c.ts:1\nc/c.tsx:1\n\nFound 2 total occurrences across 2 files.", true},
		{"without line numbers", args("pattern", "again", "path", "b", "output_mode", "content", "-n", false), "b/b.txt:Hello again", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := s.call(t, app.ToolGrep, tc.args)
			if !tc.unordered {
				wantExact(t, o, false, tc.want)
				return
			}
			if o.IsError || sortedLines(text(o)) != sortedLines(tc.want) {
				t.Fatalf("got %q (IsError %v), want the lines of %q", text(o), o.IsError, tc.want)
			}
		})
	}
}

// plainFS hides execenv.Searcher so tests can exercise the process rg path.
type plainFS struct{ execenv.FS }

type plainFSWorld struct{ execenv.World }

func (w plainFSWorld) FS() execenv.FS { return plainFS{w.World.FS()} }

// rg alone via Process (without Searcher): type filters and multiline.
func TestGrepRgOnly(t *testing.T) {
	t.Parallel()
	if !worldHasRg() {
		t.Skip("rg is not on PATH")
	}
	s := grepSession(t)
	w := plainFSWorld{World: s.world}
	wantExact(t, s.callIn(t, w, args("pattern", "Hello", "type", "go")), false, "Found 1 file\na.go")
	wantExact(t, s.callIn(t, w, args("pattern", "Hello.*hello", "multiline", true, "output_mode", "count")), false,
		"a.go:1\n\nFound 1 total occurrence across 1 file.")
}

func sortedLines(s string) string {
	lines := strings.Split(s, "\n")
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// searchingFS is a world FS that searches on its own host, as a user's
// machine does: it records the query and answers res, err.
type searchingFS struct {
	execenv.FS
	got []execenv.GrepQuery
	res execenv.GrepResult
	err error
}

func (f *searchingFS) Grep(_ context.Context, q execenv.GrepQuery) (execenv.GrepResult, error) {
	f.got = append(f.got, q)
	return f.res, f.err
}

type searchingWorld struct {
	execenv.World
	fs *searchingFS
}

func (w searchingWorld) FS() execenv.FS { return w.fs }

func (s *session) callIn(t *testing.T, w execenv.World, a map[string]any) toolrt.Outcome {
	t.Helper()
	inv := s.e.inv(app.ToolGrep, jsonArgs(a))
	inv.World = w
	return s.e.exec(t, inv)
}

// A world that searches on its own host, as a user's machine does, gets
// the query and runs no process: its output is rendered as rg's, and its
// failure is an error, never "no matches".
func TestGrepUsesWorldSearch(t *testing.T) {
	t.Parallel()
	s := grepSession(t)
	fs := &searchingFS{FS: s.world.FS(), res: execenv.GrepResult{Output: "./b/b.txt:2:Hello again\n"}}
	w := searchingWorld{World: s.world, fs: fs}
	o := s.callIn(t, w, args("pattern", "-Hello", "path", "b", "output_mode", "content", "-C", 2, "-i", true, "glob", "*.txt,*.md"))
	wantExact(t, o, false, "b/b.txt:2:Hello again")
	want := execenv.GrepQuery{Path: "b", Pattern: "-Hello", Mode: execenv.GrepContent, IgnoreCase: true, LineNumbers: true,
		Before: 2, After: 2, Globs: []string{"!.git", "!.svn", "!.hg", "!.bzr", "!.jj", "!.sl", "*.txt", "*.md"}}
	if len(fs.got) != 1 || !reflect.DeepEqual(fs.got[0], want) {
		t.Fatalf("query = %+v, want %+v", fs.got, want)
	}
	fs.res, fs.err = execenv.GrepResult{}, errors.New("invalid regex: missing closing )")
	wantExact(t, s.callIn(t, w, args("pattern", "(")), true, errText("search failed: invalid regex: missing closing )"))
	// Foreground Grep turns an unreachable world into an error result for the
	// model, keeping ErrUnavailable on the outcome's error chain.
	fs.err = execenv.ErrUnavailable
	o = s.callIn(t, w, args("pattern", "x"))
	wantText(t, o, true, "temporarily unreachable")
	if !errors.Is(o.Err, execenv.ErrUnavailable) {
		t.Fatalf("unavailable outcome err = %v, want ErrUnavailable", o.Err)
	}
	// A Searcher that has no search after all leaves it to the rg process path
	// when rg is installed, or returns a clear error without falling back to grep.
	fs.err = execenv.ErrUnsupported
	if worldHasRg() {
		wantExact(t, s.callIn(t, w, args("pattern", "Hello", "glob", "*.go")), false, "Found 1 file\na.go")
	} else {
		wantText(t, s.callIn(t, w, args("pattern", "Hello", "glob", "*.go")), true, "ripgrep (rg) is not installed")
	}
}

// missingRgProcess exits 127 on every start, simulating a world with no rg.
type missingRgProcess struct {
	execenv.Process
	cmds *[]execenv.Cmd
}

func (p missingRgProcess) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	*p.cmds = append(*p.cmds, c)
	return p.Process.Start(ctx, key, execenv.Cmd{Argv: []string{"/bin/sh", "-c", "exit 127"}})
}

type missingRgWorld struct {
	execenv.World
	cmds *[]execenv.Cmd
}

func (w missingRgWorld) FS() execenv.FS           { return plainFS{w.World.FS()} }
func (w missingRgWorld) Process() execenv.Process { return missingRgProcess{w.World.Process(), w.cmds} }

// TestGrepErrorsWithoutSearcherOrRG verifies Grep fails cleanly instead of
// silently degrading to POSIX grep when neither Searcher nor rg is available.
func TestGrepErrorsWithoutSearcherOrRG(t *testing.T) {
	t.Parallel()
	s := grepSession(t)
	var cmds []execenv.Cmd
	o := s.callIn(t, missingRgWorld{World: s.world, cmds: &cmds}, args("pattern", "Hello", "type", "go"))
	wantText(t, o, true, "ripgrep (rg) is not installed")
	if len(cmds) != 1 || len(cmds[0].Argv) == 0 || cmds[0].Argv[0] != "rg" {
		t.Fatalf("commands = %+v, want single rg attempt with no grep fallback", cmds)
	}
}

// shellWorld answers every command as a shell that cannot parse it would:
// a message and exit 1, the exit rg gives for "no matches".
type shellWorld struct {
	execenv.World
	cmds *[]execenv.Cmd
}

func (w shellWorld) FS() execenv.FS           { return plainFS{w.World.FS()} }
func (w shellWorld) Process() execenv.Process { return shellProcess{w.World.Process(), w.cmds} }

type shellProcess struct {
	execenv.Process
	cmds *[]execenv.Cmd
}

func (p shellProcess) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	*p.cmds = append(*p.cmds, c)
	msg := "ParserError: Unexpected token 'Hello' in expression or statement."
	return p.Process.Start(ctx, key, execenv.Cmd{Argv: []string{"/bin/sh", "-c", "echo \"$0\"; exit 1", msg}})
}

// The search command runs without a shell, and output on a "no matches"
// exit is that failure, not an empty result.
func TestGrepFailureIsNotNoMatches(t *testing.T) {
	t.Parallel()
	s := grepSession(t)
	var cmds []execenv.Cmd
	o := s.callIn(t, shellWorld{World: s.world, cmds: &cmds}, args("pattern", "Hello"))
	wantExact(t, o, true, errText("search failed: ParserError: Unexpected token 'Hello' in expression or statement."))
	if len(cmds) != 1 || cmds[0].Script != "" || len(cmds[0].Argv) == 0 || cmds[0].Argv[0] != "rg" {
		t.Fatalf("commands = %+v, want rg as argv", cmds)
	}
}

// Grep searches UTF-8 text attachment:/<node_id>/<n> handles directly without
// any World, rejects image/binary/missing attachments cleanly, and refuses
// space:/ paths with guidance without requiring a World.
func TestGrepAttachmentWithoutWorld(t *testing.T) {
	t.Parallel()
	blobs := newFakeImageBlobs()
	blobs.seed("u/alice/spill", "text/plain; charset=utf-8", []byte("alpha line\nTarget KEY=BLAZE-91483\nomega line\ntarget again\n"))
	blobs.seed("u/alice/log", "text/plain; charset=utf-8", []byte(strings.Repeat("2026-12-20 INFO heartbeat ok\n", 600_000)+"2026-12-20 ERROR code=LOG-7788\n2026-12-20 INFO recovered\n"))
	blobs.seed("u/alice/img", "image/png", makePNGBytes(t, 8, 8))
	blobs.seed("u/alice/bin", "application/pdf", []byte("%PDF-1.7\x00\x01"))
	conv := &fakeConvImages{entries: map[string]fakeConvEntry{
		"alice|b1|n1|0": {key: "u/alice/spill", mime: "text/plain; charset=utf-8"},
		"alice|b1|n4|0": {key: "u/alice/log", mime: "text/plain; charset=utf-8"},
		"alice|b1|n2|0": {key: "u/alice/img", mime: "image/png"},
		"alice|b1|n3|0": {key: "u/alice/bin", mime: "application/pdf"},
	}}
	cat, err := app.RegisterTools(context.Background(), app.Deps{}, app.GeneralTools(app.GeneralDeps{
		Images:       blobs,
		Conversation: conv,
		CloudSpace:   newMemSpace(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	call := func(branch kernel.BranchID, a map[string]any) toolrt.Outcome {
		t.Helper()
		o, err := cat.Execute(context.Background(), toolrt.Invocation{
			Scope: toolrt.Scope{Owner: "alice", Branch: branch, Selection: tool.Selection{Mode: "agent", Groups: []string{app.GroupFS}}},
			Name:  app.ToolGrep,
			Args:  jsonArgs(a),
		})
		if err != nil {
			t.Fatalf("Execute(Grep): %v", err)
		}
		return o
	}

	wantExact(t, call("b1", args("pattern", "BLAZE-91483", "path", "attachment:/n1/0")), false, "Found 1 file\nattachment:/n1/0")
	wantExact(t, call("b1", args("pattern", "no-such-token", "path", "attachment:/n1/0")), false, "No files found")
	wantExact(t, call("b1", args("pattern", "target", "path", "attachment:/n1/0", "-i", true, "output_mode", "count")), false,
		"attachment:/n1/0:2\n\nFound 2 total occurrences across 1 file.")
	wantExact(t, call("b1", args("pattern", "BLAZE-91483", "path", "attachment:/n1/0", "output_mode", "content", "-C", 1, "-n", true)), false,
		"1-alpha line\n2:Target KEY=BLAZE-91483\n3-omega line")
	wantExact(t, call("b1", args("pattern", "BLAZE.*omega", "path", "attachment:/n1/0", "multiline", true, "output_mode", "count")), false,
		"attachment:/n1/0:1\n\nFound 1 total occurrence across 1 file.")
	// Streamed >16 MiB user-uploaded log attachment is searched past PersistLimit with context.
	wantExact(t, call("b1", args("pattern", "LOG-7788", "path", "attachment:/n4/0", "output_mode", "content", "-C", 1, "-n", true)), false,
		"600000-2026-12-20 INFO heartbeat ok\n600001:2026-12-20 ERROR code=LOG-7788\n600002-2026-12-20 INFO recovered")

	wantText(t, call("b1", args("pattern", "(", "path", "attachment:/n1/0")), true, "search failed:")
	wantText(t, call("b1", args("pattern", "x", "path", "attachment:/n2/0")), true, "cannot Grep image attachment")
	wantText(t, call("b1", args("pattern", "x", "path", "attachment:/n3/0")), true, "cannot Grep binary attachment")
	wantText(t, call("b2", args("pattern", "x", "path", "attachment:/n1/0")), true, "not a stored attachment on this conversation branch")
	wantText(t, call("b1", args("pattern", "x", "path", "space:/docs")), true, "not File Space (space:/)")
}

type stubGrepFS struct {
	execenv.FS
	out string
}

func (f stubGrepFS) Grep(context.Context, execenv.GrepQuery) (execenv.GrepResult, error) {
	return execenv.GrepResult{Output: f.out}, nil
}

type stubGrepWorld struct {
	execenv.World
	fs execenv.FS
}

func (w stubGrepWorld) FS() execenv.FS { return w.fs }

func TestGrepFiltersDisallowedFilesByPathPolicy(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "allowed/ok.txt", "SECRET_TOKEN visible\n")
	s.put(t, "allowed/doc-12-v2.txt", "SECRET_TOKEN hyphenated\n")
	s.put(t, "allowed/foo", "decoy file\n")
	s.put(t, "private/secret.txt", "SECRET_TOKEN hidden\n")
	s.put(t, "allowed-99-leak/secret.txt", "SECRET_TOKEN escaped\n")
	allowedTarget, err := s.world.FS().Resolve(context.Background(), "allowed")
	if err != nil {
		t.Fatal(err)
	}
	policy := &toolrt.PathPolicy{
		AllowOnly: []toolrt.PathRule{{Space: toolrt.PathSpaceWorld, Prefix: allowedTarget.Path}},
	}
	runWithOutput := func(rawOut string, a map[string]any) toolrt.Outcome {
		t.Helper()
		w := stubGrepWorld{World: s.world, fs: stubGrepFS{FS: s.world.FS(), out: rawOut}}
		o, err := s.e.cat.Execute(context.Background(), toolrt.Invocation{
			Scope: toolrt.Scope{
				World:      w,
				PathPolicy: policy,
				Selection:  tool.Selection{Mode: "agent", Groups: []string{app.GroupFS}},
			},
			Name: app.ToolGrep,
			Args: jsonArgs(a),
		})
		if err != nil {
			t.Fatalf("Execute(Grep): %v", err)
		}
		return o
	}
	wantExact(t, runWithOutput("allowed/ok.txt\nprivate/secret.txt\n", args("pattern", "SECRET_TOKEN", "path", "allowed")),
		false, "Found 1 file\nallowed/ok.txt")
	wantExact(t, runWithOutput(
		"allowed/ok.txt:1:SECRET_TOKEN visible\n--\nallowed/doc-12-v2.txt:1:SECRET_TOKEN hyphenated\n--\nallowed-99-leak/secret.txt:1:SECRET_TOKEN escaped\n--\nprivate/secret.txt:1:SECRET_TOKEN hidden\n",
		args("pattern", "SECRET_TOKEN", "path", "allowed", "output_mode", "content")),
		false, "allowed/ok.txt:1:SECRET_TOKEN visible\n--\nallowed/doc-12-v2.txt:1:SECRET_TOKEN hyphenated")
	wantExact(t, runWithOutput("allowed/ok.txt:1\nprivate/secret.txt:1\n",
		args("pattern", "SECRET_TOKEN", "path", "allowed", "output_mode", "count")),
		false, "allowed/ok.txt:1\n\nFound 1 total occurrence across 1 file.")
}
