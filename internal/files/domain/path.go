package domain

import (
	"fmt"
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
