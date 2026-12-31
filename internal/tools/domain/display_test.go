package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/tool"
)

// FormatPollWithDisplay must keep LLM-facing text byte-identical to FormatPoll
// while populating structured CommandDisplay with an exact HeaderLines offset.
func TestFormatPollWithDisplayByteIdentical(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		action       string
		id           string
		prefix       string
		poll         Poll
		maxTokens    int
		savedPath    string
		savedLine    string
		aborted      bool
		lost         bool
		wantExited   bool
		wantExitCode *int
		wantAborted  bool
		wantLost     bool
		wantSaved    string
	}{
		{
			name:         "exited zero",
			poll:         Poll{Wall: 1250 * time.Millisecond, Exited: true, ExitCode: 0, Output: "line1\nline2\n"},
			wantExited:   true,
			wantExitCode: intPtr(0),
		},
		{
			name:         "exited negative with saved path and notes",
			prefix:       "Killed after timeout.\n",
			poll:         Poll{Wall: 2500 * time.Millisecond, Exited: true, ExitCode: -9, Output: strings.Repeat("x", 600)},
			maxTokens:    20,
			savedPath:    "/tmp/out.txt",
			savedLine:    "Full output saved to /tmp/out.txt; Read or Grep it for the omitted part.",
			wantExited:   true,
			wantExitCode: intPtr(-9),
			wantSaved:    "/tmp/out.txt",
		},
		{
			name:       "running session with save error",
			action:     "poll",
			id:         "sess-1",
			poll:       Poll{Wall: 10 * time.Second, Exited: false, Output: strings.Repeat("y", 600)},
			maxTokens:  20,
			savedLine:  "Full output could not be saved: disk full",
			wantExited: false,
		},
		{
			name:        "aborted omits exit code",
			poll:        Poll{Wall: 500 * time.Millisecond, Exited: true, Output: "partial\n"},
			aborted:     true,
			wantExited:  false,
			wantAborted: true,
		},
		{
			name:       "lost omits exit code",
			poll:       Poll{Wall: 500 * time.Millisecond, Exited: true, Output: "before crash\n"},
			lost:       true,
			wantExited: false,
			wantLost:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, disp := FormatPollWithDisplay(tc.action, tc.id, tc.prefix, tc.poll, tc.maxTokens, tc.savedPath, tc.savedLine, tc.aborted, tc.lost)
			if tc.prefix != "" && !strings.HasPrefix(text, tc.prefix) {
				t.Fatalf("missing prefix %q in %q", tc.prefix, text)
			}
			if !strings.Contains(text, fmt.Sprintf("Wall time: %.4f seconds\n", tc.poll.Wall.Seconds())) {
				t.Fatalf("missing Wall time header in %q", text)
			}
			if disp.Action != tc.action || disp.Exited != tc.wantExited ||
				disp.Aborted != tc.wantAborted || disp.Lost != tc.wantLost || disp.SavedPath != tc.wantSaved {
				t.Fatalf("unexpected display: %+v", disp)
			}
			if tc.savedPath == "" && tc.savedLine != "" && !slices.Contains(disp.Notes, tc.savedLine) {
				t.Fatalf("expected save-failure note %q in Notes %v", tc.savedLine, disp.Notes)
			}
			if (disp.ExitCode == nil) != (tc.wantExitCode == nil) || (disp.ExitCode != nil && *disp.ExitCode != *tc.wantExitCode) {
				t.Fatalf("exit_code = %v, want %v", disp.ExitCode, tc.wantExitCode)
			}
			wantBody, _ := TruncateMiddle(tc.poll.Output, OutputBudget(tc.maxTokens))
			gotBody := sliceHeaderLines(text, disp.HeaderLines)
			if gotBody != wantBody {
				t.Fatalf("sliceHeaderLines(%d) = %q, want %q", disp.HeaderLines, gotBody, wantBody)
			}
		})
	}
}

