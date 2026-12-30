package app

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// fakeRoutes serves RouteSource from snapshots, so each Load is a fresh copy
// as a store read would be; the branch chain and health come from states.
type fakeRoutes struct {
	mu     sync.Mutex
	model  domain.CatalogModelSnapshot
	chans  map[domain.ChannelID]domain.ChannelSnapshot
	order  []domain.ChannelID
	states *fakeStates
	manual bool
	policy *domain.RoutingPolicy
	loads  int
}

func (f *fakeRoutes) Load(_ context.Context, owner kernel.OwnerID, id domain.ModelID, branch kernel.BranchID) (control.RouteInputs, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loads++
	if f.model.ID != id || !f.model.Scope.VisibleTo(owner) {
		return RouteInputs{}, ErrNotFound
	}
	policy := domain.DefaultRoutingPolicy()
	if f.policy != nil {
		policy = *f.policy
	}
	in := RouteInputs{Model: domain.RestoreCatalogModel(f.model), Channels: map[domain.ChannelID]*domain.Channel{},
		Order: slices.Clone(f.order), Manual: f.manual, RoutingPolicy: policy}
	for id, s := range f.chans {
		in.Channels[id] = domain.RestoreChannel(s)
	}
	if branch != "" {
		in.Route = f.states.route(branch)
	}
	in.Failures = f.states.healthFor(owner)
	return in, nil
}

func (f *fakeRoutes) setState(ch domain.ChannelID, s domain.ChannelState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.chans[ch]
	c.State = s
	f.chans[ch] = c
}

// fakeStates is the branch chains and channel health; marks logs each
// health write and saves counts the route writes. Its switch-nows go to
// every Switches subscriber, as the store's Hints go to every process:
// routers sharing one fakeStates are processes sharing a store.
type fakeStates struct {
	mu        sync.Mutex
	routes    map[kernel.BranchID]domain.RouteState
	failures  map[kernel.OwnerID]map[string]time.Time // "" is SystemScope
	healed    map[kernel.OwnerID]map[string]time.Time // "" is SystemScope
	marks     []string
	saves     int
	saved     []string // channel/spent of each route written
	manual    bool
	fail      error
	onSave    func(domain.RouteState)
	published []SwitchHint
	subs      []chan SwitchHint
}

func newFakeStates() *fakeStates {
	return &fakeStates{
		routes:   map[kernel.BranchID]domain.RouteState{},
		failures: map[kernel.OwnerID]map[string]time.Time{},
		healed:   map[kernel.OwnerID]map[string]time.Time{},
	}
}

func (f *fakeStates) seedFailure(scope domain.Scope, key string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := scope.Owner()
	if f.failures[o] == nil {
		f.failures[o] = map[string]time.Time{}
	}
	f.failures[o][key] = at
	if m := f.healed[o]; m != nil {
		delete(m, key)
	}
}

func (f *fakeStates) clearFailure(scope domain.Scope, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := scope.Owner()
	if m := f.failures[o]; m != nil {
		delete(m, key)
	}
	if m := f.healed[o]; m != nil {
		delete(m, key)
	}
}

func (f *fakeStates) route(b kernel.BranchID) *domain.RouteState {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.routes[b]
	if !ok {
		return nil
	}
	s.Failed = slices.Clone(s.Failed)
	if s.Inner != nil {
		in := *s.Inner
		in.Failed = slices.Clone(in.Failed)
		s.Inner = &in
	}
	return &s
}

func (f *fakeStates) failing() map[string]time.Time {
	return f.failingFor(owner)
}

func (f *fakeStates) failingFor(caller kernel.OwnerID) map[string]time.Time {
	out := map[string]time.Time{}
	for e, at := range f.healthFor(caller) {
		if old, ok := out[e.Key]; !ok || at.After(old) {
			out[e.Key] = at
		}
	}
	return out
}

func (f *fakeStates) healthFor(caller kernel.OwnerID) domain.HealthMap {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out domain.HealthMap
	for k, at := range f.failures[""] {
		out.Set(domain.SystemScope(), k, at)
	}
	if caller != "" {
		sc := domain.OwnerScope(caller)
		for k, at := range f.failures[caller] {
			out.Set(sc, k, at)
		}
	}
	return out
}

func (f *fakeStates) Route(_ context.Context, _ kernel.OwnerID, b kernel.BranchID) (*domain.RouteState, bool, error) {
	f.mu.Lock()
	manual := f.manual
	f.mu.Unlock()
	return f.route(b), manual, nil
}

func (f *fakeStates) RouteIn(ctx context.Context, _ store.Tx, owner kernel.OwnerID, b kernel.BranchID) (*domain.RouteState, bool, error) {
	return f.Route(ctx, owner, b)
}

