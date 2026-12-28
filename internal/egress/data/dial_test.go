package data

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/testkit"
)

// fakeDNS answers the A queries one after another with ips, the last one
// again once they are used up, and every other query with no records. An
// invalid ip answers NXDOMAIN. It serves plain UDP on loopback and returns
// its address.
func fakeDNS(t *testing.T, ips ...netip.Addr) string {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 512)
		for asked := 0; ; {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			resp, qtype := dnsAnswer(buf[:n], ips[min(asked, len(ips)-1)])
			if qtype == 1 {
				asked++
			}
			if resp != nil {
				pc.WriteTo(resp, from)
			}
		}
	}()
	return pc.LocalAddr().String()
}

// dnsAnswer builds the reply to a single-question query (RFC 1035 4.1) and
// returns the question's type.
func dnsAnswer(q []byte, ip netip.Addr) ([]byte, uint16) {
	if len(q) < 12 {
		return nil, 0
	}
	end := 12
	for end < len(q) && q[end] != 0 {
		end += int(q[end]) + 1
	}
	end += 5 // root label, QTYPE, QCLASS
	if end > len(q) {
		return nil, 0
	}
	qtype := binary.BigEndian.Uint16(q[end-4:])
	resp := append([]byte{}, q[:2]...)
	resp = append(resp, 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0)
	resp = append(resp, q[12:end]...)
	if !ip.IsValid() {
		resp[3] = 0x83 // recursion available, NXDOMAIN
		return resp, qtype
	}
	if qtype != 1 {
		return resp, qtype
	}
	binary.BigEndian.PutUint16(resp[6:], 1)
	a := ip.As4()
	// name pointer to offset 12, type A, class IN, TTL 60, rdlength 4
	resp = append(resp, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
	return append(resp, a[:]...), qtype
}

func resolverAt(addr string) *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "udp", addr)
	}}
}

// DNS failure belongs to the transport: the sender contracts already
// exercise pre-connect failures, without depending on the host resolver.
func TestDialResolutionFailureIsNotSent(t *testing.T) {
	tr := newTransport(resolverAt(fakeDNS(t, netip.Addr{})))
	tr.open.Proxy = nil
	t.Cleanup(tr.CloseIdleConnections)
	resp, phase, err := tr.Do(t.Context(), post("http://unresolvable.example/v1"), domain.NetPolicy{})
	dnsErr, ok := errors.AsType[*net.DNSError](err)
	if resp != nil || !ok || !dnsErr.IsNotFound || phase != domain.PhaseResolving {
		t.Fatalf("response=%v phase=%v err=%v, want NXDOMAIN before connecting", resp, phase, err)
	}
}

// A hostname that resolves to the metadata address is refused at dial time
// even when private networks are allowed (the single form), and nothing is
// sent.
func TestDialRefusesHostResolvingToMetadata(t *testing.T) {
	dns := fakeDNS(t, netip.MustParseAddr("169.254.169.254"))
	tr := newTransport(resolverAt(dns))
	t.Cleanup(tr.CloseIdleConnections)

	resp, phase, err := tr.Do(t.Context(), post("http://metadata.mochy-test.example/v1"), domain.NetPolicy{})
	if resp != nil {
		t.Fatalf("Do returned a response with status %d", resp.Status)
	}
	var e *domain.Error
	if !errors.As(err, &e) || e.Reason != domain.ReasonPrivateNetwork {
		t.Fatalf("err = %v, want a ReasonPrivateNetwork refusal", err)
	}
	if !errors.Is(err, domain.ErrPrivateNetworkBlocked) {
		t.Fatalf("err = %v, want ErrPrivateNetworkBlocked", err)
	}
	if phase >= domain.PhaseConnAcquired {
		t.Fatalf("phase = %d, want before ConnAcquired", phase)
	}
}

