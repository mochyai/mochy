package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/capture/domain"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
)

// maxClientClockSkew bounds how far a client-supplied SentAt timestamp may
// shift event times relative to the server clock so forged or broken device
// clocks cannot bypass consent periods or retention boundaries.
const maxClientClockSkew = 24 * time.Hour

func clockOrWall(clk kernel.Clock) kernel.Clock {
	if clk != nil {
		return clk
	}
	return wallclock.Clock{}
}

// Turn is one sealed client turn. SentAt is the client's clock when it sent
// the turn; it estimates the device clock offset so capture times can be
// compared with the server-side consent ledger. Stored times stay as
// captured.
type Turn struct {
	domain.Bundle
	SentAt  time.Time   `json:"sent_at"`
	Summary TurnSummary `json:"summary"`
}

// TurnSummary is what the client says the turn was about.
type TurnSummary struct {
	Title   string `json:"title"`
	Preview string `json:"preview"`
	Model   string `json:"model"`
}

// UploadResult settles the turn: every event was stored or refused for good,
// counted by domain.Reject* reason.
type UploadResult struct {
	Accepted int            `json:"accepted"`
	Rejected map[string]int `json:"rejected,omitempty"`
}

// ErrInvalidTurn is a turn that never will be stored: its schema is not
// this one or it has no event. The unavailable errors mean retry the same
// turn; each says what is down.
var (
	ErrInvalidTurn          = errors.New("invalid recording turn")
	ErrConsentUnavailable   = errors.New("consent history unavailable; retry turn")
	ErrOwnershipUnavailable = errors.New("ownership check unavailable; retry turn")
	ErrStoreUnavailable     = errors.New("recording storage unavailable; retry turn")
)

// UploadTurn stores a client turn as one recording, for every signed-in
// user.
type UploadTurn struct {
	Store     RecordingStore
	Consent   ConsentRepo
	Trees     TreeOwner
	Clock     kernel.Clock
	Retention time.Duration
}

// Do judges each event by its capture time rather than the current switch:
// a turn captured before the owner turned the switch off still uploads
// afterwards. A problem with one event is permanent for that event only,
// so it is counted and the rest is stored. The recording id derives from
// the owner and the turn id (domain.ParseTurnID's form), so a retried turn
// replaces itself.
func (u UploadTurn) Do(ctx context.Context, p kernel.Principal, turnID string, t Turn) (UploadResult, error) {
	received := clockOrWall(u.Clock).Now().UTC()
	if t.SchemaVersion != domain.SchemaVersion || len(t.Events) == 0 {
		return UploadResult{}, ErrInvalidTurn
	}
	ledger, _, err := u.Consent.Get(ctx, p.Owner)
	if err != nil {
		return UploadResult{}, fmt.Errorf("%w: %w", ErrConsentUnavailable, err)
	}
	var skew time.Duration
	if !t.SentAt.IsZero() {
		skew = received.Sub(t.SentAt)
		if skew > maxClientClockSkew {
			skew = maxClientClockSkew
		} else if skew < -maxClientClockSkew {
			skew = -maxClientClockSkew
		}
	}
	result := UploadResult{Rejected: map[string]int{}}
	accepted := make([]domain.Event, 0, len(t.Events))
	reads := domain.SessionReads(t.Events)
	for _, e := range t.Events {
		if reason := domain.RejectReason(e, reads, ledger, skew); reason != "" {
			result.Rejected[reason]++
			continue
		}
		accepted = append(accepted, e)
	}
	if accepted, err = u.keepOwned(ctx, p.Owner, accepted, &result); err != nil {
		return UploadResult{}, fmt.Errorf("%w: %w", ErrOwnershipUnavailable, err)
	}
	if len(accepted) == 0 {
		return result, nil
	}
	id := "client:" + string(p.Owner) + ":" + turnID
	for i := range accepted {
		e := &accepted[i]
		e.UserID, e.Source, e.RecordingID = string(p.Owner), domain.SourceClient, id
		stamp(e, received)
	}
	c := domain.Summarize(id, domain.SourceClient, accepted)
	c.StartedAt = c.StartedAt.Add(skew).UTC() // on the server clock
	if c.StartedAt.After(received) {
		c.StartedAt = received
	}
	if c.StartedAt.Before(received.Add(-u.Retention)) {
		result.Rejected[domain.RejectExpired] = len(accepted)
		return result, nil
	}
	for _, reason := range slices.Sorted(maps.Keys(result.Rejected)) {
		if reason == domain.RejectOutsideConsent {
			c.MarkIncomplete(domain.IncompleteOutsideConsent)
		} else {
			c.MarkIncomplete(domain.IncompleteRejected)
		}
	}
	c.Title, c.Preview, c.Model = domain.RedactPreview(t.Summary.Title), domain.RedactPreview(t.Summary.Preview), t.Summary.Model
	redacted := domain.RedactEvents(accepted)
	if err := u.Store.Put(ctx, c, redacted); err != nil {
		return UploadResult{}, fmt.Errorf("%w: %w", ErrStoreUnavailable, err)
	}
	result.Accepted = len(accepted)
	return result, nil
}

// keepOwned drops the events that name a tree the caller does not own;
// events without a thread stay. Each distinct tree is read once.
func (u UploadTurn) keepOwned(ctx context.Context, owner kernel.OwnerID, events []domain.Event, result *UploadResult) ([]domain.Event, error) {
	owned := map[string]bool{}
	for _, e := range events {
		if e.ThreadID != "" {
			owned[e.ThreadID] = false
		}
	}
	for id := range owned {
		tree, err := kernel.ParseID[kernel.TreeID](id)
		if err != nil {
			continue // no tree has this id
		}
		o, err := u.Trees.TreeOwner(ctx, tree)
		if errors.Is(err, convdomain.ErrTreeNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		owned[id] = o == owner
	}
	kept := events[:0]
	for _, e := range events {
		if e.ThreadID != "" && !owned[e.ThreadID] {
			result.Rejected[domain.RejectNotOwned]++
			continue
		}
		kept = append(kept, e)
	}
	return kept, nil
}

// stamp sets the server-side fields of an event about to be stored.
func stamp(e *domain.Event, received time.Time) {
	if e.ID == "" {
		e.ID = kernel.NewUUID()
	}
	e.ReceivedAt = received
}
