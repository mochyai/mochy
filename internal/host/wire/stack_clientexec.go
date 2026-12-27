package wire

import (
	"log/slog"

	clientapp "github.com/mochyai/mochy/internal/clientexec/app"
	clientseal "github.com/mochyai/mochy/internal/clientexec/data/sealbox"
	clientsql "github.com/mochyai/mochy/internal/clientexec/data/sql"
	clientegress "github.com/mochyai/mochy/internal/clientexec/egress"
	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// ClientExecutor configures the browser direct-send executor when enabled.
type ClientExecutor struct {
	AllowedOrigins []string
	MaxConcurrency int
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
	box, err := clientseal.New(keys.EgressRelay)
	if err != nil {
		return nil, err
	}
	st := clientsql.New(db)
	holder := ""
	if db.Process() != nil {
		holder = db.Process().Holder()
	}
	svc, err := clientapp.New(clientapp.Config{
		Store:          st,
		Sealer:         box,
		Clock:          clk,
		Holder:         holder,
		MaxConcurrency: cfg.MaxConcurrency,
		Log:            slog.Default(),
	})
	if err != nil {
		return nil, err
	}
	return &clientExecStack{Store: st, Service: svc, cfg: cfg}, nil
}

func (c *clientExecStack) sender(clk kernel.Clock) egress.Sender {
	if c == nil || c.Service == nil {
		return nil
	}
	return clientegress.NewBrowserSender(c.Service, clk)
}
