package domain

import (
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/execenv"
)

// Grep output modes; files_with_matches is the default.
const (
	GrepContent = "content"
	GrepFiles   = "files_with_matches"
	GrepCount   = "count"
)

// grepHeadLimit is head_limit when unset (5c7889d grep.go:17).
const grepHeadLimit = 250

// vcsDirs are left out of every search (5c7889d grep.go:20).
var vcsDirs = []string{".git", ".svn", ".hg", ".bzr", ".jj", ".sl"}

// GrepArgs are the arguments of Grep, named as in 5c7889d grep.go:39-58.
type GrepArgs struct {
	Pattern         string `json:"pattern"`
	Path            string `json:"path"`
	Glob            string `json:"glob"`
	Type            string `json:"type"`
	OutputMode      string `json:"output_mode"`
	Before          *int   `json:"-B"`
	After           *int   `json:"-A"`
	ContextC        *int   `json:"-C"`
	Context         *int   `json:"context"`
	LineNumbers     *bool  `json:"-n"`
	CaseInsensitive *bool  `json:"-i"`
	HeadLimit       *int   `json:"head_limit"`
	Offset          *int   `json:"offset"`
	Multiline       *bool  `json:"multiline"`
}

func (a GrepArgs) mode() string {
	if a.OutputMode == "" {
		return GrepFiles
	}
	return a.OutputMode
}

func intOf(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func isSet(p *bool) bool { return p != nil && *p }

// contextFlags are the content mode's -n and context flags: context wins
// over -C, -C over -B and -A.
func (a GrepArgs) contextFlags() []string {
	if a.mode() != GrepContent {
		return nil
	}
	var out []string
	if a.LineNumbers == nil || *a.LineNumbers {
		out = append(out, "-n")
	}
	c := intOf(a.Context)
	if c <= 0 {
		c = intOf(a.ContextC)
	}
	if c > 0 {
		return append(out, "-C", strconv.Itoa(c))
	}
	if b := intOf(a.Before); b > 0 {
		out = append(out, "-B", strconv.Itoa(b))
	}
	if n := intOf(a.After); n > 0 {
		out = append(out, "-A", strconv.Itoa(n))
	}
	return out
}

// globs splits glob on spaces, then on commas unless braced.
func (a GrepArgs) globs() []string {
	var out []string
	for raw := range strings.FieldsSeq(a.Glob) {
		if strings.Contains(raw, "{") && strings.Contains(raw, "}") {
			out = append(out, raw)
			continue
		}
		for g := range strings.SplitSeq(raw, ",") {
			if g != "" {
				out = append(out, g)
			}
		}
	}
	return out
}

// pattern puts "-e" before a pattern that would read as a flag.
func (a GrepArgs) pattern() []string {
	if strings.HasPrefix(a.Pattern, "-") {
		return []string{"-e", a.Pattern}
	}
	return []string{a.Pattern}
}

// RgArgv is the rg argument list searching dir, as 5c7889d fsearch.RgArgs
// built it.
func RgArgv(a GrepArgs, dir string) []string {
	argv := []string{"--no-config", "--hidden", "--engine", "auto", "--path-separator", "/"}
	for _, d := range vcsDirs {
		argv = append(argv, "--glob", "!"+d)
	}
	for _, g := range a.globs() {
		argv = append(argv, "--glob", g)
	}
	if isSet(a.Multiline) {
		argv = append(argv, "-U", "--multiline-dotall")
	}
	if isSet(a.CaseInsensitive) {
		argv = append(argv, "-i")
	}
	switch a.mode() {
	case GrepFiles:
		argv = append(argv, "-l")
	case GrepCount:
		argv = append(argv, "-c", "--with-filename")
	}
	argv = append(append(argv, a.contextFlags()...), a.pattern()...)
	if a.Type != "" {
		argv = append(argv, "--type", a.Type)
	}
	return append(argv, "--", dir)
}

// GrepQuery is the search RgArgv describes, for a World that searches on
// its own host (execenv.Searcher): the same globs, modes and flags.
func GrepQuery(a GrepArgs, dir string) execenv.GrepQuery {
	q := execenv.GrepQuery{Path: dir, Pattern: a.Pattern, Type: a.Type, Mode: execenv.GrepMode(a.mode()),
		IgnoreCase: isSet(a.CaseInsensitive), Multiline: isSet(a.Multiline)}
	for _, d := range vcsDirs {
		q.Globs = append(q.Globs, "!"+d)
	}
	q.Globs = append(q.Globs, a.globs()...)
	if a.mode() != GrepContent {
		return q
	}
	q.LineNumbers = a.LineNumbers == nil || *a.LineNumbers
	c := intOf(a.Context)
	if c <= 0 {
		c = intOf(a.ContextC)
	}
	if c > 0 {
		q.Before, q.After = c, c
		return q
	}
	q.Before, q.After = max(intOf(a.Before), 0), max(intOf(a.After), 0)
	return q
}
