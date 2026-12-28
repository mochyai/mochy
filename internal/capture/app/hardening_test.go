package app_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/capture/app"
	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type captureSink struct {
	app.RecordingStore
	gotCapture domain.Capture
	gotEvents  []domain.Event
	swept      time.Time
}

func (s *captureSink) Put(_ context.Context, c domain.Capture, events []domain.Event) error {
	s.gotCapture = c
	s.gotEvents = events
	return nil
}

func (s *captureSink) Sweep(_ context.Context, cutoff time.Time) error {
	s.swept = cutoff
	return nil
}

type fixedLedger struct {
	app.ConsentRepo
	ledger domain.ConsentLedger
}

func (f fixedLedger) Get(_ context.Context, _ kernel.OwnerID) (domain.ConsentLedger, app.Version, error) {
	return f.ledger, 1, nil
}

type ownTree struct{ owner kernel.OwnerID }

func (o ownTree) TreeOwner(_ context.Context, _ kernel.TreeID) (kernel.OwnerID, error) {
	return o.owner, nil
}

func TestUploadTurnClampsSentAtSkewAndRedactsPayload(t *testing.T) {
	owner := kernel.OwnerID("u1")
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	clk := logicalclock.New(now)

	// Owner opted in only on 2026-11-10 11:00:00Z.
	ledger := domain.NewConsentLedger(owner)
	ledger.OptIn(now.Add(-time.Hour))

	sink := &captureSink{}
	u := app.UploadTurn{
		Store:     sink,
		Consent:   fixedLedger{ledger: ledger},
		Trees:     ownTree{owner: owner},
		Clock:     clk,
		Retention: 30 * 24 * time.Hour,
	}

	// Forged SentAt 10 years in the past trying to shift a 2016 event into the
	// 2026 consent window: skew must be clamped to +24h so the event is rejected.
	res, err := u.Do(t.Context(), kernel.Principal{Owner: owner}, "00000000-0000-0000-0000-000000000001", app.Turn{
		SentAt: now.Add(-10 * 365 * 24 * time.Hour),
		Bundle: domain.Bundle{
			SchemaVersion: domain.SchemaVersion,
			Events: []domain.Event{{
				Identity: domain.Identity{ThreadID: "t1"},
				Kind:     domain.KindUIAction,
				At:       now.Add(-10 * 365 * 24 * time.Hour),
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 0 || res.Rejected[domain.RejectOutsideConsent] != 1 {
		t.Fatalf("extreme SentAt skew was not clamped: %+v", res)
	}

	// Valid consented turn carrying secrets in Body, Meta, and Summary must be
	// redacted before persistence.
	res, err = u.Do(t.Context(), kernel.Principal{Owner: owner}, "00000000-0000-0000-0000-000000000002", app.Turn{
		SentAt: now,
		Summary: app.TurnSummary{
			Title:   "Using Bearer secret-header-token-1234567890",
			Preview: "key=sk-proj-secretpreview1234567890",
			Model:   "m1",
		},
		Bundle: domain.Bundle{
			SchemaVersion: domain.SchemaVersion,
			Events: []domain.Event{{
				Identity: domain.Identity{ThreadID: "t1"},
				Kind:     domain.KindUIAction,
				At:       now.Add(-5 * time.Minute),
				Body:     []byte("Authorization: Bearer secret-body-token-9876543210"),
				Meta:     json.RawMessage(`{"Authorization":"Bearer meta-token-1234567890123456"}`),
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 1 {
		t.Fatalf("accepted = %d, want 1 (%+v)", res.Accepted, res)
	}
	if strings.Contains(sink.gotCapture.Title, "secret-header-token") || strings.Contains(sink.gotCapture.Preview, "secretpreview") {
		t.Fatalf("summary leaked secret: %+v", sink.gotCapture)
	}
	if strings.Contains(string(sink.gotEvents[0].Body), "secret-body-token") || strings.Contains(string(sink.gotEvents[0].Meta), "meta-token") {
		t.Fatalf("event leaked secret: body=%q meta=%s", sink.gotEvents[0].Body, sink.gotEvents[0].Meta)
	}
}

func TestCaptureGuardsNilClock(t *testing.T) {
	sink := &captureSink{}
	ret := app.Retention{Store: sink, Keep: time.Hour}
	if err := ret.Sweep(t.Context()); err != nil {
		t.Fatalf("Retention.Sweep with nil clock = %v", err)
	}
	if sink.swept.IsZero() {
		t.Fatal("Retention.Sweep with nil clock did not pass a cutoff")
	}

	cache := app.NewConsentCache(optedIn{}, noHints{}, nil)
	rec := app.NewRecorder(sink, optedIn{}, cache, nil)
	if err := rec.Close(); err != nil {
		t.Fatalf("Recorder.Close with nil clock = %v", err)
	}

	u := app.UploadTurn{Store: sink, Consent: optedIn{}, Trees: ownTree{owner: "u1"}, Retention: time.Hour}
	if _, err := u.Do(t.Context(), kernel.Principal{Owner: "u1"}, "00000000-0000-0000-0000-000000000003", app.Turn{}); err != app.ErrInvalidTurn {
		t.Fatalf("UploadTurn.Do with nil clock = %v, want ErrInvalidTurn", err)
	}
}
