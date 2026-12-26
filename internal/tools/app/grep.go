package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// ToolGrep is the name of the content search tool.
const ToolGrep = "Grep"

const maxSearchOutput = 2 << 20

const grepDesc = `A powerful search tool built on ripgrep

  Usage:
  - Prefer this tool over ` + "`grep`" + ` or ` + "`rg`" + ` in the shell for content searches. The Grep tool has been optimized for correct permissions and access.
  - Supports full regex syntax (e.g., "log.*Error", "function\s+\w+")
  - Filter files with glob parameter (e.g., "*.js", "**/*.tsx") or type parameter (e.g., "js", "py", "rust")
  - Output modes: "content" shows matching lines, "files_with_matches" shows only file paths (default), "count" shows match counts
  - Pattern syntax: Uses ripgrep (not grep) - literal braces need escaping (use ` + "`interface\\{\\}`" + ` to find ` + "`interface{}`" + ` in Go code)
  - Multiline matching: By default patterns match within single lines only. For cross-line patterns like ` + "`struct \\{[\\s\\S]*?field`" + `, use ` + "`multiline: true`" + `
`

func grepParams(hasSpace bool) map[string]*schema.ParameterInfo {
	needsContent := " Requires output_mode: \"content\", ignored otherwise."
	pathDesc := "File or directory in the active environment (rg PATH), or a text attachment:/<node_id>/<n> handle (such as an uploaded log/table/text file or a saved tool result). Defaults to the current working directory."
	if hasSpace {
		pathDesc += " Does not accept space:/ paths."
	}
	return map[string]*schema.ParameterInfo{
		"pattern": str("The regular expression pattern to search for in file contents"),
		"path":    str(pathDesc),
		"glob":    str(`Glob pattern to filter files (e.g. "*.js", "*.{ts,tsx}") - maps to rg --glob`),
		"type": str("File type to search (rg --type). Common types: js, py, rust, go, java, etc. " +
			"More efficient than include for standard file types."),
		"output_mode": {Type: schema.String, Enum: []string{domain.GrepContent, domain.GrepFiles, domain.GrepCount},
			Desc: `Output mode: "content" shows matching lines (supports -A/-B/-C context, -n line numbers, head_limit), ` +
				`"files_with_matches" shows file paths (supports head_limit), "count" shows match counts (supports head_limit). ` +
				`Defaults to "files_with_matches".`},
		"-B":      integer("Number of lines to show before each match (rg -B)." + needsContent),
		"-A":      integer("Number of lines to show after each match (rg -A)." + needsContent),
		"-C":      integer("Alias for context."),
		"context": integer("Number of lines to show before and after each match (rg -C)." + needsContent),
		"-n":      boolean("Show line numbers in output (rg -n)." + needsContent + " Defaults to true."),
		"-i":      boolean("Case insensitive search (rg -i)"),
		"head_limit": integer(`Limit output to first N lines/entries, equivalent to "| head -N". Works across all output modes: ` +
			`content (limits output lines), files_with_matches (limits file paths), count (limits count entries). Defaults to 250 ` +
			`when unspecified. Pass 0 for unlimited (use sparingly -- large result sets waste context).`),
		"offset": integer(`Skip first N lines/entries before applying head_limit, equivalent to "| tail -n +N | head -N". ` +
			`Works across all output modes. Defaults to 0.`),
		"multiline": boolean("Enable multiline mode where . matches newlines and patterns can span lines " +
			"(rg -U --multiline-dotall). Default: false."),
	}
}

func grepFiles(images ImageStore, conv ConversationImages, space CloudSpace) toolrt.Tool {
	return outcomeTool{
		info:   info(ToolGrep, grepDesc, grepParams(space != nil), "pattern"),
		traits: pure(GroupFS, tool.Yes, tool.Needs{}),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			text, disp, err := runGrep(ctx, images, conv, space, sc, args)
			if disp == nil {
				return displayOutcome(ctx, text, nil, err)
			}
			return displayOutcome(ctx, text, *disp, err)
		},
	}
}

