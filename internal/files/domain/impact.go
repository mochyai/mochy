package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

const (
	// RefKindConvNode marks a reference from a conversation message node part.
	RefKindConvNode = "conv_node"

	// BackfillNameConvRefs identifies the legacy conversation node reference backfill.
	BackfillNameConvRefs = "conv_node_refs"

	// BackfillNameIdentityAvatars identifies the one-time legacy avatar blob backfill.
	BackfillNameIdentityAvatars = "identity_avatars"
)

// DeleteImpact summarizes the blast radius of deleting a file or folder.
type DeleteImpact struct {
	AffectedFiles int    `json:"affected_files"`
	SessionCount  int    `json:"session_count"`
	TotalRefs     int    `json:"total_refs"`
	SiblingCopies int    `json:"sibling_copies"`
	ImpactToken   string `json:"impact_token"`
}

// ImpactEntry is the entry identity hashed into DeleteImpact.ImpactToken.
type ImpactEntry struct {
	FileID   FileID
	ObjectID ObjectID
	Version  int64
	Path     string
}

// ImpactRef is the active reference identity hashed into DeleteImpact.ImpactToken.
type ImpactRef struct {
	FileID FileID
	RefID  string
}

// ComputeImpactToken hashes the canonical target path, sorted affected entry
// identities, and sorted active references so any concurrent mutation (even to
// an unreferenced child) invalidates a stale confirmation token.
func ComputeImpactToken(canonicalTarget string, entries []ImpactEntry, refs []ImpactRef) string {
	es := slices.Clone(entries)
	slices.SortFunc(es, func(a, b ImpactEntry) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.FileID), string(b.FileID)); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.ObjectID), string(b.ObjectID)); c != 0 {
			return c
		}
		if a.Version < b.Version {
			return -1
		}
		if a.Version > b.Version {
			return 1
		}
		return 0
	})
	rs := slices.Clone(refs)
	slices.SortFunc(rs, func(a, b ImpactRef) int {
		if c := strings.Compare(string(a.FileID), string(b.FileID)); c != 0 {
			return c
		}
		return strings.Compare(a.RefID, b.RefID)
	})
	h := sha256.New()
	writePart := func(s string) {
		_, _ = h.Write([]byte(strconv.Itoa(len(s)))) // sha256.Write never fails
		_, _ = h.Write([]byte{':'})                  // sha256.Write never fails
		_, _ = h.Write([]byte(s))                    // sha256.Write never fails
		_, _ = h.Write([]byte{'\n'})                 // sha256.Write never fails
	}
	writePart(canonicalTarget)
	writePart(strconv.Itoa(len(es)))
	for _, e := range es {
		writePart(string(e.FileID))
		writePart(string(e.ObjectID))
		writePart(strconv.FormatInt(e.Version, 10))
		writePart(e.Path)
	}
	writePart(strconv.Itoa(len(rs)))
	for _, r := range rs {
		writePart(string(r.FileID))
		writePart(r.RefID)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// FileReference records an attachment reference from a conversation node to an
// object (and optionally the logical space file_id created for it).
type FileReference struct {
	Owner     kernel.OwnerID
	ObjectID  ObjectID
	FileID    FileID
	RefKind   string
	RefScope  string
	BranchID  kernel.BranchID
	NodeID    kernel.NodeID
	RefID     string
	CreatedAt time.Time
	RevokedAt *time.Time
}

// Revoked reports whether this reference was explicitly revoked by a delete.
func (r FileReference) Revoked() bool { return r.RevokedAt != nil }

// SessionFolder tracks the cloud-space folder bound to a conversation tree for
// lazy upload organization.
type SessionFolder struct {
	Owner      kernel.OwnerID
	TreeID     kernel.TreeID
	FolderPath Path
	UserMoved  bool
	CreatedAt  time.Time
}

// FormatConvRefID returns the canonical ref_id for a conversation node part.
func FormatConvRefID(branch kernel.BranchID, node kernel.NodeID, partIdx int) string {
	return fmt.Sprintf("%s:%s:%d", branch, node, partIdx)
}

// WrapImpactTokenEpoch prefixes token with "<epoch>:" for gated namespaces.
func WrapImpactTokenEpoch(epoch int64, token string) string {
	return strconv.FormatInt(epoch, 10) + ":" + token
}

// UnwrapImpactTokenEpoch parses an optional "<epoch>:" prefix from token.
func UnwrapImpactTokenEpoch(raw string) (epoch int64, inner string, hasEpoch bool) {
	prefix, rest, ok := strings.Cut(raw, ":")
	if !ok || prefix == "" || rest == "" {
		return 0, raw, false
	}
	ep, err := strconv.ParseInt(prefix, 10, 64)
	if err != nil || ep < 0 {
		return 0, raw, false
	}
	return ep, rest, true
}
