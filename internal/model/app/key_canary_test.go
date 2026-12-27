package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mochyai/mochy/internal/egress"
	egressdata "github.com/mochyai/mochy/internal/egress/data"
	"github.com/mochyai/mochy/internal/egress/direct"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/probe"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const canaryKey = "sk-CANARY-not-a-real-credential"

type canaryNotices struct{ errors []error }

func (n *canaryNotices) Retried(r app.Retry)     { n.errors = append(n.errors, r.Err) }
func (n *canaryNotices) Switched(f app.Fallback) { n.errors = append(n.errors, f.Err) }

// canarySender records what leaves and, for a transport failure, fails the
// way a transport does that wrote the key into its own error text.
type canarySender struct {
	egress.Sender
	transportError bool
	mu             sync.Mutex
	requests       []egress.Request
}

func (s *canarySender) Send(ctx context.Context, target egress.Target, r egress.Request) (*egress.Response, error) {
	s.mu.Lock()
	s.requests = append(s.requests, r)
	s.mu.Unlock()
	if s.transportError {
		return nil, &egress.Error{Kind: egress.KindUnreachable, Err: fmt.Errorf("request with key %s failed", r.Auth.Value.Reveal())}
	}
	return s.Sender.Send(ctx, target, r)
}

// assertKeyOnlyInAuth checks that something was sent, that every request
// carried the key in Auth and nowhere that is recorded, and that none has a
// credential in its query.
func (s *canarySender) assertKeyOnlyInAuth(t *testing.T) {
	t.Helper()
	if len(s.requests) == 0 {
		t.Fatal("nothing was sent")
	}
	for _, r := range s.requests {
		u, err := url.Parse(r.URL)
		if err != nil {
			t.Fatal(err)
		}
		if r.Auth.Value.Reveal() != canaryKey {
			t.Fatalf("request to %s carries no key", r.URL)
		}
		if strings.Contains(r.URL+r.BaseURL+fmt.Sprint(r.Header), canaryKey) || u.Query().Has("key") {
			t.Fatalf("recorded request metadata leaks key: %+v", r)
		}
	}
}

type canaryUsage struct{ finishes []usageapp.FinishInput }

func (u *canaryUsage) Do(_ context.Context, in usageapp.FinishInput) error {
	u.finishes = append(u.finishes, in)
	return nil
}

// canaryFormats are the formats whose SDK keeps the key in the header of the
// format's slot.
var canaryFormats = []domain.Format{
	domain.FormatOpenAI,
	domain.FormatDeepSeek,
	domain.FormatOllama,
	domain.FormatNewAPI,
	domain.FormatOpenRouter,
	domain.FormatAnthropic,
	domain.FormatGoogle,
	domain.FormatOpenAIResponses,
}

// canaryKind is how the upstream fails, and what a read of the channel then
// reports of it: a fixed kind and status, never a word of the upstream's.
type canaryKind struct {
	name      string
	status    int
	transport bool // the sender fails before anything is sent
	auth      domain.ProbeAuthResult
	read      domain.ProbeError
}

var canaryKinds = []canaryKind{
	{"auth", http.StatusUnauthorized, false, domain.AuthInvalid, domain.ProbeError{Kind: domain.ProbeAuth, Status: http.StatusUnauthorized}},
	{"server", http.StatusInternalServerError, false, domain.AuthUnknown, domain.ProbeError{Kind: domain.ProbeHTTP, Status: http.StatusInternalServerError}},
	{"transport", http.StatusInternalServerError, true, domain.AuthUnknown, domain.ProbeError{Kind: domain.ProbeNetwork}},
	{"redirect", http.StatusTemporaryRedirect, false, domain.AuthUnknown, domain.ProbeError{Kind: domain.ProbeHTTP, Status: http.StatusTemporaryRedirect}},
}

