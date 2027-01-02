package helper

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fsearch"
)

const (
	RecBase         = "/tmp/.mochy-execenv"
	HelperBinPath   = RecBase + "/mochy-helper"
	ReadyMarkerPath = RecBase + "/.ready"

	// MaxGrepOutput is the maximum raw match output requested from rg or
	// mochy-helper grep.
	MaxGrepOutput = 2 << 20
	// MaxGrepJSONRead caps the host-side stdout read for mochy-helper grep so
	// worst-case \u00xx JSON string escaping on a 2 MiB output never truncates
	// valid JSON.
	MaxGrepJSONRead = MaxGrepOutput*6 + 64<<10
	// MaxSliceBytes is the maximum byte span served via `mochy-helper slice`.
	MaxSliceBytes = 2 << 20
	// MaxSliceStdout bounds the host-side stdout read for `mochy-helper slice`
	// (single-line JSON metadata header plus up to MaxSliceBytes raw bytes).
	MaxSliceStdout = MaxSliceBytes + 4<<10
)

// StartupHookScript launches $HOME/.mochy/on-start.sh (if present and
// executable) and optional $1 startup command detached in the background so
// long-running daemons never block sandbox Ensure or wake.
const StartupHookScript = `trap '' HUP
if [ -n "$HOME" ] && [ -x "$HOME/.mochy/on-start.sh" ]; then
  ( "$HOME/.mochy/on-start.sh" ) </dev/null >/dev/null 2>&1 &
fi
if [ -n "$1" ]; then
  ( sh -c "$1" ) </dev/null >/dev/null 2>&1 &
fi
exit 0
`

// GrepRequest is the JSON request written to `mochy-helper grep` stdin.
type GrepRequest struct {
	fsearch.Query
	MaxBytes int `json:"max_bytes,omitempty"`
}

