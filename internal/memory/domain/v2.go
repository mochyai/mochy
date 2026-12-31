package domain

import (
	"errors"
	"path"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// Memory v2 root prefix and layout constants. Owned by memory/domain and wired
// across deployment forms by host/wire.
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

	// GlobalSectionID is the global part's section identity, kept apart
	// from its directory: vectors store it as their section value, so it
	// does not change when the directory does.
	GlobalSectionID = "_global"
	// LegacyGlobalDir is where the global part lived before it moved to
	// GlobalDir; maintenance moves whatever is still there.
	LegacyGlobalDir = "_global"

	// MaxCardBytes is the hard size ceiling for a single topic card file.
	MaxCardBytes = 16 * 1024

	// MaxManualDiffPageBytes is the maximum byte length of a manual summary
	// edit diff inlined into a maintenance prompt before truncating with a
	// Read hint.
	MaxManualDiffPageBytes = 24_000

	// MaxInlineObservedSummaryBytes caps the baseline text stored inline in
	// memory_state.handed_edits_json / last_generated_summaries_json.
	MaxInlineObservedSummaryBytes = 256 * 1024
)

var (
	// ErrEpochMismatch indicates a fenced state or cursor write whose expected
	// reset_epoch no longer matches memory_state.reset_epoch.
	ErrEpochMismatch = errors.New("memory: reset epoch mismatch")
	// ErrInvalidRelPath indicates a path that is empty, escapes the memory root,
	// or carries a URI scheme instead of a clean relative path.
	ErrInvalidRelPath = errors.New("memory: invalid relative path")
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
	Tainted               bool
	ResetEpoch            int64
}

// ForkCursor derives a child branch's initial dual-segment cursor from its fork
// branch's cursor (which may be nil when the fork branch has never been tracked).
// The child's own BranchUpToSeq always starts at 0 because child seqs restart at
// 1. Inherited extraction coverage propagates only within the same resetEpoch
// and is clamped to forkSeq.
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
	if parent.Closed {
		c.Closed = true
	}
	if parent.ResetEpoch == resetEpoch && forkSeq > 0 {
		c.InheritedUpToSeq = min(parent.BranchUpToSeq, forkSeq)
	}
	return c
}

// ListedFile is one entry returned by FileTree.List: its content/entry token,
// physical identity (when available), and last modification time.
type ListedFile struct {
	Token   string
	FileID  string
	NodeID  string
	ModTime time.Time
}

// ResetSweep records the latest N-initiated reset epoch and whether its exact
// victim sweep is still active (resetBusy = Active) for (owner, scope_id, root_dir).
type ResetSweep struct {
	Owner      kernel.OwnerID
	ScopeID    string
	RootDir    string
	ResetEpoch int64
	Active     bool
	Found      bool
}

// ResetVictim is one exact file snapshot queued for conditional deletion during
// a reset sweep.
type ResetVictim struct {
	RootDir string
	RelPath string
	FileID  string
	Token   string
}

// SummaryPublishMeta stores desktop-only physical root/node metadata and
// crash-window candidate summary text in memory_summary_publish_state so
// memory_state's pending_publish_json and handed_edits_json stay
// byte-identical to N-1.
type SummaryPublishMeta struct {
	Owner               kernel.OwnerID
	ScopeID             string
	RelPath             string
	ResetEpoch          int64
	TargetToken         string
	RootDir             string
	ExpectedNodeID      string
	CandidateTargetText string
}

// CardStats tracks rebuildable usage timestamps for one card relative to the
// memory root (zero pseudo-URIs).
type CardStats struct {
	Owner      kernel.OwnerID
	ScopeID    string
	RelPath    string
	LastUsedAt *time.Time
	CreatedAt  time.Time
}

// ActiveTarget is what the active librarian run was dispatched to cover: the
// source branch and the last sequence of its slice. An empty Branch is a
// summary-only pass. It is stored with active_run_id so any instance that sees
// the run end commits the same progress.
type ActiveTarget struct {
	Branch kernel.BranchID
	ToSeq  kernel.Seq
}

// GardenState tracks background gardener scheduling metadata per
// (owner, scope_id) in memory_garden_state. ResetEpoch and MirroredKey stay in
// database columns for two-step retirement bidirectional sync with legacy
// sys:garden:* rows across rollbacks and are excluded from JSON snapshots.
type GardenState struct {
	LastRunAt     *time.Time   `json:"last_run_at,omitempty"`
	LastDigest    string       `json:"last_digest,omitempty"`
	NextDueAt     *time.Time   `json:"next_due_at,omitempty"`
	ActiveRunID   kernel.RunID `json:"active_run_id,omitempty"`
	BaselineRunID kernel.RunID `json:"baseline_run_id,omitempty"`
	Failed        bool         `json:"failed,omitempty"`
}

// PendingSummaryPublish records an in-flight desktop summary write between Tx1
// (intent registration) and Tx2 (baseline commit) so a crash after disk rename
// self-heals cleanly and Reset fences any stale writer before rename.
type PendingSummaryPublish struct {
	ResetEpoch   int64  `json:"reset_epoch,omitempty"`
	FileExpected string `json:"file_expected,omitempty"`
	TargetToken  string `json:"target_token"`
	TargetText   string `json:"target_text"`
}

