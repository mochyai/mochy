package toolrt

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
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
// For AllowOnly rules, Prefix is a literal rooted directory prefix.
// For DenyWrite rules, Prefix may include single-segment "*" wildcards (for
// example ".agents/memories/sections/*/summary.md"). FoldCase enables Unicode
// simple case-insensitive matching for both AllowOnly and DenyWrite rules
// across case-folding filesystems.
type PathRule struct {
	Space    PathSpace
	Prefix   string
	FoldCase bool
}

// ReadEvent describes a file read whose non-empty body was delivered after
// closing the reader and releasing its file lock.
type ReadEvent struct {
	Space    PathSpace
	WorldKey string
	Target   string
}

// WriteCommit describes a file write or delete at its commit point.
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
// When AllowOnly is non-empty, every read and write must fall inside at least
// one AllowOnly rule for the operation's PathSpace (fail-closed jail).
//
// When DenyWrite is non-empty, any PathWrite matching a DenyWrite rule for its
// PathSpace is refused with ErrPathDenied without affecting reads.
//
// World, when set, binds ordinary tool calls to this execution world instead
// of resolving the branch's normal environment focus (for example, a confined
// host root filesystem for local maintenance runs).
//
// Commit, when set, runs for each write or delete the policy allows, at the
// moment the mutation is published: inside the transaction that publishes a
// cloud entry (tx set, publish nil), or around the step that puts a host
// file in place (tx nil), which it runs only when the check passes and
// while still holding what the check took. A refusal wraps ErrPathDenied
// and the mutation does not land.
//
// OnRead, when set, runs after Read closes the reader, releases its file lock,
// and confirms non-empty file content was delivered.
//
// ValidateWrite, when set, runs before a file write or edit is published. A
// non-nil error refuses the mutation before anything lands; a non-empty
// warning is appended to the tool's success message after the write lands.
type PathPolicy struct {
	AllowOnly     []PathRule
	DenyWrite     []PathRule
	World         execenv.World
	Commit        func(ctx context.Context, tx store.Tx, ev WriteCommit, publish func() error) error
	OnRead        func(ctx context.Context, ev ReadEvent)
	ValidateWrite func(ctx context.Context, ev WriteValidation) (warning string, err error)
}

// AllowsSpace reports whether space can satisfy p. A nil policy or one with no
// AllowOnly rules permits every space; when AllowOnly is non-empty, space is
// allowed only if at least one AllowOnly rule targets it.
func (p *PathPolicy) AllowsSpace(space PathSpace) bool {
	if p == nil || len(p.AllowOnly) == 0 {
		return true
	}
	for _, rule := range p.AllowOnly {
		if rule.Space == space {
			return true
		}
	}
	return false
}

// CheckCommitFunc binds ev into a transaction check callback for cloud space
// writes/deletes, returning nil when p or p.Commit is nil.
func (p *PathPolicy) CheckCommitFunc(ev WriteCommit) func(context.Context, store.Tx) error {
	if p == nil || p.Commit == nil {
		return nil
	}
	return func(ctx context.Context, tx store.Tx) error {
		return p.Commit(ctx, tx, ev, nil)
	}
}

// CommitAround runs publish under p's Commit check for ev, or alone without one.
func (p *PathPolicy) CommitAround(ctx context.Context, ev WriteCommit, publish func() error) error {
	if p == nil || p.Commit == nil {
		return publish()
	}
	return p.Commit(ctx, nil, ev, publish)
}