// GrepResponse is the JSON response emitted by `mochy-helper grep` stdout.
type GrepResponse struct {
	Output    string `json:"output,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
}

// LSEntry is one directory entry emitted by `mochy-helper ls`.
type LSEntry struct {
	Name      string `json:"name,omitempty"`
	NameB64   string `json:"name_b64,omitempty"`
	IsDir     bool   `json:"is_dir,omitempty"`
	IsRegular bool   `json:"is_regular,omitempty"`
	IsSymlink bool   `json:"is_symlink,omitempty"`
	Size      int64  `json:"size,omitempty"`
	ModUnix   int64  `json:"mod_unix,omitempty"`
}

// LSResponse is the JSON response emitted by `mochy-helper ls`.
type LSResponse struct {
	Entries   []LSEntry `json:"entries"`
	Truncated bool      `json:"truncated,omitempty"`
}

// SliceHeader is the single-line JSON metadata header emitted by
// `mochy-helper slice <path> <offset> <length>` immediately before the raw
// payload bytes.
type SliceHeader struct {
	Size     int64 `json:"size"`
	ModNanos int64 `json:"mod_nanos"`
	Length   int64 `json:"length"`
}

// DecodeSlice parses stdout from `mochy-helper slice` into its metadata header
// and raw payload slice.
func DecodeSlice(raw []byte) (SliceHeader, []byte, error) {
	nl := bytes.IndexByte(raw, '\n')
	if nl < 0 {
		return SliceHeader{}, nil, errors.New("sandbox helper slice: missing header newline")
	}
	var hdr SliceHeader
	if err := json.Unmarshal(raw[:nl], &hdr); err != nil {
		return SliceHeader{}, nil, fmt.Errorf("sandbox helper slice: decode header: %w", err)
	}
	body := raw[nl+1:]
	if hdr.Size < 0 || hdr.Length < 0 || int64(len(body)) != hdr.Length {
		return SliceHeader{}, nil, fmt.Errorf("sandbox helper slice: header length %d != payload %d", hdr.Length, len(body))
	}
	return hdr, body, nil
}

// BuildSliceFile decodes `mochy-helper slice` stdout, verifies the file size,
// payload length, and coarse mtime consistency, and constructs a BrowseFile.
// Mismatches return a wrapped execenv.ErrVersionConflict so HTTP entries
// respond with 409 file_changed.
func BuildSliceFile(provider string, raw []byte, clean string, stSize int64, stModTime time.Time, offset, length int64) (execenv.BrowseFile, bool, error) {
	hdr, body, err := DecodeSlice(raw)
	if err != nil {
		return execenv.BrowseFile{}, false, nil
	}
	want := min(length, max(int64(0), stSize-offset))
	if hdr.Size != stSize {
		return execenv.BrowseFile{}, false, fmt.Errorf("%s: file changed while opening %s: %w", provider, clean, execenv.ErrVersionConflict)
	}
	if int64(len(body)) != want {
		return execenv.BrowseFile{}, false, fmt.Errorf("%s: file changed while opening %s (got %d of %d bytes): %w", provider, clean, len(body), want, execenv.ErrVersionConflict)
	}
	if !stModTime.IsZero() && hdr.ModNanos != 0 && time.Unix(0, hdr.ModNanos).Unix() != stModTime.Unix() {
		return execenv.BrowseFile{}, false, fmt.Errorf("%s: file changed while opening %s: %w", provider, clean, execenv.ErrVersionConflict)
	}
	modTime := stModTime
	if modTime.IsZero() && hdr.ModNanos != 0 {
		modTime = time.Unix(0, hdr.ModNanos).UTC()
	}
	return execenv.BrowseFile{
		ReadCloser: io.NopCloser(bytes.NewReader(body)),
		Entry: execenv.BrowseEntry{
			Name:      path.Base(clean),
			Path:      clean,
			IsRegular: true,
			Size:      hdr.Size,
			ModTime:   modTime,
		},
	}, true, nil
}

// IsUnsupportedSubcommand reports whether a helper exit error indicates an
// older binary that does not recognize the requested subcommand.
func IsUnsupportedSubcommand(code int, stderr []byte) bool {
	return code != 0 && strings.Contains(strings.ToLower(string(stderr)), "unknown subcommand")
}

// NormalizeArch maps known architecture strings (e.g. aarch64, x86_64) onto
// Go's canonical arch names ("arm64", "amd64") using a strict allowlist.
// Unknown values return ("", false) so untrusted container metadata can never
// influence host file paths.
func NormalizeArch(arch string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "aarch64", "arm64":
		return "arm64", true
	case "x86_64", "amd64":
		return "amd64", true
	case "":
		if runtime.GOARCH == "arm64" {
			return "arm64", true
		}
		return "amd64", true
	default:
		return "", false
	}
}

// FindHelperBinary reads the compiled sandbox-helper.<arch> binary from
// helperDir or standard installation locations.
func FindHelperBinary(helperDir, arch string) ([]byte, bool) {
	norm, ok := NormalizeArch(arch)
	if !ok {
		return nil, false
	}
	name := "sandbox-helper." + norm
	var dirs []string
	if helperDir != "" {
		dirs = append(dirs, helperDir)
	}
	dirs = append(dirs, "/usr/local/libexec/mochy", "dist")
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe), filepath.Join(filepath.Dir(exe), "dist"))
	}
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil && len(data) > 0 {
			return data, true
		}
	}
	return nil, false
}

// NormalizeBrowserPath validates and cleans an absolute browser path,
// unconditionally refusing virtual filesystems (/proc, /sys, /dev).
func NormalizeBrowserPath(value string) (string, error) {
	if value == "" || strings.ContainsRune(value, 0) || !strings.HasPrefix(value, "/") {
		return "", fmt.Errorf("%w: path must be absolute", execenv.ErrPathRefused)
	}
	clean := path.Clean(value)
	for _, root := range []string{"/proc", "/sys", "/dev"} {
		if clean == root || strings.HasPrefix(clean, root+"/") {
			return "", fmt.Errorf("%w: path %s is not browsable", execenv.ErrPathRefused, clean)
		}
	}
	return clean, nil
}

// JoinChild joins a directory path and child name without cleaning away raw
// entry names.
func JoinChild(dir, name string) string {
	if dir == "/" {
		return "/" + name
	}
	return strings.TrimRight(dir, "/") + "/" + name
}

// DecodeLSEntries parses `mochy-helper ls` JSON output into decoded entries
// (resolving NameB64 -> Name and preserving stat metadata so callers avoid N+1
// stat RPCs on non-symlink entries).
func DecodeLSEntries(raw []byte) ([]LSEntry, bool, error) {
	var resp LSResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, false, err
	}
	out := make([]LSEntry, 0, len(resp.Entries))
	for _, e := range resp.Entries {
		name := e.Name
		if e.NameB64 != "" {
			decoded, err := base64.StdEncoding.DecodeString(e.NameB64)
			if err != nil {
				continue
			}
			name = string(decoded)
		}
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
			continue
		}
		e.Name = name
		e.NameB64 = ""
		out = append(out, e)
	}
	return out, resp.Truncated, nil
}

// BuildGrepQuery converts an execenv.GrepQuery relative to root into an
// fsearch.Query suitable for rg or mochy-helper grep.
func BuildGrepQuery(root string, q execenv.GrepQuery) (fsearch.Query, error) {
	if q.Pattern == "" {
		return fsearch.Query{}, errors.New("pattern is required")
	}
	reqPath := q.Path
	if reqPath == "" {
		reqPath = "."
	}
	display := path.Clean(reqPath)
	full := display
	if !path.IsAbs(reqPath) {
		full = path.Join(root, reqPath)
	}
	mode := fsearch.Mode(q.Mode)
	if mode == "" {
		mode = fsearch.ModeFiles
	}
	return fsearch.Query{
		Pattern:     q.Pattern,
		Root:        full,
		Display:     display,
		Dir:         root,
		Globs:       q.Globs,
		Type:        q.Type,
		Mode:        mode,
		IgnoreCase:  q.IgnoreCase,
		Multiline:   q.Multiline,
		LineNumbers: q.LineNumbers,
		Before:      q.Before,
		After:       q.After,
	}, nil
}

// TrimGrepOutput cuts any trailing partial line when output was truncated.
func TrimGrepOutput(raw []byte, truncated bool) execenv.GrepResult {
	out := string(raw)
	if truncated {
		if nl := strings.LastIndexByte(out, '\n'); nl >= 0 {
			out = out[:nl+1]
		} else {
			out = ""
		}
	}
	return execenv.GrepResult{Output: out, Truncated: truncated}
}

// DecodeGrepResponse parses `mochy-helper grep` stdout/stderr and exit code.
func DecodeGrepResponse(stdout, stderr []byte, code int) (execenv.GrepResult, error) {
	var resp GrepResponse
	if err := json.Unmarshal(stdout, &resp); err == nil {
		if resp.Error != "" {
			return execenv.GrepResult{}, errors.New(resp.Error)
		}
		if code == 0 {
			return execenv.GrepResult{Output: resp.Output, Truncated: resp.Truncated}, nil
		}
	}
	msg := strings.TrimSpace(string(stderr))
	if msg == "" {
		msg = fmt.Sprintf("mochy-helper grep exited with code %d", code)
	}
	return execenv.GrepResult{}, errors.New(msg)
}

// IsExecNotFoundMsg reports whether a shell/runtime error message indicates a
// missing executable binary (such as rg not installed in the sandbox). Generic
// "not found" errors, missing working directories, permission denied, or OOM
// return false so they never poison SearchCache.
func IsExecNotFoundMsg(msg string) bool {
	s := strings.ToLower(msg)
	if strings.Contains(s, "executable file not found") ||
		strings.Contains(s, "command not found") ||
		strings.Contains(s, "not found in $path") ||
		strings.Contains(s, "not found in path") ||
		strings.Contains(s, "rg: not found") ||
		strings.Contains(s, "mochy-helper: not found") {
		return true
	}
	if strings.Contains(s, "sh:") && strings.Contains(s, ": not found") {
		return true
	}
	return strings.Contains(s, "fork/exec") && strings.Contains(s, "no such file or directory")
}