// SummaryStatePatch updates any non-nil subset of memory_state's summary
// baseline, pending-publish, and handed-edit JSON columns under a single
// reset_epoch CAS. Pass a non-nil empty map to clear a column; leave a field
// nil to keep its current value.
type SummaryStatePatch struct {
	Tokens    map[string]string
	Summaries map[string]string
	Pending   map[string]PendingSummaryPublish
	Handed    map[string]HandedEdit
}

// UpdateSingleSummaryBaseline returns a SummaryStatePatch updating (or removing)
// relPath in Tokens and Summaries, clearing Pending[relPath], and retiring any
// idle Adopted marker on Handed[relPath] so SpaceTree, LocalTree, and app share
// identical baseline transitions.
func UpdateSingleSummaryBaseline(st MemoryState, relPath, token, text string, remove bool) SummaryStatePatch {
	tokens := make(map[string]string, len(st.LastTokens)+1)
	for k, v := range st.LastTokens {
		tokens[k] = v
	}
	summaries := make(map[string]string, len(st.LastGeneratedSummaries)+1)
	for k, v := range st.LastGeneratedSummaries {
		summaries[k] = v
	}
	pending := make(map[string]PendingSummaryPublish, len(st.PendingPublish))
	for k, v := range st.PendingPublish {
		pending[k] = v
	}
	handed := make(map[string]HandedEdit, len(st.HandedEdits))
	for k, v := range st.HandedEdits {
		handed[k] = v
	}
	if remove {
		delete(tokens, relPath)
		delete(summaries, relPath)
	} else {
		tokens[relPath] = token
		summaries[relPath] = text
	}
	delete(pending, relPath)
	if h, ok := handed[relPath]; ok {
		if h.RunID == "" {
			delete(handed, relPath)
		} else {
			h.Adopted = false
			h.AdoptedToken = ""
			handed[relPath] = h
		}
	}
	return SummaryStatePatch{
		Tokens:    tokens,
		Summaries: summaries,
		Pending:   pending,
		Handed:    handed,
	}
}

// HandedEdit records an owner manual summary edit handed to the active
// librarian run, pinned to the baseline token and observed file token/text at
// handoff time. After a succeeded run adopts the edit, Adopted stays true until
// Refresh publishes the replacement card-only summary. If a subsequent manual
// edit starts while BaseToken was adopted, AdoptedToken carries that adopted
// token so both this release and a rolled-back N-1 binary restore the adopted
// baseline marker on failure instead of losing it.
//
// LegacyObservedRef / LegacyDeliveredBytes / LegacyPendingBytes / LegacyTotalBytes
// are read-only rolling-upgrade fields kept for one release so an in-flight N-1
// multi-page or snapshot-backed edit is never prematurely adopted as complete.
type HandedEdit struct {
	RunID                kernel.RunID `json:"run_id,omitempty"`
	BaseToken            string       `json:"base,omitempty"`
	ObservedToken        string       `json:"token"`
	ObservedText         string       `json:"text,omitempty"`
	DiffTruncated        bool         `json:"diff_truncated,omitempty"`
	Adopted              bool         `json:"adopted,omitempty"`
	AdoptedToken         string       `json:"adopted_token,omitempty"`
	LegacyObservedRef    string       `json:"observed_ref,omitempty"`
	LegacyDeliveredBytes int          `json:"delivered_bytes,omitempty"`
	LegacyPendingBytes   int          `json:"pending_delivered_bytes,omitempty"`
	LegacyTotalBytes     int          `json:"total_bytes,omitempty"`
}

// EffectiveAdoptedToken returns the adopted baseline token carried by h,
// honoring AdoptedToken first for N-1 rolling-upgrade/rollback interoperability.
func (h HandedEdit) EffectiveAdoptedToken() string {
	if h.AdoptedToken != "" {
		return h.AdoptedToken
	}
	if h.Adopted {
		if h.RunID != "" {
			return h.BaseToken
		}
		return h.ObservedToken
	}
	return ""
}

// IsAdopted reports whether h marks tok as an already-adopted manual summary
// baseline, either idle after adoption or carried across an in-flight run.
func (h HandedEdit) IsAdopted(tok string) bool {
	return tok != "" && h.EffectiveAdoptedToken() == tok
}

// LegacyIncomplete reports whether h came from an in-flight N-1 multi-page or
// snapshot-backed handoff that has not finished delivering inline text.
func (h HandedEdit) LegacyIncomplete() bool {
	if h.LegacyTotalBytes > 0 && max(h.LegacyDeliveredBytes, h.LegacyPendingBytes) < h.LegacyTotalBytes {
		return true
	}
	return h.LegacyObservedRef != "" && h.ObservedText == ""
}

// MemoryState is the per-(owner, scope_id) runtime baseline stored in
// memory_state: single-writer active_run_id lock with its target, reset_epoch
// fence, generated summary baselines, handed manual edits, in-flight desktop
// pending publishes, and failure backoff.
type MemoryState struct {
	Owner                  kernel.OwnerID
	ScopeID                string
	EnabledAt              *time.Time
	ResetEpoch             int64
	ActiveRunID            kernel.RunID
	Active                 ActiveTarget
	LastTokens             map[string]string
	LastGeneratedSummaries map[string]string
	HandedEdits            map[string]HandedEdit
	PendingPublish         map[string]PendingSummaryPublish
	BackoffUntil           *time.Time
	FailCount              int64
	LastRunAt              *time.Time
}
