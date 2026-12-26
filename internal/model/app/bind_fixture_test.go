package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app/media"
	"github.com/mochyai/mochy/internal/model/domain"
)

const owner kernel.OwnerID = "alice"

// memCreds is a minimal sealed provider: Payload is the plaintext. The
// credtest.Memory provider is exercised by the contract suite; app tests
// need only a key per channel.
type memCreds struct{ fail map[domain.ChannelID]error }

func (m memCreds) Resolve(ctx context.Context, b domain.Binding, ref domain.CredentialRef) (kernel.Secret, error) {
	if err := m.fail[b.ChannelID]; err != nil {
		return kernel.Secret{}, err
	}
	return kernel.NewSecret(string(ref.Payload)), ctx.Err()
}

type bindEnv struct {
	routes *fakeRoutes
	states *fakeStates
	sender *fakeSender
	chats  *fakeChats
	usage  *fakeUsage
	images *fakeImages
	creds  memCreds
	router *Router
	spec   CallSpec
}

func newBindEnv(t *testing.T, chans ...domain.ChannelID) *bindEnv {
	t.Helper()
	return newBindEnvAt(t, "", domain.FormatOpenAI, chans...)
}

// newBindEnvAt is newBindEnv with every channel at base (empty is
// https://<id>.example) in format f.
func newBindEnvAt(t *testing.T, base string, f domain.Format, chans ...domain.ChannelID) *bindEnv {
	t.Helper()
	scope := domain.OwnerScope(owner)
	caps := domain.Capabilities{
		Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText}, Out: []domain.Modality{domain.ModalityText}},
		Limits:     domain.Limits{ContextWindow: 100, MaxOutput: 10},
	}
	m, err := domain.NewCatalogModel("m1", scope, "model", caps)
	if err != nil {
		t.Fatal(err)
	}
	snaps := map[domain.ChannelID]domain.ChannelSnapshot{}
	for _, id := range chans {
		cred := domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k", Payload: []byte("sk-" + id)}}
		url := base
		if url == "" {
			url = "https://" + string(id) + ".example"
		}
		c, err := domain.NewChannel(id, scope, string(id), url, f,
			domain.Location{Kind: egressdomain.LocationServer}, cred, nil)
		if err != nil {
			t.Fatal(err)
		}
		snaps[id] = c.Snapshot()
		if err := m.Bind(domain.ModelBinding{Channel: id, Upstream: "up-" + string(id)}, scope); err != nil {
			t.Fatal(err)
		}
	}
	e := &bindEnv{states: newFakeStates(), sender: &fakeSender{script: map[string][]reply{}},
		chats: &fakeChats{}, usage: &fakeUsage{}, images: &fakeImages{}, creds: memCreds{fail: map[domain.ChannelID]error{}}}
	e.routes = &fakeRoutes{model: m.Snapshot(), chans: snaps, states: e.states}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)
	e.spec = CallSpec{Owner: owner, Branch: "b1", Run: "run-1", Root: "run-1", Lease: kernel.LeaseRef{Key: "branch:b", Gen: 1},
		Purpose: "chat", Model: "m1"}
	return e
}

// noticeLog records a call's notices.
type noticeLog struct {
	mu        sync.Mutex
	retries   []Retry
	fallbacks []Fallback
	// onRetry, when set, runs with each retry, outside the log's lock.
	onRetry func(Retry)
}

func (l *noticeLog) Retried(r Retry) {
	l.mu.Lock()
	l.retries = append(l.retries, r)
	on := l.onRetry
	l.mu.Unlock()
	if on != nil {
		on(r)
	}
}

func (l *noticeLog) Switched(f Fallback) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fallbacks = append(l.fallbacks, f)
}

func (l *noticeLog) snapshot() ([]Retry, []Fallback) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.retries), slices.Clone(l.fallbacks)
}

// manual makes the owner switch channels by hand.
func (e *bindEnv) manual() {
	e.routes.mu.Lock()
	e.routes.manual = true
	e.routes.mu.Unlock()
	e.states.mu.Lock()
	e.states.manual = true
	e.states.mu.Unlock()
}

// warm seeds a prior served turn on channel id at the router's current clock
// so id starts with warm prompt cache (full visible retry budget).
func (e *bindEnv) warm(id string) {
	e.states.mu.Lock()
	e.states.routes[e.spec.Branch] = domain.RouteState{
		Model:   e.spec.Model,
		Run:     "run-warm",
		Channel: ref(id),
		WarmAt:  e.router.opts.Clock.Now(),
	}
	e.states.mu.Unlock()
}

