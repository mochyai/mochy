package wire

import (
	"context"
	"log/slog"

	clientapp "github.com/mochyai/mochy/internal/clientexec/app"
	clientsql "github.com/mochyai/mochy/internal/clientexec/data/sql"
	clientdomain "github.com/mochyai/mochy/internal/clientexec/domain"
	clientegress "github.com/mochyai/mochy/internal/clientexec/egress"
	clientworker "github.com/mochyai/mochy/internal/clientexec/worker"
	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// ClientExecutor configures the browser direct-send executor when enabled.
type ClientExecutor struct {
	AllowedOrigins         []string
	ConnectsPerMinute      int
	LeasesPerMinute        int
	RequestsPerMinute      int
	TransferBytesPerMinute int64
}

type clientExecStack struct {
	Store   *clientsql.Store
	Service *clientapp.Service
	cfg     *ClientExecutor
}

func buildClientExec(db store.DB, keys Keys, clk kernel.Clock, cfg *ClientExecutor) (*clientExecStack, error) {
	if cfg == nil {
		return nil, nil
	}
	box, err := sealbox.New(keys.EgressRelay)
	if err != nil {
		return nil, err
	}
	st := clientsql.New(db)
	svc, err := clientapp.New(clientapp.Config{
		DB:     db,
		Store:  st,
		Sealer: box,
		Clock:  clk,
		Limits: clientdomain.RateLimits{
			ConnectsPerMinute:      cfg.ConnectsPerMinute,
			LeasesPerMinute:        cfg.LeasesPerMinute,
			RequestsPerMinute:      cfg.RequestsPerMinute,
			TransferBytesPerMinute: cfg.TransferBytesPerMinute,
		},
		Log: slog.Default(),
	})
	if err != nil {
		return nil, err
	}
	return &clientExecStack{Store: st, Service: svc, cfg: cfg}, nil
}

func (c *clientExecStack) Drain(ctx context.Context) error {
	if c == nil || c.Service == nil {
		return nil
	}
	return c.Service.Drain(ctx)
}

func (c *clientExecStack) sender(clk kernel.Clock) egress.Sender {
	if c == nil || c.Service == nil {
		return nil
	}
	return clientegress.NewBrowserSender(c.Service, clk)
}

func (c *clientExecStack) kinds(clock kernel.Clock) []workapp.KindReg {
	if c == nil || c.Service == nil {
		return nil
	}
	return clientworker.Kinds(c.Service.PurgeExpired, clock)
}

func (c *clientExecStack) joinSweep(ctx context.Context, tx store.Tx, q clientworker.Enqueuer) error {
	if c == nil || c.Service == nil {
		return nil
	}
	return clientworker.JoinSweep(ctx, tx, q)
}
