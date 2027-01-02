package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/environment/previewproxy"
	"github.com/mochyai/mochy/internal/execenv"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	identityapp "github.com/mochyai/mochy/internal/identity/app"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	"github.com/mochyai/mochy/internal/identity/httpmw"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/obs/otlp"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workworker "github.com/mochyai/mochy/internal/work/worker"
)

// Assembler builds the production stack. Its inputs are fixed at New, so
// two Assembles on the same store build equivalent stacks.
type Assembler struct {
	cat  app.ProviderCatalog
	inst app.InstallIDSource
	rks  app.RootKeyStore
	opt  Options
}

var _ app.Assembler = (*Assembler)(nil)

// New returns the Assembler; inst is used only by desktop and rks only by
// a single-process form.
func New(cat app.ProviderCatalog, inst app.InstallIDSource, rks app.RootKeyStore, opt Options) *Assembler {
	return &Assembler{cat: cat, inst: inst, rks: rks, opt: opt}
}

func (a *Assembler) Migrations() []store.Migrations {
	return append(Migrations(), a.opt.Extension.Migrations...)
}

// Assemble builds the stack on db; it claims no work. Only Runtime.Start
// brings it up. ready is the process's readiness.
func (a *Assembler) Assemble(ctx context.Context, plan hostdomain.DeploymentPlan, db store.DB, ready func() app.Readiness) (app.Runtime, error) {
	desktop := plan.Form == hostdomain.FormDesktop
	if desktop && a.opt.LocalMachine == nil {
		return nil, fmt.Errorf("%w: desktop local machine", app.ErrProviderNotLinked)
	}
	root, err := RootKey(plan.Cfg.RootKey, plan.SingleProcess, a.rks)
	if err != nil {
		return nil, err
	}
	keys, err := DeriveKeys(root)
	if err != nil {
		return nil, err
	}
	// Desktop's install id names its local machine, whose worlds are the
	// host the local memory directory is on.
	var install string
	if desktop {
		if install, err = a.inst.InstallID(); err != nil {
			return nil, err
		}
	}
	var s *stack
	clk := wallclock.Clock{}
	metrics := obs.NewMetrics(obs.Config{
		Version: a.opt.Version,
		Form:    string(plan.Form),
		Engine:  string(plan.Engine),
		Now:     clk.Now,
		Process: func() obs.ProcessState {
			r := ready()
			st := hostdomain.State(r.State)
			return obs.ProcessState{
				Ready:      r.Ready,
				Draining:   st == hostdomain.StateDraining || st == hostdomain.StateStopped,
				StoreAlive: r.StoreAlive,
			}
		},
		Pools: func() []obs.PoolStat { return store.PoolStatsOf(db) },
		ConnectedMachines: func() int {
			if s == nil || s.Machine == nil || s.Machine.Service == nil {
				return 0
			}
			return s.Machine.Service.ConnectedCount()
		},
	})
	var exp *otlp.Exporter
	if a.opt.OTLP != nil {
		ocfg := *a.opt.OTLP
		if ocfg.Version == "" {
			ocfg.Version = a.opt.Version
		}
		if ocfg.Form == "" {
			ocfg.Form = string(plan.Form)
		}
		if ocfg.Engine == "" {
			ocfg.Engine = string(plan.Engine)
		}
		if ocfg.InstanceID == "" && db != nil && db.Process() != nil {
			ocfg.InstanceID = db.Process().Holder()
		}
		exp, err = otlp.NewExporter(ocfg, metrics)
		if err != nil {
			return nil, err
		}
	}
	var exportFn func(obs.SpanData)
	if exp != nil {
		exportFn = exp.Enqueue
	}
	tracer := obs.NewTracer(obs.TracerConfig{
		Now:    clk.Now,
		Export: exportFn,
	})
	store.AttachMetrics(db, metrics)
	store.AttachTracer(db, tracer)
	s, err = buildStack(ctx, db, keys, plan, a.cat, a.opt, install, metrics, tracer)
	if err != nil {
		return nil, errors.Join(err, exp.Close())
	}
	idp, err := a.identity(plan, db, s.Profiles, s.Clock)
	if err == nil && desktop && idp.Local == nil {
		err = fmt.Errorf("%w: desktop identity has no local subject", app.ErrProviderNotLinked)
	}
	if err != nil {
		s.releaseBlob()
		return nil, errors.Join(err, exp.Close())
	}
	ReportKeyring(ctx, s.Model.Keyring)
	if err := RegisterKinds(s.Kinds, s.Jobs, nil); err != nil {
		s.releaseBlob()
		return nil, errors.Join(err, exp.Close())
	}
	ids := identityapp.NewService(identityapp.Config{
		Accounts: identitydata.NewAccounts(db),
		Sessions: identitydata.NewSessions(db),
		Feed:     db.Hints(),
		Clock:    s.Clock,
		Admins:   idp.Admins,
	})
	s.PreviewHandler = buildPreviewHandler(s, plan, keys, idp, ids, db)
	caps := newCapsCache(s.Clock, capsRefreshInterval, func(cctx context.Context) hostdomain.Capabilities {
		return s.capabilities(cctx, plan, a.opt)
	})
	// Prime the cached capabilities snapshot synchronously before Boot.Run
	// listens so GET /capabilities serves lock-free without inline Docker RPCs.
	caps.Refresh(ctx)
	var capsRun func(context.Context)
	if plan.Sandbox != "" && s.Worlds[string(plan.Sandbox)].DaemonInfo != nil {
		capsRun = caps.Run
	}
	l := &loops{work: s.worker(db), stack: s, watch: ids.WatchRevocations, capsRefresh: capsRun}
	// A starting process restarts the pending questions' away clocks
	// before it serves when no other process was serving: that gap is not
	// the user's time. Historical attachment reference backfill runs
	// idempotently before serving so delete-impact checks see accurate counts.
	// Sandbox daemon binding and legacy monitor backfill run before workers
	// start so env.sweep never sees unpinned legacy monitors.
	steps := []func(context.Context) error{
		s.Questions.RestartAwayClocks,
		convapp.NewRefBackfiller(s.Conversation.ScanNodesAfter, s.Files.Keys.Refs()).Run,
		filesapp.NewAvatarBackfiller(s.Files.DB, s.Files.Bind, s.Files.Blob.Store, s.Clock, slog.Default()).Run,
	}
	if plan.Sandbox != "" {
		steps = append(steps, s.startupSandbox)
	}
	if desktop {
		steps = append(steps, a.localMachineStep(l, s, ids, *idp.Local, install))
	}
	if idp.Local != nil && s.Memory != nil && s.memRoot != nil {
		localSubj := *idp.Local
		steps = append(steps, func(ctx context.Context) error {
			p, err := ids.Resolve(ctx, localSubj)
			if err != nil {
				return err
			}
			if err := s.Memory.EnsureScopeRoot(ctx, p.Owner); err != nil {
				return err
			}
			_, err = s.Memory.ResumeActiveSweep(ctx, p.Owner)
			return err
		})
	}
	metricsHandler := metrics.Handler()
	rt := NewRuntime(plan.Cfg.Listen, nil, l, steps...)
	rt.metricsListen = plan.Cfg.MetricsAddr
	rt.metricsHandler = metricsHandler
	if len(plan.SandboxPolicy.PreviewListenAddrs) > 0 && s.PreviewHandler != nil {
		rt.previewListens = plan.SandboxPolicy.PreviewListenAddrs
		rt.previewHandlerFor = func(port uint16) http.Handler {
			return httpapi.DrainedStream(rt.DrainSignal(), s.PreviewHandler.DedicatedPortHandler(port))
		}
		rt.onPreviewListen = func(ports []uint16) {
			s.PreviewOrigin.SetPreviewPorts(ports)
			s.Previews.SetSelfPreviewPorts(ports)
		}
	}
	rt.capsFn = caps.Load
	rt.onListen = func(port uint16) {
		s.PreviewOrigin.SetListenPort(port)
		s.Previews.SetSelfListenPort(port)
		caps.Refresh(ctx)
	}
	rt.release = append(rt.release, s.closers()...)
	if exp != nil {
		rt.release = append(rt.release, exp)
	}
	if desktop {
		rt.activeRuns = localRuns(s, ids, *idp.Local)
	}
	rest, stream := s.nativeMuxes()
	var public *http.ServeMux
	if register := s.extension.RegisterRoutes; register != nil {
		public = http.NewServeMux()
		register(rest, public)
	}
	restMW := httpmw.Middleware(idp.Provider, ids)
	streamMW := httpmw.StreamMiddleware(idp.Provider, ids)
	if wrap := s.extension.WrapAuthed; wrap != nil {
		rest := restMW
		stream := streamMW
		restMW = func(next http.Handler) http.Handler { return rest(wrap(next)) }
		streamMW = func(next http.Handler) http.Handler { return stream(wrap(next)) }
	}
	rt.handler = httpapi.New(httpapi.Config{
		Ready:        ready,
		Caps:         caps.Load,
		Identity:     idp.Provider,
		Rest:         restMW,
		Stream:       streamMW,
		Account:      idp.Account,
		TimeZone:     idp.TimeZone,
		Public:       public,
		NativeRest:   rest,
		NativeStream: stream,
		Daemon:       s.Machine.Daemon,
		Blob:         s.Files.Blob.Handler,
		Signed:       s.filesSigned(),
		Preview:      s.PreviewHandler,
		PreviewHost:  s.PreviewHandler.MatchesHost,
		Version:      a.opt.Version,
		Frontend:     a.opt.Frontend,
		Drain:        rt.DrainSignal(),
		Metrics:      metrics,
		Tracer:       tracer,
		Clock:        s.Clock,
		Log:          slog.Default(),
	})
	if a.opt.OnMetrics != nil {
		a.opt.OnMetrics(metricsHandler)
	}
	return rt, nil
}

