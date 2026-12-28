package local_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/local"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// ticketed is a provider that requires tickets.
func ticketed() *local.Provider {
	p := local.New()
	p.RequireTickets()
	return p
}

// pageRequest is a direct local page load with ticket in its query.
func pageRequest(ticket string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:52538/?"+local.TicketParam+"="+ticket, nil)
	r.RemoteAddr, r.Host = "127.0.0.1:1", "127.0.0.1:52538"
	return r
}

// grant runs Grant and returns its error and the cookies it set.
func grant(p *local.Provider, r *http.Request) ([]*http.Cookie, error) {
	w := httptest.NewRecorder()
	err := p.Grant(w, r)
	return w.Result().Cookies(), err
}

// TestTicketGrantsOnce: under RequireTickets a page load gets the cookie
// for a ticket Ticket issued, once; the cookie then authenticates.
func TestTicketGrantsOnce(t *testing.T) {
	p := ticketed()
	tk := p.Ticket()
	cs, err := grant(p, pageRequest(tk))
	if err != nil || len(cs) != 1 || cs[0].Name != local.CookieName {
		t.Fatalf("first use: err %v, cookies %v", err, cs)
	}
	api := request("127.0.0.1:1", "127.0.0.1:52538")
	api.AddCookie(cs[0])
	if _, err := p.Authenticate(t.Context(), api); err != nil {
		t.Fatalf("granted cookie: %v", err)
	}
	if cs, err := grant(p, pageRequest(tk)); !errors.Is(err, identity.ErrRejected) || len(cs) != 0 {
		t.Fatalf("second use: err %v, cookies %v; want ErrRejected and none", err, cs)
	}
}

// TestTicketRequired: without a valid ticket or the cookie a local page
// load is refused, so a local process cannot get the token by asking.
func TestTicketRequired(t *testing.T) {
	p := ticketed()
	other := ticketed().Ticket()
	for name, tk := range map[string]string{"none": "", "unknown": "not-a-ticket", "other process": other} {
		t.Run(name, func(t *testing.T) {
			if cs, err := grant(p, pageRequest(tk)); !errors.Is(err, identity.ErrRejected) || len(cs) != 0 {
				t.Fatalf("err %v, cookies %v; want ErrRejected and none", err, cs)
			}
		})
	}
}

// TestTicketReloadKeepsCookie: a page load that carries the cookie and no
// ticket, a reload or the launch redirect, passes and sets nothing new
// when the app, the person or this origin's own page started it, whatever
// Authenticate's same-origin rule says of it. One another origin started,
// a wrong cookie or none is refused.
func TestTicketReloadKeepsCookie(t *testing.T) {
	p := ticketed()
	cs, err := grant(p, pageRequest(p.Ticket()))
	if err != nil || len(cs) != 1 {
		t.Fatalf("err %v, cookies %v", err, cs)
	}
	wrong := *cs[0]
	wrong.Value = local.New().LaunchToken().Reveal()
	for _, tc := range []struct {
		name    string
		cookie  *http.Cookie
		site    string   // Sec-Fetch-Site; "" sends none
		origins []string // Origin values; empty sends none
		ok      bool
	}{
		{"no fetch metadata", cs[0], "", nil, true},
		{"started by the app or the person", cs[0], "none", nil, true},
		{"started by its own page", cs[0], "same-origin", nil, true},
		{"own origin without fetch metadata", cs[0], "", []string{"http://127.0.0.1:52538"}, true},
		{"own origin with same-origin", cs[0], "same-origin", []string{"http://127.0.0.1:52538"}, true},
		{"foreign loopback port without fetch metadata", cs[0], "", []string{"http://127.0.0.1:9999"}, false},
		{"foreign loopback port with Sec-Fetch-Site none", cs[0], "none", []string{"http://127.0.0.1:9999"}, false},
		{"null origin without fetch metadata", cs[0], "", []string{"null"}, false},
		{"null origin with Sec-Fetch-Site none", cs[0], "none", []string{"null"}, false},
		{"wrong scheme origin", cs[0], "", []string{"https://127.0.0.1:52538"}, false},
		{"multiple origin headers", cs[0], "", []string{"http://127.0.0.1:52538", "http://127.0.0.1:9999"}, false},
		{"started by another port on this host", cs[0], "same-site", nil, false},
		{"started by another site", cs[0], "cross-site", nil, false},
		{"wrong cookie", &wrong, "none", nil, false},
		{"no cookie", nil, "none", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := pageRequest("")
			if tc.cookie != nil {
				r.AddCookie(tc.cookie)
			}
			if tc.site != "" {
				r.Header.Set("Sec-Fetch-Site", tc.site)
			}
			for _, o := range tc.origins {
				r.Header.Add("Origin", o)
			}
			set, err := grant(p, r)
			if tc.ok && (err != nil || len(set) != 0) {
				t.Fatalf("err %v, cookies %v; want nil and none", err, set)
			}
			if !tc.ok && (!errors.Is(err, identity.ErrRejected) || len(set) != 0) {
				t.Fatalf("err %v, cookies %v; want ErrRejected and none", err, set)
			}
		})
	}
}

