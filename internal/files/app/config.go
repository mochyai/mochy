package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// ErrInvalidPolicy: a ReclaimPolicy breaks the timing constraints.
var ErrInvalidPolicy = errors.New("files: invalid reclaim policy")

// ReclaimPolicy times signed URLs, reads and reclaim against each other.
type ReclaimPolicy struct {
	// SignTTL caps a signed PUT; at most PendingTTL and blob.MaxPutTTL.
	SignTTL time.Duration
	// SignGetTTL is the life of a signed GET; at most blob.MaxGetTTL.
	SignGetTTL time.Duration
	// ReadDeadline bounds a server-side read stream.
	ReadDeadline time.Duration
	// UploadGrace delays the pending reclaim past ExpiresAt, so an upload
	// started before expiry lands before its blob is deleted.
	UploadGrace time.Duration
	// ReadGrace delays the released reclaim, so open reads and signed GETs
	// of a replaced object stay valid; at least max(SignGetTTL, ReadDeadline).
	ReadGrace time.Duration
}

// Config is the validated configuration every use case shares.
type Config struct {
	limits   domain.Limits
	grants   domain.GrantTable
	policy   ReclaimPolicy
	model    modelURLs
	edge     modelEdge
	urlCache *urlCache
	gates    []NamespaceGate
}

// NewConfig checks the policy against the limits and the blob signing
// bounds: SignTTL ≤ PendingTTL, ReadGrace ≥ max(SignGetTTL, ReadDeadline).
func NewConfig(lim domain.Limits, g domain.GrantTable, p ReclaimPolicy) (Config, error) {
	switch {
	case p.SignTTL <= 0 || p.SignTTL > lim.PendingTTL() || p.SignTTL > blob.MaxPutTTL:
		return Config{}, fmt.Errorf("%w: SignTTL %v outside (0, min(PendingTTL %v, %v)]",
			ErrInvalidPolicy, p.SignTTL, lim.PendingTTL(), blob.MaxPutTTL)
	case p.SignGetTTL <= 0 || p.SignGetTTL > blob.MaxGetTTL:
		return Config{}, fmt.Errorf("%w: SignGetTTL %v outside (0, %v]", ErrInvalidPolicy, p.SignGetTTL, blob.MaxGetTTL)
	case p.ReadDeadline <= 0:
		return Config{}, fmt.Errorf("%w: ReadDeadline %v, want > 0", ErrInvalidPolicy, p.ReadDeadline)
	case p.UploadGrace < 0:
		return Config{}, fmt.Errorf("%w: UploadGrace %v, want >= 0", ErrInvalidPolicy, p.UploadGrace)
	case p.ReadGrace < max(p.SignGetTTL, p.ReadDeadline):
		return Config{}, fmt.Errorf("%w: ReadGrace %v < max(SignGetTTL %v, ReadDeadline %v)",
			ErrInvalidPolicy, p.ReadGrace, p.SignGetTTL, p.ReadDeadline)
	}
	return Config{limits: lim, grants: g, policy: p, urlCache: newURLCache(KeyURLTTL, maxCachedURLs)}, nil
}

func (c Config) invalidateURL(owner kernel.OwnerID, key string) {
	c.urlCache.invalidateKey(owner, key)
}

func (c Config) invalidateOwnerURLs(owner kernel.OwnerID) {
	c.urlCache.invalidateOwner(owner)
}

// The timings a deployment does not set. A pending upload waits as long
// as a signed PUT may live (blob.MaxPutTTL); a server-side read gets
// deploymentRead, and a pending object is reclaimed deploymentUploadGrace
// after it expires.
const (
	deploymentPendingTTL  = 15 * time.Minute
	deploymentRead        = 10 * time.Minute
	deploymentUploadGrace = time.Minute
	// DraftOrphanTTL is how long a committed client upload without any space
	// entry or conversation reference lives before background reclaim sweeps it.
	DraftOrphanTTL = 24 * time.Hour
)

// DeploymentConfig is files' Config from the deployment's two storage
// settings. maxFileSize bounds both uses, as the old
// storage.max_file_size bounded uploads and cloud-space files;
// presignExpiry is the life of a signed GET and, up to the pending wait,
// of a signed PUT, as the old storage.presign_expiry signed both. A
// replaced object is kept as long as a download signed for it or a read
// of it may run.
func DeploymentConfig(maxFileSize int64, presignExpiry time.Duration) (Config, error) {
	lim, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: maxFileSize, domain.UseEntry: maxFileSize},
		deploymentPendingTTL)
	if err != nil {
		return Config{}, err
	}
	grants, err := domain.NewGrantTable()
	if err != nil {
		return Config{}, err
	}
	return NewConfig(lim, grants, ReclaimPolicy{SignTTL: min(presignExpiry, deploymentPendingTTL), SignGetTTL: presignExpiry,
		ReadDeadline: deploymentRead, UploadGrace: deploymentUploadGrace, ReadGrace: max(presignExpiry, deploymentRead)})
}

