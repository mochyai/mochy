package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/model/domain"
)

// readerFunc is a ChannelReader that sees what it is asked to read.
type readerFunc func(ctx context.Context, c ProbeChannel) domain.ProbeResult

func (f readerFunc) Probe(ctx context.Context, c ProbeChannel) domain.ProbeResult { return f(ctx, c) }

func (f readerFunc) Balance(ctx context.Context, c ProbeChannel) (*domain.ChannelBalance, string, error) {
	res := f(ctx, c)
	return &domain.ChannelBalance{Kind: domain.BalanceAccount, Amount: "1", Currency: "CNY"}, res.BalanceAdapter, nil
}

// ownedMachines: every machine in it is the owner's.
type ownedMachines map[kernel.MachineID]bool

func (m ownedMachines) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	if !m[id] {
		return machinedomain.StatusView{}, machinedomain.ErrNotOwner
	}
	return machinedomain.StatusView{ID: id, Owner: o, Presence: machinedomain.PresenceOnline}, nil
}

// seedAt saves a channel of alice at base, with key (none when "").
func seedAt(t *testing.T, repo *fakeChannels, id domain.ChannelID, base, key string, loc domain.Location) {
	t.Helper()
	cred := domain.NoCredential()
	if key != "" {
		cred = domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k1", Payload: []byte(key)}}
	}
	c, err := domain.NewChannel(id, domain.OwnerScope(owner), "n", base, domain.FormatOpenAI, loc, cred, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), c); err != nil {
		t.Fatal(err)
	}
}

var serverLoc = domain.Location{Kind: egress.LocationServer}

// Port of TestProviderProbeTarget: a saved channel is read with its stored
// key unless one is given, disabled or not; a draft as it is sent; one not
// there, or not the caller's, is not found. Every read is bounded by
// ProbeTimeout. Without a key there is no balance to read.
func TestProviderProbeTarget(t *testing.T) {
	repo := newFakeChannels()
	seedAt(t, repo, "ds", "https://api.deepseek.com", "sk-stored", serverLoc)
	seedAt(t, repo, "nokey", "https://api.deepseek.com", "", serverLoc)
	var got ProbeChannel
	var deadline time.Time
	asked := 0
	reader := readerFunc(func(ctx context.Context, c ProbeChannel) domain.ProbeResult {
		got, asked = c, asked+1
		deadline, _ = ctx.Deadline()
		return domain.ProbeResult{Auth: domain.AuthUnknown}
	})
	p := NewProbe(repo, keyring{"k1": true}, reader, ownedMachines{})
	ctx := context.Background()
	alice := domain.OwnerScope(owner)

	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "ds"}); err != nil ||
		got.Key.Reveal() != "sk-stored" || !got.HasPreset || got.Preset.ID != "deepseek" || got.DetectFormats {
		t.Fatalf("saved: %v key %q preset %+v detect %v", err, got.Key.Reveal(), got.Preset, got.DetectFormats)
	}
	if left := time.Until(deadline); left > ProbeTimeout || left < ProbeTimeout-time.Second {
		t.Fatalf("read bounded by %v", left)
	}
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "ds", Key: kernel.NewSecret("sk-new")}); err != nil ||
		got.Key.Reveal() != "sk-new" || got.DetectFormats {
		t.Fatalf("saved, new key: %v %q detect %v", err, got.Key.Reveal(), got.DetectFormats)
	}
	draft := &ProbeDraft{BaseURL: "https://relay.example.com/v1", Formats: []domain.Format{domain.FormatOpenAI},
		Location: serverLoc, Key: kernel.NewSecret("sk-draft")}
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Draft: draft}); err != nil ||
		got.Channel.BaseURL() != "https://relay.example.com/v1" || got.HasPreset || !got.DetectFormats || got.Key.Reveal() != "sk-draft" {
		t.Fatalf("draft: %v %+v", err, got)
	}
	presetDraft := &ProbeDraft{BaseURL: "https://api.deepseek.com", Formats: []domain.Format{domain.FormatOpenAI},
		Location: serverLoc, Key: kernel.NewSecret("sk-ds")}
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Draft: presetDraft}); err != nil ||
		!got.HasPreset || got.DetectFormats {
		t.Fatalf("preset draft must not enable DetectFormats: %v %+v", err, got)
	}
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "gone"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nothing: %v", err)
	}
	if _, err := p.Probe(ctx, "bob", ProbeTarget{Scope: domain.OwnerScope("bob"), Channel: "ds"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner's: %v", err)
	}
	// A disabled channel is read all the same (old browser transport read
	// disabled channels; only chat resolution skips them).
	c, _ := repo.Get(ctx, alice, "ds")
	if err := c.Disable(); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "ds"}); err != nil || got.Key.Reveal() != "sk-stored" {
		t.Fatalf("disabled: %v", err)
	}
	asked = 0
	if _, err := p.Balance(ctx, owner, ProbeTarget{Scope: alice, Channel: "nokey"}); !errors.Is(err, domain.ErrNoBalance) || asked != 0 {
		t.Fatalf("keyless balance: %v, reader asked %d", err, asked)
	}
	if b, err := p.Balance(ctx, owner, ProbeTarget{Scope: alice, Channel: "ds"}); err != nil || b == nil || asked != 1 {
		t.Fatalf("balance: %v", err)
	}
}