func (f *fakeStates) SaveRoute(_ context.Context, _ kernel.OwnerID, b kernel.BranchID, s domain.RouteState,
	_ *kernel.LeaseRef) error {
	f.mu.Lock()
	f.saves++
	if f.fail != nil {
		err := f.fail
		f.mu.Unlock()
		return err
	}
	s.Failed = slices.Clone(s.Failed)
	f.routes[b] = s
	f.saved = append(f.saved, fmt.Sprintf("%s/%d", s.Channel.ID, len(s.Failed)))
	cb := f.onSave
	f.mu.Unlock()
	if cb != nil {
		cb(s)
	}
	return nil
}

func (f *fakeStates) SaveRouteIn(ctx context.Context, _ store.Tx, owner kernel.OwnerID, b kernel.BranchID, s domain.RouteState) error {
	return f.SaveRoute(ctx, owner, b, s, nil)
}

func (f *fakeStates) ForgetBranchesIn(_ context.Context, _ store.Tx, bs []kernel.BranchID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, b := range bs {
		delete(f.routes, b)
	}
	return nil
}

func (f *fakeStates) savedLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.saved)
}

func (f *fakeStates) MarkFailed(_ context.Context, scope domain.Scope, key string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := scope.Owner()
	if h, ok := f.healed[o][key]; ok && !at.After(h) {
		f.marks = append(f.marks, "failed "+key)
		return nil
	}
	if f.failures[o] == nil {
		f.failures[o] = map[string]time.Time{}
	}
	if old, ok := f.failures[o][key]; !ok || at.After(old) {
		f.failures[o][key] = at
		if m := f.healed[o]; m != nil {
			delete(m, key)
		}
	}
	f.marks = append(f.marks, "failed "+key)
	return nil
}

func (f *fakeStates) MarkServed(_ context.Context, scope domain.Scope, key string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := scope.Owner()
	old, hasFail := f.failures[o][key]
	prevHeal, hasHeal := f.healed[o][key]
	if hasFail {
		if old.After(at) {
			f.marks = append(f.marks, "served "+key)
			return nil
		}
		delete(f.failures[o], key)
	} else if !hasHeal {
		f.marks = append(f.marks, "served "+key)
		return nil
	}
	if f.healed[o] == nil {
		f.healed[o] = map[string]time.Time{}
	}
	if !hasHeal || at.After(prevHeal) {
		f.healed[o][key] = at
	}
	f.marks = append(f.marks, "served "+key)
	return nil
}

func (f *fakeStates) PublishSwitch(_ context.Context, s SwitchHint) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.published = append(f.published, s)
	for _, ch := range f.subs {
		ch <- s
	}
	return nil
}

func (f *fakeStates) Switches(ctx context.Context) <-chan SwitchHint {
	ch := make(chan SwitchHint, 8)
	f.mu.Lock()
	f.subs = append(f.subs, ch)
	f.mu.Unlock()
	go func() {
		<-ctx.Done()
		f.mu.Lock()
		defer f.mu.Unlock()
		i := slices.Index(f.subs, ch)
		f.subs = slices.Delete(f.subs, i, i+1)
		close(ch)
	}()
	return ch
}

func (f *fakeStates) publishedLog() []SwitchHint {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.published)
}

func (f *fakeStates) markLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.marks)
}

// reply is one scripted upstream answer for a channel.
type reply struct {
	status  int
	body    []string // chunks
	tailErr error    // error after the chunks
	sendErr error    // Send fails instead
	hang    bool     // Send holds until the request's context ends
	// retryAfter is sent as the Retry-After header.
	retryAfter string
}

// midStream is n replies that fail after one chunk.
func midStream(n int) []reply {
	out := make([]reply, n)
	for i := range out {
		out[i] = reply{status: 200, body: []string{"partial"}, tailErr: errFake}
	}
	return out
}

// failing is n replies of status with body.
func failing(n, status int, body string) []reply {
	out := make([]reply, n)
	for i := range out {
		out[i] = reply{status: status, body: []string{body}}
	}
	return out
}

// fakeSender answers by channel id; unscripted channels answer 200 "ok".
type fakeSender struct {
	mu      sync.Mutex
	script  map[string][]reply
	notOK   map[egress.Location]bool
	sent    []egress.Request
	readies int
	onSend  func() // runs before each reply
	onReady func() // runs in each Ready of a machine target
	// hung hears the channel of each request that hangs.
	hung chan string
}

