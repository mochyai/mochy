package domain

import "time"

// ClaimableView is the inline projection of an Item used only to pick
// candidates: due Scheduled items, and Running items whose lease the data
// layer judged expired by FenceKey. A real claim still goes through the
// item's version CAS and Leases.Acquire, so a stale view is harmless.
type ClaimableView struct {
	ID        ItemID
	Kind      KindName
	State     ItemState
	Due       time.Time
	FenceKey  string
	StartedAt time.Time
}

// ClaimableOf projects it; ok is false for states that are never claimed.
func ClaimableOf(it *Item) (ClaimableView, bool) {
	s := it.s
	if s.State != Scheduled && s.State != Running {
		return ClaimableView{}, false
	}
	var startedAt time.Time
	if s.Attempt != nil {
		startedAt = s.Attempt.StartedAt
	}
	return ClaimableView{ID: s.ID, Kind: s.Kind, State: s.State, Due: s.Due, FenceKey: s.FenceKey, StartedAt: startedAt}, true
}

// TakeOver reports a takeover candidate rather than a first claim.
func (v ClaimableView) TakeOver() bool { return v.State == Running }