func TestParseCommandNoticeDisplay(t *testing.T) {
	t.Parallel()
	text, _ := FormatPollWithDisplay(
		"",
		"sess-9",
		"Stopped by user.\n",
		Poll{Wall: 3200 * time.Millisecond, Exited: true, ExitCode: 143, Output: strings.Repeat("a", 500)},
		20,
		"/tmp/stopped.log",
		"Full output saved to /tmp/stopped.log; Read or Grep it for the omitted part.",
		false,
		false,
	)
	disp, ok := ParseCommandNoticeDisplay("stop", "sess-9", text)
	if !ok {
		t.Fatalf("ParseCommandNoticeDisplay failed on %q", text)
	}
	if disp.Action != "stop" || disp.SessionID != "sess-9" ||
		!disp.Exited || disp.ExitCode == nil || *disp.ExitCode != 143 || disp.SavedPath != "/tmp/stopped.log" ||
		!slices.Equal(disp.Notes, []string{"Stopped by user."}) {
		t.Fatalf("unexpected display: %+v", disp)
	}
	wantBody, _ := TruncateMiddle(strings.Repeat("a", 500), OutputBudget(20))
	if got := sliceHeaderLines(text, disp.HeaderLines); got != wantBody {
		t.Fatalf("body = %q, want %q", got, wantBody)
	}

	if _, ok := ParseCommandNoticeDisplay("stop", "sess-9", "not a poll output"); ok {
		t.Fatal("expected ParseCommandNoticeDisplay to reject non-poll text")
	}

	unsavedText, _ := FormatPollWithDisplay(
		"",
		"sess-10",
		"",
		Poll{Wall: time.Second, Exited: true, ExitCode: 0, Output: strings.Repeat("b", 500)},
		20,
		"",
		UnsavedNote("disk full"),
		false,
		false,
	)
	unsavedDisp, ok := ParseCommandNoticeDisplay("poll", "sess-10", unsavedText)
	if !ok || !slices.Contains(unsavedDisp.Notes, UnsavedNote("disk full")) {
		t.Fatalf("expected unsaved note preserved in ParseCommandNoticeDisplay: ok=%v disp=%+v", ok, unsavedDisp)
	}
}