func buildPreviewHandler(s *stack, plan hostdomain.DeploymentPlan, keys Keys, idp identityStack, ids *identityapp.Service, db store.DB) *previewproxy.Handler {
	var (
		sandboxDialer execenv.Dialer
		localDialer   execenv.Dialer
		localBootID   string
		watchSession  func(ctx context.Context, sessionID string, expires time.Time) <-chan struct{}
		sessionAlive  func(ctx context.Context, sessionID string) (bool, error)
	)
	if plan.Sandbox != "" {
		sandboxDialer = s.Worlds[string(plan.Sandbox)].Dialer
	}
	localDialer = s.Worlds[envapp.MachineProvider].Dialer
	if plan.Identity == hostdomain.IdentityLocal {
		localBootID = idp.BootID
	} else {
		watchSession = ids.WatchSession
		if idp.Sessions != nil {
			sessionAlive = idp.Sessions.SessionAlive
		}
	}
	h := previewproxy.NewHandler(previewproxy.Config{
		Resolver:         s.PreviewOrigin,
		Previews:         s.Previews,
		SandboxDialer:    sandboxDialer,
		LocalDialer:      localDialer,
		LocalProvisioner: s.Worlds[envapp.MachineProvider].Provisioner,
		SigningKey:       keys.PreviewCookie,
		LocalBootID:      localBootID,
		WatchSession:     watchSession,
		SessionAlive:     sessionAlive,
		Hints:            db.Hints(),
		Process:          db.Process(),
		Clock:            s.Clock,
		Log:              slog.Default(),
	})
	if s.Previews != nil {
		s.Previews.SetOnRevoke(h.InvalidatePreview)
	}
	return h
}

