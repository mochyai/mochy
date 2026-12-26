package app_test

import (
	"context"
	"crypto/rand"
	"errors"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	egressdata "github.com/mochyai/mochy/internal/egress/data"
	"github.com/mochyai/mochy/internal/egress/direct"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/app/credtest"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
)

// compatEnv is the model use cases over sqlrepo on one engine.
type compatEnv struct {
	db       store.DB
	repo     *modelsql.Settings
	sealer   *credtest.Memory
	system   *app.SystemChannels
	settings *app.Settings
	catalog  *app.Catalog
	channels *app.Channels
	router   *app.Router
	machines *fakeMachines
	usage    *beginRecorder
	images   app.Images
}

// deployCfg is a deployment: every owner's defaults and the channels it
// serves to all of them.
type deployCfg struct {
	defaults app.DeploymentDefaults
	system   []app.SystemChannel
}

// defaultsCfg has two default models and one keyed deployment channel,
// "aihubmix", serving both.
func defaultsCfg() deployCfg {
	return deployCfg{
		defaults: app.DeploymentDefaults{DefaultModel: "gpt-4",
			Catalog: []app.DefaultModel{{ID: "gpt-4", Name: "GPT-4", ContextWindow: 128000},
				{ID: "claude/sonnet", Name: "Claude Sonnet"}}},
		system: []app.SystemChannel{{ID: "aihubmix", Name: "AiHubMix", Format: domain.FormatOpenAI,
			BaseURL: "https://aihubmix.example/v1", Key: kernel.NewSecret("sk-default-1234"),
			Models: []app.SystemListing{{Model: "gpt-4"}, {Model: "claude/sonnet", Upstream: "claude-sonnet"}}}},
	}
}

func newCompatEnv(t *testing.T, db store.DB, cfg deployCfg) *compatEnv {
	t.Helper()
	sealer := credtest.NewMemory()
	e := &compatEnv{db: db, repo: modelsql.NewSettings(db), sealer: sealer, machines: &fakeMachines{},
		usage: &beginRecorder{}}
	system, err := app.NewSystemChannels(cfg.system, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.system = system
	opts := []app.Option{app.WithSystem(system), app.WithDefaults(app.NewDefaults(cfg.defaults, e.repo)), app.WithClock(wallclock.Clock{})}
	chans, routes := modelsql.NewChannels(db), modelsql.NewRoutes(db)
	e.catalog = app.NewCatalog(modelsql.NewCatalog(db), chans, routes, opts...)
	e.settings = app.NewSettings(e.repo, append(opts, app.WithCatalog(e.catalog))...)
	e.channels = app.NewChannels(chans, sealer, e.machines, opts...)
	ropts := append(opts, app.WithBackoff(func(int) time.Duration { return 0 }))
	e.router = app.NewRouter(routes, routes, readySender{e.machines}, failingChats{}, app.NewCredentials(sealer, nil, system, sealer), nil,
		app.UsageLog{Begin: e.usage, Finish: discardFinish{}}, false, ropts...)
	return e
}

// realRouter is a Router that sends through the real transport to whatever
// base URLs the channels hold and builds the real SDK clients. It waits
// nothing before a retry unless an option says so. states is where it saves
// routes and health.
func (e *compatEnv) realRouter(t *testing.T, states app.RouteRepo, usage app.UsageLog, creds *app.Credentials, opts ...app.Option) *app.Router {
	t.Helper()
	tr := egressdata.New()
	t.Cleanup(tr.CloseIdleConnections)
	return app.NewRouter(modelsql.NewRoutes(e.db), states, direct.New(tr, egressdomain.NetPolicy{}), protocol.Models{}, creds, e.images, usage, true,
		append([]app.Option{app.WithClock(wallclock.Clock{}), app.WithBackoff(func(int) time.Duration { return 0 })}, opts...)...)
}

// runCompat runs fn on a fresh migrated instance of each engine.
func runCompat(t *testing.T, cfg deployCfg, fn func(t *testing.T, e *compatEnv)) {
	migs := []store.Migrations{modelsql.Migrations()}
	matrix.Fresh(t, migs, func(t *testing.T, fresh func(t *testing.T) store.DB) {
		fn(t, newCompatEnv(t, fresh(t), cfg))
	})
}

func newOwner() kernel.OwnerID { return kernel.OwnerID("own_" + rand.Text()) }

// fakeMachines answers GetStatus from a set of online machines; a machine
// outside owned is not the owner's.
type fakeMachines struct {
	mu     sync.Mutex
	online map[kernel.MachineID]bool
	owned  map[kernel.MachineID]bool
}

func (f *fakeMachines) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.owned[id] {
		return machinedomain.StatusView{}, machinedomain.ErrNotOwner
	}
	v := machinedomain.StatusView{ID: id, Owner: o, Presence: machinedomain.PresenceOffline}
	if f.online[id] {
		v.Presence = machinedomain.PresenceOnline
	}
	return v, nil
}

// readySender never sends: attempts stop at the client factory. It is
// ready from the server, and from a machine m says is online.
type readySender struct{ m *fakeMachines }

func (r readySender) Ready(ctx context.Context, t egress.Target) egress.Readiness {
	if t.Location == egress.LocationMachine {
		if v, err := r.m.GetStatus(ctx, t.Owner, t.Machine); err != nil || v.Presence != machinedomain.PresenceOnline {
			return egress.Readiness{Reason: egress.ReasonMachineOffline}
		}
	}
	return egress.Readiness{OK: true, Reason: egress.ReasonReady}
}

func (readySender) Send(context.Context, egress.Target, egress.Request) (*egress.Response, error) {
	return nil, errors.New("readySender: no sends")
}

var errNoClient = errors.New("fake: no client")

// failingChats fails every client build, after usage Begin recorded the
// attempt's channel.
type failingChats struct{}

func (failingChats) New(context.Context, domain.Format, app.ModelConfig, http.RoundTripper) (llm.ToolCallingChatModel, error) {
	return nil, errNoClient
}

func (failingChats) Slot(domain.Format, egress.Location) (egress.AuthSlot, http.Header) {
	return egress.AuthSlot{Header: "Authorization", Prefix: "Bearer "}, nil
}

// beginRecorder records the channel of each usage Begin.
type beginRecorder struct {
	mu       sync.Mutex
	channels []string
}

func (b *beginRecorder) Do(_ context.Context, u usageapp.BeginInput) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.channels = append(b.channels, u.Attribution.ChannelID)
	return nil
}

type discardFinish struct{}

func (discardFinish) Do(context.Context, usageapp.FinishInput) error { return nil }
