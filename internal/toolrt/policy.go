package toolrt

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/store"
)

// ErrPathDenied is returned when a run's PathPolicy forbids an operation on a
// target path.
var ErrPathDenied = errors.New("toolrt: path denied by run policy")

// PathSpace distinguishes execution-world (OS/sandbox) paths, cloud-space
// relative paths, and stored attachment keys so a policy rule for one space
// never matches another.
type PathSpace uint8

const (
	PathSpaceWorld PathSpace = iota + 1
	PathSpaceCloud
	PathSpaceAttachment
)

// PathOp classifies whether a tool operation reads or mutates a path.
type PathOp uint8

const (
	PathRead PathOp = iota + 1
	PathWrite
)

// PathRule names one rooted subtree or pattern inside a PathSpace.
// Prefix may include single-segment "*" wildcards. FoldCase enables Unicode
// simple case-insensitive matching across case-folding filesystems. When
// WorldPrefix is non-empty on a PathSpaceWorld rule, the rule applies only
// when the caller's worldKey is non-empty and starts with WorldPrefix.
type PathRule struct {
	Space       PathSpace
	Prefix      string
	FoldCase    bool
	WorldPrefix string
}

// WriteCommit describes a file write or delete at its transactional commit point.
type WriteCommit struct {
	Space    PathSpace
	WorldKey string
	Target   string
}

