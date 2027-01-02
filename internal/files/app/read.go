package app

import (
	"context"
	"io"
	"net/http"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Reads take offset and length as blob.GetOpts does: length < 0 reads to
// the end. Streams end at ReclaimPolicy.ReadDeadline; ReadGrace keeps a
// replaced object alive that long.

// WholeFile is the length that reads a file from offset to its end.
const WholeFile = -1

// ReadEntry streams a span of an entry.
type ReadEntry struct {
	tx    txRepos
	blobs Blobs
	cfg   Config
}

func NewReadEntry(t store.Transactor, bind Binder, b Blobs, cfg Config) *ReadEntry {
	return &ReadEntry{tx: txRepos{t, bind}, blobs: b, cfg: cfg}
}

func (u *ReadEntry) Do(ctx context.Context, a domain.Actor, p domain.Path, offset, length int64) (domain.EntryView, io.ReadCloser, error) {
	e, err := readableEntry(ctx, u.tx, u.cfg, a, p)
	if err != nil {
		return domain.EntryView{}, nil, err
	}
	rc, err := open(ctx, u.blobs, e.Key(), offset, length, u.cfg.policy.ReadDeadline)
	if err != nil {
		return domain.EntryView{}, nil, err
	}
	return e.View(), rc, nil
}

// DoByFileID resolves id directly and streams a span of the entry without
// an intermediate path lookup.
func (u *ReadEntry) DoByFileID(ctx context.Context, a domain.Actor, id domain.FileID, offset, length int64) (domain.EntryView, io.ReadCloser, error) {
	e, err := readableEntryByFileID(ctx, u.tx, u.cfg, a, id)
	if err != nil {
		return domain.EntryView{}, nil, err
	}
	rc, err := open(ctx, u.blobs, e.Key(), offset, length, u.cfg.policy.ReadDeadline)
	if err != nil {
		return domain.EntryView{}, nil, err
	}
	return e.View(), rc, nil
}

// ResolvedEntry is an authorized cloud-space entry handle bound to the object
// key resolved during authorization. Only ResolveEntry and ResolveEntryByFileID
// populate blobKey, preventing callers from forging arbitrary object opens.
type ResolvedEntry struct {
	domain.EntryView
	blobKey string
}

// OpenObject opens a span of an entry already authorized by ResolveEntry or
// ResolveEntryByFileID without repeating the database lookup.
func (u *ReadEntry) OpenObject(ctx context.Context, r ResolvedEntry, offset, length int64) (io.ReadCloser, error) {
	if r.blobKey == "" {
		return nil, domain.ErrNotFound
	}
	return open(ctx, u.blobs, r.blobKey, offset, length, u.cfg.policy.ReadDeadline)
}

// EntryURL signs a download of an entry named after its last segment.
type EntryURL struct {
	tx    txRepos
	blobs Blobs
	cfg   Config
}

func NewEntryURL(t store.Transactor, bind Binder, b Blobs, cfg Config) *EntryURL {
	return &EntryURL{tx: txRepos{t, bind}, blobs: b, cfg: cfg}
}

// Do signs a download URL for p, forcing Content-Disposition: attachment so
// cross-origin browser downloads save the file instead of navigating away.
func (u *EntryURL) Do(ctx context.Context, a domain.Actor, p domain.Path) (Signed, domain.EntryView, error) {
	return u.DoWithAttachment(ctx, a, p, true)
}

// DoWithAttachment signs a GET URL for p. When attachment is true,
// Content-Disposition is forced to attachment; when false, blob.Download
// permits InlineSafe types inline while forcing all other types to attachment.
func (u *EntryURL) DoWithAttachment(ctx context.Context, a domain.Actor, p domain.Path, attachment bool) (Signed, domain.EntryView, error) {
	e, err := readableEntry(ctx, u.tx, u.cfg, a, p)
	if err != nil {
		return Signed{}, domain.EntryView{}, err
	}
	return u.signEntry(ctx, e, p.Base(), attachment)
}

// DoByFileID resolves id directly and signs a download URL for its current
// entry without an intermediate path lookup.
func (u *EntryURL) DoByFileID(ctx context.Context, a domain.Actor, id domain.FileID) (Signed, domain.EntryView, error) {
	return u.DoByFileIDWithAttachment(ctx, a, id, true)
}

// DoByFileIDWithAttachment resolves id directly and signs a GET URL with the
// requested attachment disposition.
func (u *EntryURL) DoByFileIDWithAttachment(ctx context.Context, a domain.Actor, id domain.FileID, attachment bool) (Signed, domain.EntryView, error) {
	e, err := readableEntryByFileID(ctx, u.tx, u.cfg, a, id)
	if err != nil {
		return Signed{}, domain.EntryView{}, err
	}
	return u.signEntry(ctx, e, e.Path().Base(), attachment)
}

func (u *EntryURL) signEntry(ctx context.Context, e domain.SpaceEntry, filename string, attachment bool) (Signed, domain.EntryView, error) {
	s, err := u.blobs.SignedURL(ctx, e.Key(), blob.SignOpts{
		Method:      http.MethodGet,
		TTL:         u.cfg.policy.SignGetTTL,
		ContentType: e.MediaType(),
		Filename:    filename,
		Attachment:  attachment,
	})
	if err != nil {
		return Signed{}, domain.EntryView{}, err
	}
	return s, e.View(), nil
}

func readableEntry(ctx context.Context, at txRepos, cfg Config, a domain.Actor, p domain.Path) (domain.SpaceEntry, error) {
	var e domain.SpaceEntry
	err := at.read(ctx, func(s Store) (err error) {
		e = domain.SpaceEntry{}
		e, err = s.Entry(a.Owner, p)
		return err
	})
	if err != nil {
		return domain.SpaceEntry{}, err
	}
	return e, e.Readable(a, cfg.grants)
}

func readableEntryByFileID(ctx context.Context, at txRepos, cfg Config, a domain.Actor, id domain.FileID) (domain.SpaceEntry, error) {
	if !domain.IsFileID(string(id)) {
		return domain.SpaceEntry{}, domain.ErrNotFound
	}
	var e domain.SpaceEntry
	err := at.read(ctx, func(s Store) (err error) {
		e = domain.SpaceEntry{}
		e, err = s.EntryByFileID(a.Owner, id)
		return err
	})
	if err != nil {
		return domain.SpaceEntry{}, err
	}
	return e, e.Readable(a, cfg.grants)
}

// MaxListLimit caps one ListSpace page.
const MaxListLimit = 1000

// Listing is one page of a directory.
type Listing struct {
	Entries []domain.EntryView
	Dirs    []domain.Path
	Next    string
}

// ListSpace lists the readable entries below dir and its readable direct
// subdirectories.
type ListSpace struct {
	tx  txRepos
	cfg Config
}

func NewListSpace(t store.Transactor, bind Binder, cfg Config) *ListSpace {
	return &ListSpace{tx: txRepos{t, bind}, cfg: cfg}
}

func (u *ListSpace) Do(ctx context.Context, a domain.Actor, dir domain.Path, cursor string, limit int) (Listing, error) {
	if limit <= 0 || limit > MaxListLimit {
		limit = MaxListLimit
	}
	if err := u.cfg.grants.CanRead(a, a.Owner, dir); err != nil {
		return Listing{}, err
	}
	var es []domain.EntryView
	var dirs []domain.Path
	var l Listing
	err := u.tx.read(ctx, func(s Store) (err error) {
		es, dirs, l.Next = nil, nil, ""
		es, dirs, l.Next, err = s.ListEntries(a.Owner, dir, cursor, limit)
		return err
	})
	if err != nil {
		return Listing{}, err
	}
	for _, e := range es {
		if u.cfg.grants.CanRead(a, a.Owner, e.Path) == nil {
			l.Entries = append(l.Entries, e)
		}
	}
	for _, d := range dirs {
		if u.cfg.grants.CanRead(a, a.Owner, d) == nil {
			l.Dirs = append(l.Dirs, d)
		}
	}
	return l, nil
}
