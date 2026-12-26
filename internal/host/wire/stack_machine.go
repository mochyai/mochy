package wire

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/data/sealbox"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	machineegress "github.com/mochyai/mochy/internal/machine/egress"
	machineexec "github.com/mochyai/mochy/internal/machine/execenv"
	machinehttp "github.com/mochyai/mochy/internal/machine/httpapi"
	"github.com/mochyai/mochy/internal/machine/proto"
	machineworker "github.com/mochyai/mochy/internal/machine/worker"
	machinews "github.com/mochyai/mochy/internal/machine/ws"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// supportedProtocol is every minor of the frame protocol's current major.
var supportedProtocol = machinedomain.SupportedThrough(machinedomain.ProtocolVersion(proto.Current))

// Machines turns on user machines (the old machines.enabled): pairing,
// the daemon WebSocket, the device routes and machine.sweep. Zero values
// take the old defaults.
type Machines struct {
	MaxMachinesPerUser int
	// MaxMessageBytes bounds a daemon's message once it is verified.
	MaxMessageBytes int64
	PingInterval    time.Duration
	// Grace is how long calls wait for a dropped daemon; nil is the
	// default, zero fails them at once.
	Grace *time.Duration
	// Pairing limits, per minute.
	PairingStartsPerIP    int64
	PairingStarts         int64
	PairingLookupsPerUser int64
	// DownloadURL is where the web page tells users to get the client.
	DownloadURL string
}

// machineStack is the machine context and its execenv provider; Daemon is
// the pairing routes and the daemon WebSocket, nil without user machines.
type machineStack struct {
	Store    *machinesql.Store
	Service  *machineapp.Service
	Provider *machineexec.Provider
	Daemon   http.Handler
	cfg      *Machines
}

func buildMachine(db store.DB, keys Keys, clk kernel.Clock, cfg *Machines, siteURL string, trusted httpkit.TrustedProxies) (*machineStack, error) {
	box, err := sealbox.New(keys.MachineRelay)
	if err != nil {
		return nil, err
	}
	st := machinesql.New(db)
	c := machineapp.Config{Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: box,
		Holds: db.Process(), Clock: clk, Supported: supportedProtocol}
	if cfg != nil {
		c.Grace, c.StartupWait = machineapp.GraceOf(cfg.Grace), machineapp.DefaultStartupWait
		c.Pairing = machineapp.PairingConfig{MaxMachinesPerUser: cfg.MaxMachinesPerUser,
			StartsPerIP: cfg.PairingStartsPerIP, Starts: cfg.PairingStarts, LookupsPerUser: cfg.PairingLookupsPerUser}
	}
	svc, err := machineapp.New(c)
	if err != nil {
		return nil, err
	}
	var maxMsg int64
	if cfg != nil {
		maxMsg = cfg.MaxMessageBytes
	}
	m := &machineStack{
		Store: st, Service: svc,
		Provider: machineexec.New(svc, clk, 0, machinews.MessageLimit(maxMsg)),
		cfg:      cfg,
	}
	if cfg != nil {
		log := slog.Default()
		mux := http.NewServeMux()
		mux.Handle("/machine/v1/pair/", machinehttp.Handler(machinehttp.Config{Service: svc, SiteURL: siteURL, Peers: trusted, Log: log}))
		ws := machinews.Handler(machinews.Config{Service: svc, Clock: clk, MaxMessageBytes: cfg.MaxMessageBytes,
			PingInterval: cfg.PingInterval, Peers: trusted, Log: log})
		mux.Handle("/machine/", ws)
		m.Daemon = mux
	}
	return m, nil
}

// sender is the machine location's egress: model requests relayed from
// the owner's computer, within the call frame the daemon reads. Plain http
// goes anywhere: a model server on the computer's own network is the
// point.
func (m *machineStack) sender(clk kernel.Clock) *machineegress.MachineSender {
	var max int64
	if m.cfg != nil {
		max = m.cfg.MaxMessageBytes
	}
	g := egressdomain.Guard{AnyHTTP: true, MaxRequestBytes: machinedomain.RelayBodyBudget(machinews.MessageLimit(max)),
		MaxHeaderBytes: machinedomain.RelayMaxHeaderBytes}
	return machineegress.NewMachineSender(m.Service, g, clk)
}

// kinds is machine.sweep when user machines are on.
func (m *machineStack) kinds(clock kernel.Clock) []workapp.KindReg {
	if m.cfg == nil {
		return nil
	}
	return machineworker.Kinds(m.Service.Sweep, clock)
}

// joinSweep queues machine.sweep when user machines are on.
func (m *machineStack) joinSweep(ctx context.Context, tx store.Tx, q machineworker.Enqueuer) error {
	if m.cfg == nil {
		return nil
	}
	return machineworker.JoinSweep(ctx, tx, q)
}

// downloadURL is the device routes' client folder; "" without machines.
func (m *machineStack) downloadURL() string {
	if m.cfg == nil {
		return ""
	}
	return m.cfg.DownloadURL
}