func runGrep(ctx context.Context, images ImageStore, conv ConversationImages, space CloudSpace, sc toolrt.Scope, args string) (string, *domain.GrepDisplay, error) {
	var a domain.GrepArgs
	if err := decode(args, &a); err != nil {
		return "", nil, err
	}
	if a.Pattern == "" {
		return "", nil, errPatternRequired
	}
	if a.Path != "" {
		ref, err := resourceuri.Parse(a.Path)
		if err != nil {
			return "", nil, err
		}
		switch ref.Kind {
		case resourceuri.KindAttachment:
			return grepAttachment(ctx, images, conv, sc, a, ref.Attachment)
		case resourceuri.KindSpace:
			return "", nil, errGrepSpace
		}
	}
	if !domain.FSPermissions(sc.Selection, false).AllowNativeFS && !domain.HasGroup(sc.Selection, GroupWeb) {
		return "", nil, errNativeFSDenied
	}
	if !sc.PathPolicy.AllowsSpace(toolrt.PathSpaceWorld) {
		return "", nil, fmt.Errorf("%w: world paths are outside run policy", toolrt.ErrPathDenied)
	}
	if !hasWorld(sc.World) {
		return "", nil, domain.ErrNeedsWorld
	}
	dir, isFile, err := searchDir(ctx, sc, a.Path)
	if err != nil {
		return "", nil, err
	}
	out, cut, err := grep(ctx, sc, a, dir)
	if err != nil {
		return "", nil, err
	}
	if !isFile && sc.PathPolicy != nil && len(sc.PathPolicy.AllowOnly) > 0 {
		out = filterGrepByPathPolicy(ctx, sc, a.OutputMode, out)
	}
	defaultFile := ""
	if isFile {
		defaultFile = dir
	}
	text, disp := domain.GrepTextWithDisplay(a, out, cut, defaultFile)
	return text, disp, nil
}

func grepAttachment(ctx context.Context, images ImageStore, conv ConversationImages, sc toolrt.Scope, a domain.GrepArgs, at resourceuri.AttachmentRef) (string, *domain.GrepDisplay, error) {
	opened, err := openStoredAttachment(ctx, images, conv, sc, "grep", a.Path, at)
	if err != nil {
		return "", nil, err
	}
	defer opened.Close()
	if opened.isImage {
		return "", nil, fmt.Errorf("cannot Grep image attachment %s; use Read to view it", a.Path)
	}
	if !opened.isText {
		return "", nil, fmt.Errorf("cannot Grep binary attachment %s", a.Path)
	}
	return domain.GrepAttachmentReaderWithDisplay(a, a.Path, opened.br)
}

// errGrepSpace refuses a space reference in Grep and points the model at
// copying the directory into the active environment with Copy first.
//
//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
var errGrepSpace = fmt.Errorf("Grep searches the active environment or text attachment:/ references, not File Space (space:/). "+
	"Use %s to copy the space:/ file or directory into the active environment first, then run Grep there.", domain.ToolCopy)

// searchDir is path as the World's processes see it: relative to the
// World root, where they start, and whether it names a single non-directory file.
func searchDir(ctx context.Context, sc toolrt.Scope, p string) (string, bool, error) {
	p, err := worldPath(p)
	if err != nil {
		return "", false, err
	}
	if p == "" {
		if sc.PathPolicy != nil && len(sc.PathPolicy.AllowOnly) > 0 {
			t, err := sc.World.FS().Resolve(ctx, ".")
			if err != nil {
				return "", false, err
			}
			if err := sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathRead, t.Path); err != nil {
				return "", false, err
			}
		}
		return ".", false, nil
	}
	t, err := sc.World.FS().Resolve(ctx, p)
	if err != nil {
		return "", false, err
	}
	if err := sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathRead, t.Path); err != nil {
		return "", false, err
	}
	info, serr := sc.World.FS().Stat(ctx, t)
	isFile := serr == nil && !info.IsDir
	if t.DisplayPath == "" {
		return ".", isFile, nil
	}
	return t.DisplayPath, isFile, nil
}