func (s *stack) startupSandbox(ctx context.Context) error {
	if _, err := s.Lifecycle.EnsureDaemonBound(ctx); err != nil {
		if errors.Is(err, envdomain.ErrProviderDaemonMismatch) {
			return err
		}
		slog.WarnContext(ctx, "wire: sandbox daemon check skipped at startup; non-sandbox chat remains available", "err", err)
	}
	if err := s.reconcileSandbox(ctx); err != nil {
		slog.WarnContext(ctx, "wire: sandbox startup reconciliation deferred to env.sweep", "err", err)
	}
	return nil
}

func (s *stack) reconcileSandbox(ctx context.Context) error {
	if s.Lifecycle == nil {
		return nil
	}
	s.sandboxReconcileMu.Lock()
	defer s.sandboxReconcileMu.Unlock()
	if s.sandboxReconciled {
		return nil
	}
	if _, err := s.Lifecycle.AdoptLegacyAll(ctx); err != nil {
		return fmt.Errorf("adopt legacy sandboxes: %w", err)
	}
	if s.Monitor != nil {
		if err := s.Monitor.BackfillWorldIDs(ctx); err != nil {
			return fmt.Errorf("backfill monitor world_ids: %w", err)
		}
	}
	s.sandboxReconciled = true
	return nil
}

const capsRefreshInterval = 30 * time.Second

// capsCache serves GET /capabilities from an atomic snapshot primed before
// listening and refreshed asynchronously in the background when a sandbox
// daemon probe is active.
type capsCache struct {
	clk     kernel.Clock
	every   time.Duration
	refresh func(context.Context) hostdomain.Capabilities
	snap    atomic.Pointer[hostdomain.Capabilities]
}

