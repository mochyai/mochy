package signal

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/hintbus"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type booter struct {
	err    error
	onBoot func()
}

func (b booter) Run(context.Context, app.BootInput) (*app.Running, error) {
	if b.onBoot != nil {
		b.onBoot()
	}
	if b.err != nil {
		return nil, b.err
	}
	return &app.Running{}, nil
}

type fixedDrain struct {
	reason domain.StopReason
	err    error
	calls  atomic.Int32
}

func (d *fixedDrain) Run(context.Context) (domain.StopReason, error) {
	d.calls.Add(1)
	return d.reason, d.err
}

// serve runs Serve with ctx cancelled once serving is called, standing in
// for the first signal.
func serve(t *testing.T, b Booter, d Drainer) (r *app.Running, err error, served bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r, err = Serve(ctx, b, d, app.BootInput{}, func(*app.Running) { served = true; cancel() }, nil)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
	return r, err, served
}

func TestServeDrainsOnceAfterServing(t *testing.T) {
	d := &fixedDrain{reason: domain.StopDrained}
	r, err, served := serve(t, booter{}, d)
	if r == nil || err != nil || !served || d.calls.Load() != 1 {
		t.Fatalf("running %v, err %v, served %v, drains %d", r, err, served, d.calls.Load())
	}
}

func TestServePastDeadline(t *testing.T) {
	r, err, _ := serve(t, booter{}, &fixedDrain{reason: domain.StopDeadline})
	if r == nil || !errors.Is(err, ErrPastDeadline) {
		t.Fatalf("running %v, err %v; want ErrPastDeadline", r, err)
	}
}

func TestServeReturnsTheDrainError(t *testing.T) {
	boom := errors.New("release failed")
	r, err, _ := serve(t, booter{}, &fixedDrain{err: boom})
	if r == nil || !errors.Is(err, boom) {
		t.Fatalf("running %v, err %v; want %v", r, err, boom)
	}
}

func TestServeBootFailureReleasesTheWatcher(t *testing.T) {
	boom := errors.New("store locked")
	d := &fixedDrain{reason: domain.StopDrained}
	r, err, served := serve(t, booter{err: boom}, d)
	if r != nil || !errors.Is(err, boom) || served {
		t.Fatalf("running %v, err %v, served %v; want nil, %v, false", r, err, served, boom)
	}
}

// A signal during boot drains it: the watcher is armed before Boot runs.
func TestServeSignalDuringBootDrains(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &fixedDrain{reason: domain.StopDrained}
	b := booter{onBoot: cancel}
	r, err := Serve(ctx, b, d, app.BootInput{}, func(*app.Running) {}, nil)
	if r == nil || err != nil || d.calls.Load() != 1 {
		t.Fatalf("running %v, err %v, drains %d", r, err, d.calls.Load())
	}
}

type hookDrain struct {
	mu     *sync.Mutex
	order  *[]string
	reason domain.StopReason
	err    error
}

func (d hookDrain) Run(context.Context) (domain.StopReason, error) {
	d.mu.Lock()
	*d.order = append(*d.order, "drain")
	d.mu.Unlock()
	return d.reason, d.err
}

// On SIGTERM, Serve invokes onDrain synchronously before Drain.Run starts,
// so callers observing shutdown see it before drain runs or returns.
// A boot failure on its own does not invoke onDrain.
func TestServeOnSignalInvokesOnDrainBeforeDrain(t *testing.T) {
	t.Run("signal runs onDrain before drain", func(t *testing.T) {
		var mu sync.Mutex
		var order []string
		sigs := make(chan os.Signal, 1)
		d := hookDrain{mu: &mu, order: &order, reason: domain.StopDeadline}
		r, err := serveOn(t.Context(), sigs, booter{}, d, app.BootInput{}, func(*app.Running) {
			sigs <- syscall.SIGTERM
		}, func() {
			mu.Lock()
			order = append(order, "onDrain")
			mu.Unlock()
		})
		if r == nil || !errors.Is(err, ErrPastDeadline) {
			t.Fatalf("running=%v err=%v, want ErrPastDeadline", r, err)
		}
		if !slices.Equal(order, []string{"onDrain", "drain"}) {
			t.Fatalf("order = %v, want [onDrain drain]", order)
		}
	})

	t.Run("boot failure skips onDrain", func(t *testing.T) {
		boom := errors.New("bind failed")
		hooked := false
		d := &fixedDrain{reason: domain.StopDrained}
		r, err := serveOn(t.Context(), make(chan os.Signal, 1), booter{err: boom}, d, app.BootInput{}, func(*app.Running) {}, func() {
			hooked = true
		})
		if r != nil || !errors.Is(err, boom) {
			t.Fatalf("running=%v err=%v, want nil and %v", r, err, boom)
		}
		if hooked || d.calls.Load() != 0 {
			t.Fatalf("hooked=%v drains=%d, want false and 0 on boot failure", hooked, d.calls.Load())
		}
	})
}

