package app_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	pushapp "github.com/mochyai/mochy/internal/push/app"
	"github.com/mochyai/mochy/internal/push/domain"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type fakeStore struct {
	mu         sync.Mutex
	devices    map[string]domain.DeviceRegistration
	activities map[string]domain.BranchActivityRegistration
	onRevoke   chan string
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		devices:    map[string]domain.DeviceRegistration{},
		activities: map[string]domain.BranchActivityRegistration{},
	}
}

func devKey(o kernel.OwnerID, d domain.DeviceID) string { return string(o) + ":" + string(d) }
func actKey(o kernel.OwnerID, b kernel.BranchID, d domain.DeviceID) string {
	return string(o) + ":" + string(b) + ":" + string(d)
}

func (f *fakeStore) UpsertDevice(_ context.Context, reg domain.DeviceRegistration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.devices[devKey(reg.Owner, reg.DeviceID)] = reg
	return nil
}

func (f *fakeStore) DeleteDevice(_ context.Context, owner kernel.OwnerID, deviceID domain.DeviceID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.devices, devKey(owner, deviceID))
	for k, a := range f.activities {
		if a.Owner == owner && a.DeviceID == deviceID {
			delete(f.activities, k)
		}
	}
	return nil
}

func (f *fakeStore) DeleteDeviceIfToken(_ context.Context, owner kernel.OwnerID, deviceID domain.DeviceID, token domain.DeviceToken) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := devKey(owner, deviceID)
	if cur, ok := f.devices[k]; ok && cur.DeviceToken == token {
		delete(f.devices, k)
	}
	return nil
}

func (f *fakeStore) DeleteBySession(_ context.Context, sessionID string) error {
	f.mu.Lock()
	for k, d := range f.devices {
		if d.SessionID == sessionID {
			delete(f.devices, k)
		}
	}
	for k, a := range f.activities {
		if a.SessionID == sessionID {
			delete(f.activities, k)
		}
	}
	ch := f.onRevoke
	f.mu.Unlock()
	if ch != nil {
		ch <- sessionID
	}
	return nil
}