// The address is judged where it is dialed, not where the host name was
// first checked: a name whose answer changes between connections, the way
// a rebinding attacker's does, is refused on the connection that gets the
// metadata address, and a refusal does not stick to the name.
func TestDialChecksEachConnectionsAddress(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	dns := fakeDNS(t, netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("127.0.0.1"))
	tr := newTransport(resolverAt(dns))
	tr.open.Proxy = nil
	// Every request dials: a kept connection would skip the name.
	tr.open.DisableKeepAlives = true
	t.Cleanup(tr.CloseIdleConnections)
	url := "http://rebind.mochy-test.example:" + port + "/v1"

	for i, want := range []bool{true, false, true} {
		resp, phase, err := tr.Do(t.Context(), post(url), domain.NetPolicy{})
		if want {
			if err != nil {
				t.Fatalf("lookup %d: %v, want the loopback answer to be dialed", i+1, err)
			}
			for range resp.Body {
			}
			continue
		}
		var e *domain.Error
		if resp != nil || !errors.As(err, &e) || e.Reason != domain.ReasonPrivateNetwork || phase >= domain.PhaseConnAcquired {
			t.Fatalf("lookup %d: response=%v phase=%v err=%v, want a refusal before a connection", i+1, resp, phase, err)
		}
	}
	if n := hits.Load(); n != 2 {
		t.Fatalf("upstream saw %d requests, want the two on loopback and none from the metadata lookup", n)
	}
}

// A connection dialed under one policy is never reused under the other: a
// request that must not reach private networks does not ride on an idle
// connection an open request left to one.
func TestBlockingRequestDoesNotReuseAnOpenConnection(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	tr := New()
	tr.open.Proxy = nil
	t.Cleanup(tr.CloseIdleConnections)

	var idle atomic.Bool
	trace := &httptrace.ClientTrace{PutIdleConn: func(error) { idle.Store(true) }}
	ctx := httptrace.WithClientTrace(t.Context(), trace)
	resp, _, err := tr.Do(ctx, post(srv.URL), domain.NetPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	for range resp.Body {
	}
	testkit.Eventually(t, "the open connection to be kept idle", 10*time.Second, idle.Load)

	resp, _, err = tr.Do(t.Context(), post(srv.URL), domain.NetPolicy{BlockPrivateNetworks: true})
	var e *domain.Error
	if resp != nil || !errors.As(err, &e) || e.Reason != domain.ReasonPrivateNetwork {
		t.Fatalf("response=%v err=%v, want the loopback refused under the blocking policy", resp, err)
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("upstream saw %d requests, want only the open one", n)
	}
}

// Even when BlockPrivateNetworks is false and an HTTP proxy is configured,
// requests targeting cloud metadata, link-local, or other always-refused IPs
// are rejected before touching the proxy.
func TestOpenProxyBlocksMetadataAndAlwaysRefusedTargets(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxySrv.Close)
	proxyURL, err := url.Parse(proxySrv.URL)
	if err != nil {
		t.Fatal(err)
	}

	dns := fakeDNS(t, netip.MustParseAddr("169.254.169.254"))
	tr := newTransport(resolverAt(dns))
	tr.open.Proxy = http.ProxyURL(proxyURL)
	t.Cleanup(tr.CloseIdleConnections)

	targets := []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://[fe80::1]/",
		"http://[64:ff9b::a9fe:a9fe]/",
		"http://metadata.mochy-test.example/latest/meta-data/",
	}
	for _, raw := range targets {
		resp, phase, err := tr.Do(t.Context(), post(raw), domain.NetPolicy{})
		if resp != nil {
			t.Fatalf("%s: got response %d, want blocked", raw, resp.Status)
		}
		var e *domain.Error
		if !errors.As(err, &e) || e.Reason != domain.ReasonPrivateNetwork || phase >= domain.PhaseConnAcquired {
			t.Fatalf("%s: phase=%d err=%v, want ReasonPrivateNetwork before connect", raw, phase, err)
		}
	}
	if n := proxyHits.Load(); n != 0 {
		t.Fatalf("proxy saw %d requests for blocked targets, want 0", n)
	}
}
