package domain

import (
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxPathLen bounds a whole path in bytes.
	MaxPathLen = 1024
	// MaxSegmentLen bounds one path segment in bytes.
	MaxSegmentLen = 255
)

// Path is a validated, case-sensitive relative path inside one owner's
// space. It never starts or ends with '/'. The zero Path is the space root;
// it is accepted as a directory and never names an entry.
type Path struct{ s string }

// ParsePath validates s as an entry path.
func ParsePath(s string) (Path, error) {
	if s == "" || len(s) > MaxPathLen {
		return Path{}, fmt.Errorf("%w: length %d", ErrInvalidPath, len(s))
	}
	if !utf8.ValidString(s) {
		return Path{}, fmt.Errorf("%w: not utf-8", ErrInvalidPath)
	}
	for _, seg := range strings.Split(s, "/") {
		if err := checkSegment(seg); err != nil {
			return Path{}, fmt.Errorf("%w: %q: %s", ErrInvalidPath, s, err)
		}
	}
	return Path{s: s}, nil
}

// ParseDir validates s as a directory: "" is the root, a trailing '/' is
// dropped, everything else follows ParsePath.
func ParseDir(s string) (Path, error) {
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return Path{}, nil
	}
	return ParsePath(s)
}

func checkSegment(seg string) error {
	switch {
	case seg == "":
		return fmt.Errorf("empty segment")
	case seg == "." || seg == "..":
		return fmt.Errorf("dot segment")
	case len(seg) > MaxSegmentLen:
		return fmt.Errorf("segment of %d bytes", len(seg))
	}
	for _, r := range seg {
		if unicode.IsControl(r) {
			return fmt.Errorf("control character %U", r)
		}
	}
	return nil
}

func (p Path) String() string { return p.s }

// IsRoot reports whether p is the zero Path, the root of the space.
func (p Path) IsRoot() bool { return p.s == "" }

// Base returns the last segment.
func (p Path) Base() string { return p.s[strings.LastIndexByte(p.s, '/')+1:] }

// Dir returns the parent directory path, or the root Path when p is a top-level segment.
func (p Path) Dir() Path {
	if idx := strings.LastIndexByte(p.s, '/'); idx >= 0 {
		return Path{s: p.s[:idx]}
	}
	return Path{}
}

// Within reports whether p is dir or lies below it. Every path lies within
// the root.
func (p Path) Within(dir Path) bool {
	return dir.s == "" || p.s == dir.s || strings.HasPrefix(p.s, dir.s+"/")
}

// IsAgentsPath reports whether p is the reserved .agents directory or lies
// beneath it.
func IsAgentsPath(p Path) bool {
	return p.s == ".agents" || strings.HasPrefix(p.s, ".agents/")
}

// NormalizeSpaceFilename cleans a user-supplied leaf filename for File Space
// while preserving Unicode characters (including CJK and spaces) and keeping
// its full length. It strips any leading directory components, replaces invalid
// UTF-8 and control characters with '_', trims surrounding whitespace, and
// falls back to "file" when nothing usable remains.
func NormalizeSpaceFilename(name string) string {
	s := strings.TrimRight(name, "/\\")
	if i := strings.LastIndexAny(s, "/\\"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.ToValidUTF8(s, "_")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '_'
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." {
		return "file"
	}
	return s
}

// SpaceFilename returns NormalizeSpaceFilename(name) capped at MaxSegmentLen
// bytes on a valid UTF-8 rune boundary while keeping a short file extension
// when possible. The result is always a valid single-segment Path.
func SpaceFilename(name string) string {
	s := NormalizeSpaceFilename(name)
	if len(s) > MaxSegmentLen {
		stem, ext := splitSpaceName(s)
		s = truncateUTF8(stem, MaxSegmentLen-len(ext)) + ext
		if s == "" || s == "." || s == ".." {
			return "file"
		}
	}
	return s
}

// SpaceFilenameInDir cleans name and inserts suffix before any short file
// extension while bounding the segment to both MaxSegmentLen and the remaining
// MaxPathLen budget under dir. Returns ErrInvalidPath if dir leaves too little
// room for suffix or no valid single-segment filename can be formed.
func SpaceFilenameInDir(dir Path, name, suffix string) (string, error) {
	dirPrefixLen := 0
	if !dir.IsRoot() {
		dirPrefixLen = len(dir.String()) + 1
	}
	maxBytes := min(MaxSegmentLen, MaxPathLen-dirPrefixLen)
	if maxBytes <= len(suffix) {
		return "", fmt.Errorf("%w: directory %q leaves %d bytes for filename with suffix %q", ErrInvalidPath, dir, maxBytes, suffix)
	}
	base := NormalizeSpaceFilename(name)
	if suffix == "" && len(base) <= maxBytes {
		return base, nil
	}
	stem, ext := splitSpaceName(base)
	if len(ext)+len(suffix) >= maxBytes {
		stem = base
		ext = ""
	}
	stemBudget := maxBytes - len(suffix) - len(ext)
	stem = truncateUTF8(stem, stemBudget)
	if stem == "" {
		stem = truncateUTF8("file", stemBudget)
	}
	out := stem + suffix + ext
	if out == "" || out == "." || out == ".." || len(out) > maxBytes {
		return "", fmt.Errorf("%w: %q", ErrInvalidPath, out)
	}
	return out, nil
}

func splitSpaceName(s string) (stem, ext string) {
	ext = path.Ext(s)
	stem = strings.TrimSuffix(s, ext)
	if len(ext) <= 1 || len(ext) > maxExtLen || stem == "" {
		return s, ""
	}
	return stem, ext
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return strings.TrimRightFunc(s, unicode.IsSpace)
}