// Upstreams sometimes echo credentials in their error bodies, and a
// redirect can point at a URL that carries one. Errors, notices, logs,
// recorded requests, usage rows and the result of reading the channel must
// keep the useful failure without disclosing the key, in every format.
func TestKeyCanaryNeverLeaks(t *testing.T) {
	matrix.Fresh(t, []store.Migrations{modelsql.Migrations()}, func(t *testing.T, fresh func(*testing.T) store.DB) {
		// Only the database is shared. Each case creates a new owner and
		// keeps its own keys, usage recorder, upstream and logs.
		db := fresh(t)
		for _, format := range canaryFormats {
			for _, kind := range canaryKinds {
				t.Run(string(format)+"/"+kind.name, func(t *testing.T) {
					e := newCompatEnv(t, db, noDefaults())
					var logs bytes.Buffer
					previous := slog.Default()
					slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
					t.Cleanup(func() { slog.SetDefault(previous) })
					up, hits := canaryUpstream(t, format, kind)
					r := newCanaryRun(t, e, format, kind, up.URL)
					defer r.tr.CloseIdleConnections()
					r.chat()
					r.read()
					if reached := hits.Load() > 0; reached == kind.transport {
						t.Fatalf("upstream reached = %v for a transport failure = %v", reached, kind.transport)
					}
					if strings.Contains(logs.String(), canaryKey) {
						t.Fatalf("log leaks key: %s", logs.String())
					}
				})
			}
		}
	})
}

// canaryUpstream answers every request with kind's failure, echoing the key,
// and fails the test when the key reached it anywhere but the slot's header.
func canaryUpstream(t *testing.T, format domain.Format, kind canaryKind) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	slot, _ := (protocol.Models{}).Slot(format, egress.LocationServer)
	hits := new(atomic.Int32)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if got := r.Header.Get(slot.Header); got != slot.Prefix+canaryKey {
			t.Errorf("upstream auth %q", got)
		}
		if r.URL.Query().Has("key") || strings.Contains(r.URL.String(), canaryKey) {
			t.Errorf("upstream got a credential in its URL: %s", r.URL.Path)
		}
		if kind.status == http.StatusTemporaryRedirect {
			w.Header().Set("Location", "/elsewhere?key="+canaryKey)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(kind.status)
		if _, err := fmt.Fprintf(w, `{"error":{"message":"upstream rejected %s","type":"api_error","code":%d,"status":"UNAVAILABLE"}}`, canaryKey, kind.status); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(up.Close)
	return up, hits
}

// canaryRun is one owner with two channels of a format, both keyed with the
// canary, on one upstream.
type canaryRun struct {
	t      *testing.T
	e      *compatEnv
	format domain.Format
	kind   canaryKind
	owner  kernel.OwnerID
	creds  *app.Credentials
	tr     *egressdata.Transport
	model  app.ModelView
	ids    []domain.ChannelID
	base   string
}

func newCanaryRun(t *testing.T, e *compatEnv, format domain.Format, kind canaryKind, base string) *canaryRun {
	t.Helper()
	ctx, owner := t.Context(), newOwner()
	scope := domain.OwnerScope(owner)
	m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "chat", Name: "Chat"})
	if err != nil {
		t.Fatal(err)
	}
	r := &canaryRun{t: t, e: e, format: format, kind: kind, owner: owner, base: base, tr: egressdata.New(),
		creds: app.NewCredentials(e.sealer, nil, nil, e.sealer)}
	for _, name := range []string{"first", "second"} {
		ch, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: name, BaseURL: base,
			Format: format, Location: server, Key: app.Key{Plain: kernel.NewSecret(canaryKey)}})
		if err != nil {
			t.Fatal(err)
		}
		m = bind(t, e, owner, m, ch.ID, "chat-model")
		r.ids = append(r.ids, ch.ID)
	}
	r.model = m
	return r
}

func (r *canaryRun) sender() *canarySender {
	return &canarySender{Sender: direct.New(r.tr, egressdomain.NetPolicy{}), transportError: r.kind.transport}
}