// filterGrepByPathPolicy drops lines from directory-level Grep output whose
// matched file violates sc.PathPolicy (fail-closed if Resolve/Stat fails or
// if any ambiguous existing-file candidate on the line is disallowed).
func filterGrepByPathPolicy(ctx context.Context, sc toolrt.Scope, mode, out string) string {
	if out == "" {
		return ""
	}
	type fileVerdict struct {
		existsFile bool
		allowed    bool
	}
	cache := map[string]fileVerdict{}
	checkFile := func(rel string) fileVerdict {
		if v, seen := cache[rel]; seen {
			return v
		}
		var v fileVerdict
		if t, err := sc.World.FS().Resolve(ctx, rel); err == nil {
			if info, serr := sc.World.FS().Stat(ctx, t); serr == nil && !info.IsDir {
				v.existsFile = true
				v.allowed = sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathRead, t.Path) == nil
			}
		}
		cache[rel] = v
		return v
	}
	lineAllowed := func(line string) bool {
		cands := grepLineCandidates(mode, line)
		if len(cands) == 0 {
			return false
		}
		matchedFile := false
		for _, rel := range cands {
			v := checkFile(rel)
			if !v.existsFile {
				continue
			}
			matchedFile = true
			if !v.allowed {
				return false
			}
		}
		return matchedFile
	}
	var kept []string
	pendingSep := false
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimPrefix(line, "./")
		if strings.TrimSpace(trimmed) == "" {
			continue
		}
		if mode == domain.GrepContent && trimmed == "--" {
			if len(kept) > 0 {
				pendingSep = true
			}
			continue
		}
		if !lineAllowed(trimmed) {
			continue
		}
		if pendingSep {
			kept = append(kept, "--")
			pendingSep = false
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// grepLineCandidates returns all candidate file-path prefixes for one line of
// directory Grep output across files_with_matches, count, and content modes.
func grepLineCandidates(mode, line string) []string {
	switch mode {
	case "", domain.GrepFiles:
		return []string{line}
	case domain.GrepCount:
		i := strings.LastIndexByte(line, ':')
		if i <= 0 {
			return nil
		}
		return []string{line[:i]}
	case domain.GrepContent:
		var out []string
		add := func(p string) {
			if p == "" {
				return
			}
			for _, prev := range out {
				if prev == p {
					return
				}
			}
			out = append(out, p)
		}
		for i := 1; i < len(line); i++ {
			sep := line[i]
			if sep != ':' && sep != '-' {
				continue
			}
			if sep == ':' {
				add(line[:i])
			}
			if i+2 < len(line) && line[i+1] >= '0' && line[i+1] <= '9' {
				j := i + 1
				for j < len(line) && line[j] >= '0' && line[j] <= '9' {
					j++
				}
				if j < len(line) && line[j] == sep {
					add(line[:i])
				}
			}
		}
		return out
	default:
		return nil
	}
}

// grep searches where the World's files are. A World that implements
// execenv.Searcher (user machines and Docker sandboxes) runs the structured
// query directly (rg fast path or native fsearch / mochy-helper). Any other
// world runs rg without a shell and returns a clear error when rg is missing
// (127), never silently degrading to POSIX grep.
func grep(ctx context.Context, sc toolrt.Scope, a domain.GrepArgs, dir string) (string, bool, error) {
	if s, ok := sc.World.FS().(execenv.Searcher); ok {
		res, err := s.Grep(ctx, domain.GrepQuery(a, dir))
		if !errors.Is(err, execenv.ErrUnsupported) {
			if err != nil {
				return "", false, fmt.Errorf("search failed: %w", err)
			}
			return res.Output, res.Truncated, nil
		}
	}
	rg := append([]string{"rg", "--no-messages"}, domain.RgArgv(a, dir)...)
	out, e, cut, err := runOnce(ctx, sc, "grep-", execenv.Cmd{Argv: rg})
	if err != nil {
		return "", false, err
	}
	switch {
	case e.Signal != "" || e.Lost || e.Aborted:
		return "", false, errors.New("search did not finish")
	case e.Code == 127:
		return "", false, errors.New("search failed: ripgrep (rg) is not installed and this environment has no built-in searcher")
	case e.Code == 0, e.Code == 1 && out == "":
		return out, cut, nil
	case e.Code == 2 && out != "" && !strings.HasPrefix(out, "rg:"):
		return out, cut, nil // some files could not be read; the matches found still count
	}
	msg := strings.TrimSpace(out)
	if msg == "" {
		msg = fmt.Sprintf("exit code %d", e.Code)
	}
	return "", false, fmt.Errorf("search failed: %s", msg)
}

// runOnce runs a short command to completion and releases it, keeping at
// most maxSearchOutput bytes cut at a line; cut reports a cut. Its key
// derives from the exec, so a redispatch reads the same run.
func runOnce(ctx context.Context, sc toolrt.Scope, prefix string, c execenv.Cmd) (string, execenv.Exit, bool, error) {
	p := sc.World.Process()
	key := execenv.StartKey(prefix + string(sc.Exec))
	if err := p.Start(ctx, key, c); err != nil {
		return "", execenv.Exit{}, false, err
	}
	defer release(ctx, p, key)
	var out strings.Builder
	var off int64
	cut := false
	for {
		c, err := p.Read(ctx, key, off, 1<<16)
		if err != nil {
			return "", execenv.Exit{}, false, err
		}
		room := maxSearchOutput - out.Len()
		cut = cut || len(c.Data) > room
		out.Write(c.Data[:min(len(c.Data), max(room, 0))])
		off = c.Next
		if c.Exit != nil {
			s := out.String()
			if cut {
				s = s[:strings.LastIndexByte(s, '\n')+1]
			}
			return s, *c.Exit, cut, nil
		}
	}
}

// release drops a finished process (a search, a command whose result is
// durable) in the background: the call's end, a stopped run's too, does
// not wait for the world to reap it, which a silent machine connection
// holds for up to 30s (main #160). A failure, a panic in the world's
// Release too, is only logged; a machine that is offline gets the release
// on its next connection.
func release(ctx context.Context, p execenv.Process, key execenv.StartKey) {
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), domain.ReleaseTimeout)
		defer cancel()
		if err := recovered(func() error { return p.Release(ctx, key) }); err != nil {
			slog.Warn("tools: release a process", "key", key, "err", err)
		}
	}()
}
