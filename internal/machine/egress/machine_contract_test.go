//go:build darwin || linux || windows

package egress_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/egress/egresstest"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	machineegress "github.com/mochyai/mochy/internal/machine/egress"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	machineproto "github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/inproc"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/contract"
)

var _ egress.Sender = (*machineegress.MachineSender)(nil)

// TestMachineSenderContract runs the egress contract against the machine
// sender over the real machine service and store, a host connected
// in-process to hostexec and announcing the relay, as a paired computer
// connects.
func TestMachineSenderContract(t *testing.T) {
	matrix.Run(t, []store.Migrations{machinesql.Migrations()}, func(t *testing.T, db store.DB) {
		svc := machineService(t, db)
		owner := kernel.OwnerID("o-" + randHex())
		online := relayHost(t, svc, owner, machinedomain.Capabilities{Exec: true, HTTPRelay: true})
		noRelay := relayHost(t, svc, owner, machinedomain.Capabilities{Exec: true})
		offline, err := svc.RegisterLocal(t.Context(), owner, machinedomain.InstallID("i-"+randHex()), machinedomain.Metadata{})
		if err != nil {
			t.Fatal(err)
		}
		s := machineegress.NewMachineSender(svc, domain.Guard{AnyHTTP: true, MaxRequestBytes: 1 << 20, MaxHeaderBytes: 64 << 10}, wallclock.Clock{})
		target := func(m kernel.MachineID) egress.Target {
			return egress.Target{Location: egress.LocationMachine, Owner: owner, Machine: m}
		}
		egresstest.Run(t, egresstest.Provider{
			Caps: egresstest.Caps{PreciseFailure: true, RawRedirect: true},
			NotApplicable: contract.NotApplicable{
				"ForbiddenHeaders": "the computer sends every header but the hop-by-hop ones, as the server does",
				"PrivateBlock":     "a computer reaching its own network is the point; the cloud's policy is the server's",
			},
			New: func(*testing.T) (egress.Sender, egress.Target) { return s, target(online) },
			NotReady: func(*testing.T) []egresstest.NotReadyCase {
				other := target(online)
				other.Owner = "stranger"
				none := target(online)
				none.Owner = ""
				return []egresstest.NotReadyCase{
					{Name: "Offline", Sender: s, Target: target(offline), Reason: egress.ReasonMachineOffline},
					{Name: "NoRelay", Sender: s, Target: target(noRelay), Reason: egress.ReasonMachineNoRelay},
					{Name: "AnotherOwners", Sender: s, Target: other, Reason: egress.ReasonMachineRevoked},
					{Name: "NoPrincipal", Sender: s, Target: none, Reason: egress.ReasonMachineRevoked},
				}
			},
		})
	})
}

func machineService(t *testing.T, db store.DB) *machineapp.Service {
	t.Helper()
	st := machinesql.New(db)
	svc, err := machineapp.New(machineapp.Config{Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: plainSealer{},
		Holds: db.Process(), Clock: wallclock.Clock{},
		Supported: machinedomain.SupportedThrough(machinedomain.ProtocolVersion(machineproto.Current))})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// relayHost registers a host of owner and connects it to svc in-process,
// announcing caps. It dials directly: the suite's upstreams are local and
// must not reach a proxy.
func relayHost(t *testing.T, svc *machineapp.Service, owner kernel.OwnerID, caps machinedomain.Capabilities) kernel.MachineID {
	t.Helper()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: "boot", Shell: "/bin/sh", HTTP: tr})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id, err := svc.RegisterLocal(ctx, owner, machinedomain.InstallID("i-"+randHex()), machinedomain.Metadata{})
	if err != nil {
		t.Fatal(err)
	}
	link, err := inproc.DialWith(ctx, svc, x, id, caps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		x.Close()
		_ = link.Close(context.Background())
	})
	return id
}

// plainSealer stores headers as JSON: nothing here needs them secret.
type plainSealer struct{}

func (plainSealer) Seal(_ machinedomain.CallID, h http.Header) (machinedomain.SealedHeaders, error) {
	return json.Marshal(h)
}

func (plainSealer) Open(_ machinedomain.CallID, s machinedomain.SealedHeaders) (http.Header, error) {
	var h http.Header
	return h, json.Unmarshal(s, &h)
}

func randHex() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}
