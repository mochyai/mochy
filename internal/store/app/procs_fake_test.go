package app

import (
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store/query"
)

// fakeProcesses keeps liveness rows in memory; a row is alive until a test
// or Retire marks it dead. renewErr fails every Renew while set.
type fakeProcesses struct {
	mu         sync.Mutex
	rows       map[string]bool // holder -> alive
	leases     *fakeLeases
	renewErr   error
	renews     int
	onRegister func(q query.Q) error
	onRenew    func(q query.Q) error
}

func newFakeProcesses() *fakeProcesses { return &fakeProcesses{rows: map[string]bool{}} }

func (f *fakeProcesses) alive(h string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[h]
}

// kill marks holder's row dead, as an expiry does.
func (f *fakeProcesses) kill(h string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.rows[h]; ok {
		f.rows[h] = false
	}
}

func (f *fakeProcesses) failRenew(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renewErr = err
}

func (f *fakeProcesses) Register(q query.Q, h string, _ time.Duration) error {
	f.mu.Lock()
	hook := f.onRegister
	f.mu.Unlock()
	if hook != nil {
		if err := hook(q); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[h] = true
	return nil
}

func (f *fakeProcesses) Renew(q query.Q, h string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	hook := f.onRenew
	f.mu.Unlock()
	if hook != nil {
		if err := hook(q); err != nil {
			return false, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renews++
	if f.renewErr != nil {
		return false, f.renewErr
	}
	return f.rows[h], nil
}

func (f *fakeProcesses) Owned(_ query.Q, h string) ([]kernel.LeaseRef, error) {
	return f.leases.owned(h), nil
}

func (f *fakeProcesses) Let(_ query.Q, ref kernel.LeaseRef, h string) (bool, error) {
	return f.leases.let(ref, h), nil
}

func (f *fakeProcesses) Live(query.Q) ([]string, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for h, ok := range f.rows {
		if ok {
			out = append(out, h)
		}
	}
	return out, time.Time{}, nil
}

// Peers reports the other alive rows; fake rows never expire by time.
func (f *fakeProcesses) Peers(_ query.Q, me string) ([]string, time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for h, ok := range f.rows {
		if ok && h != me {
			out = append(out, h)
		}
	}
	return out, 0, nil
}

func (f *fakeProcesses) ExpireAllBut(_ query.Q, boot string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for h, ok := range f.rows {
		if ok && !strings.HasPrefix(h, boot) {
			f.rows[h], n = false, n+1
		}
	}
	return n, nil
}

func (f *fakeProcesses) Retire(_ query.Q, h string) error { f.kill(h); return nil }

func (f *fakeProcesses) Delete(_ query.Q, h string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rows, h)
	return nil
}

func (f *fakeProcesses) Purge(query.Q, time.Duration) error { return nil }
