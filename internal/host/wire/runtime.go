package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
)

// Worker is work's in-process entry; *work/worker.Worker has it.
type Worker interface {
	Start(ctx context.Context)
	Drain(ctx context.Context, grace time.Duration) int
}

// Runtime is an assembled stack: an HTTP listener and the work loops.
// Steps run first on Start, in order (desktop's local-machine
// registration); each must be idempotent.
type Runtime struct {
	listen         string
	handler        http.Handler
	metricsListen  string
	metricsHandler http.Handler
	previewListen  string
	previewHandler http.Handler
	work           Worker
	steps          []func(ctx context.Context) error
	release        []io.Closer

	drain         chan struct{}
	drainOnce     sync.Once
	mu            sync.Mutex
	srv           *http.Server
	addr          string
	served        chan error
	metricsSrv    *http.Server
	metricsAddr   string
	metricsServed chan error
	previewSrv    *http.Server
	previewAddr   string
	previewServed chan error

	// activeRuns counts the desktop owner's runs that have not ended; nil
	// on a form without a single local owner.
	activeRuns func(context.Context) (int, error)
	// onPreviewListen runs once net.Listen binds the dedicated preview port.
	onPreviewListen func(port uint16)
	// onListen runs once net.Listen binds a port, before serving HTTP or
	// starting workers (updates dynamic :0 loopback preview ports).
	onListen func(port uint16)
	caps     hostdomain.Capabilities
	capsFn   func() hostdomain.Capabilities
}

var _ app.Runtime = (*Runtime)(nil)

// NewRuntime returns a Runtime whose DrainSignal closes when Drain begins.
func NewRuntime(listen string, h http.Handler, w Worker, steps ...func(ctx context.Context) error) *Runtime {
	return &Runtime{listen: listen, handler: h, work: w, steps: steps, drain: make(chan struct{})}
}

// ActiveRuns is how many of the desktop owner's runs have not ended: the
// desktop's windows keep the system awake while there are any, and ask
// before a quit interrupts them. A form without a single local owner has
// none.
func (r *Runtime) ActiveRuns(ctx context.Context) (int, error) {
	if r.activeRuns == nil {
		return 0, nil
	}
	return r.activeRuns(ctx)
}

// DrainSignal closes when Drain begins; attempts yield at their next
// boundary.
func (r *Runtime) DrainSignal() <-chan struct{} { return r.drain }

func (r *Runtime) Start(ctx context.Context) error {
	for _, s := range r.steps {
		if err := s(ctx); err != nil {
			return err
		}
	}
	ln, err := net.Listen("tcp", r.listen)
	if err != nil {
		return err
	}
	var mln net.Listener
	if r.metricsListen != "" && r.metricsHandler != nil {
		mln, err = net.Listen("tcp", r.metricsListen)
		if err != nil {
			return errors.Join(err, ln.Close())
		}
	}
	var pln net.Listener
	if r.previewListen != "" && r.previewHandler != nil {
		pln, err = net.Listen("tcp", r.previewListen)
		if err != nil {
			if mln != nil {
				return errors.Join(err, mln.Close(), ln.Close())
			}
			return errors.Join(err, ln.Close())
		}
	}
	if pln != nil && r.onPreviewListen != nil {
		if tcpAddr, ok := pln.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
			r.onPreviewListen(uint16(tcpAddr.Port))
		}
	}
	if r.onListen != nil {
		if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
			r.onListen(uint16(tcpAddr.Port))
		}
	}
	srv := &http.Server{Handler: r.handler, ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	var (
		msrv    *http.Server
		maddr   string
		mserved chan error
	)
	if mln != nil {
		mux := http.NewServeMux()
		mux.Handle("/metrics", r.metricsHandler)
		msrv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		maddr = mln.Addr().String()
		mserved = make(chan error, 1)
		go func() { mserved <- msrv.Serve(mln) }()
	}

	var (
		psrv    *http.Server
		paddr   string
		pserved chan error
	)
	if pln != nil {
		psrv = &http.Server{Handler: r.previewHandler, ReadHeaderTimeout: 10 * time.Second}
		paddr = pln.Addr().String()
		pserved = make(chan error, 1)
		go func() { pserved <- psrv.Serve(pln) }()
	}

	r.mu.Lock()
	r.srv, r.addr, r.served = srv, ln.Addr().String(), served
	r.metricsSrv, r.metricsAddr, r.metricsServed = msrv, maddr, mserved
	r.previewSrv, r.previewAddr, r.previewServed = psrv, paddr, pserved
	r.mu.Unlock()
	// The loops outlive Start's ctx: Drain stops them.
	r.work.Start(context.WithoutCancel(ctx))
	return nil
}