type stubAssembler struct{}

func (stubAssembler) Migrations() []store.Migrations { return nil }
func (stubAssembler) Assemble(context.Context, domain.DeploymentPlan, store.DB, func() app.Readiness) (app.Runtime, error) {
	return nil, errors.New("unexpected assemble")
}

// Interrupting Boot via SIGTERM or ctx cancellation when onDrain cancels ctx
// must still cancel Boot's ctx only through Drain.Run (after Booting -> Draining),
// ending as ErrBootInterrupted / StopDrained rather than StopBootFailed.
func TestServeBootInterruptEndsAsDrained(t *testing.T) {
	cases := []struct {
		name    string
		trigger func(sigs chan os.Signal, cancel context.CancelFunc)
	}{
		{"sigterm during boot", func(sigs chan os.Signal, _ context.CancelFunc) { sigs <- syscall.SIGTERM }},
		{"ctx cancel during boot", func(_ chan os.Signal, cancel context.CancelFunc) { cancel() }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inStore := make(chan struct{})
			var bootCtx context.Context
			cat := app.ProviderCatalog{
				Store: map[domain.EngineKind]func(hintbus.New) func(context.Context, string, []store.Migrations) (store.DB, error){
					domain.EngineSQLite: func(hintbus.New) func(context.Context, string, []store.Migrations) (store.DB, error) {
						return func(ctx context.Context, _ string, _ []store.Migrations) (store.DB, error) {
							bootCtx = ctx
							close(inStore)
							<-ctx.Done()
							return nil, ctx.Err()
						}
					},
				},
				Blob: map[domain.BlobKind]func(domain.RawConfig) (app.BlobProvider, error){
					domain.BlobLocalFS: func(domain.RawConfig) (app.BlobProvider, error) { return app.BlobProvider{}, nil },
				},
				Identity: map[domain.IdentityKind]func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error){
					domain.IdentityLocal: func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error) {
						return app.IdentityProvider{}, nil
					},
				},
			}
			clk := logicalclock.New(time.Unix(1_700_000_000, 0))
			boot := app.NewBoot(cat, stubAssembler{}, clk)
			drain := app.NewDrain(boot.Process(), clk)
			in := app.BootInput{
				Bin: domain.BinaryDesktop,
				Cfg: domain.RawConfig{
					DSN:     "sqlite:///s/state.db",
					BlobDir: "/s/blob",
					Listen:  "127.0.0.1:0",
					Timings: domain.DefaultTimings(),
				},
				LaunchToken: kernel.NewSecret("tok"),
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sigs := make(chan os.Signal, 1)
			type result struct {
				r   *app.Running
				err error
			}
			done := make(chan result, 1)
			go func() {
				r, err := serveOn(ctx, sigs, boot, drain, in, func(*app.Running) {
					t.Error("serving called on interrupted boot")
				}, func() {
					cancel()
					if bootCtx.Err() != nil {
						t.Errorf("boot ctx cancelled before drain began: %v", bootCtx.Err())
					}
				})
				done <- result{r, err}
			}()

			select {
			case <-inStore:
			case <-time.After(5 * time.Second):
				t.Fatal("boot did not reach store open")
			}
			tc.trigger(sigs, cancel)

			select {
			case res := <-done:
				if res.r != nil || !errors.Is(res.err, app.ErrBootInterrupted) {
					t.Fatalf("serveOn = (%v, %v), want (nil, ErrBootInterrupted)", res.r, res.err)
				}
				if got := boot.Process().Reason(); got != domain.StopDrained {
					t.Fatalf("process reason = %q, want %q", got, domain.StopDrained)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("serveOn did not return after boot interrupt")
			}
		})
	}
}
