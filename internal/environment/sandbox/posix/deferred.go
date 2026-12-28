package posix

import (
	"sync"

	"github.com/mochyai/mochy/internal/execenv"
)

// DeferredQueue stores process keys queued for release per world ID until the
// world wakes. The zero value is ready for use.
type DeferredQueue struct {
	mu      sync.Mutex
	byWorld map[string]map[execenv.StartKey]struct{}
}

// Record enqueues key for worldID.
func (q *DeferredQueue) Record(worldID string, key execenv.StartKey) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.byWorld == nil {
		q.byWorld = map[string]map[execenv.StartKey]struct{}{}
	}
	set := q.byWorld[worldID]
	if set == nil {
		set = map[execenv.StartKey]struct{}{}
		q.byWorld[worldID] = set
	}
	set[key] = struct{}{}
}

// Take atomically removes and returns all deferred keys for worldID.
func (q *DeferredQueue) Take(worldID string) []execenv.StartKey {
	q.mu.Lock()
	defer q.mu.Unlock()
	set := q.byWorld[worldID]
	if len(set) == 0 {
		return nil
	}
	keys := make([]execenv.StartKey, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	delete(q.byWorld, worldID)
	return keys
}

// Forget drops any queued keys for a destroyed world.
func (q *DeferredQueue) Forget(worldID string) {
	q.mu.Lock()
	delete(q.byWorld, worldID)
	q.mu.Unlock()
}
