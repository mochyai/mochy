package domain

import (
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

func TestIsAdmin(t *testing.T) {
	allow := Allowlist(oidcRef)
	other := SubjectRef{Issuer: oidcRef.Issuer, Subject: "u-2"}
	otherIssuer := SubjectRef{Issuer: "https://evil.example", Subject: oidcRef.Subject}
	cases := []struct {
		name string
		rule AdminRule
		ref  SubjectRef
		want bool
	}{
		{"sole user", SoleUser(), singleRef, true},
		{"listed", allow, oidcRef, true},
		{"not listed", allow, other, false},
		{"same subject other issuer", allow, otherIssuer, false},
		{"empty allowlist", Allowlist(), oidcRef, false},
		{"zero rule", AdminRule{}, oidcRef, false},
		{"single kind ignores allowlist", RuleFor(KindSingle, Allowlist()), singleRef, true},
		{"oidc kind uses allowlist", RuleFor(KindOIDC, Allowlist()), oidcRef, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsAdmin(c.rule, c.ref); got != c.want {
				t.Fatalf("IsAdmin = %v", got)
			}
		})
	}
}

func TestResolvePrincipal(t *testing.T) {
	acc, _, _ := Register(oidcRef, "o1", "Ann")
	got := ResolvePrincipal(acc, Allowlist(oidcRef))
	want := kernel.Principal{Owner: "o1", Subject: "u-1", DisplayName: "Ann", Admin: true}
	if got != want {
		t.Fatalf("principal = %+v", got)
	}
}
