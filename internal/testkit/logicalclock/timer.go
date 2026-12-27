package logicalclock

import "time"

type timerState int

const (
	statePending timerState = iota
	stateFired              // value sent on ch, maybe not received yet
	stateStopped
)

// timer state is guarded by its clock's mu.
type timer struct {
	c        *Clock
	ch       chan time.Time // capacity 1, so firing never blocks the clock
	deadline time.Time
	order    uint64
	state    timerState
}

func (t *timer) before(o *timer) bool {
	if !t.deadline.Equal(o.deadline) {
		return t.deadline.Before(o.deadline)
	}
	return t.order < o.order
}

func (t *timer) fire(v time.Time) {
	t.state = stateFired
	t.ch <- v
}

func (t *timer) C() <-chan time.Time { return t.ch }

// Stop drops a fired but unreceived value, matching synchronous Go timers.
func (t *timer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	switch t.state {
	case statePending:
		t.c.remove(t)
		t.state = stateStopped
		return true
	case stateFired:
		t.state = stateStopped
		select {
		case <-t.ch:
			return true
		default:
			return false
		}
	}
	return false
}
