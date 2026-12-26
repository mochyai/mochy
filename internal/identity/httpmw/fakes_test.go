package httpmw_test

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

var errDown = errors.New("store down")

type accounts struct {
	mu      sync.Mutex
	rows    map[domain.SubjectRef]domain.Account
	down    bool
	nextErr error
}

func (a *accounts) GetBySubject(_ context.Context, ref domain.SubjectRef) (domain.Account, uint64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.down {
		return domain.Account{}, 0, errDown
	}
	if err := a.nextErr; err != nil {
		a.nextErr = nil
		return domain.Account{}, 0, err
	}
	acc, ok := a.rows[ref]
	if !ok {
		return domain.Account{}, 0, app.ErrNotFound
	}
	return acc, 1, nil
}

func (a *accounts) GetByOwner(context.Context, kernel.OwnerID) (domain.Account, uint64, error) {
	return domain.Account{}, 0, app.ErrNotFound
}

func (a *accounts) Create(_ context.Context, acc domain.Account, _ domain.AccountRegistered) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.rows[acc.Ref()]; ok {
		return domain.ErrSubjectConflict
	}
	a.rows[acc.Ref()] = acc
	return nil
}

func (a *accounts) Save(_ context.Context, acc domain.Account, _ uint64, _ domain.ProfileChanged) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rows[acc.Ref()] = acc
	return nil
}

func (a *accounts) SaveTimeZone(ctx context.Context, acc domain.Account, ver uint64, ev domain.ProfileChanged, _ func(context.Context, store.Tx) error) error {
	return a.Save(ctx, acc, ver, ev)
}

// feed delivers hints sent on in to its one subscriber.
type feed struct{ in chan store.Hint }

func (f feed) Subscribe(ctx context.Context, _ ...string) <-chan store.Hint {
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

type liveSessions struct{}

func (liveSessions) Create(context.Context, [32]byte, domain.Session) error { return nil }
func (liveSessions) Get(context.Context, [32]byte) (domain.Session, error) {
	return domain.Session{}, app.ErrNotFound
}
func (liveSessions) GetByIDPrefix(context.Context, [16]byte) (domain.Session, error) {
	return domain.Session{}, app.ErrNotFound
}
func (liveSessions) Renew(context.Context, [32]byte, time.Time) error { return nil }
func (liveSessions) Delete(context.Context, [32]byte) error           { return nil }
func (liveSessions) Live(_ context.Context, ids []string, _ time.Time) (map[string]bool, error) {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}
