package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

var errDown = errors.New("store down")

type accountRow struct {
	acc domain.Account
	ver uint64
}

type fakeAccounts struct {
	mu   sync.Mutex
	rows map[domain.SubjectRef]accountRow
	fail error // returned by every call when set
	// raceCreate, when set, is stored by Create before it reports a conflict,
	// simulating a concurrent registration that won.
	raceCreate *domain.Account
	saveErr    error
	saves      []domain.ProfileChanged
	// racing saves lose to a concurrent write: each moves the stored
	// version on before it compares.
	racing int
}

func newFakeAccounts() *fakeAccounts {
	return &fakeAccounts{rows: make(map[domain.SubjectRef]accountRow)}
}

func (f *fakeAccounts) GetBySubject(_ context.Context, ref domain.SubjectRef) (domain.Account, uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return domain.Account{}, 0, f.fail
	}
	r, ok := f.rows[ref]
	if !ok {
		return domain.Account{}, 0, ErrNotFound
	}
	return r.acc, r.ver, nil
}

func (f *fakeAccounts) GetByOwner(_ context.Context, owner kernel.OwnerID) (domain.Account, uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return domain.Account{}, 0, f.fail
	}
	for _, r := range f.rows {
		if r.acc.Owner() == owner {
			return r.acc, r.ver, nil
		}
	}
	return domain.Account{}, 0, ErrNotFound
}

func (f *fakeAccounts) Create(_ context.Context, acc domain.Account, _ domain.AccountRegistered) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	if f.raceCreate != nil {
		f.rows[f.raceCreate.Ref()] = accountRow{*f.raceCreate, 1}
		f.raceCreate = nil
	}
	if _, ok := f.rows[acc.Ref()]; ok {
		return domain.ErrSubjectConflict
	}
	f.rows[acc.Ref()] = accountRow{acc, 1}
	return nil
}

func (f *fakeAccounts) Save(ctx context.Context, acc domain.Account, ver uint64, e domain.ProfileChanged) error {
	return f.SaveTimeZone(ctx, acc, ver, e, nil)
}

func (f *fakeAccounts) SaveTimeZone(ctx context.Context, acc domain.Account, ver uint64, e domain.ProfileChanged, hook func(context.Context, store.Tx) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saveErr != nil {
		return f.saveErr
	}
	r, ok := f.rows[acc.Ref()]
	if ok && f.racing > 0 {
		f.racing--
		r.ver++
		f.rows[acc.Ref()] = r
	}
	if !ok || r.ver != ver {
		return ErrVersionConflict
	}
	if hook != nil {
		if err := hook(ctx, nil); err != nil {
			return err
		}
	}
	f.rows[acc.Ref()] = accountRow{acc, ver + 1}
	f.saves = append(f.saves, e)
	return nil
}

func (f *fakeAccounts) get(ref domain.SubjectRef) accountRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[ref]
}

// fakeSessions is a SessionStore in memory; fail fails every call,
// renewErr only Renew.
type fakeSessions struct {
	mu       sync.Mutex
	rows     map[[32]byte]domain.Session
	fail     error
	renewErr error
	renews   int
	deleted  [][32]byte
}

func newFakeSessions() *fakeSessions { return &fakeSessions{rows: make(map[[32]byte]domain.Session)} }

func (f *fakeSessions) Create(_ context.Context, hash [32]byte, s domain.Session) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.rows[hash] = s
	return nil
}

func (f *fakeSessions) Get(_ context.Context, hash [32]byte) (domain.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return domain.Session{}, f.fail
	}
	s, ok := f.rows[hash]
	if !ok {
		return domain.Session{}, ErrNotFound
	}
	return s, nil
}

func (f *fakeSessions) GetByIDPrefix(_ context.Context, prefix [16]byte) (domain.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return domain.Session{}, f.fail
	}
	for h, s := range f.rows {
		if [16]byte(h[:16]) == prefix {
			return s, nil
		}
	}
	return domain.Session{}, ErrNotFound
}

func (f *fakeSessions) Renew(_ context.Context, hash [32]byte, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil || f.renewErr != nil {
		return errors.Join(f.fail, f.renewErr)
	}
	s, ok := f.rows[hash]
	if ok && !s.Renewed.After(at.Add(-domain.SessionRenewEvery)) {
		s.Renewed = at
		f.rows[hash] = s
		f.renews++
	}
	return nil
}

func (f *fakeSessions) Delete(_ context.Context, hash [32]byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	delete(f.rows, hash)
	f.deleted = append(f.deleted, hash)
	return nil
}

func (f *fakeSessions) Live(_ context.Context, sessionIDs []string, now time.Time) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	want := make(map[string]struct{}, len(sessionIDs))
	for _, id := range sessionIDs {
		want[id] = struct{}{}
	}
	live := make(map[string]bool, len(want))
	for hash, s := range f.rows {
		id := SessionID(hash)
		if _, ok := want[id]; ok && s.Check(now) == nil {
			live[id] = true
		}
	}
	return live, nil
}

// fakeFeed forwards hints sent on in; the subscription closes when ctx ends.
type fakeFeed struct {
	in     chan store.Hint
	topics chan []string
}

func newFakeFeed() *fakeFeed {
	return &fakeFeed{in: make(chan store.Hint), topics: make(chan []string, 1)}
}

func (f *fakeFeed) Subscribe(ctx context.Context, topics ...string) <-chan store.Hint {
	f.topics <- topics
	out := make(chan store.Hint)
	go func() {
		defer close(out)
		for {
			select {
			case h := <-f.in:
				select {
				case out <- h:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

type fakeFile struct {
	owner, contentType string
	data               []byte
}

type fakeFiles struct {
	mu      sync.Mutex
	n       int
	objects map[domain.FileKey]fakeFile
	putKey  domain.FileKey // when set, Put returns it instead of a fresh key
	putErr  error
	delErr  error
	deleted []domain.FileKey
}

func newFakeFiles() *fakeFiles { return &fakeFiles{objects: make(map[domain.FileKey]fakeFile)} }

func (f *fakeFiles) Put(_ context.Context, owner kernel.OwnerID, contentType string, data []byte) (domain.FileKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return "", f.putErr
	}
	f.n++
	k := domain.FileKey(fmt.Sprintf("%sk%d", domain.AvatarPrefix, f.n))
	if f.putKey != "" {
		k = f.putKey
	}
	f.objects[k] = fakeFile{string(owner), contentType, data}
	return k, nil
}

func (f *fakeFiles) Open(_ context.Context, owner kernel.OwnerID, key domain.FileKey) (io.ReadCloser, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	if !ok || o.owner != string(owner) {
		return nil, "", ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(o.data)), o.contentType, nil
}

func (f *fakeFiles) Delete(_ context.Context, _ kernel.OwnerID, key domain.FileKey) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, key)
	if f.delErr != nil {
		return f.delErr
	}
	delete(f.objects, key)
	return nil
}

func (f *fakeFiles) has(key domain.FileKey) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.objects[key]
	return ok
}

func (f *fakeFiles) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects)
}
