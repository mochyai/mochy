package app

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Space is the owner's cloud space as the agent's cloud tools and the old
// frontend's cloud space pages reach it: every call acts as the owner's
// user, as the old cloud space did on the owner's whole prefix.
type Space struct {
	list    *ListSpace
	browse  *BrowseSpace
	read    *ReadEntry
	stat    *StatEntry
	put     *PutEntry
	write   *WriteEntry
	del     *DeleteEntry
	tree    *DeleteTree
	folder  *MakeFolder
	url     *EntryURL
	grants  *PutGrants
	attach  *UploadAttachment
	tx      txRepos
	blobs   Blobs
	clock   Clock
	cfg     Config
	idMu    sync.RWMutex
	spaceID map[kernel.OwnerID]string
	seeded  map[kernel.OwnerID]bool
}

// NewSpace builds Space; grantKey signs the put grants of a server upload
// plan, which live grantTTL.
func NewSpace(t Transactor, bind Binder, b Blobs, c Clock, cfg Config, grantKey []byte, grantTTL time.Duration) *Space {
	write := NewWriteEntry(t, bind, b, c, cfg)
	stat := NewStatEntry(t, bind, cfg)
	return &Space{list: NewListSpace(t, bind, cfg), browse: NewBrowseSpace(t, bind, cfg),
		read: NewReadEntry(t, bind, b, cfg), stat: stat, put: &PutEntry{write: write, stat: stat}, write: write,
		del: NewDeleteEntry(t, bind, c, cfg), tree: NewDeleteTree(t, bind, c, cfg), folder: NewMakeFolder(t, bind, cfg),
		url: NewEntryURL(t, bind, b, cfg), grants: NewPutGrants(grantKey, grantTTL, t, bind, b, c, cfg),
		attach: NewUploadAttachment(t, bind, b, c, cfg),
		tx:     txRepos{t, bind}, blobs: b, clock: c, cfg: cfg, spaceID: map[kernel.OwnerID]string{}, seeded: map[kernel.OwnerID]bool{}}
}

func userOf(owner kernel.OwnerID) domain.Actor { return domain.Actor{Owner: owner} }

// Walk calls fn for every entry at p or below it, in path order.
func (s *Space) Walk(ctx context.Context, owner kernel.OwnerID, p domain.Path, fn func(domain.EntryView) error) error {
	return s.list.Walk(ctx, userOf(owner), p, fn)
}

// Browse is one directory, or the files below it whose name holds q.
func (s *Space) Browse(ctx context.Context, owner kernel.OwnerID, dir domain.Path, q string) (domain.Browsed, error) {
	return s.browse.Do(ctx, userOf(owner), dir, q)
}

// UploadTrees resolves the owner's automatic folders on a visible page.
func (s *Space) UploadTrees(ctx context.Context, owner kernel.OwnerID, dirs []domain.Path) (map[domain.Path]kernel.TreeID, error) {
	var trees map[domain.Path]kernel.TreeID
	err := s.tx.read(ctx, func(r Store) (err error) {
		trees = nil
		trees, err = r.UploadTrees(owner, dirs)
		return err
	})
	return trees, err
}

// Read streams length bytes of p from offset (length < 0: to the end).
func (s *Space) Read(ctx context.Context, owner kernel.OwnerID, p domain.Path, offset, length int64) (domain.EntryView, io.ReadCloser, error) {
	return s.read.Do(ctx, userOf(owner), p, offset, length)
}

// Stat is p's entry.
func (s *Space) Stat(ctx context.Context, owner kernel.OwnerID, p domain.Path) (domain.EntryView, error) {
	return s.stat.Do(ctx, userOf(owner), p)
}

// Put writes data to p over whatever it holds. When non-nil, check runs inside
// the transaction that publishes the entry.
func (s *Space) Put(ctx context.Context, owner kernel.OwnerID, p domain.Path, data []byte, mediaType string,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	return s.put.Do(ctx, WriteRequest{Actor: userOf(owner), Path: p, Data: data, MediaType: mediaType, Check: check})
}

// PutStream streams body to p over whatever it holds in bounded memory.
func (s *Space) PutStream(ctx context.Context, owner kernel.OwnerID, p domain.Path, body io.ReadSeeker, mediaType string,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	return s.put.Do(ctx, WriteRequest{Actor: userOf(owner), Path: p, Body: body, MediaType: mediaType, Check: check})
}

// PutExpected writes data to p only when p currently holds expected token
// ("" requires p to be absent). Unlike Put, it never retries on conflict;
// a concurrent modification fails with domain.ErrVersionConflict.
func (s *Space) PutExpected(ctx context.Context, owner kernel.OwnerID, p domain.Path, data []byte, mediaType string, expected domain.EntryToken,
	check func(context.Context, store.Tx) error) (domain.EntryView, error) {
	return s.write.Do(ctx, WriteRequest{Actor: userOf(owner), Path: p, Data: data, MediaType: mediaType, Expected: expected, Check: check})
}

// DeleteExpected removes the entry at p only when p currently holds expected
// token. Unlike Delete, it never retries on conflict; a concurrent modification
// fails with domain.ErrVersionConflict. When non-nil, check runs inside the
// transaction that removes the entry.
func (s *Space) DeleteExpected(ctx context.Context, owner kernel.OwnerID, p domain.Path, expected domain.EntryToken,
	check func(context.Context, store.Tx) error) error {
	return s.del.Do(ctx, userOf(owner), p, expected, check)
}