func (f *fakeStore) ListByOwner(_ context.Context, owner kernel.OwnerID) ([]domain.DeviceRegistration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.DeviceRegistration
	for _, d := range f.devices {
		if d.Owner == owner {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeStore) UpsertBranchActivity(_ context.Context, reg domain.BranchActivityRegistration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activities[actKey(reg.Owner, reg.Branch, reg.DeviceID)] = reg
	return nil
}

func (f *fakeStore) ListBranchActivities(_ context.Context, owner kernel.OwnerID, branch kernel.BranchID) ([]domain.BranchActivityRegistration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.BranchActivityRegistration
	for _, a := range f.activities {
		if a.Owner == owner && a.Branch == branch {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeStore) DeleteBranchActivity(_ context.Context, owner kernel.OwnerID, branch kernel.BranchID, deviceID domain.DeviceID, token domain.DeviceToken) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := actKey(owner, branch, deviceID)
	if cur, ok := f.activities[k]; ok && cur.ActivityToken == token {
		delete(f.activities, k)
	}
	return nil
}

func (f *fakeStore) HasTargetsIn(_ context.Context, _ store.Tx, owner kernel.OwnerID, branch kernel.BranchID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range f.devices {
		if d.Owner == owner {
			return true, nil
		}
	}
	for _, a := range f.activities {
		if a.Owner == owner && a.Branch == branch {
			return true, nil
		}
	}
	return false, nil
}

type fakeSender struct {
	mu         sync.Mutex
	alerts     []domain.AlertMessage
	activities []domain.LiveActivityMessage
	alertErr   map[domain.DeviceToken]error
	actErr     map[domain.DeviceToken]error
}

func (s *fakeSender) SendAlert(_ context.Context, msg domain.AlertMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alerts = append(s.alerts, msg)
	return s.alertErr[msg.DeviceToken]
}

func (s *fakeSender) SendLiveActivity(_ context.Context, msg domain.LiveActivityMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activities = append(s.activities, msg)
	return s.actErr[msg.ActivityToken]
}

type fakeHints struct {
	ch chan store.Hint
}

func (h *fakeHints) Publish(store.Tx, string, []byte) error { return nil }
func (h *fakeHints) Subscribe(ctx context.Context, _ ...string) <-chan store.Hint {
	out := make(chan store.Hint)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case v, ok := <-h.ch:
				if !ok {
					return
				}
				select {
				case out <- v:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out
}

func TestDeliverPrunesInvalidAndEndsLiveActivity(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	st := newFakeStore()
	goodTok := domain.DeviceToken(strings.Repeat("11", 32))
	staleTok := domain.DeviceToken(strings.Repeat("22", 32))
	actTok := domain.DeviceToken(strings.Repeat("33", 32))

	sender := &fakeSender{
		alertErr: map[domain.DeviceToken]error{staleTok: domain.ErrTokenInvalid},
		actErr:   map[domain.DeviceToken]error{},
	}
	svc := pushapp.New(pushapp.Deps{Store: st, Sender: sender, Clock: clk})
	owner := kernel.OwnerID("o1")

	if err := svc.RegisterDevice(t.Context(), owner, "s1", "dev-good", "ios", "production", string(goodTok)); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterDevice(t.Context(), owner, "s1", "dev-stale", "ios", "sandbox", string(staleTok)); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterBranchActivity(t.Context(), owner, "s1", "br-1", "dev-good", "production", string(actTok)); err != nil {
		t.Fatal(err)
	}

	payload, _ := json.Marshal(map[string]any{
		"owner": "o1", "branch": "br-1", "run": "r1", "kind": domain.KindRunSucceeded, "started_at": clk.Now().Add(-time.Minute).Unix(),
	})
	out := svc.Deliver(t.Context(), workapp.AttemptInput{Payload: payload})
	if out.Kind != workdomain.OutcomeSucceeded {
		t.Fatalf("Deliver outcome = %+v, want succeeded", out)
	}
	if len(sender.alerts) != 2 || len(sender.activities) != 1 || sender.activities[0].Event != "end" {
		t.Fatalf("sent alerts=%d activities=%+v", len(sender.alerts), sender.activities)
	}
	if sender.alerts[0].Body != "已完成" {
		t.Fatalf("alert body = %q, want 已完成", sender.alerts[0].Body)
	}
	act := sender.activities[0]
	if act.Phase != domain.PhaseSucceeded || act.StatusText != "已完成" || act.HasPendingQuestion ||
		act.StartedAt != clk.Now().Add(-time.Minute).Unix() || act.UpdatedAt != clk.Now().Unix() {
		t.Fatalf("live activity = %+v", act)
	}
	devs, _ := st.ListByOwner(t.Context(), "o1")
	if len(devs) != 1 || devs[0].DeviceID != "dev-good" {
		t.Fatalf("remaining devices = %+v, want only dev-good", devs)
	}
	acts, _ := st.ListBranchActivities(t.Context(), "o1", "br-1")
	if len(acts) != 0 {
		t.Fatalf("ended live activity still stored: %+v", acts)
	}
}

func TestDeliverQuestionPendingAndFailureReasons(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	st := newFakeStore()
	devTok := domain.DeviceToken(strings.Repeat("66", 32))
	actTok := domain.DeviceToken(strings.Repeat("77", 32))
	sender := &fakeSender{}
	svc := pushapp.New(pushapp.Deps{Store: st, Sender: sender, Clock: clk})
	owner := kernel.OwnerID("o1")

	if err := svc.RegisterDevice(t.Context(), owner, "s1", "dev-1", "ios", "production", string(devTok)); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterBranchActivity(t.Context(), owner, "s1", "br-1", "dev-1", "production", string(actTok)); err != nil {
		t.Fatal(err)
	}

	// Question pending sends alert + live-activity update and keeps activity registered.
	qPayload, _ := json.Marshal(map[string]any{
		"owner": "o1", "branch": "br-1", "run": "r1",
		"kind": domain.KindQuestionPending, "summary": "是否继续部署？", "started_at": clk.Now().Add(-10 * time.Second).Unix(),
	})
	if out := svc.Deliver(t.Context(), workapp.AttemptInput{Payload: qPayload}); out.Kind != workdomain.OutcomeSucceeded {
		t.Fatalf("question Deliver = %+v", out)
	}
	if len(sender.alerts) != 1 || sender.alerts[0].Body != "是否继续部署？" {
		t.Fatalf("question alert = %+v", sender.alerts)
	}
	if len(sender.activities) != 1 {
		t.Fatalf("question activities = %+v", sender.activities)
	}
	la := sender.activities[0]
	if la.Event != "update" || la.Phase != domain.PhaseWaitingQuestion || !la.HasPendingQuestion || la.StatusText != "是否继续部署？" {
		t.Fatalf("question live activity = %+v", la)
	}
	if acts, _ := st.ListBranchActivities(t.Context(), owner, "br-1"); len(acts) != 1 {
		t.Fatalf("activity token deleted on update event: %+v", acts)
	}

	// Failure includes Chinese prefix + error reason.
	fPayload, _ := json.Marshal(map[string]any{
		"owner": "o1", "branch": "br-1", "run": "r1",
		"kind": domain.KindRunFailed, "summary": "upstream timeout",
	})
	if out := svc.Deliver(t.Context(), workapp.AttemptInput{Payload: fPayload}); out.Kind != workdomain.OutcomeSucceeded {
		t.Fatalf("failed Deliver = %+v", out)
	}
	if got := sender.alerts[1].Body; got != "运行失败：upstream timeout" {
		t.Fatalf("failed alert body = %q", got)
	}
	if got := sender.activities[1]; got.Event != "end" || got.Phase != domain.PhaseFailed || got.HasPendingQuestion || got.StatusText != "运行失败：upstream timeout" {
		t.Fatalf("failed live activity = %+v", got)
	}
}

func TestOnQuestionOpenedEnqueuesDedupedWork(t *testing.T) {
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, db store.DB) {
		clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
		wstore := workdata.New(db, workdata.Options{Kinds: func(workdomain.KindName) (workdomain.KindSpec, error) {
			return workdomain.KindSpec{
				MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
				Backoff:  workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
				FenceKey: func(id workdomain.ItemID, _ []byte) string { return "item:" + string(id) },
			}, nil
		}})
		queue := workapp.NewQueue(wstore, clk)
		st := newFakeStore()
		svc := pushapp.New(pushapp.Deps{Store: st, Sender: &fakeSender{}, Work: queue, Clock: clk})

		owner := kernel.OwnerID("o1")
		p := inboxdomain.NewPresence(inboxdomain.PresenceKey{Owner: owner, RootRun: "r-root"})
		q, _, err := inboxdomain.Ask("q-1", inboxdomain.AskSpec{
			Owner: owner, Branch: "b-sub", RootBranch: "b-root", Run: "r-sub", RootRun: "r-root",
			ToolCallID: "tc-1", Policy: inboxdomain.AwayPolicy{AwayTimeout: time.Minute},
			Intent: inboxdomain.AskIntent{
				Kind: inboxdomain.KindQuestion,
				Prompts: []inboxdomain.Prompt{{
					Text: "选择哪个环境？",
					Options: []inboxdomain.Option{
						{Label: "Staging"},
						{Label: "Prod"},
					},
				}},
			},
		}, p, clk.Now())
		if err != nil {
			t.Fatal(err)
		}

		// Without registered targets, OnQuestionOpened enqueues nothing.
		if err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			return svc.OnQuestionOpened(ctx, tx, q)
		}); err != nil {
			t.Fatal(err)
		}
		var live []workapp.LiveItem
		if err := db.Read(t.Context(), func(ctx context.Context, sn store.Snapshot) error {
			var rerr error
			live, rerr = wstore.LiveAt(ctx, sn, pushapp.KindDeliver, "")
			return rerr
		}); err != nil || len(live) != 0 {
			t.Fatalf("live items without targets = %d, err=%v", len(live), err)
		}

		// Register a target and call OnQuestionOpened twice: deduped to one work item.
		if err := svc.RegisterDevice(t.Context(), owner, "s1", "d1", "ios", "production", strings.Repeat("88", 32)); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
				return svc.OnQuestionOpened(ctx, tx, q)
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Read(t.Context(), func(ctx context.Context, sn store.Snapshot) error {
			var rerr error
			live, rerr = wstore.LiveAt(ctx, sn, pushapp.KindDeliver, "")
			return rerr
		}); err != nil {
			t.Fatal(err)
		}
		if len(live) != 1 {
			t.Fatalf("live push items = %d, want 1", len(live))
		}
		var got struct {
			Owner     kernel.OwnerID          `json:"owner"`
			Branch    kernel.BranchID         `json:"branch"`
			Run       kernel.RunID            `json:"run"`
			Kind      domain.NotificationKind `json:"kind"`
			Summary   string                  `json:"summary"`
			StartedAt int64                   `json:"started_at"`
		}
		if err := json.Unmarshal(live[0].Payload, &got); err != nil {
			t.Fatal(err)
		}
		if got.Owner != owner || got.Branch != "b-root" || got.Run != "r-root" ||
			got.Kind != domain.KindQuestionPending || got.Summary != "选择哪个环境？" || got.StartedAt != clk.Now().Unix() {
			t.Fatalf("enqueued question payload = %+v", got)
		}
	})
}

