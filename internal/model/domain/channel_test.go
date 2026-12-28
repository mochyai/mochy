package domain

import (
	"errors"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
)

var (
	server  = Location{Kind: egressdomain.LocationServer}
	sealed  = Credential{Ref: CredentialRef{Kind: RefSealed, KeyID: "k1", Payload: []byte("ct")}, Hint: "abcd"}
	envCred = Credential{Ref: CredentialRef{Kind: RefEnv, Payload: []byte("OPENAI_KEY")}}
	alice   = OwnerScope("alice")
)

func TestNewChannelInvariants(t *testing.T) {
	cases := []struct {
		name  string
		scope Scope
		url   string
		f     Format
		loc   Location
		cred  Credential
		want  error
	}{
		{"ok", alice, "https://api.example.com/v1/", FormatOpenAI, server, sealed, nil},
		{"system env", SystemScope(), "http://h:8080", FormatAnthropic, server, envCred, nil},
		{"zero scope", Scope{}, "https://h", FormatOpenAI, server, sealed, ErrInvalidScope},
		{"relative url", alice, "/v1", FormatOpenAI, server, sealed, ErrInvalidBaseURL},
		{"ftp url", alice, "ftp://h", FormatOpenAI, server, sealed, ErrInvalidBaseURL},
		{"query", alice, "https://h/v1?x=1", FormatOpenAI, server, sealed, ErrInvalidBaseURL},
		{"responses", alice, "https://h", "openairesponses", server, sealed, nil},
		{"unknown format", alice, "https://h", "grpc", server, sealed, ErrInvalidFormat},
		{"empty format", alice, "https://h", "", server, sealed, ErrInvalidFormat},
		{"machine unbound", alice, "https://h", FormatOpenAI, Location{Kind: egressdomain.LocationMachine}, sealed, nil},
		{"browser with id", alice, "https://h", FormatOpenAI, Location{Kind: egressdomain.LocationBrowser, Machine: "m1"}, sealed, ErrMachineRequired},
		{"bad location", alice, "https://h", FormatOpenAI, Location{}, sealed, ErrInvalidLocation},
		{"system browser", SystemScope(), "https://h", FormatOpenAI, Location{Kind: egressdomain.LocationBrowser}, envCred, ErrSystemLocation},
		{"owner env key", alice, "https://h", FormatOpenAI, server, envCred, ErrEnvKeyScope},
		{"empty ref", alice, "https://h", FormatOpenAI, server, Credential{}, ErrInvalidCredential},
		{"owner deploy key", alice, "https://h", FormatOpenAI, server, DeployCredential("official"), nil},
		{"deploy without id", alice, "https://h", FormatOpenAI, server, DeployCredential(""), ErrInvalidCredential},
		{"deploy with hint", alice, "https://h", FormatOpenAI, server,
			Credential{Ref: DeployCredential("official").Ref, Hint: "1234"}, ErrInvalidCredential},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ch, err := NewChannel("ch1", c.scope, "n", c.url, c.f, c.loc, c.cred, nil)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if err == nil {
				if _, ok := ch.Events()[0].(ChannelCreated); !ok || ch.State() != StateEnabled {
					t.Fatalf("events=%v state=%q", ch.Events(), ch.State())
				}
			}
		})
	}
}

