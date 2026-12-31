package domain

import (
	"strings"

	"github.com/mochyai/mochy/internal/tool"
)

// Display keys on wire.Node.Display and tool_result_metadata carrying
// backend-authored structured display data.
const (
	DisplayKeyCommand   = "command"
	DisplayKeyGrep      = "grep"
	DisplayKeyGlob      = "glob"
	DisplayKeyTree      = "tree"
	DisplayKeyDelete    = "delete"
	DisplayKeyRead      = "read"
	DisplayKeyWebSearch = "web_search"
)

// CommandDisplay is structured display metadata for exec_command, write_stdin,
// and stopped exec_command sessions via TaskStop. Command stdout stays in
// ToolResult.Content and is sliced after HeaderLines newline-terminated lines.
type CommandDisplay struct {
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
	Target       string `json:"target"`
	IsDir        bool   `json:"is_dir,omitempty"`
	DeletedCount *int   `json:"deleted_count,omitempty"`
}

// ReadDisplay is structured display metadata for text Read results.
// TotalLines is only populated when ReadPage reached EOF.
type ReadDisplay struct {
	Target     string `json:"target"`
	StartLine  int    `json:"start_line,omitempty"`
	NumLines   int    `json:"num_lines,omitempty"`
	TotalLines int    `json:"total_lines,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	Unchanged  bool   `json:"unchanged,omitempty"`
}

// WebSearchDisplayHit is one result item in WebSearchDisplay.
type WebSearchDisplayHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
	Site    string `json:"site,omitempty"`
}

// WebSearchDisplay is structured display metadata for WebSearch results.
type WebSearchDisplay struct {
	Query          string                `json:"query"`
	Results        []WebSearchDisplayHit `json:"results,omitempty"`
	ResultCount    int                   `json:"result_count"`
	Truncated      bool                  `json:"truncated,omitempty"`
	DisplayLimited bool                  `json:"display_limited,omitempty"`
}

// NewDeleteDisplay constructs DeleteDisplay with an explicit deleted count.
func NewDeleteDisplay(target string, isDir bool, count int) DeleteDisplay {
	c := count
	return DeleteDisplay{
		Target:       target,
		IsDir:        isDir,
		DeletedCount: &c,
	}
}

// CapCommandDisplay fits d within tool.MaxDisplayBytes by trimming trailing
// notes if needed.
func CapCommandDisplay(d CommandDisplay) CommandDisplay {
	if len(d.Notes) == 0 {
		return d
	}
	notes := d.Notes
	kept := tool.FitDisplayPrefix(len(notes), tool.MaxDisplayBytes, func(n int) any {
		cp := d
		cp.Notes = notes[:n]
		return cp
	})
	d.Notes = notes[:kept]
	return d
}

// NewGlobDisplay builds a GlobDisplay bounded to tool.MaxDisplayBytes at
// whole-item boundaries while preserving the exact Total file count.
func NewGlobDisplay(files []string, truncated bool) GlobDisplay {
	d := GlobDisplay{
		Total:     len(files),
		Truncated: truncated,
		NoMatches: len(files) == 0 && !truncated,
	}
	if len(files) == 0 {
		return d
	}
	d.Files = files
	kept := tool.FitDisplayPrefix(len(files), tool.MaxDisplayBytes, func(n int) any {
		cp := d
		cp.Files = files[:n]
		cp.DisplayLimited = n < len(files)
		return cp
	})
	d.Files = files[:kept]
	d.DisplayLimited = kept < len(files)
	return d
}

// CapTreeDisplay bounds d.Entries to tool.MaxDisplayBytes at whole-item
// boundaries while preserving d.Total.
func CapTreeDisplay(d TreeDisplay) TreeDisplay {
	if len(d.Entries) == 0 {
		return d
	}
	entries := d.Entries
	kept := tool.FitDisplayPrefix(len(entries), tool.MaxDisplayBytes, func(n int) any {
		cp := d
		cp.Entries = entries[:n]
		cp.DisplayLimited = n < len(entries)
		return cp
	})
	d.Entries = entries[:kept]
	d.DisplayLimited = kept < len(entries)
	return d
}

// NewWebSearchDisplay builds a WebSearchDisplay bounded to tool.MaxDisplayBytes
// at whole-item boundaries while preserving ResultCount.
func NewWebSearchDisplay(query string, hits []WebSearchDisplayHit) WebSearchDisplay {
	d := WebSearchDisplay{
		Query:       query,
		ResultCount: len(hits),
	}
	if len(hits) == 0 {
		return d
	}
	cleaned := make([]WebSearchDisplayHit, len(hits))
	for i, h := range hits {
		cleaned[i] = WebSearchDisplayHit{
			Title:   Preview(h.Title, 300),
			URL:     h.URL,
			Snippet: Preview(h.Snippet, 600),
			Site:    Preview(h.Site, 255),
		}
	}
	d.Results = cleaned
	kept := tool.FitDisplayPrefix(len(cleaned), tool.MaxDisplayBytes, func(n int) any {
		cp := d
		cp.Results = cleaned[:n]
		cp.DisplayLimited = n < len(cleaned)
		return cp
	})
	d.Results = cleaned[:kept]
	d.DisplayLimited = kept < len(cleaned)
	return d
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
