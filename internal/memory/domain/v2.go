package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// Memory root prefix and layout constants.
const (
	// DefaultScopeID identifies the primary memory scope when no narrower
	// scope is specified.
	DefaultScopeID       = "default"
	GlobalDir            = "global"
	SectionsDir          = "sections"
	CardsSubdir          = "cards"
	V2SummaryFilename    = "summary.md"
	GlobalSummaryRelPath = GlobalDir + "/" + V2SummaryFilename
	GlobalCardsPrefix    = GlobalDir + "/" + CardsSubdir + "/"
	SectionsPrefix       = SectionsDir + "/"

	// GlobalSectionID is the global section identity, kept apart from its
	// directory name so sections/global/ remains distinct from global/.
	GlobalSectionID = "_global"
	// LegacyGlobalDir is the pre-rename global directory normalized during
	// one-time upgrade seeding.
	LegacyGlobalDir    = "_global"
	LegacyGlobalPrefix = LegacyGlobalDir + "/"

	// MaxCardBytes is the hard size ceiling for a single topic card.
	MaxCardBytes = 16 * 1024
)

var (
	// ErrEpochMismatch indicates a fenced state or cursor write whose expected
	// reset_epoch no longer matches memory_state.reset_epoch.
	ErrEpochMismatch = errors.New("memory: reset epoch mismatch")
	// ErrInvalidRelPath indicates a path that is empty, escapes the memory root,
	// or carries a URI scheme instead of a clean relative path.
	ErrInvalidRelPath = errors.New("memory: invalid relative path")
	// ErrCardNotFound indicates a card path does not exist in memory_cards.
	ErrCardNotFound = errors.New("memory: card not found")
	// ErrCardConflict indicates a CAS mismatch on memory_cards (card already
	// exists on create, or expected_hash does not match the current card).
	ErrCardConflict = errors.New("memory: card conflict")
)

// NormalizeScopeID returns DefaultScopeID when scopeID is empty.
func NormalizeScopeID(scopeID string) string {
	if scopeID == "" {
		return DefaultScopeID
	}
	return scopeID
}

// ValidateRelPath verifies that relPath is a clean, forward-slash relative path
// under the memory root, with no URI scheme.
func ValidateRelPath(relPath string) error {
	if relPath == "" ||
		strings.HasPrefix(relPath, "/") ||
		strings.HasSuffix(relPath, "/") ||
		strings.ContainsAny(relPath, "\\\x00:") {
		return ErrInvalidRelPath
	}
	cleaned := path.Clean(relPath)
	if cleaned != relPath || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ErrInvalidRelPath
	}
	return nil
}

// CardContentHash returns the canonical lowercase hex SHA-256 digest of raw
// card Markdown (with CRLF normalized to LF).
func CardContentHash(raw []byte) string {
	norm := strings.ReplaceAll(string(raw), "\r\n", "\n")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

// CardRecord is one authoritative topic card row persisted in memory_cards.
type CardRecord struct {
	DocID           int64
	Owner           kernel.OwnerID
	ScopeID         string
	RelPath         string
	Section         string
	CardID          string
	Title           string
	Summary         string
	Body            string
	RawMarkdown     string
	ContentHash     string
	Pinned          bool
	FrontpageHidden bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
	LastUsedAt      *time.Time
}

// SearchHit is one ranked card summary returned by MemorySearch.
type SearchHit struct {
	RelPath     string
	Section     string
	CardID      string
	Title       string
	Summary     string
	ContentHash string
	UpdatedAt   time.Time
	Pinned      bool
}

// MirrorSnapshot is the consistent single-query snapshot handed to the
// optional one-way desktop filesystem mirror.
type MirrorSnapshot struct {
	ExportRev int64
	Cards     []CardRecord
}

// Cursor is the dual-segment extraction progress of one conversation branch.
// Child branch sequences restart at 1 (genesis), so inherited ancestor coverage
// is tracked separately from this branch's own physical sequence progress.
type Cursor struct {
	Owner                 kernel.OwnerID
	ScopeID               string
	BranchID              kernel.BranchID
	InheritedParentBranch kernel.BranchID
	InheritedUpToSeq      kernel.Seq
	BranchUpToSeq         kernel.Seq
	DueAt                 *time.Time
	Closed                bool
	ResetEpoch            int64
}

// ForkCursor derives a child branch's initial dual-segment cursor from its fork
// branch's cursor (which may be nil when the fork branch has never been tracked).
// The child's own BranchUpToSeq always starts at 0 because child seqs restart at
// 1. Inherited extraction coverage propagates only within the same resetEpoch
// and is clamped to forkSeq; closed status always propagates so disabled
// branches never reopen on fork.
func ForkCursor(parent *Cursor, owner kernel.OwnerID, scopeID string, child, forkBranch kernel.BranchID, forkSeq kernel.Seq, resetEpoch int64) Cursor {
	c := Cursor{
		Owner:                 owner,
		ScopeID:               NormalizeScopeID(scopeID),
		BranchID:              child,
		InheritedParentBranch: forkBranch,
		BranchUpToSeq:         0,
		ResetEpoch:            resetEpoch,
	}
	if parent == nil {
		return c
	}
	c.Closed = parent.Closed
	if parent.ResetEpoch == resetEpoch && forkSeq > 0 {
		c.InheritedUpToSeq = min(parent.BranchUpToSeq, forkSeq)
	}
	return c
}

// CardStats tracks usage timestamps for one card relative to the memory root.
type CardStats struct {
	Owner      kernel.OwnerID
	ScopeID    string
	RelPath    string
	LastUsedAt *time.Time
	CreatedAt  time.Time
}

// ActiveTarget is what the active librarian run was dispatched to cover: the
// source branch and the last sequence of its slice.
type ActiveTarget struct {
	Branch kernel.BranchID
	ToSeq  kernel.Seq
}

// GardenState tracks background gardener scheduling metadata per
// (owner, scope_id) in memory_garden_state.
type GardenState struct {
	LastRunAt     *time.Time   `json:"last_run_at,omitempty"`
	LastDigest    string       `json:"last_digest,omitempty"`
	NextDueAt     *time.Time   `json:"next_due_at,omitempty"`
	ActiveRunID   kernel.RunID `json:"active_run_id,omitempty"`
	BaselineRunID kernel.RunID `json:"baseline_run_id,omitempty"`
	Failed        bool         `json:"failed,omitempty"`
}

// MemoryState is the per-(owner, scope_id) runtime baseline stored in
// memory_state: single-writer active_run_id lock with its target, reset_epoch
// fence, one-time seed state, monotonic card/export revisions, and failure
// backoff.
type MemoryState struct {
	Owner        kernel.OwnerID
	ScopeID      string
	EnabledAt    *time.Time
	ResetEpoch   int64
	ActiveRunID  kernel.RunID
	Active       ActiveTarget
	BackoffUntil *time.Time
	FailCount    int64
	LastRunAt    *time.Time
	Seeded       bool
	CardsRev     int64
	ExportRev    int64
}

// Stage1Output is a stored legacy stage-1 output read during one-time upgrade
// seeding so un-consolidated memories are bridged into memory_cards.
type Stage1Output struct {
	ThreadID        string
	SourceUpdatedAt int64
	RawMemory       string
	Summary         string
	Slug            string
	GeneratedAt     int64
}

// Readiness reports whether the owner's memory knowledge base has a valid
// summary and enough learned sources/cards for readiness checks.
type Readiness struct {
	Ready          bool
	MaxThreadCount int
	ValidSummary   bool
}