// Delete removes the entry at p whatever it holds; a missing entry is
// domain.ErrNotFound. When non-nil, check runs inside the transaction that
// removes the entry.
func (s *Space) Delete(ctx context.Context, owner kernel.OwnerID, p domain.Path,
	check func(context.Context, store.Tx) error) error {
	for try := 1; ; try++ {
		cur, err := s.stat.Do(ctx, userOf(owner), p)
		if err != nil {
			return err
		}
		err = s.del.Do(ctx, userOf(owner), p, cur.Token, check)
		if !errors.Is(err, domain.ErrVersionConflict) || try == overwriteTries {
			return err
		}
	}
}

// DeleteTree removes everything below dir.
func (s *Space) DeleteTree(ctx context.Context, owner kernel.OwnerID, dir domain.Path) error {
	return s.tree.Do(ctx, userOf(owner), dir)
}

// MakeFolder records an empty folder at p.
func (s *Space) MakeFolder(ctx context.Context, owner kernel.OwnerID, p domain.Path) error {
	return s.folder.Do(ctx, userOf(owner), p)
}

// URL signs a download of p.
func (s *Space) URL(ctx context.Context, owner kernel.OwnerID, p domain.Path) (Signed, domain.EntryView, error) {
	return s.url.Do(ctx, userOf(owner), p)
}

// PlanServerUpload decides an MD5 manifest and grants each upload.
func (s *Space) PlanServerUpload(ctx context.Context, owner kernel.OwnerID, items []domain.ManifestItem) ([]ServerPlan, error) {
	return s.grants.PlanServerUpload(ctx, userOf(owner), items)
}

// PutGranted writes the body a put grant allows.
func (s *Space) PutGranted(ctx context.Context, token, mediaType string, body io.Reader) (domain.EntryView, error) {
	return s.grants.Put(ctx, token, mediaType, body)
}

// Upload stores an upload the old frontend sent through the server, for a
// chat or for the space alike: the attachment its key names, which a
// message may cite, and the same bytes at that key's path of the space
// (domain.NamedPath), over whatever the path held, where the old system
// kept every upload. The attachment comes first: a retry of a failed
// space write finds it already there.
func (s *Space) Upload(ctx context.Context, r UploadRequest) (ObjectMeta, error) {
	m, err := s.attach.Do(ctx, r)
	if err != nil {
		return m, err
	}
	if p, perr := domain.ParsePath(domain.NamedPath(r.Dir, r.Filename)); perr == nil {
		_, err = s.put.Do(ctx, WriteRequest{Actor: r.Actor, Path: p, Data: r.Data, Body: r.Body, MediaType: m.MediaType})
	}
	return m, err
}

// GrantTTL is how long a put grant lives.
func (s *Space) GrantTTL() time.Duration { return s.grants.TTL() }

// defaultHomeFolders returns the one-time Unix-home pre-classified folders
// seeded into a fresh owner's Cloud Space.
func defaultHomeFolders() []domain.Path {
	names := []string{"Documents", "Pictures", "Projects", "Downloads"}
	out := make([]domain.Path, 0, len(names))
	for _, name := range names {
		if p, err := domain.ParsePath(name); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// EnsureDefaultFolders seeds Documents, Pictures, Projects, and Downloads once
// for a fresh owner whose Cloud Space has not been initialized yet and holds
// zero entries and zero folders. Once committed, the owner is cached in memory
// so subsequent root listings incur zero extra SQL.
func (s *Space) EnsureDefaultFolders(ctx context.Context, owner kernel.OwnerID) error {
	s.idMu.RLock()
	done := s.seeded[owner]
	s.idMu.RUnlock()
	if done {
		return nil
	}
	engine := engineOf(s.tx.t)
	candidate := domain.NewSpaceID()
	now := s.clock.Now()
	defaults := defaultHomeFolders()
	return s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		st := s.tx.b.Bind(ctx, tx)
		if err := st.LockOwnerNamespace(engine, owner); err != nil {
			return err
		}
		if _, err := st.EnsureDefaultFolders(owner, candidate, defaults, now); err != nil {
			return err
		}
		tx.OnCommit(func() {
			s.idMu.Lock()
			s.seeded[owner] = true
			s.idMu.Unlock()
		})
		return nil
	})
}

// SpaceID returns owner's persistent cloud space identifier, minting one on
// first access. Because a space ID is immutable once committed, each Space
// caches it per owner via tx.OnCommit so subsequent lookups issue zero SQL.
func (s *Space) SpaceID(ctx context.Context, owner kernel.OwnerID) (string, error) {
	s.idMu.RLock()
	id, ok := s.spaceID[owner]
	s.idMu.RUnlock()
	if ok {
		return id, nil
	}
	candidate := domain.NewSpaceID()
	now := s.clock.Now()
	var committed string
	err := s.tx.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		got, err := s.tx.b.Bind(ctx, tx).EnsureSpaceID(owner, candidate, now)
		if err != nil {
			return err
		}
		tx.OnCommit(func() {
			committed = got
			s.idMu.Lock()
			s.spaceID[owner] = got
			s.idMu.Unlock()
		})
		return nil
	})
	if err != nil {
		return "", err
	}
	return committed, nil
}
