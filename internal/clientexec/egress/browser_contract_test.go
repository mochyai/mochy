package egress_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"

	clientapp "github.com/mochyai/mochy/internal/clientexec/app"
	clientsql "github.com/mochyai/mochy/internal/clientexec/data/sql"
	clientdomain "github.com/mochyai/mochy/internal/clientexec/domain"
	clientegress "github.com/mochyai/mochy/internal/clientexec/egress"
	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/egress/egresstest"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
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
			DB:     db,
			Store:  clientsql.New(db),
			Sealer: box,
			Clock:  wallclock.Clock{},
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
		sess, err := svc.Attach(t.Context(), owner, "browser-tab-1", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID
		t.Cleanup(func() { svc.Detach(context.Background(), owner, execID) })

		sender := clientegress.NewBrowserSender(svc, wallclock.Clock{})
		target := egress.Target{Location: egress.LocationBrowser, Owner: owner}

		egresstest.Run(t, egresstest.Provider{
			Caps: egresstest.Caps{RawRedirect: true, ForbiddenHeaders: true},
			NotApplicable: contract.NotApplicable{
				"PrivateBlock":   "browser fetch executes from the user's own browser network context",
				"PreciseFailure": "browser Fetch API throws an indistinguishable TypeError for both pre-connect and mid-request network errors, requiring conservative MaybeSent=true",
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

func TestBrowserSenderPathTraversalAndForbiddenHeaders(t *testing.T) {
	matrix.One(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		box, err := sealbox.New(bytes.Repeat([]byte{0x12}, sealbox.KeySize))
		if err != nil {
			t.Fatal(err)
		}
		svc, err := clientapp.New(clientapp.Config{
			DB:     db,
			Store:  clientsql.New(db),
			Sealer: box,
			Clock:  wallclock.Clock{},
		})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-guard")
		sess, err := svc.Attach(t.Context(), owner, "tab-guard", &loopbackBrowserConn{svc: svc})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { svc.Detach(context.Background(), owner, sess.ExecutorID) })

		sender := clientegress.NewBrowserSender(svc, wallclock.Clock{})
		target := egress.Target{Location: egress.LocationBrowser, Owner: owner}

		// Empty r.Bound must be strictly refused before send (no defaulting to r.URL).
		_, err = sender.Send(t.Context(), target, egress.Request{
			Method: http.MethodPost,
			URL:    "https://api.example.com/v1/messages",
		})
		var emptyBoundErr *egress.Error
		if !errors.As(err, &emptyBoundErr) || emptyBoundErr.Reason != egress.ReasonInvalidRequest || emptyBoundErr.MaybeSent {
			t.Fatalf("Send(empty Bound) = %v, want ReasonInvalidRequest MaybeSent=false", err)
		}

		// Path traversal via raw ".." and percent-encoded "%2e%2e" must be refused before send.
		for _, badURL := range []string{
			"https://api.example.com/v1/../admin",
			"https://api.example.com/v1/%2e%2e/admin",
		} {
			_, err := sender.Send(t.Context(), target, egress.Request{
				Method: http.MethodPost,
				URL:    badURL,
				Bound:  "https://api.example.com/v1",
			})
			var ee *egress.Error
			if !errors.As(err, &ee) || ee.Reason != egress.ReasonInvalidRequest || ee.MaybeSent {
				t.Fatalf("Send(%q) = %v, want ReasonInvalidRequest MaybeSent=false", badURL, err)
			}
		}

		// Forbidden browser headers (Cookie, Origin, Sec-Fetch-Mode, Proxy-Authorization) must be refused.
		for _, hdr := range []http.Header{
			{"Cookie": {"sid=secret"}},
			{"Origin": {"https://evil.example.com"}},
			{"Sec-Fetch-Mode": {"cors"}},
			{"Proxy-Authorization": {"Basic abc"}},
		} {
			_, err := sender.Send(t.Context(), target, egress.Request{
				Method: http.MethodPost,
				URL:    "https://api.example.com/v1/messages",
				Bound:  "https://api.example.com/v1",
				Header: hdr,
			})
			var ee *egress.Error
			if !errors.As(err, &ee) || ee.Reason != egress.ReasonForbiddenHeader || ee.MaybeSent {
				t.Fatalf("Send(%v) = %v, want ReasonForbiddenHeader MaybeSent=false", hdr, err)
			}
		}
	})
}

func TestBrowserSenderCallerLostAndPrivateCallerLifecycle(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		box, err := sealbox.New(bytes.Repeat([]byte{0x13}, sealbox.KeySize))
		if err != nil {
			t.Fatal(err)
		}
		svc, err := clientapp.New(clientapp.Config{
			DB:     db,
			Store:  clientsql.New(db),
			Sealer: box,
			Clock:  wallclock.Clock{},
		})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-caller-egress")
		var execID clientdomain.ExecutorID
		conn := &staticBrowserConn{svc: svc, execID: &execID}
		sess, err := svc.Attach(t.Context(), owner, "tab-caller", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID
		t.Cleanup(func() { svc.Detach(context.Background(), owner, execID) })

		sender := clientegress.NewBrowserSender(svc, wallclock.Clock{})

		// 1. Dead explicit t.Caller maps to ReasonCallerLost.
		deadCaller := kernel.LeaseRef{Key: "run/dead-caller", Gen: 9}
		_, err = sender.Send(t.Context(), egress.Target{
			Location: egress.LocationBrowser,
			Owner:    owner,
			Caller:   &deadCaller,
		}, egress.Request{
			Method: http.MethodPost,
			URL:    "https://api.example.com/v1/messages",
			Bound:  "https://api.example.com/v1",
		})
		var ee *egress.Error
		if !errors.As(err, &ee) || ee.Reason != egress.ReasonCallerLost {
			t.Fatalf("dead Caller err = %v, want ReasonCallerLost", err)
		}

		// 2. Nil t.Caller with Request.ID acquires private caller lease and forgets it after body completion.
		reqID := kernel.RequestID("req-private-1")
		resp, err := sender.Send(t.Context(), egress.Target{
			Location: egress.LocationBrowser,
			Owner:    owner,
		}, egress.Request{
			ID:     reqID,
			Method: http.MethodPost,
			URL:    "https://api.example.com/v1/messages",
			Bound:  "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatalf("private caller Send: %v", err)
		}
		// While body is open, private caller lease must be live.
		var liveDuring bool
		if err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
			infos, rerr := db.Leases().Get(snap, relayapp.PrivateCallerKey(reqID))
			if rerr != nil {
				return rerr
			}
			liveDuring = len(infos) == 1 && infos[0].Live
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !liveDuring {
			t.Fatal("private caller lease was not live while response body was open")
		}
		for _, cerr := range resp.Body {
			if cerr != nil {
				t.Fatal(cerr)
			}
		}
		// After body drains, private caller lease must be released and forgotten.
		var leftAfter int
		if err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
			infos, rerr := db.Leases().Get(snap, relayapp.PrivateCallerKey(reqID))
			if rerr != nil {
				return rerr
			}
			leftAfter = len(infos)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if leftAfter != 0 {
			t.Fatalf("private caller lease rows after body drain = %d, want 0", leftAfter)
		}
	})
}

type staticBrowserConn struct {
	svc    *clientapp.Service
	execID *clientdomain.ExecutorID
}

func (c *staticBrowserConn) SendCall(_ context.Context, callID clientdomain.CallID, _ clientdomain.CallSpec) (bool, error) {
	go func() {
		c.svc.OnResponseHead(*c.execID, callID, clientdomain.ResponseHead{Status: http.StatusOK})
		c.svc.OnResponseChunk(*c.execID, callID, []byte("ok"))
		c.svc.OnResponseEnd(*c.execID, callID)
	}()
	return true, nil
}
func (c *staticBrowserConn) CancelCall(clientdomain.CallID) {}
func (c *staticBrowserConn) Close()                         {}

type loopbackBrowserConn struct {
	svc    *clientapp.Service
	execID *clientdomain.ExecutorID
	client *http.Client
	mu     sync.Mutex
	cancel map[clientdomain.CallID]context.CancelFunc
}

func (c *loopbackBrowserConn) SendCall(ctx context.Context, callID clientdomain.CallID, spec clientdomain.CallSpec) (bool, error) {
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
	return true, nil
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

type errorAfterSendConn struct {
	svc    *clientapp.Service
	execID *clientdomain.ExecutorID
	code   string
}

func (c *errorAfterSendConn) SendCall(_ context.Context, callID clientdomain.CallID, _ clientdomain.CallSpec) (bool, error) {
	go c.svc.OnCallError(*c.execID, callID, c.code, "from browser")
	return true, nil
}
func (c *errorAfterSendConn) CancelCall(clientdomain.CallID) {}
func (c *errorAfterSendConn) Close()                         {}

func TestBrowserSenderPostSendBusyAndInvalidAreInterruptedMaybeSent(t *testing.T) {
	matrix.One(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		box, err := sealbox.New(bytes.Repeat([]byte{0x14}, sealbox.KeySize))
		if err != nil {
			t.Fatal(err)
		}
		svc, err := clientapp.New(clientapp.Config{
			DB:     db,
			Store:  clientsql.New(db),
			Sealer: box,
			Clock:  wallclock.Clock{},
		})
		if err != nil {
			t.Fatal(err)
		}
		sender := clientegress.NewBrowserSender(svc, wallclock.Clock{})

		for _, code := range []string{"executor_busy", "invalid_request"} {
			t.Run(code, func(t *testing.T) {
				owner := kernel.OwnerID("owner-postsend-" + code)
				var execID clientdomain.ExecutorID
				conn := &errorAfterSendConn{svc: svc, execID: &execID, code: code}
				sess, err := svc.Attach(t.Context(), owner, clientdomain.InstanceID("tab-"+code), conn)
				if err != nil {
					t.Fatal(err)
				}
				execID = sess.ExecutorID
				t.Cleanup(func() { svc.Detach(context.Background(), owner, execID) })

				_, err = sender.Send(t.Context(), egress.Target{
					Location: egress.LocationBrowser,
					Owner:    owner,
				}, egress.Request{
					Method: http.MethodPost,
					URL:    "https://api.example.com/v1/messages",
					Bound:  "https://api.example.com/v1",
				})
				var ee *egress.Error
				if !errors.As(err, &ee) || ee.Kind != egress.KindInterrupted || !ee.MaybeSent {
					t.Fatalf("Send(%s after write) = %+v, want KindInterrupted MaybeSent=true", code, err)
				}
			})
		}
	})
}