// pendingReclaim schedules the reclaim of a new pending object.
func (c Config) pendingReclaim(o domain.Object) ReclaimAt {
	return ReclaimAt{Owner: o.Owner(), ID: o.ID(), Stage: StagePending, At: o.ExpiresAt().Add(c.policy.UploadGrace)}
}

// draftReclaim schedules the abandoned-draft orphan check for a committed upload.
func (c Config) draftReclaim(o domain.Object, now time.Time) ReclaimAt {
	return ReclaimAt{Owner: o.Owner(), ID: o.ID(), Stage: StageDraft, At: now.Add(DraftOrphanTTL)}
}

// newPending creates o and schedules its reclaim, in one Apply.
func (c Config) newPending(s Store, o domain.Object, idemKey string) error {
	return s.Apply(Changes{Objects: []ObjectWrite{{Obj: o, IdemKey: idemKey}}, Reclaim: []ReclaimAt{c.pendingReclaim(o)}})
}

// placementChanges turns a non-Noop placement into one Apply. versions
// holds the current row version of every object in it. Release candidates are
// checked and released separately after the entry write under the owner lock.
func (c Config) placementChanges(pl domain.Placement, versions map[domain.ObjectID]Version, _ time.Time) Changes {
	var ch Changes
	for _, o := range pl.Objects {
		ch.Objects = append(ch.Objects, ObjectWrite{Obj: o, Expected: versions[o.ID()]})
	}
	owner := pl.Owner
	if owner == "" && len(pl.Objects) > 0 {
		owner = pl.Objects[0].Owner()
	}
	ew := EntryWrite{Owner: owner, Path: pl.Path, Expected: pl.Expected, Delete: pl.DeleteEntry}
	if pl.Entry != nil {
		ew.Entry = pl.Entry.View()
	}
	ch.Entries = []EntryWrite{ew}
	return ch
}

// releaseCandidates transitions each candidate object to Released and enqueues
// its deferred reclaim ONLY if zero files_entries and zero active
// files_references remain for (owner, id). Caller must hold owner namespace lock.
// When tx is non-nil, cached signed URLs for released objects are invalidated
// on commit.
func (c Config) releaseCandidates(tx store.Tx, s Store, owner kernel.OwnerID, ids []domain.ObjectID, now time.Time) error {
	return c.releaseCandidatesWithMode(tx, s, owner, ids, now, false)
}

// releaseReplacedCandidates behaves like releaseCandidates for non-delete
// entry replacements, keeping attachment-shared UseEntry objects live until
// their DraftOrphanTTL deadline so queued turns can still bind and deliver them.
func (c Config) releaseReplacedCandidates(tx store.Tx, s Store, owner kernel.OwnerID, ids []domain.ObjectID, now time.Time) error {
	return c.releaseCandidatesWithMode(tx, s, owner, ids, now, true)
}

func (c Config) releaseCandidatesWithMode(tx store.Tx, s Store, owner kernel.OwnerID, ids []domain.ObjectID, now time.Time, preserveSharedDraft bool) error {
	seen := make(map[domain.ObjectID]bool, len(ids))
	var ch Changes
	var releasedKeys []string
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		entries, err := s.CountEntriesByObject(owner, id)
		if err != nil {
			return err
		}
		if entries > 0 {
			continue
		}
		refs, err := s.CountActiveRefsByObject(owner, id)
		if err != nil {
			return err
		}
		if refs > 0 {
			continue
		}
		o, v, err := s.Object(owner, id)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if !o.Live() {
			continue
		}
		if preserveSharedDraft && o.Use() == domain.UseEntry && o.AttachmentShared(o.Key()) && !o.ExpiresAt().IsZero() && now.Before(o.ExpiresAt()) {
			ch.Reclaim = append(ch.Reclaim, ReclaimAt{
				Owner: owner,
				ID:    id,
				Stage: StageDraft,
				At:    o.ExpiresAt(),
			})
			continue
		}
		o.Release()
		releasedKeys = append(releasedKeys, o.Key())
		ch.Objects = append(ch.Objects, ObjectWrite{Obj: o, Expected: v})
		ch.Reclaim = append(ch.Reclaim, ReclaimAt{
			Owner: owner,
			ID:    id,
			Stage: StageReleased,
			At:    now.Add(c.policy.ReadGrace),
		})
	}
	if len(ch.Objects) == 0 && len(ch.Reclaim) == 0 {
		return nil
	}
	if err := s.Apply(ch); err != nil {
		return err
	}
	if tx != nil && c.urlCache != nil && len(releasedKeys) > 0 {
		keys := releasedKeys
		tx.OnCommit(func() {
			for _, k := range keys {
				c.invalidateURL(owner, k)
			}
		})
	}
	return nil
}
