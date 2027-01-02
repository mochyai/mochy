package domain

import (
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// SpaceEntry is a mutable path in an owner's space pointing at one bound
// entry object. It has no exported write command: PlaceEntry and
// RemoveEntry are the only writers.
type SpaceEntry struct {
	owner     kernel.OwnerID
	path      Path
	fileID    FileID
	object    ObjectID
	version   int64
	decl      Declared
	createdAt time.Time
	modified  time.Time
}

// EntryView is the inline projection of a SpaceEntry, also its snapshot.
// Modified is when the path last took an object, zero for an entry written
// before it was kept; MD5 is zero when the object's digest is not known.
type EntryView struct {
	Owner     kernel.OwnerID
	Path      Path
	FileID    FileID
	ObjectID  ObjectID
	Version   int64
	Token     EntryToken
	Size      int64
	Hash      ContentHash
	MD5       MD5Sum
	MediaType string
	CreatedAt time.Time
	Modified  time.Time
}

// RestoreEntry rebuilds an entry read back from storage.
func RestoreEntry(v EntryView) SpaceEntry {
	obj := v.ObjectID
	ver := v.Version
	if obj == "" || ver <= 0 {
		pObj, pVer, hasVer := ParseEntryToken(v.Token)
		if obj == "" {
			obj = pObj
		}
		if ver <= 0 {
			if hasVer {
				ver = pVer
			} else {
				ver = 1
			}
		}
	}
	return SpaceEntry{
		owner:     v.Owner,
		path:      v.Path,
		fileID:    v.FileID,
		object:    obj,
		version:   ver,
		decl:      Declared{Size: v.Size, Hash: v.Hash, MD5: v.MD5, MediaType: v.MediaType},
		createdAt: v.CreatedAt,
		modified:  v.Modified,
	}
}

// View returns the projection, which is also the persisted form.
func (e SpaceEntry) View() EntryView {
	ver := e.version
	if ver <= 0 {
		ver = 1
	}
	return EntryView{
		Owner:     e.owner,
		Path:      e.path,
		FileID:    e.fileID,
		ObjectID:  e.object,
		Version:   ver,
		Token:     e.Token(),
		Size:      e.decl.Size,
		Hash:      e.decl.Hash,
		MD5:       e.decl.MD5,
		MediaType: e.decl.MediaType,
		CreatedAt: e.createdAt,
		Modified:  e.modified,
	}
}

func (e SpaceEntry) Owner() kernel.OwnerID { return e.owner }
func (e SpaceEntry) Path() Path            { return e.path }
func (e SpaceEntry) FileID() FileID        { return e.fileID }
func (e SpaceEntry) Object() ObjectID      { return e.object }
func (e SpaceEntry) Version() int64        { return e.version }
func (e SpaceEntry) CreatedAt() time.Time  { return e.createdAt }
func (e SpaceEntry) MediaType() string     { return e.decl.MediaType }
func (e SpaceEntry) Key() string           { return ObjectKey(e.owner, e.object) }

// Token is the CAS token: "<object_id>:<version>".
func (e SpaceEntry) Token() EntryToken { return FormatEntryToken(e.object, e.version) }

// Readable checks owner and read access.
func (e SpaceEntry) Readable(a Actor, g GrantTable) error { return g.CanRead(a, e.owner, e.path) }