// httpShutdownReserve is the maximum portion of Drain's deadline reserved for
// graceful HTTP listener shutdown so an exhausting work.Drain never hands an
// already-expired context to srv.Shutdown.
const httpShutdownReserve = 2 * time.Second

// Drain lets attempts yield until ctx's deadline (minus a bounded HTTP
// shutdown reserve), then shuts the listener down, forcing open streams closed
// at the deadline.
func (r *Runtime) Drain(ctx context.Context) error {
	r.drainOnce.Do(func() { close(r.drain) })
	grace := 20 * time.Second
	workCtx := ctx
	if dl, ok := ctx.Deadline(); ok {
		remaining := time.Until(dl)
		grace = remaining
		if remaining > 0 {
			reserve := min(httpShutdownReserve, remaining/4)
			if workGrace := remaining - reserve; workGrace > 0 {
				grace = workGrace
				var cancelWork context.CancelFunc
				workCtx, cancelWork = context.WithTimeout(ctx, workGrace)
				defer cancelWork()
			}
		}
	}
	forced := r.work.Drain(workCtx, grace)
	r.mu.Lock()
	srv, msrv, psrv := r.srv, r.metricsSrv, r.previewSrv
	r.mu.Unlock()
	var err error
	if forced > 0 {
		err = errors.Join(err, fmt.Errorf("wire: %d work attempts past drain deadline: %w", forced, context.DeadlineExceeded))
	}
	if srv != nil {
		if serr := srv.Shutdown(ctx); serr != nil {
			err = errors.Join(err, serr, srv.Close())
		}
	}
	if psrv != nil {
		if perr := psrv.Shutdown(ctx); perr != nil {
			err = errors.Join(err, perr, psrv.Close())
		}
	}
	if msrv != nil {
		if merr := msrv.Shutdown(ctx); merr != nil {
			err = errors.Join(err, merr, msrv.Close())
		}
	}
	return err
}

// Close releases the listener, then the providers the stack opened; it
// does not close the store.
func (r *Runtime) Close() error {
	r.mu.Lock()
	srv, served := r.srv, r.served
	msrv, mserved := r.metricsSrv, r.metricsServed
	psrv, pserved := r.previewSrv, r.previewServed
	release := r.release
	r.srv, r.metricsSrv, r.previewSrv, r.release = nil, nil, nil, nil
	r.mu.Unlock()
	var err error
	if srv != nil {
		err = srv.Close()
		if s := <-served; !errors.Is(s, http.ErrServerClosed) {
			err = errors.Join(err, s)
		}
	}
	if psrv != nil {
		err = errors.Join(err, psrv.Close())
		if s := <-pserved; !errors.Is(s, http.ErrServerClosed) {
			err = errors.Join(err, s)
		}
	}
	if msrv != nil {
		err = errors.Join(err, msrv.Close())
		if s := <-mserved; !errors.Is(s, http.ErrServerClosed) {
			err = errors.Join(err, s)
		}
	}
	for _, c := range release {
		err = errors.Join(err, c.Close())
	}
	return err
}

func (r *Runtime) Handler() http.Handler { return r.handler }

func (r *Runtime) Capabilities() hostdomain.Capabilities {
	if r.capsFn != nil {
		return r.capsFn()
	}
	return r.caps
}

// Addr is the bound address, valid after Start.
func (r *Runtime) Addr() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addr
}

// MetricsAddr is the bound address of the dedicated metrics listener, valid
// after Start when MetricsAddr was configured, or "" otherwise.
func (r *Runtime) MetricsAddr() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.metricsAddr
}

// PreviewAddr is the bound address of the dedicated preview listener, valid
// after Start when PreviewListen was configured, or "" otherwise.
func (r *Runtime) PreviewAddr() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.previewAddr
}