func TestGrepTextWithDisplayByteIdenticalAndHonest(t *testing.T) {
	t.Parallel()

	t.Run("files_with_matches uses fixed baseline and leaves NumMatches 0", func(t *testing.T) {
		in := "a.go\nb.go\n"
		q := GrepArgs{OutputMode: GrepFiles}
		want := "Found 2 files\na.go\nb.go"
		got, disp := GrepTextWithDisplay(q, in, false, "")
		if got != want {
			t.Fatalf("text drift:\ngot:  %q\nwant: %q", got, want)
		}
		if disp == nil || disp.Mode != GrepFiles ||
			disp.NumFiles != 2 || disp.NumMatches != 0 || !slices.Equal(disp.Filenames, []string{"a.go", "b.go"}) {
			t.Fatalf("unexpected display: %+v", disp)
		}
	})

	t.Run("count uses fixed baseline and omits display on unparseable count line", func(t *testing.T) {
		in := "a.go:3\nb.go:1\n"
		q := GrepArgs{OutputMode: GrepCount}
		want := "a.go:3\nb.go:1\n\nFound 4 total occurrences across 2 files."
		got, disp := GrepTextWithDisplay(q, in, false, "")
		if got != want {
			t.Fatalf("text drift:\ngot:  %q\nwant: %q", got, want)
		}
		if disp == nil || disp.Mode != GrepCount || disp.NumFiles != 2 || disp.NumMatches != 4 || len(disp.Counts) != 2 {
			t.Fatalf("unexpected display: %+v", disp)
		}
		if _, badDisp := GrepTextWithDisplay(q, "a.go:notanumber\n", false, ""); badDisp != nil {
			t.Fatalf("expected nil display for unparseable count line, got %+v", badDisp)
		}
	})

	t.Run("single-file content handles colons in text", func(t *testing.T) {
		in := "41-before:1:2\n42:foo:bar:baz\n43-after\n"
		q := GrepArgs{OutputMode: GrepContent}
		want := "41-before:1:2\n42:foo:bar:baz\n43-after"
		got, disp := GrepTextWithDisplay(q, in, false, "doc.txt")
		if got != want {
			t.Fatalf("text drift:\ngot:  %q\nwant: %q", got, want)
		}
		if disp == nil || disp.Mode != GrepContent || disp.NumFiles != 1 || disp.NumMatches != 1 || len(disp.Matches) != 3 {
			t.Fatalf("unexpected display: %+v", disp)
		}
		if !disp.Matches[1].IsMatch || disp.Matches[1].File != "doc.txt" || disp.Matches[1].Line != 42 || disp.Matches[1].Text != "foo:bar:baz" {
			t.Fatalf("unexpected match item: %+v", disp.Matches[1])
		}
	})

	t.Run("ambiguous multi-file colon line omits structured display honestly", func(t *testing.T) {
		// "a:1:b:2:c" has two valid (file, line, text) interpretations -> do not guess.
		in := "a:1:b:2:c\n"
		q := GrepArgs{OutputMode: GrepContent}
		want := "a:1:b:2:c"
		got, disp := GrepTextWithDisplay(q, in, false, "")
		if got != want {
			t.Fatalf("text drift:\ngot:  %q\nwant: %q", got, want)
		}
		if disp != nil {
			t.Fatalf("expected nil display for ambiguous multi-file line, got %+v", disp)
		}
	})

	t.Run("oversized single match line is skipped while subsequent matches fit, and all-oversized omits display", func(t *testing.T) {
		huge := strings.Repeat("x", tool.MaxDisplayBytes+512)
		in := fmt.Sprintf("a.go:1:%s\na.go:2:small match\n", huge)
		q := GrepArgs{OutputMode: GrepContent, HeadLimit: intPtr(0)}
		_, disp := GrepTextWithDisplay(q, in, false, "")
		if disp == nil || !disp.DisplayLimited || disp.NumMatches != 2 || len(disp.Matches) != 1 || disp.Matches[0].Line != 2 {
			t.Fatalf("expected oversized line skipped and line 2 kept, got %+v", disp)
		}
		// When ZERO match lines fit within 32 KiB, omit display cleanly.
		if _, nilDisp := GrepTextWithDisplay(q, fmt.Sprintf("a.go:1:%s\n", huge), false, ""); nilDisp != nil {
			t.Fatalf("expected nil display when no match lines fit budget, got %+v", nilDisp)
		}
	})

	t.Run("content cap prioritizes match lines over context lines within 32 KiB", func(t *testing.T) {
		var sb strings.Builder
		for i := 1; i <= 250; i++ {
			fmt.Fprintf(&sb, "a.go-%d-context line %d\n", i, i)
		}
		for i := 251; i <= 255; i++ {
			fmt.Fprintf(&sb, "a.go:%d:REAL MATCH %d\n", i, i)
		}
		q := GrepArgs{OutputMode: GrepContent, HeadLimit: intPtr(0)}
		_, disp := GrepTextWithDisplay(q, sb.String(), false, "")
		if disp == nil || !disp.DisplayLimited || disp.NumMatches != 5 {
			t.Fatalf("expected display_limited with num_matches=5, got %+v", disp)
		}
		raw, err := json.Marshal(disp)
		if err != nil || len(raw) > tool.MaxDisplayBytes {
			t.Fatalf("encoded len = %d (err=%v), want <= %d", len(raw), err, tool.MaxDisplayBytes)
		}
		matchCount := 0
		for _, m := range disp.Matches {
			if m.IsMatch {
				matchCount++
			}
		}
		if matchCount != 5 {
			t.Fatalf("prioritized matches = %d, want all 5 matches retained", matchCount)
		}
	})
}

