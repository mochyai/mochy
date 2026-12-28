package domain

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func formatPoll(id string, p Poll, maxTokens int, saved string) string {
	text, _ := FormatPollWithDisplay("", id, "", p, maxTokens, "", saved, false, false)
	return text
}

// Port of 910e189 TestFormatPollLayout (code:tools#29): the layout the
// web UI parses.
func TestFormatPollLayout(t *testing.T) {
	running := formatPoll("abc", Poll{Output: "hi\n", Wall: 250 * time.Millisecond}, 0, "")
	if running != "Wall time: 0.2500 seconds\nProcess running with session ID abc\nOutput:\nhi\n" {
		t.Fatalf("running = %q", running)
	}
	exited := formatPoll("abc", Poll{Wall: 1500 * time.Millisecond, Exited: true, ExitCode: 3}, 0, "")
	if exited != "Wall time: 1.5000 seconds\nProcess exited with code 3\nOutput:\n" {
		t.Fatalf("exited = %q", exited)
	}
}

// Port of 910e189 TestFormatPollTruncatesMiddle.
func TestFormatPollTruncatesMiddle(t *testing.T) {
	output := "HEAD" + strings.Repeat("x", 1000) + "TAIL"
	got := formatPoll("abc", Poll{Output: output}, 50, SavedNote("/f"))
	if !strings.Contains(got, "\nOriginal token count: 252\nFull output saved to /f; Read or Grep it for the omitted part.\nOutput:\nHEAD") ||
		!strings.HasSuffix(got, "TAIL") || !strings.Contains(got, "tokens truncated") {
		t.Fatalf("truncated = %q", got)
	}
	body := got[strings.Index(got, "Output:\n")+len("Output:\n"):]
	if len(body) > 50*BytesPerToken {
		t.Fatalf("body %d bytes exceeds budget", len(body))
	}
	if within := formatPoll("abc", Poll{Output: "short"}, 50, SavedNote("/f")); strings.Contains(within, "Original token count") || strings.Contains(within, "saved") {
		t.Fatalf("untruncated poll reported truncation: %q", within)
	}
	if got := formatPoll("abc", Poll{Output: output}, 50, UnsavedNote("disk full")); !strings.Contains(got, "\nFull output could not be saved: disk full\nOutput:\n") {
		t.Fatalf("unsaved = %q", got)
	}
}

// Port of 910e189 TestOutputBudgetDefaultsTo10000Tokens.
func TestOutputBudgetDefaultsTo10000Tokens(t *testing.T) {
	for name, requested := range map[string]int{"default": 0, "negative": -1} {
		if got := OutputBudget(requested); got != 10_000*BytesPerToken {
			t.Errorf("%s: budget %d", name, got)
		}
	}
	// Codex does not cap a requested budget.
	if got := OutputBudget(1_000_000); got != 1_000_000*BytesPerToken {
		t.Errorf("large budget = %d", got)
	}
	if NeedsTruncation(strings.Repeat("y", 40_000), 0) || !NeedsTruncation(strings.Repeat("y", 40_001), 0) {
		t.Error("default budget boundary is not 40000 bytes")
	}
}

// Port of 910e189 TestTruncateMiddleKeepsRunesWhole (commits-2#69): a
// 1 MB CJK output keeps head and tail and stays valid UTF-8.
func TestTruncateMiddleKeepsRunesWhole(t *testing.T) {
	text := strings.Repeat("完成", 500)
	got, truncated := TruncateMiddle(text, 101)
	if !truncated || !utf8.ValidString(got) || len(got) > 101 {
		t.Fatalf("truncated=%v valid=%v len=%d", truncated, utf8.ValidString(got), len(got))
	}
	big := "头" + strings.Repeat("中文", 1<<20/6) + "尾"
	got, _ = TruncateMiddle(big, OutputBudget(0))
	if !utf8.ValidString(got) || !strings.HasPrefix(got, "头") || !strings.HasSuffix(got, "尾") {
		t.Fatalf("1 MB CJK: valid=%v head=%q tail=%q", utf8.ValidString(got), got[:3], got[len(got)-3:])
	}
}

// Port of 910e189 TestExecYieldBounds (code:tools#27).
func TestExecYieldBounds(t *testing.T) {
	for requested, want := range map[int]time.Duration{
		0: 120 * time.Second, -5: 120 * time.Second, 1: 250 * time.Millisecond,
		2000: 2 * time.Second, 30000: 30 * time.Second, 600000: 600 * time.Second,
		700000: 600 * time.Second,
	} {
		if got := ExecYield(requested); got != want {
			t.Errorf("ExecYield(%d) = %v, want %v", requested, got, want)
		}
	}
}

// Port of 910e189 biz TestWriteStdinYieldBounds (docs-2#39).
func TestWriteStdinYieldBounds(t *testing.T) {
	for _, tc := range []struct {
		chars string
		ms    int
		want  time.Duration
	}{
		{"y\n", 0, 250 * time.Millisecond},
		{"y\n", 10, 250 * time.Millisecond},
		{"y\n", 1000, time.Second},
		{"y\n", 60000, 30 * time.Second},
		{"", 0, 5 * time.Second},
		{"", 1000, 5 * time.Second},
		{"", 20000, 20 * time.Second},
		{"", 600000, 300 * time.Second},
		{"", -5, 5 * time.Second},
	} {
		if got := WriteStdinYield(tc.chars, tc.ms); got != tc.want {
			t.Errorf("WriteStdinYield(%q, %d) = %v, want %v", tc.chars, tc.ms, got, tc.want)
		}
	}
}

// A signal death reads as a shell reports it (910e189 cmd/mochy
// proc_unix.go exitCode): 128 plus the signal number.
func TestExitCode(t *testing.T) {
	for _, tc := range []struct {
		code   int
		signal string
		want   int
	}{{0, "", 0}, {7, "", 7}, {-1, "TERM", 143}, {-1, "KILL", 137}, {-1, "INT", 130}, {-1, "USR1", -1}} {
		if got := ExitCode(tc.code, tc.signal); got != tc.want {
			t.Errorf("ExitCode(%d, %q) = %d, want %d", tc.code, tc.signal, got, tc.want)
		}
	}
}