// noBackoff retries at once.
var noBackoff = WithBackoff(func(int) time.Duration { return 0 })

// agentRun runs one ChatModelAgent turn on b, counting GetFailoverModel
// calls, and returns the final assistant content or the error.
func agentRun(t *testing.T, b Bound, stream bool, switches *int) (string, error) {
	t.Helper()
	return agentRunWith(t, b, stream, switches, []*schema.Message{schema.UserMessage("hi")})
}

// agentRunWith is agentRun over the messages in, with handlers wrapping the
// model as the loop's does.
func agentRunWith(t *testing.T, b Bound, stream bool, switches *int, in []*schema.Message,
	handlers ...adk.ChatModelAgentMiddleware) (string, error) {
	t.Helper()
	ctx := context.Background()
	cfg := *b.Failover
	inner := cfg.GetFailoverModel
	cfg.GetFailoverModel = func(ctx context.Context, fc *adk.FailoverContext[*schema.Message]) (
		einomodel.BaseChatModel, []*schema.Message, error) {
		*switches++
		return inner(ctx, fc)
	}
	agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{Name: "a", Description: "d",
		Model: b.Model, ModelFailoverConfig: &cfg, Handlers: handlers})
	if err != nil {
		t.Fatal(err)
	}
	it := adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent, EnableStreaming: stream}).Run(ctx, in)
	var content string
	for {
		ev, ok := it.Next()
		if !ok {
			return content, nil
		}
		if ev.Err != nil {
			return content, ev.Err
		}
		if ev.Output != nil && ev.Output.MessageOutput != nil {
			m, err := ev.Output.MessageOutput.GetMessage()
			var again *adk.WillRetryError
			if errors.As(err, &again) {
				// A failed try the call makes again, as the loop drains it.
				continue
			}
			if err != nil {
				return content, err
			}
			content = m.Content
		}
	}
}

// fakeImages serves blob keys of owner alice except the missing ones.
type fakeImages struct {
	reads, fileReads, signs int
	missing                 map[string]bool
	readErr                 error
	signErr                 error
	inlineMIME              map[string]string
	lastMaxBytes            int64
}

func (f *fakeImages) Read(_ context.Context, o kernel.OwnerID, key string) ([]byte, string, error) {
	if o != owner || f.missing[key] {
		return nil, "", ErrNotFound
	}
	if f.readErr != nil {
		return nil, "", f.readErr
	}
	f.fileReads++
	return []byte("file:" + key), "application/pdf", nil
}

func (f *fakeImages) ReadForInline(_ context.Context, o kernel.OwnerID, key string, maxBytes int64, pureImage bool) (filesapp.FittedImage, error) {
	f.lastMaxBytes = maxBytes
	_ = pureImage
	if o != owner || f.missing[key] {
		return filesapp.FittedImage{}, ErrNotFound
	}
	if f.readErr != nil {
		return filesapp.FittedImage{}, f.readErr
	}
	f.reads++
	mime := "image/png"
	if m, ok := f.inlineMIME[key]; ok {
		mime = m
	}
	return filesapp.FittedImage{Data: []byte("img:" + key), MIME: mime, Passthrough: true}, nil
}

func (f *fakeImages) ModelURL(_ context.Context, o kernel.OwnerID, key string) (string, error) {
	if o != owner {
		return "", ErrNotFound
	}
	f.signs++
	if f.signErr != nil {
		return "", f.signErr
	}
	return "https://files.example/" + key + "?sig=1", nil
}

func (f *fakeImages) ModelImageURL(ctx context.Context, o kernel.OwnerID, key string) (string, error) {
	return f.ModelURL(ctx, o, key)
}

func (f *fakeImages) ModelReadURL(ctx context.Context, o kernel.OwnerID, key string, fileID filesdomain.FileID, _ bool) (string, error) {
	if fileID != "" {
		return "", media.ErrScopedURLUnavailable
	}
	return f.ModelURL(ctx, o, key)
}

func (f *fakeImages) CheckAttachmentLive(_ context.Context, _ kernel.OwnerID, fileID filesdomain.FileID, _ string) error {
	if fileID != "" {
		return media.ErrRefCheckUnavailable
	}
	return nil
}

// firstGroupSourceKeys returns the internal source channel keys of the first
// aggregate system channel in sys, in configured order.
func firstGroupSourceKeys(sys *SystemChannels) []string {
	src, _ := sys.GroupSource(domain.ChannelID(sys.Keys()[0]), "")
	return src.Keys()
}