// chat fails calls over both channels until the chain ends and checks what
// the failures expose: the call errors, the retry and fallback notices,
// the usage rows and the requests as recorded.
func (r *canaryRun) chat() {
	t := r.t
	ctx := t.Context()
	sender, usage, notices := r.sender(), &canaryUsage{}, &canaryNotices{}
	routes := modelsql.NewRoutes(r.e.db)
	router := app.NewRouter(routes, routes, sender, protocol.Models{}, r.creds, nil,
		app.UsageLog{Begin: r.e.usage, Finish: usage}, true, app.WithClock(wallclock.Clock{}), app.WithBackoff(func(int) time.Duration { return 0 }))
	bound, err := router.Bind(ctx, app.CallSpec{Owner: r.owner, Branch: "branch", Run: "run", Root: "run", Model: r.model.ID,
		Purpose: "chat", Lease: kernel.LeaseRef{Key: "branch:branch", Gen: 1}, Notices: notices})
	if err != nil {
		t.Fatal(err)
	}
	defer bound.Release()
	var model llm.BaseChatModel = bound.Model
	for range 30 {
		_, err = model.Generate(ctx, []*llm.Message{llm.UserMessage("hi")})
		if err == nil {
			t.Fatal("failed upstream succeeded")
		}
		if strings.Contains(err.Error(), canaryKey) {
			t.Fatalf("call error leaks key: %v", err)
		}
		if !bound.Failover.ShouldFailover(ctx, nil, err) {
			break
		}
		if model, err = bound.Failover.Next(ctx, 1, err); err != nil {
			t.Fatal(err)
		}
	}
	sender.assertKeyOnlyInAuth(t)
	for _, id := range r.ids {
		if !slices.ContainsFunc(sender.requests, func(req egress.Request) bool {
			return req.Attempt.ChannelID == string(id) && req.Attempt.CatalogModelID == string(r.model.ID)
		}) {
			t.Fatalf("no request on channel %s for model %s", id, r.model.ID)
		}
	}
	if len(usage.finishes) != len(sender.requests) {
		t.Fatalf("sends=%d finishes=%d", len(sender.requests), len(usage.finishes))
	}
	if len(notices.errors) == 0 {
		t.Fatal("no failure notices to check")
	}
	for _, notice := range notices.errors {
		if strings.Contains(notice.Error(), canaryKey) {
			t.Fatalf("notice leaks key: %v", notice)
		}
	}
	if strings.Contains(fmt.Sprint(usage.finishes), canaryKey) {
		t.Fatal("usage leaks key")
	}
}

// read reads each saved channel's models and key, and a draft with the key
// typed, as the channel settings do. A failed read reports a kind and a
// status from the fixed set; the exact comparison is what shows none of the
// upstream's words, or the key its error text carried, comes with it.
func (r *canaryRun) read() {
	t := r.t
	ctx, scope := t.Context(), domain.OwnerScope(r.owner)
	sender := r.sender()
	prober := app.NewProbe(modelsql.NewChannels(r.e.db), r.creds, probe.NewReader(sender, wallclock.Clock{}), r.e.machines)
	for _, id := range r.ids {
		got, err := prober.Probe(ctx, r.owner, app.ProbeTarget{Scope: scope, Channel: id})
		r.expectRead("saved channel "+string(id), got, err)
		_, err = prober.Models(ctx, r.owner, scope, id)
		var failure *domain.ProbeError
		if !errors.As(err, &failure) || *failure != r.kind.read || strings.Contains(err.Error(), canaryKey) {
			t.Fatalf("models of %s: %v, want the read failure %+v", id, err, r.kind.read)
		}
	}
	got, err := prober.Probe(ctx, r.owner, app.ProbeTarget{Scope: scope, Draft: &app.ProbeDraft{BaseURL: r.base,
		Formats: []domain.Format{r.format}, Location: server, Key: kernel.NewSecret(canaryKey)}})
	r.expectRead("draft", got, err)
	sender.assertKeyOnlyInAuth(t)
}

func (r *canaryRun) expectRead(what string, got domain.ProbeResult, err error) {
	t := r.t
	t.Helper()
	want := domain.ProbeResult{Auth: r.kind.auth, Error: &r.kind.read, Models: []domain.ChannelModel{}, ModelsError: &r.kind.read}
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if g, w := toJSON(t, got), toJSON(t, want); g != w {
		t.Fatalf("%s: read reports %s, want %s", what, g, w)
	}
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