// NotifyRead invokes p.OnRead when both p and p.OnRead are non-nil.
func (p *PathPolicy) NotifyRead(ctx context.Context, ev ReadEvent) {
	if p == nil || p.OnRead == nil {
		return
	}
	p.OnRead(ctx, ev)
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

// AllowOnlyPaths constructs a jail policy that permits reads and writes only
// within rules.
func AllowOnlyPaths(rules ...PathRule) *PathPolicy {
	return &PathPolicy{AllowOnly: append([]PathRule(nil), rules...)}
}

// Check verifies whether op on target in space is permitted by p.
func (p *PathPolicy) Check(space PathSpace, op PathOp, target string) error {
	if p == nil || (len(p.AllowOnly) == 0 && len(p.DenyWrite) == 0) {
		return nil
	}
	if op != PathRead && op != PathWrite {
		return fmt.Errorf("%w: unknown op %d", ErrPathDenied, op)
	}
	if len(p.AllowOnly) == 0 && op == PathRead {
		return nil
	}
	cleanTarget, ok := cleanPolicyPath(space, target)
	if !ok {
		return fmt.Errorf("%w: invalid path %q", ErrPathDenied, target)
	}
	if len(p.AllowOnly) > 0 {
		allowed := false
		for _, rule := range p.AllowOnly {
			if rule.Space != space {
				continue
			}
			cleanPrefix, prefixOK := cleanPolicyPath(space, rule.Prefix)
			if !prefixOK {
				continue
			}
			if hasPathPrefix(cleanTarget, cleanPrefix, rule.FoldCase) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("%w: %q is outside allowed roots", ErrPathDenied, target)
		}
	}
	if op == PathWrite && len(p.DenyWrite) > 0 {
		for _, rule := range p.DenyWrite {
			if rule.Space != space {
				continue
			}
			if matchesDenyRule(cleanTarget, rule) {
				return fmt.Errorf("%w: %q is read-only under run policy", ErrPathDenied, target)
			}
		}
	}
	return nil
}

// RelUnderRoot normalizes target and root in space and returns target's path
// relative to root when target lies inside root.
func RelUnderRoot(space PathSpace, target, root string) (string, bool) {
	cleanTarget, ok := cleanPolicyPath(space, target)
	if !ok {
		return "", false
	}
	cleanRoot, ok := cleanPolicyPath(space, root)
	if !ok {
		return "", false
	}
	return relUnderRoot(cleanTarget, cleanRoot)
}

func relUnderRoot(target, root string) (string, bool) {
	if root == "" {
		return target, true
	}
	if root == "/" {
		if !strings.HasPrefix(target, "/") {
			return "", false
		}
		return strings.TrimPrefix(target, "/"), true
	}
	if isWindowsDriveRoot(root) {
		if !strings.HasPrefix(target, root) {
			return "", false
		}
		return strings.TrimPrefix(target, root), true
	}
	if target == root {
		return "", true
	}
	if rest, ok := strings.CutPrefix(target, root+"/"); ok {
		return rest, true
	}
	return "", false
}

// PathPolicyReq is the read-only context passed to a PathPolicyResolver when
// building a tool call's Scope or preparing a round's tool selection and world.
type PathPolicyReq struct {
	Owner      kernel.OwnerID
	Tree       kernel.TreeID
	Branch     kernel.BranchID
	Run        kernel.RunID
	SourceKind string
	SourceID   string
	Hidden     bool
}

// PathPolicyResolver resolves the per-run PathPolicy placed on toolrt.Scope.
// It is an L0 seam implemented by higher contexts (for example, to jail
// maintenance runs to a root) and wired into the run loop by the composition
// root.
type PathPolicyResolver interface {
	ResolvePathPolicy(ctx context.Context, req PathPolicyReq) (*PathPolicy, error)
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

// cleanWorldPath normalizes a world path according to the target path's OS
// conventions (Windows drive/UNC/backslash paths vs POSIX paths) regardless of
// the server process's host runtime.GOOS.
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
		if strings.HasPrefix(rest, "/") {
			return drive + path.Clean(rest), true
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

func hasPathPrefix(target, prefix string, foldCase bool) bool {
	if prefix == "" {
		return true
	}
	if prefix == "/" {
		return strings.HasPrefix(target, "/")
	}
	if isWindowsDriveRoot(prefix) {
		if len(target) < 3 {
			return false
		}
		if foldCase {
			return strings.EqualFold(target[:3], prefix)
		}
		return target[:3] == prefix
	}
	if !foldCase {
		return target == prefix || strings.HasPrefix(target, prefix+"/")
	}
	if strings.HasPrefix(target, "//") != strings.HasPrefix(prefix, "//") ||
		strings.HasPrefix(target, "/") != strings.HasPrefix(prefix, "/") {
		return false
	}
	tSegs := strings.Split(strings.TrimLeft(target, "/"), "/")
	pSegs := strings.Split(strings.TrimLeft(prefix, "/"), "/")
	if len(tSegs) < len(pSegs) {
		return false
	}
	for i, ps := range pSegs {
		if !strings.EqualFold(tSegs[i], ps) {
			return false
		}
	}
	return true
}

// matchesDenyRule checks whether cleanTarget matches rule's segment prefix
// (supporting single-segment "*" wildcards and Unicode simple case folding via
// strings.EqualFold; filesystem-specific normalizations such as NFD or OS short
// names remain the responsibility of the underlying filesystem).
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