func TestChannelCommands(t *testing.T) {
	ch, err := NewChannel("ch1", alice, "n", "https://h/v1/", FormatOpenAI, server, sealed, DialectParams{"a": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if ch.BaseURL() != "https://h/v1" {
		t.Fatalf("BaseURL = %q", ch.BaseURL())
	}
	if b := ch.CredBinding(); b != (Binding{ChannelID: "ch1", Owner: "alice"}) {
		t.Fatalf("CredBinding = %+v", b)
	}
	ch.MarkSaved()
	if err := ch.Enable(); err != nil || len(ch.Events()) != 0 {
		t.Fatalf("idempotent enable: err=%v events=%v", err, ch.Events())
	}
	if err := ch.Disable(); err != nil {
		t.Fatal(err)
	}
	if ev := ch.Events()[0].(ChannelStateChanged); ev.State != StateDisabled || ev.Version != 2 {
		t.Fatalf("event = %+v", ev)
	}
	if err := ch.SetLocation(Location{Kind: egressdomain.LocationMachine, Machine: "m1"}); err != nil {
		t.Fatal(err)
	}
	rotated := Credential{Ref: CredentialRef{Kind: RefSealed, KeyID: "k2", Payload: []byte("x")}, Hint: "wxyz"}
	if err := ch.RotateKey(rotated); err != nil || ch.KeyHint() != "wxyz" {
		t.Fatalf("rotate: err=%v hint=%q", err, ch.KeyHint())
	}
	ch.Delete()
	ch.Delete()
	if n := len(ch.Events()); n != 4 {
		t.Fatalf("events = %d, want 4 (delete once)", n)
	}
	for _, err := range []error{ch.Enable(), ch.SetEndpoint("https://h", FormatOpenAI, nil), ch.RotateKey(sealed)} {
		if !errors.Is(err, ErrChannelDeleted) {
			t.Fatalf("command on deleted: err = %v", err)
		}
	}
	back := RestoreChannel(ch.Snapshot())
	if back.Snapshot().Version != ch.Version() || back.State() != StateDeleted || len(back.Events()) != 0 {
		t.Fatalf("restore = %+v", back.Snapshot())
	}
}

func TestKeyHint(t *testing.T) {
	for in, want := range map[string]string{"sk-123456": "3456", "abcd": "", "": ""} {
		if got := KeyHint(in); got != want {
			t.Errorf("KeyHint(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFormatTraitsAndInline(t *testing.T) {
	if !TraitsOf(FormatOpenAI).ImageURL || TraitsOf(FormatDeepSeek).ImageURL {
		t.Fatal("traits table")
	}
	cases := []struct{ public, formatURL, want bool }{
		{true, true, false}, {false, true, true}, {true, false, true}, {false, false, true},
	}
	for _, c := range cases {
		if got := InlineImage(c.public, c.formatURL); got != c.want {
			t.Errorf("InlineImage(%v, %v) = %v", c.public, c.formatURL, got)
		}
	}
}

func TestBalanceAdapterLifecycle(t *testing.T) {
	valid := []string{
		"", BalanceAdapterNone, "newapi_token", "sub2api_usage",
		"litellm_key", "crs_stats", "user_balance",
		"billing_compat",
	}
	for _, a := range valid {
		if got, err := ParseBalanceAdapter(a); err != nil || got != a {
			t.Fatalf("ParseBalanceAdapter(%q) = %q, %v", a, got, err)
		}
	}
	if _, err := ParseBalanceAdapter("bogus"); !errors.Is(err, ErrInvalidBalanceAdapter) {
		t.Fatalf("ParseBalanceAdapter(bogus) = %v, want ErrInvalidBalanceAdapter", err)
	}

	ch, err := NewChannel("ch_ba", alice, "relay", "https://relay.example.com/v1", FormatOpenAI, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.SetBalanceAdapter("bogus"); !errors.Is(err, ErrInvalidBalanceAdapter) {
		t.Fatalf("invalid adapter: %v", err)
	}
	if err := ch.SetBalanceAdapter("newapi_token"); err != nil {
		t.Fatal(err)
	}
	if ch.BalanceAdapter() != "newapi_token" {
		t.Fatalf("BalanceAdapter = %q", ch.BalanceAdapter())
	}
	if restored := RestoreChannel(ch.Snapshot()); restored.BalanceAdapter() != "newapi_token" {
		t.Fatalf("restored BalanceAdapter = %q", restored.BalanceAdapter())
	}

	// Updating format/params on the same base URL preserves balance_adapter.
	if err := ch.SetEndpoint("https://relay.example.com/v1/", FormatOpenAIResponses, DialectParams{"k": "v"}); err != nil {
		t.Fatal(err)
	}
	if ch.BalanceAdapter() != "newapi_token" {
		t.Fatalf("same base URL cleared BalanceAdapter: %q", ch.BalanceAdapter())
	}

	// Changing base URL clears cached balance_adapter.
	if err := ch.SetEndpoint("https://other.example.com/v1", FormatOpenAI, nil); err != nil {
		t.Fatal(err)
	}
	if ch.BalanceAdapter() != "" {
		t.Fatalf("changed base URL kept BalanceAdapter = %q, want empty", ch.BalanceAdapter())
	}

	// Changing execution location clears cached balance_adapter; same location keeps it.
	if err := ch.SetBalanceAdapter(BalanceAdapterNone); err != nil {
		t.Fatal(err)
	}
	if err := ch.SetLocation(server); err != nil {
		t.Fatal(err)
	}
	if ch.BalanceAdapter() != BalanceAdapterNone {
		t.Fatalf("same location cleared BalanceAdapter: %q", ch.BalanceAdapter())
	}
	if err := ch.SetLocation(Location{Kind: egressdomain.LocationMachine, Machine: "m1"}); err != nil {
		t.Fatal(err)
	}
	if ch.BalanceAdapter() != "" {
		t.Fatalf("changed location kept BalanceAdapter = %q, want empty", ch.BalanceAdapter())
	}

	// Rotating or clearing the key clears cached balance_adapter (including none).
	if err := ch.SetBalanceAdapter(BalanceAdapterNone); err != nil {
		t.Fatal(err)
	}
	if err := ch.RotateKey(sealed); err != nil {
		t.Fatal(err)
	}
	if ch.BalanceAdapter() != "" {
		t.Fatalf("RotateKey kept BalanceAdapter = %q, want empty", ch.BalanceAdapter())
	}
	if err := ch.SetBalanceAdapter("newapi_token"); err != nil {
		t.Fatal(err)
	}
	if err := ch.ClearKey(); err != nil {
		t.Fatal(err)
	}
	if ch.BalanceAdapter() != "" {
		t.Fatalf("ClearKey kept BalanceAdapter = %q, want empty", ch.BalanceAdapter())
	}

	ch.Delete()
	if err := ch.SetBalanceAdapter(BalanceAdapterNone); !errors.Is(err, ErrChannelDeleted) {
		t.Fatalf("deleted channel SetBalanceAdapter = %v, want ErrChannelDeleted", err)
	}
}
