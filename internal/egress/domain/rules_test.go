package domain

import (
	"errors"
	"net/http"
	"net/netip"
	"testing"
)

func TestClassifyDirectFailure(t *testing.T) {
	tests := []struct {
		phase     SendPhase
		kind      Kind
		maybeSent bool
	}{
		{PhaseNotStarted, KindUnreachable, false},
		{PhaseResolving, KindUnreachable, false},
		{PhaseConnecting, KindUnreachable, false},
		{PhaseConnAcquired, KindInterrupted, true},
		{PhaseRequestWritten, KindInterrupted, true},
		{PhaseHeadReceived, KindInterrupted, true},
		{PhaseStreaming, KindInterrupted, true},
	}
	for _, tt := range tests {
		f := ClassifyDirectFailure(tt.phase, ReasonStreamBroken)
		if f.Kind != tt.kind || f.MaybeSent != tt.maybeSent || f.Reason != ReasonStreamBroken {
			t.Fatalf("phase %d: %+v", tt.phase, f)
		}
		cause := errors.New("boom")
		e := f.AsError(cause)
		if e.Kind != f.Kind || e.MaybeSent != f.MaybeSent || !errors.Is(e, cause) {
			t.Fatalf("AsError = %+v", e)
		}
	}
}

// Link-local is refused under every policy (metadata endpoints, decision
// M39); the rest of the non-public space only when private networks are
// blocked.
func TestCheckDialAddr(t *testing.T) {
	tests := []struct {
		ip                 string
		blocked, openBlock bool
	}{
		{"127.0.0.1", true, false},
		{"::1", true, false},
		{"10.1.2.3", true, false},
		{"172.16.0.1", true, false},
		{"192.168.1.1", true, false},
		{"192.168.1.2", true, false},
		{"169.254.169.254", true, true},
		{"169.254.0.1", true, true},
		{"::ffff:169.254.169.254", true, true},
		{"fe80::1", true, true},
		{"100.100.100.200", true, true},
		{"fd00:ec2::254", true, true},
		{"224.0.0.1", true, true},
		{"ff02::1", true, true},
		{"255.255.255.255", true, true},
		{"0.1.2.3", true, true},
		{"64:ff9b::a9fe:a9fe", true, true},
		{"2002:a9fe:a9fe::1", true, true},
		{"2001:0000:4136:e378:8000:63bf:5601:5601", true, true},
		{"fd00::1", true, false},
		{"100.64.0.1", true, false},
		{"0.0.0.0", true, true},
		{"::", true, true},
		{"::ffff:127.0.0.1", true, false},
		{"::ffff:10.0.0.1", true, false},
		{"8.8.8.8", false, false},
		{"2606:4700::1111", false, false},
		{"100.128.0.1", false, false},
	}
	for _, tt := range tests {
		for _, p := range []struct {
			policy NetPolicy
			want   bool
		}{{NetPolicy{BlockPrivateNetworks: true}, tt.blocked}, {NetPolicy{}, tt.openBlock}} {
			err := CheckDialAddr(p.policy, netip.MustParseAddr(tt.ip))
			if p.want != (err != nil) {
				t.Fatalf("%s %+v: err = %v, want blocked=%v", tt.ip, p.policy, err, p.want)
			}
			if err != nil && !errors.Is(err, ErrPrivateNetworkBlocked) {
				t.Fatalf("%s %+v: err = %v", tt.ip, p.policy, err)
			}
		}
	}
}

func TestValidateTarget(t *testing.T) {
	tests := []struct {
		name string
		t    Target
		ok   bool
	}{
		{"server", Target{Location: LocationServer}, true},
		{"browser", Target{Location: LocationBrowser, Owner: "o"}, true},
		{"machine with id", Target{Location: LocationMachine, Machine: "m"}, true},
		{"machine without id", Target{Location: LocationMachine}, false},
		{"zero location", Target{}, false},
		{"unknown location", Target{Location: "moon"}, false},
	}
	for _, tt := range tests {
		err := ValidateTarget(tt.t)
		if tt.ok != (err == nil) {
			t.Fatalf("%s: err = %v", tt.name, err)
		}
		if err != nil && !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("%s: err = %v", tt.name, err)
		}
	}
}

func TestValidateRequest(t *testing.T) {
	auth := Auth{Header: "x-api-key"}
	tests := []struct {
		name   string
		r      Request
		reason Reason
	}{
		{"https ok", Request{Method: "POST", URL: "https://api.example.com/v1"}, ""},
		{"http ok", Request{URL: "http://localhost:8080/v1"}, ""},
		{"auth header absent ok", Request{URL: "https://a.b", Auth: auth, Header: http.Header{"X-Other": {"1"}}}, ""},
		{"ftp", Request{URL: "ftp://a.b/c"}, ReasonInvalidRequest},
		{"relative", Request{URL: "/v1/chat"}, ReasonInvalidRequest},
		{"unparsable", Request{URL: "http://a b:x"}, ReasonInvalidRequest},
		{"auth conflict, other case", Request{URL: "https://a.b", Auth: auth, Header: http.Header{"X-Api-Key": {"k"}}}, ReasonForbiddenHeader},
	}
	for _, tt := range tests {
		err := ValidateRequest(tt.r)
		if tt.reason == "" {
			if err != nil {
				t.Fatalf("%s: err = %v", tt.name, err)
			}
			continue
		}
		var e *Error
		if !errors.As(err, &e) || e.Reason != tt.reason || e.Kind != KindBlocked || e.MaybeSent {
			t.Fatalf("%s: err = %v, want %s", tt.name, err, tt.reason)
		}
	}
}