func newCapsCache(clk kernel.Clock, every time.Duration, refresh func(context.Context) hostdomain.Capabilities) *capsCache {
	return &capsCache{clk: clk, every: every, refresh: refresh}
}

func (c *capsCache) Refresh(ctx context.Context) hostdomain.Capabilities {
	got := c.refresh(ctx)
	c.snap.Store(&got)
	return got
}

func (c *capsCache) Load() hostdomain.Capabilities {
	if p := c.snap.Load(); p != nil {
		return *p
	}
	return hostdomain.Capabilities{}
}

func (c *capsCache) Run(ctx context.Context) {
	if c.every <= 0 {
		return
	}
	for {
		t := c.clk.NewTimer(c.every)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C():
			c.Refresh(ctx)
		}
	}
}

func (s *stack) capabilities(ctx context.Context, plan hostdomain.DeploymentPlan, opt Options) hostdomain.Capabilities {
	var isoAvail, strongIso bool
	if plan.Sandbox != "" {
		if di := s.Worlds[string(plan.Sandbox)].DaemonInfo; di != nil {
			pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			ds, err := di.DaemonStatus(pctx)
			cancel()
			if err == nil {
				isoAvail = !plan.SandboxPolicy.RequireFirewall || ds.IsolationVerified
				strongIso = ds.StrongIsolation
			}
		} else {
			isoAvail = true
		}
	}
	var blobPublicOrigin string
	if s.Files != nil && s.Files.Blob.Store != nil {
		blobPublicOrigin = s.Files.Blob.Store.Capabilities().PublicOrigin
	}
	return hostdomain.DeriveCapabilities(plan, hostdomain.Optional{
		WebSearch:          opt.Web.Search != nil,
		BlobPublicOrigin:   blobPublicOrigin,
		CloudSpace:         !opt.DisableCloudSpace,
		Extensions:         s.extension.Extensions,
		Memory:             s.Memory != nil,
		Pairing:            s.Machine.Daemon != nil,
		MachinesEnabled:    s.Machine.Daemon != nil || s.ownHost,
		ClientExecutor:     s.ClientExec != nil && s.ClientExec.cfg != nil,
		IsolationAvailable: isoAvail,
		StrongIsolation:    strongIso,
	})
}

// localMachineStep resolves desktop's owner and opens the local machine
// link for install; once open, a later Start skips it.
func (a *Assembler) localMachineStep(l *loops, s *stack, ids *identityapp.Service, ext identity.External, install string) func(context.Context) error {
	return func(ctx context.Context) error {
		return l.connect(ctx, func(ctx context.Context) (io.Closer, error) {
			p, err := ids.Resolve(ctx, ext)
			if err != nil {
				return nil, err
			}
			return a.opt.LocalMachine(ctx, s.Machine.Service, p.Owner, install, s.memRoot)
		})
	}
}

// localRuns counts the runs of desktop's owner that have not ended.
func localRuns(s *stack, ids *identityapp.Service, ext identity.External) func(context.Context) (int, error) {
	return func(ctx context.Context) (int, error) {
		p, err := ids.Resolve(ctx, ext)
		if err != nil {
			return 0, err
		}
		rs, err := s.Queries.ListActiveRuns(ctx, p, nil)
		return len(rs), err
	}
}

// worker is work's loops over the stack's work store.
func (s *stack) worker(db store.DB) *workworker.Worker {
	return workworker.New(workworker.Config{Items: s.Work, Hints: db.Hints(), Clock: s.Clock,
		Kinds: s.Kinds, Process: s.WorkProc})
}

// localClaim is work's local claim on the worker's Process: run's
// admission runs a new run's first attempt with it, the loop claims the
// item of a call gone to the background in this process's memory.
func (s *stack) localClaim() workapp.ClaimLocal {
	return workapp.ClaimLocal{Items: s.Work, Clock: s.Clock, Kinds: s.Kinds, Process: s.WorkProc,
		Attempt: workapp.RunAttempt{Items: s.Work, Clock: s.Clock, Process: s.WorkProc}}
}

// workOptions are work's options; the End that closes an attempt gets the
// old write bound. The liveness rhythm is the store's (D-r2-1).
func workOptions() workapp.Options {
	return workapp.Options{EndTimeout: hostdomain.WriteTimeout}
}