func (f *fakeSender) Ready(_ context.Context, t egress.Target) egress.Readiness {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readies++
	if f.onReady != nil && t.Location == egress.LocationMachine {
		f.onReady()
	}
	if f.notOK[t.Location] {
		if t.Location == egress.LocationBrowser {
			return egress.Readiness{Reason: egress.ReasonNoBrowserExecutor}
		}
		return egress.Readiness{Reason: egress.ReasonMachineOffline}
	}
	return egress.Readiness{OK: true, Reason: egress.ReasonReady}
}

func (f *fakeSender) Send(ctx context.Context, _ egress.Target, r egress.Request) (*egress.Response, error) {
	f.mu.Lock()
	f.sent = append(f.sent, r)
	rep := reply{status: 200, body: []string{"ok"}}
	if q := f.script[r.Attempt.ChannelID]; len(q) > 0 {
		rep, f.script[r.Attempt.ChannelID] = q[0], q[1:]
	}
	f.mu.Unlock()
	if f.onSend != nil {
		f.onSend()
	}
	if rep.hang {
		egress.ObservationFrom(ctx).RecordWrote(time.Now())
		if f.hung != nil {
			f.hung <- r.Attempt.ChannelID
		}
		<-ctx.Done()
		return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: context.Cause(ctx)}
	}
	if rep.sendErr != nil {
		return nil, rep.sendErr
	}
	body := func(yield func([]byte, error) bool) {
		for _, c := range rep.body {
			if !yield([]byte(c), nil) {
				return
			}
		}
		if rep.tailErr != nil {
			yield(nil, rep.tailErr)
		}
	}
	h := http.Header{}
	if rep.retryAfter != "" {
		h.Set("Retry-After", rep.retryAfter)
	}
	return &egress.Response{Status: rep.status, Header: h, Body: iter.Seq2[[]byte, error](body)}, nil
}

// count is how many requests ch was sent.
func (f *fakeSender) count(ch string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.sent {
		if r.Attempt.ChannelID == ch {
			n++
		}
	}
	return n
}

func (f *fakeSender) channels() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.sent {
		out = append(out, r.Attempt.ChannelID)
	}
	return out
}

// fakeUsage records Begin and Finish in order.
type fakeUsage struct {
	mu       sync.Mutex
	events   []string // "begin:<ch>" / "finish:<ch>:ok|failed|canceled"
	byID     map[kernel.RequestID]string
	beginErr error
	// beginFailures is how many Begins fail with beginErr before they
	// succeed; zero fails every Begin while beginErr is set.
	beginFailures int
	begins        int
	finished      []usagedomain.TokenUsage // the usage of every successful Finish
	failedUsage   []usagedomain.TokenUsage // the usage of every failed Finish
	canceledUsage []usagedomain.TokenUsage // the usage of every cancelled Finish
}

type beginFunc func(context.Context, usageapp.BeginInput) error

func (f beginFunc) Do(ctx context.Context, in usageapp.BeginInput) error { return f(ctx, in) }

type finishFunc func(context.Context, usageapp.FinishInput) error

func (f finishFunc) Do(ctx context.Context, in usageapp.FinishInput) error { return f(ctx, in) }

func (f *fakeUsage) log() UsageLog {
	return UsageLog{Begin: beginFunc(f.begin), Finish: finishFunc(f.finish)}
}

func (f *fakeUsage) begin(_ context.Context, b usageapp.BeginInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.begins++
	if f.beginErr != nil && (f.beginFailures == 0 || f.begins <= f.beginFailures) {
		return f.beginErr
	}
	if f.byID == nil {
		f.byID = map[kernel.RequestID]string{}
	}
	f.byID[b.RequestID] = b.Attribution.ChannelID
	f.events = append(f.events, "begin:"+b.Attribution.ChannelID)
	return nil
}

func (f *fakeUsage) finish(_ context.Context, in usageapp.FinishInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	res := "ok"
	switch {
	case in.Failure != nil && in.Failure.Cancelled:
		res = "canceled"
		f.canceledUsage = append(f.canceledUsage, in.Usage)
	case in.Failure != nil:
		res = "failed"
		f.failedUsage = append(f.failedUsage, in.Usage)
	default:
		f.finished = append(f.finished, in.Usage)
	}
	f.events = append(f.events, "finish:"+f.byID[in.RequestID]+":"+res)
	return nil
}

// paired reports whether every Begin has exactly one later Finish.
func (f *fakeUsage) paired() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	open := map[string]int{}
	for _, e := range f.events {
		parts := strings.Split(e, ":")
		if parts[0] == "begin" {
			open[parts[1]]++
		} else if open[parts[1]]--; open[parts[1]] < 0 {
			return false
		}
	}
	return !slices.ContainsFunc(slices.Collect(maps.Values(open)), func(n int) bool { return n != 0 })
}

var errFake = errors.New("fake failure")
