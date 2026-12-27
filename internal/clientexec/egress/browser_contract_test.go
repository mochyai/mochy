package egress_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sync"
	"testing"

	clientapp "github.com/mochyai/mochy/internal/clientexec/app"
	"github.com/mochyai/mochy/internal/clientexec/data/sealbox"
	clientsql "github.com/mochyai/mochy/internal/clientexec/data/sql"
	clientdomain "github.com/mochyai/mochy/internal/clientexec/domain"
	clientegress "github.com/mochyai/mochy/internal/clientexec/egress"
	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/egress/egresstest"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/contract"
)

var _ egress.Sender = (*clientegress.BrowserSender)(nil)

func TestBrowserSenderContract(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		box, err := sealbox.New(bytes.Repeat([]byte{0x11}, sealbox.KeySize))
		if err != nil {
			t.Fatal(err)
		}
		svc, err := clientapp.New(clientapp.Config{
			Store:  clientsql.New(db),
			Sealer: box,
			Clock:  wallclock.Clock{},
			Holder: "test-holder",
		})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-contract")
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		client := &http.Client{
			Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		var execID clientdomain.ExecutorID
		conn := &loopbackBrowserConn{svc: svc, execID: &execID, client: client}
		lease, err := svc.Attach(t.Context(), owner, "browser-tab-1", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = lease.ExecutorID
		t.Cleanup(func() { svc.Detach(context.Background(), owner, execID) })

		sender := clientegress.NewBrowserSender(svc, wallclock.Clock{})
		target := egress.Target{Location: egress.LocationBrowser, Owner: owner}

		egresstest.Run(t, egresstest.Provider{
			Caps: egresstest.Caps{RawRedirect: true},
			NotApplicable: contract.NotApplicable{
				"ForbiddenHeaders": "browser fetch enforces forbidden request headers natively in the user agent",
				"PrivateBlock":     "browser fetch executes from the user's own browser network context",
				"PreciseFailure":   "browser Fetch API throws an indistinguishable TypeError for both pre-connect and mid-request network errors, requiring conservative MaybeSent=true",
			},
			New: func(*testing.T) (egress.Sender, egress.Target) { return sender, target },
			NotReady: func(*testing.T) []egresstest.NotReadyCase {
				return []egresstest.NotReadyCase{
					{Name: "NoExecutor", Sender: sender, Target: egress.Target{Location: egress.LocationBrowser, Owner: "stranger"}, Reason: egress.ReasonNoBrowserExecutor},
					{Name: "NoPrincipal", Sender: sender, Target: egress.Target{Location: egress.LocationBrowser}, Reason: egress.ReasonNoBrowserExecutor},
				}
			},
		})
	})
}

type loopbackBrowserConn struct {
	svc    *clientapp.Service
	execID *clientdomain.ExecutorID
	client *http.Client
	mu     sync.Mutex
	cancel map[clientdomain.CallID]context.CancelFunc
}

func (c *loopbackBrowserConn) SendCall(ctx context.Context, callID clientdomain.CallID, spec clientdomain.CallSpec) error {
	reqCtx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	if c.cancel == nil {
		c.cancel = map[clientdomain.CallID]context.CancelFunc{}
	}
	c.cancel[callID] = cancel
	c.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			c.mu.Lock()
			delete(c.cancel, callID)
			c.mu.Unlock()
		}()
		var body io.Reader
		if spec.Method != http.MethodGet && spec.Method != http.MethodHead {
			body = bytes.NewReader(spec.Body)
		}
		req, err := http.NewRequestWithContext(reqCtx, spec.Method, spec.URL, body)
		if err != nil {
			c.svc.OnCallError(*c.execID, callID, "CLIENT_FETCH_FAILED", err.Error())
			return
		}
		for k, vals := range spec.Header {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		resp, err := c.client.Do(req)
		if err != nil {
			c.svc.OnCallError(*c.execID, callID, "CLIENT_FETCH_FAILED", err.Error())
			return
		}
		defer func() { _ = resp.Body.Close() }() // closing test HTTP response
		c.svc.OnResponseHead(*c.execID, callID, clientdomain.ResponseHead{Status: resp.StatusCode, Header: resp.Header.Clone()})
		buf := make([]byte, 8192)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				c.svc.OnResponseChunk(*c.execID, callID, buf[:n])
			}
			if rerr == io.EOF {
				c.svc.OnResponseEnd(*c.execID, callID)
				return
			}
			if rerr != nil {
				c.svc.OnCallError(*c.execID, callID, "CLIENT_FETCH_FAILED", rerr.Error())
				return
			}
		}
	}()
	return nil
}

func (c *loopbackBrowserConn) CancelCall(callID clientdomain.CallID) {
	c.mu.Lock()
	cancel := c.cancel[callID]
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *loopbackBrowserConn) Close() {}
