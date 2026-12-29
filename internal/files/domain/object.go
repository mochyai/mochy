package domain

import (
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// ObjectState is where an object is in its lifecycle.
type ObjectState string

const (
	Pending   ObjectState = "pending"
	Committed ObjectState = "committed" // attachment only; for entry it is in-memory only
	Bound     ObjectState = "bound"
	Released  ObjectState = "released"
	Expired   ObjectState = "expired"
)

// Object is one immutable unit of content backed by one blob.
type Object struct {
	owner      kernel.OwnerID
	id         ObjectID
	use        Use
	decl       Declared
	target     Path
	state      ObjectState
	expiresAt  time.Time
	key        string // set for a named attachment only
	boundEpoch *int64 // optional namespace gate epoch captured at initiation
}

// ObjectSnapshot is the persisted form of an Object.
type ObjectSnapshot struct {
	Owner     kernel.OwnerID
	ID        ObjectID
	Use       Use
	Declared  Declared
	Target    Path
	State     ObjectState
	ExpiresAt time.Time
	// Key is the blob key of a named attachment, empty when the key
	// follows from the ID.
	Key string
	// BoundEpoch is the optional namespace gate epoch stamped at initiation.
	// Nil means unstamped (pre-upgrade row or ungated target).
	BoundEpoch *int64
}

// RestoreObject rebuilds an Object read back from storage.
func RestoreObject(s ObjectSnapshot) Object {
	var be *int64
	if s.BoundEpoch != nil {
		v := *s.BoundEpoch
		be = &v
	}
	return Object{owner: s.Owner, id: s.ID, use: s.Use, decl: s.Declared, target: s.Target,
		state: s.State, expiresAt: s.ExpiresAt, key: s.Key, boundEpoch: be}
}

// Snapshot returns the persisted form.
func (o Object) Snapshot() ObjectSnapshot {
	var be *int64
	if o.boundEpoch != nil {
		v := *o.boundEpoch
		be = &v
	}
	return ObjectSnapshot{Owner: o.owner, ID: o.id, Use: o.use, Declared: o.decl, Target: o.target,
		State: o.state, ExpiresAt: o.expiresAt, Key: o.key, BoundEpoch: be}
}

// NewPending creates an object waiting for its bytes. target is required
// for UseEntry and must be the root for UseAttachment.
func NewPending(owner kernel.OwnerID, use Use, d Declared, target Path, now time.Time, lim Limits) (Object, error) {
	switch {
	case use != UseAttachment && use != UseEntry:
		return Object{}, fmt.Errorf("%w: use %q", ErrInvalidDeclaration, use)
	case d.Size < 0 || d.Hash.IsZero() || d.MediaType == "":
		return Object{}, fmt.Errorf("%w: size %d, hash set %v, media type %q",
			ErrInvalidDeclaration, d.Size, !d.Hash.IsZero(), d.MediaType)
	case (use == UseEntry) == target.IsRoot():
		return Object{}, fmt.Errorf("%w: %s object with target %q", ErrInvalidDeclaration, use, target)
	case d.Size > lim.MaxSize(use):
		return Object{}, fmt.Errorf("%w: %d > %d", ErrTooLarge, d.Size, lim.MaxSize(use))
	}
	id := NewObjectID()
	var key string
	if use == UseAttachment {
		key = ObjectKey(owner, id)
	}
	return Object{owner: owner, id: id, use: use, decl: d, target: target,
		state: Pending, expiresAt: now.Add(lim.PendingTTL()), key: key}, nil
}

func (o Object) Owner() kernel.OwnerID { return o.owner }
func (o Object) ID() ObjectID          { return o.id }
func (o Object) Use() Use              { return o.use }
func (o Object) Declared() Declared    { return o.decl }
func (o Object) Target() Path          { return o.target }
func (o Object) State() ObjectState    { return o.state }

// BoundEpoch returns the optional namespace gate epoch stamped at initiation.
func (o Object) BoundEpoch() *int64 {
	if o.boundEpoch == nil {
		return nil
	}
	v := *o.boundEpoch
	return &v
}

// WithBoundEpoch returns a copy of o stamped with epoch.
func (o Object) WithBoundEpoch(epoch int64) Object {
	v := epoch
	o.boundEpoch = &v
	return o
}

// Unmeasured is an attachment created without a size or digest: the client
// uploads to a staging key and the server measures the bytes on first use.
func (o Object) Unmeasured() bool { return o.use == UseAttachment && o.decl.Hash.IsZero() }

// StagedUpload reports whether this attachment enters through a staging key
// before freezing at its final key (both before and after Measure binds its
// digest).
func (o Object) StagedUpload() bool   { return o.use == UseAttachment && !o.target.IsRoot() }
func (o Object) ExpiresAt() time.Time { return o.expiresAt }

// Key is the blob key: ObjectKey for an entry object, NamedKey for a named
// attachment, the owner-partitioned attachment layout otherwise.
func (o Object) Key() string {
	if o.key != "" {
		return o.key
	}
	if o.use == UseAttachment {
		return attachmentKey(o.owner, o.id, o.decl.MediaType)
	}
	return ObjectKey(o.owner, o.id)
}

// NeedsObservation reports that the app must Stat the blob before
// committing.
func (o Object) NeedsObservation() bool { return o.state == Pending }

// Live reports whether readers may see the object.
func (o Object) Live() bool { return o.state == Committed || o.state == Bound }

// Commit finalizes a pending attachment.
func (o *Object) Commit(obs Observed, now time.Time) error {
	if o.use != UseAttachment {
		return fmt.Errorf("%w: commit of a %s object", ErrObjectMisbound, o.use)
	}
	return o.commit(&obs, now)
}

// Measure binds the size, digests and media type observed from staging onto a
// pending unmeasured attachment while keeping it pending, so concurrent
// commits elect one content digest in the database before writing the final
// blob key.
func (o *Object) Measure(obs Observed, md5 MD5Sum, mediaType string, lim Limits, now time.Time) error {
	switch {
	case !o.Unmeasured():
		return fmt.Errorf("%w: measure of %s object", ErrObjectMisbound, o.use)
	case o.state == Expired, o.state == Pending && !now.Before(o.expiresAt):
		return ErrObjectExpired
	case o.state != Pending:
		return fmt.Errorf("%w: object is %s", ErrObjectMisbound, o.state)
	case obs.Size < 0 || obs.Hash.IsZero() || mediaType == "":
		return fmt.Errorf("%w: size %d, hash set %v, media type %q",
			ErrInvalidDeclaration, obs.Size, !obs.Hash.IsZero(), mediaType)
	case obs.Size > lim.MaxSize(UseAttachment):
		return fmt.Errorf("%w: %d > %d", ErrTooLarge, obs.Size, lim.MaxSize(UseAttachment))
	}
	o.decl.Size = obs.Size
	o.decl.Hash = obs.Hash
	o.decl.MD5 = md5
	o.decl.MediaType = mediaType
	return nil
}

func (o *Object) commit(obs *Observed, now time.Time) error {
	switch {
	case o.state == Expired, o.state == Pending && !now.Before(o.expiresAt):
		return ErrObjectExpired
	case o.state != Pending:
		return fmt.Errorf("%w: object is %s", ErrObjectMisbound, o.state)
	case obs == nil:
		return fmt.Errorf("%w: no observation", ErrContentMismatch)
	case obs.Size != o.decl.Size || obs.Hash != o.decl.Hash:
		return fmt.Errorf("%w: observed %d bytes %s, declared %d bytes %s",
			ErrContentMismatch, obs.Size, obs.Hash, o.decl.Size, o.decl.Hash)
	}
	o.state = Committed
	return nil
}

// SetDraftExpiry records the orphan reclaim deadline on a committed draft
// attachment or a live attachment-shared UseEntry object so StageDraft reclaim
// never releases it before DraftOrphanTTL.
func (o *Object) SetDraftExpiry(at time.Time) {
	if o.state == Committed && o.use == UseAttachment {
		o.expiresAt = at
		return
	}
	if o.use == UseEntry && o.Live() && o.AttachmentShared(o.Key()) {
		if o.expiresAt.IsZero() || at.After(o.expiresAt) {
			o.expiresAt = at
		}
	}
}

// bind commits a pending entry object and binds it to p in one step.
func (o *Object) bind(owner kernel.OwnerID, p Path, obs *Observed, now time.Time) error {
	if o.owner != owner || o.use != UseEntry || o.target != p {
		return fmt.Errorf("%w: object %s (%s, %s) for %s", ErrObjectMisbound, o.id, o.use, o.target, p)
	}
	if err := o.commit(obs, now); err != nil {
		return err
	}
	o.state = Bound
	return nil
}

// Release transitions an unreferenced object to Released for deferred reclaim.
func (o *Object) Release() { o.state = Released }

// ShareAsAttachment authorizes a live UseEntry object to be referenced as a
// conversation attachment at ObjectKey(owner, id) without copying its blob.
func (o *Object) ShareAsAttachment() {
	if o.use == UseEntry && o.Live() && o.key == "" {
		o.key = ObjectKey(o.owner, o.id)
	}
}

// AttachmentShared reports whether o may be accessed through KeyAccess at key:
// either a UseAttachment stored at key, or a UseEntry explicitly shared via
// ShareFileIDs (whose persisted Snapshot().Key equals ObjectKey(owner, id)).
func (o Object) AttachmentShared(key string) bool {
	if key == "" || o.Key() != key {
		return false
	}
	return o.use == UseAttachment || o.key == ObjectKey(o.owner, o.id)
}

// SetTarget updates an entry object's recorded target path on rename.
func (o *Object) SetTarget(p Path) { o.target = p }

// Readable checks that a may read the object by ID: same owner, live, and
// for an entry object, read access to its path. Every refusal is
// ErrNotFound; pending objects do not exist for readers.
func (o Object) Readable(a Actor, g GrantTable) error {
	if a.Owner != o.owner || !o.Live() {
		return ErrNotFound
	}
	if o.use == UseEntry {
		return g.CanRead(a, o.owner, o.target)
	}
	return nil
}