// Port of TestProviderProbeClient: the read is sent from where the
// channel's chat requests are (browser or machine, for the caller), with
// the User-Agent and the known channel's headers; a draft is checked as
// creating it would be.
func TestProviderProbeClient(t *testing.T) {
	var c ProbeChannel
	reader := readerFunc(func(_ context.Context, got ProbeChannel) domain.ProbeResult { c = got; return domain.ProbeResult{} })
	p := NewProbe(newFakeChannels(), keyring{}, reader, ownedMachines{"mbp": true},
		WithSiteURL("https://chat.example.com"))
	ctx := context.Background()
	alice := domain.OwnerScope(owner)
	browser := domain.Location{Kind: egress.LocationBrowser}
	or := &ProbeDraft{BaseURL: "https://openrouter.ai/api/v1", Formats: []domain.Format{domain.FormatOpenRouter}, Location: browser}
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Draft: or}); err != nil {
		t.Fatal(err)
	}
	if c.Target != (egress.Target{Location: egress.LocationBrowser, Owner: owner}) {
		t.Fatalf("browser target %+v", c.Target)
	}
	if c.Header.Get("HTTP-Referer") != "https://chat.example.com" || c.Header.Get("X-OpenRouter-Title") != "Mochy" ||
		!slices.Equal(c.Header.Values("User-Agent"), []string{"Mochy"}) {
		t.Fatalf("headers %v", c.Header)
	}
	m := &ProbeDraft{BaseURL: "https://api.deepseek.com", Location: domain.Location{Kind: egress.LocationMachine, Machine: "mbp"}}
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Draft: m}); err != nil {
		t.Fatal(err)
	}
	if c.Target != (egress.Target{Location: egress.LocationMachine, Owner: owner, Machine: "mbp"}) ||
		!reflect.DeepEqual(c.Header, http.Header{"User-Agent": {"Mochy"}}) {
		t.Fatalf("machine target %+v headers %v", c.Target, c.Header)
	}
	if got := c.Channel.Formats(); len(got) != 1 || got[0] != domain.FormatOpenAI {
		t.Fatalf("a draft without formats lists openai: %v", got)
	}
	for _, bad := range []struct {
		name  string
		draft ProbeDraft
		want  error
	}{
		{"not the caller's machine", ProbeDraft{BaseURL: "https://a.test/v1", Location: domain.Location{Kind: egress.LocationMachine, Machine: "other"}}, ErrNotFound},
		{"bad scheme", ProbeDraft{BaseURL: "file:///etc/passwd", Location: serverLoc}, domain.ErrInvalidBaseURL},
		{"endpoint of another format", ProbeDraft{BaseURL: "https://a.test/v1", Formats: []domain.Format{domain.FormatOpenAI}, Location: serverLoc,
			Endpoints: domain.Endpoints{domain.FormatAnthropic: {Mode: domain.EndpointBase, URL: "https://a.test"}}}, domain.ErrInvalidEndpoints},
	} {
		if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Draft: &bad.draft}); !errors.Is(err, bad.want) {
			t.Errorf("%s: %v, want %v", bad.name, err, bad.want)
		}
	}
}

// Port of TestProviderProbeServerSender: the server's own reads go from
// the server with the channel's headers; without a site address the
// Referer is left out and the title still sent.
func TestProviderProbeServerSender(t *testing.T) {
	repo := newFakeChannels()
	seedAt(t, repo, "or", "https://openrouter.ai/api/v1", "sk-or", serverLoc)
	var c ProbeChannel
	reader := readerFunc(func(_ context.Context, got ProbeChannel) domain.ProbeResult { c = got; return domain.ProbeResult{} })
	p := NewProbe(repo, keyring{"k1": true}, reader, ownedMachines{})
	if _, err := p.Probe(context.Background(), owner, ProbeTarget{Scope: domain.OwnerScope(owner), Channel: "or"}); err != nil {
		t.Fatal(err)
	}
	if c.Target != (egress.Target{Location: egress.LocationServer, Owner: owner}) {
		t.Fatalf("server target %+v", c.Target)
	}
	if _, has := c.Header["Http-Referer"]; has || c.Header.Get("X-OpenRouter-Title") != "Mochy" ||
		!slices.Equal(c.Header.Values("User-Agent"), []string{"Mochy"}) {
		t.Fatalf("headers %v", c.Header)
	}
}