func TestDeliverRetriesOnTransientFailure(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	st := newFakeStore()
	tok := domain.DeviceToken(strings.Repeat("44", 32))
	sender := &fakeSender{alertErr: map[domain.DeviceToken]error{tok: domain.ErrRetryable}}
	svc := pushapp.New(pushapp.Deps{Store: st, Sender: sender, Clock: clk})

	if err := svc.RegisterDevice(t.Context(), "o1", "", "d1", "ios", "production", string(tok)); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"owner": "o1", "branch": "br-1", "run": "r1", "kind": domain.KindRunFailed,
	})
	out := svc.Deliver(t.Context(), workapp.AttemptInput{Payload: payload})
	if out.Kind != workdomain.OutcomeFailed || !out.Retryable {
		t.Fatalf("Deliver outcome = %+v, want retryable failure", out)
	}
}

func TestOnRunEndedSkipsSubagentHiddenAndNoTargets(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	st := newFakeStore()
	svc := pushapp.New(pushapp.Deps{Store: st, Sender: &fakeSender{}, Clock: clk})

	// Hidden, delegated, or no-target runs return nil without touching Work.
	for _, ev := range []rundomain.RunEnded{
		{Owner: "o1", Branch: "b1", Run: "r1", Kind: rundomain.KindDelegated, Succeeded: true},
		{Owner: "o1", Branch: "b1", Run: "r2", Kind: rundomain.KindUser, Hidden: true, Succeeded: true},
		{Owner: "o1", Branch: "b1", Run: "r3", Kind: rundomain.KindUser, Succeeded: true}, // no registered devices
	} {
		if err := svc.OnRunEnded(t.Context(), nil, ev); err != nil {
			t.Fatalf("OnRunEnded(%+v) = %v", ev, err)
		}
	}
}

func TestWatchRevocationsCleansUpSessionTokens(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	st := newFakeStore()
	st.onRevoke = make(chan string, 1)
	hints := &fakeHints{ch: make(chan store.Hint, 1)}
	svc := pushapp.New(pushapp.Deps{Store: st, Sender: &fakeSender{}, Hints: hints, Clock: clk})

	tok := strings.Repeat("55", 32)
	if err := svc.RegisterDevice(t.Context(), "o1", "sid-gone", "d1", "ios", "production", tok); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterDevice(t.Context(), "o1", "sid-keep", "d2", "ios", "production", tok); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.WatchRevocations(ctx)
	}()

	hints.ch <- store.Hint{Topic: identity.RevokedHint, Payload: []byte("sid-gone")}
	select {
	case sid := <-st.onRevoke:
		if sid != "sid-gone" {
			t.Fatalf("revoked sid = %q, want sid-gone", sid)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for revocation cleanup")
	}
	devs, _ := st.ListByOwner(t.Context(), "o1")
	if len(devs) != 1 || devs[0].DeviceID != "d2" {
		t.Fatalf("remaining devices = %+v, want only d2", devs)
	}
	cancel()
	<-done
}
