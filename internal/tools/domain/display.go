package domain

import (
	"encoding/json"
	"strings"
)

// ToolDisplayKey is the display-only JSON object key on wire.Node.Display and
// tool_result_metadata carrying backend-authored structured display data.
const ToolDisplayKey = "tool_display"

// MaxToolDisplayBytes caps the serialized JSON size of any tool_display value
// so large tool outputs never bloat conversation rows or SSE streams.
const MaxToolDisplayBytes = 32 << 10

// Display kind discriminators.
const (
	DisplayKindCommand   = "command"
	DisplayKindGrep      = "grep"
	DisplayKindGlob      = "glob"
	DisplayKindTree      = "tree"
	DisplayKindDelete    = "delete"
	DisplayKindRead      = "read"
	DisplayKindWebSearch = "web_search"
)

// CommandDisplay is structured display metadata for exec_command, write_stdin,
// and stopped exec_command sessions via TaskStop. Command stdout stays in
// ToolResult.Content and is sliced after HeaderLines newline-terminated lines.
type CommandDisplay struct {
	Kind        string   `json:"kind"`
	Action      string   `json:"action,omitempty"`
	SessionID   string   `json:"session_id,omitempty"`
	Exited      bool     `json:"exited"`
	ExitCode    *int     `json:"exit_code,omitempty"`
	SavedPath   string   `json:"saved_path,omitempty"`
	HeaderLines int      `json:"header_lines,omitempty"`
	Notes       []string `json:"notes,omitempty"`
	Aborted     bool     `json:"aborted,omitempty"`
	Lost        bool     `json:"lost,omitempty"`
}

// GrepCountItem is one file match count in GrepDisplay.
type GrepCountItem struct {
	File  string `json:"file"`
	Count int    `json:"count"`
}

// GrepLineItem is one located line (match or context) in GrepDisplay.
type GrepLineItem struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Text    string `json:"text"`
	IsMatch bool   `json:"is_match,omitempty"`
}

// GrepDisplay is structured display metadata for Grep results.
type GrepDisplay struct {
	Kind           string          `json:"kind"`
	Mode           string          `json:"mode"`
	Filenames      []string        `json:"filenames,omitempty"`
	Counts         []GrepCountItem `json:"counts,omitempty"`
	Matches        []GrepLineItem  `json:"matches,omitempty"`
	NumFiles       int             `json:"num_files"`
	NumMatches     int             `json:"num_matches"`
	Truncated      bool            `json:"truncated,omitempty"`
	DisplayLimited bool            `json:"display_limited,omitempty"`
	NoMatches      bool            `json:"no_matches,omitempty"`
}

// GlobDisplay is structured display metadata for Glob results.
type GlobDisplay struct {
	Kind           string   `json:"kind"`
	Files          []string `json:"files,omitempty"`
	Total          int      `json:"total"`
	Truncated      bool     `json:"truncated,omitempty"`
	DisplayLimited bool     `json:"display_limited,omitempty"`
	NoMatches      bool     `json:"no_matches,omitempty"`
}

// TreeEntry is one flattened entry in TreeDisplay.
type TreeEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir,omitempty"`
	Depth int    `json:"depth,omitempty"`
	Size  string `json:"size,omitempty"`
}

// TreeDisplay is structured display metadata for Tree results.
type TreeDisplay struct {
	Kind           string      `json:"kind"`
	Target         string      `json:"target,omitempty"`
	Entries        []TreeEntry `json:"entries,omitempty"`
	Total          int         `json:"total"`
	Truncated      bool        `json:"truncated,omitempty"`
	DisplayLimited bool        `json:"display_limited,omitempty"`
}

// DeleteDisplay is structured display metadata for Delete results.
// DeletedCount uses a pointer so deleting an empty directory (0) is
// distinguished from unknown (nil).
type DeleteDisplay struct {
	Kind         string `json:"kind"`
	Target       string `json:"target"`
	IsDir        bool   `json:"is_dir,omitempty"`
	DeletedCount *int   `json:"deleted_count,omitempty"`
}