// The native remote-models list is the probe's model list; a list that could
// not be read is its ProbeError.
func TestProbeModels(t *testing.T) {
	repo := newFakeChannels()
	seedAt(t, repo, "a", "https://a.example", "sk-a", serverLoc)
	res := domain.ProbeResult{Models: []domain.ChannelModel{{ID: "gpt-1"}}}
	p := NewProbe(repo, keyring{"k1": true}, readerFunc(func(context.Context, ProbeChannel) domain.ProbeResult { return res }), ownedMachines{})
	alice := domain.OwnerScope(owner)
	if ms, err := p.Models(context.Background(), owner, alice, "a"); err != nil || len(ms) != 1 || ms[0].ID != "gpt-1" {
		t.Fatalf("models %v %v", ms, err)
	}
	res = domain.ProbeResult{Models: []domain.ChannelModel{}, ModelsError: &domain.ProbeError{Kind: domain.ProbeAuth, Status: 401}}
	var pe *domain.ProbeError
	if _, err := p.Models(context.Background(), owner, alice, "a"); !errors.As(err, &pe) || pe.Kind != domain.ProbeAuth {
		t.Fatalf("refused: %v", err)
	}
}

type failAdapterRepo struct {
	*fakeChannels
	setErr error
}

func (f *failAdapterRepo) SetBalanceAdapter(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int, adapter string) error {
	if f.setErr != nil {
		return f.setErr
	}
	return f.fakeChannels.SetBalanceAdapter(ctx, scope, id, version, adapter)
}

func TestProbePersistsCustomBalanceAdapter(t *testing.T) {
	ctx := context.Background()
	alice := domain.OwnerScope(owner)
	repo := newFakeChannels()
	seedAt(t, repo, "custom", "https://relay.example.com/v1", "sk-relay", serverLoc)
	seedAt(t, repo, "preset", "https://api.deepseek.com", "sk-preset", serverLoc)

	detected := "newapi_token"
	reader := readerFunc(func(_ context.Context, _ ProbeChannel) domain.ProbeResult {
		return domain.ProbeResult{Auth: domain.AuthOK, BalanceAdapter: detected}
	})
	p := NewProbe(repo, keyring{"k1": true}, reader, ownedMachines{})

	// Draft and key-override must NOT persist to repo.
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Draft: &ProbeDraft{
		BaseURL: "https://relay.example.com/v1", Location: serverLoc, Key: kernel.NewSecret("sk-draft"),
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "custom", Key: kernel.NewSecret("sk-override")}); err != nil {
		t.Fatal(err)
	}
	if c, _ := repo.Get(ctx, alice, "custom"); c.BalanceAdapter() != "" {
		t.Fatalf("override persisted adapter = %q", c.BalanceAdapter())
	}

	// Preset channel must NOT persist.
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "preset"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := repo.Get(ctx, alice, "preset"); c.BalanceAdapter() != "" {
		t.Fatalf("preset persisted adapter = %q", c.BalanceAdapter())
	}

	// Saved custom channel persists on first Probe without bumping version.
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "custom"}); err != nil {
		t.Fatal(err)
	}
	c, _ := repo.Get(ctx, alice, "custom")
	if c.BalanceAdapter() != "newapi_token" || c.Version() != 1 {
		t.Fatalf("after first probe: adapter=%q version=%d", c.BalanceAdapter(), c.Version())
	}

	// Once cached, subsequent Probe or Balance never overwrites existing adapter.
	detected = "crs_stats"
	if _, err := p.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "custom"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Balance(ctx, owner, ProbeTarget{Scope: alice, Channel: "custom"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := repo.Get(ctx, alice, "custom"); c.BalanceAdapter() != "newapi_token" {
		t.Fatalf("subsequent probe overwrote adapter: %q", c.BalanceAdapter())
	}

	// Standalone Balance persists on empty adapter too.
	seedAt(t, repo, "custom2", "https://relay2.example.com/v1", "sk-r2", serverLoc)
	detected = domain.BalanceAdapterNone
	if _, err := p.Balance(ctx, owner, ProbeTarget{Scope: alice, Channel: "custom2"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := repo.Get(ctx, alice, "custom2"); c.BalanceAdapter() != domain.BalanceAdapterNone {
		t.Fatalf("standalone Balance did not persist none: %q", c.BalanceAdapter())
	}

	// Invalid adapter from reader is rejected with warning and never written.
	seedAt(t, repo, "custom3", "https://relay3.example.com/v1", "sk-r3", serverLoc)
	var logs bytes.Buffer
	prevLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prevLog) })
	detected = "bogus"
	pLog := NewProbe(repo, keyring{"k1": true}, reader, ownedMachines{})
	if _, err := pLog.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "custom3"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := repo.Get(ctx, alice, "custom3"); c.BalanceAdapter() != "" || !strings.Contains(logs.String(), "invalid balance adapter") {
		t.Fatalf("invalid adapter: stored=%q logs=%q", c.BalanceAdapter(), logs.String())
	}

	// Persistence error logs a warning and does not fail Probe.
	logs.Reset()
	detected = "crs_stats"
	fr := &failAdapterRepo{fakeChannels: repo, setErr: errors.New("db busy")}
	pWarn := NewProbe(fr, keyring{"k1": true}, reader, ownedMachines{})
	if _, err := pWarn.Probe(ctx, owner, ProbeTarget{Scope: alice, Channel: "custom3"}); err != nil {
		t.Fatalf("Probe should succeed when adapter persist warns: %v", err)
	}
	if !strings.Contains(logs.String(), "db busy") {
		t.Fatalf("expected warning log, got %q", logs.String())
	}
}
