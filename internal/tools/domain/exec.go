package domain

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Names of the shell tools (memory-2#53: one tool per required field).
const (
	ToolExecCommand = "exec_command"
	ToolWriteStdin  = "write_stdin"
)

// Shell yield bounds stated in the tool schemas: exec_command's default and
// cap follow Claude Code's Bash (2m / 10m, floor 250ms); write_stdin's
// bounds follow Codex unified exec.
const (
	ExecYieldDefault  = 120 * time.Second
	ExecYieldMin      = 250 * time.Millisecond
	ExecYieldMax      = 600 * time.Second
	WriteYieldDefault = 250 * time.Millisecond
	WriteYieldMax     = 30 * time.Second
	PollYieldMin      = 5 * time.Second
	PollYieldMax      = 300 * time.Second
	// ForegroundLimit caps a command that cannot move to the background.
	ForegroundLimit = 10 * time.Minute
)

// ExecYield is how long exec_command waits before the command moves to
// the background.
func ExecYield(requestedMs int) time.Duration {
	if requestedMs <= 0 {
		return ExecYieldDefault
	}
	return min(max(time.Duration(requestedMs)*time.Millisecond, ExecYieldMin), ExecYieldMax)
}

// WriteStdinYield is how long write_stdin waits for output: a write
// briefly, a poll (empty chars) at least PollYieldMin.
func WriteStdinYield(chars string, requestedMs int) time.Duration {
	yield := time.Duration(max(requestedMs, 0)) * time.Millisecond
	if chars == "" {
		return min(max(yield, PollYieldMin), PollYieldMax)
	}
	if requestedMs <= 0 {
		return WriteYieldDefault
	}
	return min(max(yield, WriteYieldDefault), WriteYieldMax)
}

// The output budget of exec_command, write_stdin and TaskStop, as in
// Codex (910e189 exec_output.go:11-16).
const (
	ExecMaxOutputTokens = 10_000
	BytesPerToken       = 4
)

// OutputBudget is maxTokens in bytes; zero or less is the default. A large
// request is not capped, as in Codex.
func OutputBudget(maxTokens int) int {
	if maxTokens <= 0 {
		maxTokens = ExecMaxOutputTokens
	}
	return maxTokens * BytesPerToken
}

// NeedsTruncation reports whether output is over the budget, so its full
// text is saved.
func NeedsTruncation(output string, maxTokens int) bool {
	return len(output) > OutputBudget(maxTokens)
}

// Poll is what one look at a command saw: the output since the last
// read, how long the look took, and the exit once it was seen.
type Poll struct {
	Output   string
	Wall     time.Duration
	Exited   bool
	ExitCode int
}

// FormatPollWithDisplay renders a poll in unified exec layout (with optional
// prefix lines such as status notices prepended before "Wall time:") and
// returns its structured CommandDisplay metadata. header_lines counts the
// exact newline-terminated lines preceding the output body.
func FormatPollWithDisplay(action, id, prefix string, p Poll, maxTokens int, savedPath, savedLine string, aborted, lost bool) (string, CommandDisplay) {
	var header strings.Builder
	if prefix != "" {
		header.WriteString(prefix)
	}
	fmt.Fprintf(&header, "Wall time: %.4f seconds\n", p.Wall.Seconds())
	if p.Exited {
		fmt.Fprintf(&header, "Process exited with code %d\n", p.ExitCode)
	} else {
		fmt.Fprintf(&header, "Process running with session ID %s\n", id)
	}
	output, truncated := TruncateMiddle(p.Output, OutputBudget(maxTokens))
	if truncated {
		fmt.Fprintf(&header, "Original token count: %d\n", (len(p.Output)+BytesPerToken-1)/BytesPerToken)
		if savedLine != "" {
			header.WriteString(savedLine + "\n")
		}
	}
	header.WriteString("Output:\n")
	headerText := header.String()
	notes := splitNonEmptyLines(prefix)
	if truncated && savedPath == "" && savedLine != "" {
		notes = append(notes, savedLine)
	}
	disp := CommandDisplay{
		Kind:        DisplayKindCommand,
		Action:      action,
		SessionID:   id,
		Exited:      p.Exited && !aborted && !lost,
		HeaderLines: strings.Count(headerText, "\n"),
		Notes:       notes,
		Aborted:     aborted,
		Lost:        lost,
	}
	if p.Exited && !aborted && !lost {
		code := p.ExitCode
		disp.ExitCode = &code
	}
	if truncated && savedPath != "" {
		disp.SavedPath = savedPath
	}
	return headerText + output, CapCommandDisplay(disp)
}

var (
	pollWallLine   = regexp.MustCompile(`^Wall time: [\d.]+ seconds$`)
	pollExitLine   = regexp.MustCompile(`^Process exited with code (-?\d+)$`)
	pollRunLine    = regexp.MustCompile(`^Process running with session ID (\S+)$`)
	pollTokensLine = regexp.MustCompile(`^Original token count: \d+$`)
	pollSavedLine  = regexp.MustCompile(`^Full output saved to (.+); Read or Grep it for the omitted part\.$`)
	pollUnsaved    = regexp.MustCompile(`^Full output could not be saved: .*$`)
)

// ParseCommandNoticeDisplay extracts CommandDisplay from a stored poll-layout
// notice (e.g. write_stdin endedNotice or TaskStop of a stopped exec_command
// session). Returns false if text does not conform to the exact poll header
// layout, so callers omit tool_display cleanly rather than guessing.
func ParseCommandNoticeDisplay(action, sessionID, text string) (CommandDisplay, bool) {
	const marker = "Output:\n"
	idx := strings.Index(text, marker)
	if idx < 0 {
		return CommandDisplay{}, false
	}
	// Ensure "Output:\n" starts at a line boundary.
	if idx > 0 && text[idx-1] != '\n' {
		return CommandDisplay{}, false
	}
	prefix := text[:idx]
	lines := strings.Split(strings.TrimSuffix(prefix, "\n"), "\n")
	wallIdx := -1
	for i, l := range lines {
		if pollWallLine.MatchString(l) {
			wallIdx = i
			break
		}
	}
	if wallIdx < 0 || wallIdx+1 >= len(lines) {
		return CommandDisplay{}, false
	}
	var (
		exited    bool
		exitCode  *int
		foundSess = sessionID
		savedPath string
	)
	statusLine := lines[wallIdx+1]
	if m := pollExitLine.FindStringSubmatch(statusLine); m != nil {
		code, err := strconv.Atoi(m[1])
		if err != nil {
			return CommandDisplay{}, false
		}
		exited = true
		exitCode = &code
	} else if m := pollRunLine.FindStringSubmatch(statusLine); m != nil {
		if foundSess == "" {
			foundSess = m[1]
		}
	} else {
		return CommandDisplay{}, false
	}
	var unsavedNote string
	rest := lines[wallIdx+2:]
	if len(rest) > 0 && pollTokensLine.MatchString(rest[0]) {
		rest = rest[1:]
	}
	if len(rest) > 0 {
		if m := pollSavedLine.FindStringSubmatch(rest[0]); m != nil {
			savedPath = m[1]
			rest = rest[1:]
		} else if pollUnsaved.MatchString(rest[0]) {
			unsavedNote = rest[0]
			rest = rest[1:]
		}
	}
	if len(rest) != 0 {
		return CommandDisplay{}, false
	}
	var notes []string
	var aborted, lost bool
	for _, l := range lines[:wallIdx] {
		if t := strings.TrimSpace(l); t != "" {
			notes = append(notes, t)
			if t == "The command was stopped before it started." {
				aborted = true
			} else if t == "The command vanished without an exit status." {
				lost = true
			}
		}
	}
	if unsavedNote != "" {
		notes = append(notes, unsavedNote)
	}
	if aborted || lost {
		exited = false
		exitCode = nil
	}
	disp := CommandDisplay{
		Kind:        DisplayKindCommand,
		Action:      action,
		SessionID:   foundSess,
		Exited:      exited,
		ExitCode:    exitCode,
		SavedPath:   savedPath,
		HeaderLines: strings.Count(text[:idx+len(marker)], "\n"),
		Notes:       notes,
		Aborted:     aborted,
		Lost:        lost,
	}
	return CapCommandDisplay(disp), true
}

// SavedNote and UnsavedNote are the saved line of a truncated poll.
func SavedNote(path string) string {
	return "Full output saved to " + path + "; Read or Grep it for the omitted part."
}

func UnsavedNote(reason string) string { return "Full output could not be saved: " + reason }

// ExecSpillPath is where the output a read of session took from offset
// from is saved: one file per read, the same on a rerun.
func ExecSpillPath(session string, from int64) string {
	return fmt.Sprintf("%s%s-%d.txt", spillDir, session, from)
}

// TruncateMiddle keeps the head and tail of text within limit bytes, cut
// on character boundaries.
func TruncateMiddle(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	marker := fmt.Sprintf("\n…%d tokens truncated…\n", (len(text)-limit+BytesPerToken-1)/BytesPerToken)
	keep := max(limit-len(marker), 0)
	head := runeFloor(text, keep/2)
	tail := runeCeil(text, len(text)-(keep-keep/2))
	return text[:head] + marker + text[tail:], true
}

func runeFloor(text string, at int) int {
	for at > 0 && !utf8.RuneStart(text[at]) {
		at--
	}
	return at
}

func runeCeil(text string, at int) int {
	for at < len(text) && !utf8.RuneStart(text[at]) {
		at++
	}
	return at
}

// signalNumbers are the signals whose number POSIX fixes.
var signalNumbers = map[string]int{"HUP": 1, "INT": 2, "QUIT": 3, "ILL": 4, "TRAP": 5, "ABRT": 6,
	"KILL": 9, "SEGV": 11, "PIPE": 13, "ALRM": 14, "TERM": 15}

// ExitCode is how a command exited as a shell reports it: its code, or
// 128 plus the signal that killed it (-1 for a signal without a portable
// number).
func ExitCode(code int, signal string) int {
	if signal == "" {
		return code
	}
	if n, ok := signalNumbers[signal]; ok {
		return 128 + n
	}
	return -1
}