// WriteFenceToken carries initiation-bound generation and optional slot
// metadata returned by PathPolicy.BeginWriteFence.
type WriteFenceToken struct {
	Valid       bool
	LocalPermit bool
	ScopeID     string
	Epoch       int64
	SlotHolder  string
	Gardener    bool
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

// ReadEvent describes a completed, non-empty text file read delivered to a
// foreground run.
type ReadEvent struct {
	Space    PathSpace
	WorldKey string
	Target   string
}

// PathPolicy is a per-run path access policy carried on Scope.
// A nil policy or an empty policy allows every path.
//
// When DenyAll is true, every space and path is denied (used so intersecting
// two disjoint AllowOnly policies stays fail-closed rather than collapsing to
// an empty allow-all slice).
//
// When AllowOnly is non-empty, both PathRead and PathWrite must fall under at
// least one matching AllowOnly rule.
//
// When DenyWrite is non-empty, any PathWrite matching a DenyWrite rule for its
// PathSpace is refused with ErrPathDenied without affecting reads.
//
// When DenySubtreeWrite is non-empty, bulk/subtree mutations (copy destination,
// move source/destination, directory delete) whose target overlaps any rule
// prefix bidirectionally (target under prefix OR prefix under target) are
// refused with ErrPathDenied.
//
// BeginWrite, when set, runs at operation initiation before the first Stat/Read
// so the caller's context carries any initiation-bound fence (such as a reset
// epoch or maintenance slot) to subsequent reads and commits.
//
// Commit, when set, runs inside the database transaction that publishes a
// cloud space write or delete. A refusal wraps ErrPathDenied and rolls back
// the mutation.
//
// ValidateWrite, when set, runs before a file write or edit is published. A
// non-nil error refuses the mutation before anything lands; a non-empty
// warning is appended to the tool's success message after the write lands.
//
// OnRead, when set, runs best-effort after a successful non-empty file read is
// delivered to the caller.
type PathPolicy struct {
	DenyAll          bool
	AllowOnly        []PathRule
	DenyWrite        []PathRule
	DenySubtreeWrite []PathRule
	BeginWrite       func(ctx context.Context, ev WriteValidation) (context.Context, WriteFenceToken, error)
	Commit           func(ctx context.Context, tx store.Tx, ev WriteCommit) error
	ValidateWrite    func(ctx context.Context, ev WriteValidation) (warning string, err error)
	AfterWrite       func(ctx context.Context, ev WriteCommit)
	OnRead           func(ctx context.Context, ev ReadEvent)
}

// AllowsSpace reports whether p permits accessing any path in space.
func (p *PathPolicy) AllowsSpace(space PathSpace) bool {
	if p == nil {
		return true
	}
	if p.DenyAll {
		return false
	}
	if len(p.AllowOnly) == 0 {
		return true
	}
	for _, r := range p.AllowOnly {
		if r.Space == space {
			return true
		}
	}
	return false
}

// BeginWriteFence runs p.BeginWrite when configured, binding initiation-time
// fencing onto ctx and returning its generic WriteFenceToken before the first
// Stat/Read of a mutation.
func (p *PathPolicy) BeginWriteFence(ctx context.Context, ev WriteValidation) (context.Context, WriteFenceToken, error) {
	if p == nil || p.BeginWrite == nil {
		return ctx, WriteFenceToken{}, nil
	}
	return p.BeginWrite(ctx, ev)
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

// NotifyWrite fires p.AfterWrite best-effort after a mutation lands.
func (p *PathPolicy) NotifyWrite(ctx context.Context, ev WriteCommit) {
	if p == nil || p.AfterWrite == nil {
		return
	}
	p.AfterWrite(ctx, ev)
}

// NotifyRead fires p.OnRead when configured.
func (p *PathPolicy) NotifyRead(ctx context.Context, ev ReadEvent) {
	if p == nil || p.OnRead == nil {
		return
	}
	p.OnRead(ctx, ev)
}

func worldRuleMatches(rule PathRule, space PathSpace, worldKey string) bool {
	if rule.Space != space {
		return false
	}
	if space == PathSpaceWorld && rule.WorldPrefix != "" {
		return worldKey != "" && strings.HasPrefix(worldKey, rule.WorldPrefix)
	}
	return true
}

// Check verifies whether op on target in space is permitted by p.
func (p *PathPolicy) Check(space PathSpace, op PathOp, target string) error {
	return p.checkWorld(space, "", op, target)
}

// CheckWorld verifies whether op on target in PathSpaceWorld with worldKey is
// permitted by p. Rules specifying WorldPrefix apply only to matching worlds.
func (p *PathPolicy) CheckWorld(worldKey string, op PathOp, target string) error {
	return p.checkWorld(PathSpaceWorld, worldKey, op, target)
}

func (p *PathPolicy) checkWorld(space PathSpace, worldKey string, op PathOp, target string) error {
	if p == nil {
		return nil
	}
	if p.DenyAll {
		return fmt.Errorf("%w: run policy denies all paths", ErrPathDenied)
	}
	if len(p.AllowOnly) == 0 && len(p.DenyWrite) == 0 {
		return nil
	}
	if op != PathRead && op != PathWrite {
		return fmt.Errorf("%w: unknown op %d", ErrPathDenied, op)
	}
	cleanTarget, ok := cleanPolicyPath(space, target)
	if !ok {
		return fmt.Errorf("%w: invalid path %q", ErrPathDenied, target)
	}
	if len(p.AllowOnly) > 0 {
		allowed := false
		for _, rule := range p.AllowOnly {
			if !worldRuleMatches(rule, space, worldKey) {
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
			if !worldRuleMatches(rule, space, worldKey) {
				continue
			}
			if matchesDenyRule(cleanTarget, rule) {
				return fmt.Errorf("%w: %q is read-only under run policy", ErrPathDenied, target)
			}
		}
	}
	return nil
}

// CheckSubtreeWrite refuses bulk/subtree mutations (copy destinations, move
// sources/destinations, directory deletes) whenever target overlaps any
// DenySubtreeWrite rule prefix in either direction (target within prefix OR
// prefix within target).
func (p *PathPolicy) CheckSubtreeWrite(space PathSpace, target string) error {
	return p.checkSubtreeWriteWorld(space, "", target)
}

// CheckWorldSubtreeWrite behaves like CheckSubtreeWrite for PathSpaceWorld
// while respecting each rule's optional WorldPrefix.
func (p *PathPolicy) CheckWorldSubtreeWrite(worldKey string, target string) error {
	return p.checkSubtreeWriteWorld(PathSpaceWorld, worldKey, target)
}

func (p *PathPolicy) checkSubtreeWriteWorld(space PathSpace, worldKey string, target string) error {
	if p == nil {
		return nil
	}
	if p.DenyAll {
		return fmt.Errorf("%w: run policy denies all paths", ErrPathDenied)
	}
	if len(p.DenySubtreeWrite) == 0 {
		return nil
	}
	cleanTarget, ok := cleanPolicyPath(space, target)
	if !ok {
		return fmt.Errorf("%w: invalid path %q", ErrPathDenied, target)
	}
	for _, rule := range p.DenySubtreeWrite {
		if !worldRuleMatches(rule, space, worldKey) {
			continue
		}
		cleanPrefix, prefixOK := cleanPolicyPath(space, rule.Prefix)
		if !prefixOK {
			continue
		}
		if pathsOverlap(cleanTarget, cleanPrefix, rule.FoldCase) {
			return fmt.Errorf("%w: subtree mutation on %q overlaps protected path", ErrPathDenied, target)
		}
	}
	return nil
}

// IntersectPathPolicies combines outer (for example EnvLockPathPolicy) and
// inner (for example a run-scope contributor's policy) by taking the
// intersection of allowed paths and the union of denials. outer.Commit and
// outer.BeginWrite always execute before inner's so lock ordering across
// layers is preserved. Two disjoint non-empty AllowOnly slices yield DenyAll.
func IntersectPathPolicies(outer, inner *PathPolicy) *PathPolicy {
	if outer == nil {
		return inner
	}
	if inner == nil {
		return outer
	}
	out := &PathPolicy{
		DenyAll:          outer.DenyAll || inner.DenyAll,
		DenyWrite:        slices.Concat(outer.DenyWrite, inner.DenyWrite),
		DenySubtreeWrite: slices.Concat(outer.DenySubtreeWrite, inner.DenySubtreeWrite),
	}
	if !out.DenyAll {
		switch {
		case len(outer.AllowOnly) == 0:
			out.AllowOnly = slices.Clone(inner.AllowOnly)
		case len(inner.AllowOnly) == 0:
			out.AllowOnly = slices.Clone(outer.AllowOnly)
		default:
			var inter []PathRule
			for _, a := range outer.AllowOnly {
				ca, okA := cleanPolicyPath(a.Space, a.Prefix)
				if !okA {
					continue
				}
				for _, b := range inner.AllowOnly {
					if a.Space != b.Space {
						continue
					}
					cb, okB := cleanPolicyPath(b.Space, b.Prefix)
					if !okB {
						continue
					}
					wp, wpOK := intersectWorldPrefix(a.Space, a.WorldPrefix, b.WorldPrefix)
					if !wpOK {
						continue
					}
					fold := a.FoldCase || b.FoldCase
					switch {
					case hasPathPrefix(ca, cb, fold):
						inter = append(inter, PathRule{Space: a.Space, Prefix: ca, FoldCase: fold, WorldPrefix: wp})
					case hasPathPrefix(cb, ca, fold):
						inter = append(inter, PathRule{Space: a.Space, Prefix: cb, FoldCase: fold, WorldPrefix: wp})
					}
				}
			}
			if len(inter) == 0 {
				out.DenyAll = true
			} else {
				out.AllowOnly = inter
			}
		}
	}
	switch {
	case outer.BeginWrite != nil && inner.BeginWrite != nil:
		out.BeginWrite = func(ctx context.Context, ev WriteValidation) (context.Context, WriteFenceToken, error) {
			ctx, tok1, err := outer.BeginWrite(ctx, ev)
			if err != nil {
				return ctx, WriteFenceToken{}, err
			}
			ctx, tok2, err := inner.BeginWrite(ctx, ev)
			if err != nil {
				return ctx, WriteFenceToken{}, err
			}
			if tok2.Valid {
				return ctx, tok2, nil
			}
			return ctx, tok1, nil
		}
	case outer.BeginWrite != nil:
		out.BeginWrite = outer.BeginWrite
	case inner.BeginWrite != nil:
		out.BeginWrite = inner.BeginWrite
	}
	switch {
	case outer.Commit != nil && inner.Commit != nil:
		out.Commit = func(ctx context.Context, tx store.Tx, ev WriteCommit) error {
			if err := outer.Commit(ctx, tx, ev); err != nil {
				return err
			}
			return inner.Commit(ctx, tx, ev)
		}
	case outer.Commit != nil:
		out.Commit = outer.Commit
	case inner.Commit != nil:
		out.Commit = inner.Commit
	}
	switch {
	case outer.ValidateWrite != nil && inner.ValidateWrite != nil:
		out.ValidateWrite = func(ctx context.Context, ev WriteValidation) (string, error) {
			w1, err := outer.ValidateWrite(ctx, ev)
			if err != nil {
				return "", err
			}
			w2, err := inner.ValidateWrite(ctx, ev)
			if err != nil {
				return "", err
			}
			switch {
			case w1 == "":
				return w2, nil
			case w2 == "":
				return w1, nil
			default:
				return w1 + "\n" + w2, nil
			}
		}
	case outer.ValidateWrite != nil:
		out.ValidateWrite = outer.ValidateWrite
	case inner.ValidateWrite != nil:
		out.ValidateWrite = inner.ValidateWrite
	}
	switch {
	case outer.AfterWrite != nil && inner.AfterWrite != nil:
		out.AfterWrite = func(ctx context.Context, ev WriteCommit) {
			outer.AfterWrite(ctx, ev)
			inner.AfterWrite(ctx, ev)
		}
	case outer.AfterWrite != nil:
		out.AfterWrite = outer.AfterWrite
	case inner.AfterWrite != nil:
		out.AfterWrite = inner.AfterWrite
	}
	switch {
	case outer.OnRead != nil && inner.OnRead != nil:
		out.OnRead = func(ctx context.Context, ev ReadEvent) {
			outer.OnRead(ctx, ev)
			inner.OnRead(ctx, ev)
		}
	case outer.OnRead != nil:
		out.OnRead = outer.OnRead
	case inner.OnRead != nil:
		out.OnRead = inner.OnRead
	}
	return out
}

func intersectWorldPrefix(space PathSpace, a, b string) (string, bool) {
	if space != PathSpaceWorld || (a == "" && b == "") {
		return "", true
	}
	switch {
	case a == "":
		return b, true
	case b == "":
		return a, true
	case strings.HasPrefix(a, b):
		return a, true
	case strings.HasPrefix(b, a):
		return b, true
	default:
		return "", false
	}
}

// RelUnderRoot normalizes target and root in space and returns target's path
// relative to root when target lies inside root.
func RelUnderRoot(space PathSpace, target, root string, foldCase bool) (string, bool) {
	cleanTarget, ok := cleanPolicyPath(space, target)
	if !ok {
		return "", false
	}
	cleanRoot, ok := cleanPolicyPath(space, root)
	if !ok {
		return "", false
	}
	if !hasPathPrefix(cleanTarget, cleanRoot, foldCase) {
		return "", false
	}
	if cleanRoot == "" {
		return cleanTarget, true
	}
	if cleanRoot == "/" {
		return strings.TrimPrefix(cleanTarget, "/"), true
	}
	if isWindowsDriveRoot(cleanRoot) {
		return strings.TrimPrefix(cleanTarget, cleanRoot), true
	}
	if len(cleanTarget) == len(cleanRoot) {
		return "", true
	}
	return cleanTarget[len(cleanRoot)+1:], true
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
	case PathSpaceAttachment:
		if raw == "" {
			return "", false
		}
		return raw, true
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

func pathsOverlap(a, b string, foldCase bool) bool {
	return hasPathPrefix(a, b, foldCase) || hasPathPrefix(b, a, foldCase)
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