func TestFormatTreeWithDisplayByteIdentical(t *testing.T) {
	t.Parallel()
	root := &TreeNode{
		IsDir: true,
		Children: []*TreeNode{
			{
				Name:  "docs",
				IsDir: true,
				Children: []*TreeNode{
					{Name: "plan.md", Size: 2048},
					{
						Name:  "drafts",
						IsDir: true,
						Children: []*TreeNode{
							{Name: "v1.md", Size: 812},
						},
					},
				},
			},
			{Name: "empty", IsDir: true},
			{Name: "root.txt", Size: 10},
		},
	}
	gotText, disp := FormatTreeWithDisplay("space:/", root, 100, false)
	wantText := strings.Join([]string{
		"space:/",
		"├── docs/",
		"│   ├── drafts/",
		"│   │   └── v1.md  (812 B)",
		"│   └── plan.md  (2.0 KB)",
		"├── empty/",
		"└── root.txt  (10 B)",
	}, "\n")
	if gotText != wantText {
		t.Fatalf("FormatTreeWithDisplay text drifted:\ngot:\n%s\nwant:\n%s", gotText, wantText)
	}
	if disp.Target != "space:/" || disp.Total != 6 || len(disp.Entries) != 6 || disp.Truncated {
		t.Fatalf("unexpected tree display: %+v", disp)
	}
	wantPaths := []string{"docs/", "docs/drafts/", "docs/drafts/v1.md", "docs/plan.md", "empty/", "root.txt"}
	gotPaths := make([]string, len(disp.Entries))
	for i, e := range disp.Entries {
		gotPaths[i] = e.Path
	}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("nested TreeEntry.Path = %v, want %v", gotPaths, wantPaths)
	}

	// Truncated tree marks Truncated=true while preserving displayed cap.
	gotCut, cutDisp := FormatTreeWithDisplay("/workspace", root, 2, false)
	wantCut := strings.Join([]string{
		"/workspace",
		"├── docs/",
		"│   ├── drafts/",
		"… (truncated; narrow path or lower depth)",
	}, "\n")
	if gotCut != wantCut {
		t.Fatalf("truncated FormatTreeWithDisplay text drifted:\ngot:\n%s\nwant:\n%s", gotCut, wantCut)
	}
	if !cutDisp.Truncated || len(cutDisp.Entries) != 2 {
		t.Fatalf("unexpected truncated tree display: %+v", cutDisp)
	}
}

