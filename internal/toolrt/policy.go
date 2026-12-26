package toolrt

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/mochyai/mochy/internal/store"
)

// ErrPathDenied is returned when a run's PathPolicy forbids an operation on a
// target path.
var ErrPathDenied = errors.New("toolrt: path denied by run policy")

// PathSpace distinguishes execution-world (OS/sandbox) paths from cloud-space
// relative paths so a policy rule for one space never matches the other.
type PathSpace uint8

const (
	PathSpaceWorld PathSpace = iota + 1
	PathSpaceCloud
)

// PathOp classifies whether a tool operation reads or mutates a path.
type PathOp uint8

const (
	PathRead PathOp = iota + 1
	PathWrite
)

// PathRule names one rooted subtree or pattern inside a PathSpace.
// Prefix may include single-segment "*" wildcards. FoldCase enables Unicode
// simple case-insensitive matching across case-folding filesystems.
type PathRule struct {
	Space    PathSpace
	Prefix   string
	FoldCase bool
}

// WriteCommit describes a file write or delete at its transactional commit point.
type WriteCommit struct {
	Space    PathSpace
	WorldKey string
	Target   string
}

// WriteValidation describes a proposed file write or edit before it lands.
// OldExists is true when replacing or editing an existing file; OldSize is
// the existing file's byte length, and OldData holds its bytes when within
// tool read limits.
type WriteValidation struct {
	Space     PathSpace
	WorldKey  string
	Target    string
	OldExists bool
	OldSize   int64
	OldData   []byte
	NewData   []byte
}

// PathPolicy is a per-run path access policy carried on Scope.
// A nil policy or an empty policy allows every path.
//
// When DenyWrite is non-empty, any PathWrite matching a DenyWrite rule for its
// PathSpace is refused with ErrPathDenied without affecting reads.
//
// Commit, when set, runs inside the database transaction that publishes a
// cloud space write or delete. A refusal wraps ErrPathDenied and rolls back
// the mutation.
//
// ValidateWrite, when set, runs before a file write or edit is published. A
// non-nil error refuses the mutation before anything lands; a non-empty
// warning is appended to the tool's success message after the write lands.
type PathPolicy struct {
	DenyWrite     []PathRule
	Commit        func(ctx context.Context, tx store.Tx, ev WriteCommit) error
	ValidateWrite func(ctx context.Context, ev WriteValidation) (warning string, err error)
}

// CheckCommitFunc binds ev into a transaction check callback for cloud space
// writes/deletes, returning nil when p or p.Commit is nil.
func (p *PathPolicy) CheckCommitFunc(ev WriteCommit) func(context.Context, store.Tx) error {
	if p == nil || p.Commit == nil {
		return nil
	}
	return func(ctx context.Context, tx store.Tx) error {
		return p.Commit(ctx, tx, ev)
	}
}

// CheckWriteContent runs p's pre-publish content check when configured.
// A non-nil error refuses the write before mutation; a non-empty warning is
// appended to the tool's success message after the write lands.
func (p *PathPolicy) CheckWriteContent(ctx context.Context, ev WriteValidation) (string, error) {
	if p == nil || p.ValidateWrite == nil {
		return "", nil
	}
	return p.ValidateWrite(ctx, ev)
}

// Check verifies whether op on target in space is permitted by p.
func (p *PathPolicy) Check(space PathSpace, op PathOp, target string) error {
	if p == nil || len(p.DenyWrite) == 0 {
		return nil
	}
	if op != PathRead && op != PathWrite {
		return fmt.Errorf("%w: unknown op %d", ErrPathDenied, op)
	}
	if op == PathRead {
		return nil
	}
	cleanTarget, ok := cleanPolicyPath(space, target)
	if !ok {
		return fmt.Errorf("%w: invalid path %q", ErrPathDenied, target)
	}
	for _, rule := range p.DenyWrite {
		if rule.Space != space {
			continue
		}
		if matchesDenyRule(cleanTarget, rule) {
			return fmt.Errorf("%w: %q is read-only under run policy", ErrPathDenied, target)
		}
	}
	return nil
}

func cleanPolicyPath(space PathSpace, raw string) (string, bool) {
	if strings.ContainsRune(raw, 0) {
		return "", false
	}
	switch space {
	case PathSpaceCloud:
		trimmed := strings.TrimLeft(raw, "/")
		if trimmed == "" {
			return "", true
		}
		c := path.Clean(trimmed)
		if c == "." {
			return "", true
		}
		if c == ".." || strings.HasPrefix(c, "../") {
			return "", false
		}
		return c, true
	case PathSpaceWorld:
		return cleanWorldPath(raw)
	default:
		return "", false
	}
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWindowsDrive(raw string) bool {
	return len(raw) >= 2 && isASCIIAlpha(raw[0]) && raw[1] == ':'
}

func isWindowsDriveRoot(p string) bool {
	return len(p) == 3 && isASCIIAlpha(p[0]) && p[1] == ':' && p[2] == '/'
}

func cleanWorldPath(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	switch {
	case isWindowsDrive(raw):
		s := strings.ReplaceAll(raw, `\`, "/")
		drive := strings.ToUpper(s[:2])
		rest := s[2:]
		if rest == "" {
			return drive + "/", true
		}
		return drive + path.Clean(rest), true
	case strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, "//"):
		s := strings.ReplaceAll(raw, `\`, "/")
		trimmed := strings.TrimLeft(s, "/")
		if trimmed == "" {
			return "", false
		}
		cleaned := path.Clean("/" + trimmed)
		if cleaned == "/" {
			return "", false
		}
		return "/" + cleaned, true
	case strings.HasPrefix(raw, `\`):
		s := strings.ReplaceAll(raw, `\`, "/")
		return path.Clean(s), true
	default:
		return path.Clean(raw), true
	}
}

func matchesDenyRule(cleanTarget string, rule PathRule) bool {
	cleanPat, ok := cleanPolicyPath(rule.Space, rule.Prefix)
	if !ok {
		return false
	}
	if cleanPat == "" {
		return true
	}
	if cleanPat == "/" {
		return strings.HasPrefix(cleanTarget, "/")
	}
	if isWindowsDriveRoot(cleanPat) {
		if len(cleanTarget) < 3 {
			return false
		}
		if rule.FoldCase {
			return strings.EqualFold(cleanTarget[:3], cleanPat)
		}
		return cleanTarget[:3] == cleanPat
	}
	if strings.HasPrefix(cleanTarget, "//") != strings.HasPrefix(cleanPat, "//") ||
		strings.HasPrefix(cleanTarget, "/") != strings.HasPrefix(cleanPat, "/") {
		return false
	}
	tSegs := strings.Split(strings.TrimLeft(cleanTarget, "/"), "/")
	pSegs := strings.Split(strings.TrimLeft(cleanPat, "/"), "/")
	if len(tSegs) < len(pSegs) {
		return false
	}
	for i, ps := range pSegs {
		if ps == "*" {
			if tSegs[i] == "" {
				return false
			}
			continue
		}
		if rule.FoldCase {
			if !strings.EqualFold(tSegs[i], ps) {
				return false
			}
		} else if tSegs[i] != ps {
			return false
		}
	}
	return true
}