// ReadDisplay is structured display metadata for text Read results.
// TotalLines is only populated when ReadPage reached EOF.
type ReadDisplay struct {
	Kind       string `json:"kind"`
	Target     string `json:"target"`
	StartLine  int    `json:"start_line,omitempty"`
	NumLines   int    `json:"num_lines,omitempty"`
	TotalLines int    `json:"total_lines,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	Unchanged  bool   `json:"unchanged,omitempty"`
}

// WebSearchDisplay is structured display metadata for WebSearch results.
type WebSearchDisplay struct {
	Kind           string      `json:"kind"`
	Query          string      `json:"query"`
	Results        []SearchHit `json:"results,omitempty"`
	ResultCount    int         `json:"result_count"`
	Truncated      bool        `json:"truncated,omitempty"`
	DisplayLimited bool        `json:"display_limited,omitempty"`
}

// NewDeleteDisplay constructs DeleteDisplay with an explicit deleted count.
func NewDeleteDisplay(target string, isDir bool, count int) DeleteDisplay {
	c := count
	return DeleteDisplay{
		Kind:         DisplayKindDelete,
		Target:       target,
		IsDir:        isDir,
		DeletedCount: &c,
	}
}

// CapCommandDisplay fits d within MaxToolDisplayBytes by trimming trailing
// notes if needed.
func CapCommandDisplay(d CommandDisplay) CommandDisplay {
	if encodedLen(d) <= MaxToolDisplayBytes {
		return d
	}
	for len(d.Notes) > 0 && encodedLen(d) > MaxToolDisplayBytes {
		d.Notes = d.Notes[:len(d.Notes)-1]
	}
	return d
}

// NewGlobDisplay builds a GlobDisplay bounded to MaxToolDisplayBytes at
// whole-item boundaries while preserving the exact Total file count.
func NewGlobDisplay(files []string, truncated bool) GlobDisplay {
	d := GlobDisplay{
		Kind:      DisplayKindGlob,
		Total:     len(files),
		Truncated: truncated,
		NoMatches: len(files) == 0 && !truncated,
	}
	if len(files) == 0 {
		return d
	}
	d.Files = files
	if encodedLen(d) <= MaxToolDisplayBytes {
		return d
	}
	kept := fitPrefix(len(files), func(n int) any {
		cp := d
		cp.Files = files[:n]
		cp.DisplayLimited = n < len(files)
		return cp
	})
	d.Files = files[:kept]
	d.DisplayLimited = kept < len(files)
	return d
}

// CapTreeDisplay bounds d.Entries to MaxToolDisplayBytes at whole-item
// boundaries while preserving d.Total.
func CapTreeDisplay(d TreeDisplay) TreeDisplay {
	if len(d.Entries) == 0 || encodedLen(d) <= MaxToolDisplayBytes {
		return d
	}
	entries := d.Entries
	kept := fitPrefix(len(entries), func(n int) any {
		cp := d
		cp.Entries = entries[:n]
		cp.DisplayLimited = n < len(entries)
		return cp
	})
	d.Entries = entries[:kept]
	d.DisplayLimited = kept < len(entries)
	return d
}

// NewWebSearchDisplay builds a WebSearchDisplay bounded to MaxToolDisplayBytes
// at whole-item boundaries while preserving ResultCount.
func NewWebSearchDisplay(query string, hits []SearchHit) WebSearchDisplay {
	d := WebSearchDisplay{
		Kind:        DisplayKindWebSearch,
		Query:       query,
		ResultCount: len(hits),
	}
	if len(hits) == 0 {
		return d
	}
	cleaned := make([]SearchHit, len(hits))
	for i, h := range hits {
		cleaned[i] = SearchHit{
			Title:   Preview(h.Title, 300),
			URL:     h.URL,
			Snippet: Preview(h.Snippet, 600),
		}
	}
	d.Results = cleaned
	if encodedLen(d) <= MaxToolDisplayBytes {
		return d
	}
	kept := fitPrefix(len(cleaned), func(n int) any {
		cp := d
		cp.Results = cleaned[:n]
		cp.DisplayLimited = n < len(cleaned)
		return cp
	})
	d.Results = cleaned[:kept]
	d.DisplayLimited = kept < len(cleaned)
	return d
}

// fitPrefix finds the largest n in [0, total] whose JSON encoding fits within
// MaxToolDisplayBytes via binary search.
func fitPrefix(total int, makeVal func(n int) any) int {
	lo, hi := 0, total
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		if encodedLen(makeVal(mid)) <= MaxToolDisplayBytes {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

func encodedLen(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return MaxToolDisplayBytes + 1
	}
	return len(b)
}

func splitNonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			out = append(out, t)
		}
	}
	return out
}