func TestDisplay32KiBBudgetCaps(t *testing.T) {
	t.Parallel()

	t.Run("GlobDisplay budget and truncated empty semantics", func(t *testing.T) {
		emptyDone := NewGlobDisplay(nil, false)
		if !emptyDone.NoMatches || emptyDone.Truncated {
			t.Fatalf("empty non-truncated glob: %+v", emptyDone)
		}
		emptyCut := NewGlobDisplay(nil, true)
		if emptyCut.NoMatches || !emptyCut.Truncated {
			t.Fatalf("empty truncated glob must not set no_matches: %+v", emptyCut)
		}
		many := make([]string, 1500)
		for i := range many {
			many[i] = fmt.Sprintf("very/long/directory/path/segment/file_%04d.go", i)
		}
		d := NewGlobDisplay(many, false)
		if d.Total != 1500 || !d.DisplayLimited || len(d.Files) >= 1500 || len(d.Files) == 0 {
			t.Fatalf("unexpected capped glob: total=%d kept=%d limited=%v", d.Total, len(d.Files), d.DisplayLimited)
		}
		if b, _ := json.Marshal(d); len(b) > tool.MaxDisplayBytes {
			t.Fatalf("GlobDisplay encoded to %d bytes > %d", len(b), tool.MaxDisplayBytes)
		}
	})

	t.Run("TreeDisplay budget", func(t *testing.T) {
		entries := make([]TreeEntry, 800)
		for i := range entries {
			entries[i] = TreeEntry{Name: fmt.Sprintf("entry_%04d.txt", i), Path: fmt.Sprintf("dir/sub/entry_%04d.txt", i), Size: "1.2 KB"}
		}
		d := CapTreeDisplay(TreeDisplay{Target: ".", Entries: entries, Total: len(entries)})
		if d.Total != 800 || !d.DisplayLimited || len(d.Entries) >= 800 || len(d.Entries) == 0 {
			t.Fatalf("unexpected capped tree: total=%d kept=%d limited=%v", d.Total, len(d.Entries), d.DisplayLimited)
		}
		if b, _ := json.Marshal(d); len(b) > tool.MaxDisplayBytes {
			t.Fatalf("TreeDisplay encoded to %d bytes > %d", len(b), tool.MaxDisplayBytes)
		}
	})

	t.Run("WebSearchDisplay budget", func(t *testing.T) {
		hits := make([]WebSearchDisplayHit, 200)
		for i := range hits {
			hits[i] = WebSearchDisplayHit{
				Title:   fmt.Sprintf("Result %03d %s", i, strings.Repeat("t", 100)),
				URL:     fmt.Sprintf("https://example.com/path/%03d", i),
				Snippet: strings.Repeat("s", 500),
			}
		}
		d := NewWebSearchDisplay("golang", hits)
		if d.ResultCount != 200 || !d.DisplayLimited || len(d.Results) >= 200 || len(d.Results) == 0 {
			t.Fatalf("unexpected capped web_search: count=%d kept=%d limited=%v", d.ResultCount, len(d.Results), d.DisplayLimited)
		}
		if b, _ := json.Marshal(d); len(b) > tool.MaxDisplayBytes {
			t.Fatalf("WebSearchDisplay encoded to %d bytes > %d", len(b), tool.MaxDisplayBytes)
		}
	})

	t.Run("WebSearchDisplay site serialization", func(t *testing.T) {
		d := NewWebSearchDisplay("golang", []WebSearchDisplayHit{
			{Title: "Redirect", URL: "https://redirect.example/x", Snippet: "s", Site: "docs.example.com"},
			{Title: "Direct", URL: "https://direct.example/y"},
		})
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatalf("marshal WebSearchDisplay: %v", err)
		}
		var parsed struct {
			Results []map[string]any `json:"results"`
		}
		if err := json.Unmarshal(b, &parsed); err != nil {
			t.Fatalf("unmarshal WebSearchDisplay: %v", err)
		}
		if len(parsed.Results) != 2 {
			t.Fatalf("results len = %d, want 2", len(parsed.Results))
		}
		if got, ok := parsed.Results[0]["site"]; !ok || got != "docs.example.com" {
			t.Fatalf("redirect hit site = %v (present=%v), want docs.example.com", got, ok)
		}
		if _, exists := parsed.Results[1]["site"]; exists {
			t.Fatalf("direct hit unexpectedly included site key: %s", b)
		}
	})

	t.Run("CommandDisplay notes budget", func(t *testing.T) {
		notes := make([]string, 100)
		for i := range notes {
			notes[i] = strings.Repeat("n", 600)
		}
		d := CapCommandDisplay(CommandDisplay{Exited: true, Notes: notes})
		if b, _ := json.Marshal(d); len(b) > tool.MaxDisplayBytes {
			t.Fatalf("CommandDisplay encoded to %d bytes > %d", len(b), tool.MaxDisplayBytes)
		}
	})
}

func sliceHeaderLines(text string, n int) string {
	pos := 0
	for range n {
		nl := strings.IndexByte(text[pos:], '\n')
		if nl < 0 {
			return ""
		}
		pos += nl + 1
	}
	return text[pos:]
}