// TestTicketPageRuleLeavesAPIRule: the request a page load passes with,
// the cookie on a navigation the app started, is still no credential for
// the API.
func TestTicketPageRuleLeavesAPIRule(t *testing.T) {
	p := ticketed()
	cs, err := grant(p, pageRequest(p.Ticket()))
	if err != nil || len(cs) != 1 {
		t.Fatalf("err %v, cookies %v", err, cs)
	}
	api := request("127.0.0.1:1", "127.0.0.1:52538")
	api.AddCookie(cs[0])
	api.Header.Set("Sec-Fetch-Site", "none")
	if _, err := p.Authenticate(t.Context(), api); !errors.Is(err, identity.ErrRejected) {
		t.Fatalf("Authenticate = %v, want ErrRejected", err)
	}
}

// TestTicketStillDirectLocal: a valid ticket does not lift the loopback,
// Host and proxy rules, and a refused request does not spend it.
func TestTicketStillDirectLocal(t *testing.T) {
	p := ticketed()
	tk := p.Ticket()
	remote := pageRequest(tk)
	remote.RemoteAddr = "192.168.1.5:1"
	proxied := pageRequest(tk)
	proxied.Header.Set("X-Forwarded-For", "1.2.3.4")
	for name, r := range map[string]*http.Request{"remote": remote, "proxied": proxied} {
		if cs, err := grant(p, r); !errors.Is(err, identity.ErrRejected) || len(cs) != 0 {
			t.Fatalf("%s: err %v, cookies %v; want ErrRejected and none", name, err, cs)
		}
	}
	if cs, err := grant(p, pageRequest(tk)); err != nil || len(cs) != 1 {
		t.Fatalf("direct after refusals: err %v, cookies %v", err, cs)
	}
}

// TestNoTicketsGrantsDirectLocal: without RequireTickets every direct local
// page load is granted, as before.
func TestNoTicketsGrantsDirectLocal(t *testing.T) {
	p := local.New()
	if cs, err := grant(p, pageRequest("")); err != nil || len(cs) != 1 {
		t.Fatalf("err %v, cookies %v", err, cs)
	}
}

func TestTicketExpiresAfterTTLAndEvictsOldestAtCap(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	p := local.New().WithClock(clk)
	p.RequireTickets()

	expiring := p.Ticket()
	clk.AdvanceTo(clk.Now().Add(local.TicketTTL))
	if cs, err := grant(p, pageRequest(expiring)); !errors.Is(err, identity.ErrRejected) || len(cs) != 0 {
		t.Fatalf("expired ticket: err=%v cookies=%v; want ErrRejected", err, cs)
	}

	// Issue more than maxOpenTickets (64); the oldest must be evicted while the newest succeeds.
	first := p.Ticket()
	var last string
	for i := range 70 {
		clk.AdvanceTo(clk.Now().Add(time.Millisecond))
		last = p.Ticket()
		_ = i
	}
	if cs, err := grant(p, pageRequest(first)); !errors.Is(err, identity.ErrRejected) || len(cs) != 0 {
		t.Fatalf("evicted oldest ticket: err=%v cookies=%v; want ErrRejected", err, cs)
	}
	if cs, err := grant(p, pageRequest(last)); err != nil || len(cs) != 1 {
		t.Fatalf("newest ticket after cap eviction: err=%v cookies=%v; want success", err, cs)
	}
}
