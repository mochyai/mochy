package control

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// ProbeTimeout bounds one read of a channel, every request in it included
// (old biz.ProbeTimeout).
const ProbeTimeout = 15 * time.Second

// ProbeChannel is a channel as it is read (main #161): its addresses, its
// key (zero for none), the known channel it is, where its requests leave
// from, and the headers every request to it carries. DetectFormats is set
// only for custom drafts so saved channels and presets never incur extra
// protocol probes.
type ProbeChannel struct {
	Channel       *domain.Channel
	Key           kernel.Secret
	Preset        domain.Preset
	HasPreset     bool
	DetectFormats bool
	Target        egress.Target
	Header        http.Header
}

// ChannelReader reads channels' model lists, keys and balances through
// egress (model/data/probe). Balance answers domain.ErrNoBalance for a
// channel without one, or a *domain.ProbeError when the read failed; it
// also returns any newly detected custom-relay balance adapter to cache.
type ChannelReader interface {
	Probe(ctx context.Context, c ProbeChannel) domain.ProbeResult
	Balance(ctx context.Context, c ProbeChannel) (*domain.ChannelBalance, string, error)
}

// ProbeTarget is the channel to read: a saved one of Scope (its stored key
// unless Key is given), or a Draft not saved yet.
type ProbeTarget struct {
	Scope   domain.Scope
	Channel domain.ChannelID
	Key     kernel.Secret
	Draft   *ProbeDraft
}

// ProbeDraft is a channel as the add-channel form holds it. It is checked
// as creating it would be, and never stored; its key is the one typed.
type ProbeDraft struct {
	BaseURL   string
	Formats   []domain.Format
	Endpoints domain.Endpoints
	Location  domain.Location
	Key       kernel.Secret
}

// Probe reads a channel's model list, key and balance from where its chat
// requests are sent (main #161). Saved channels and drafts go the same
// way: only where the key comes from differs (D-model-app-11). A disabled
// channel is read too; only a deleted one is not there.
type Probe struct {
	repo     ChannelRepo
	creds    CredentialSource
	reader   ChannelReader
	machines Machines
	opts     Config
}

// NewProbe checks a draft's machine location against the owner through
// machines.
func NewProbe(repo ChannelRepo, creds CredentialSource, reader ChannelReader, machines Machines, opts ...Option) *Probe {
	return &Probe{repo: repo, creds: creds, reader: reader, machines: machines, opts: Collect(opts...)}
}

// Probe reads the target's model list, key and balance at once.
func (p *Probe) Probe(ctx context.Context, owner kernel.OwnerID, t ProbeTarget) (domain.ProbeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	c, err := p.channel(ctx, owner, t)
	if err != nil {
		return domain.ProbeResult{}, err
	}
	res := p.reader.Probe(ctx, c)
	p.persistBalanceAdapter(ctx, t, c, res.BalanceAdapter)
	return res, nil
}

// Balance reads the target's balance alone: domain.ErrNoBalance for a
// channel without a key, else the reader's answer.
func (p *Probe) Balance(ctx context.Context, owner kernel.OwnerID, t ProbeTarget) (*domain.ChannelBalance, error) {
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	c, err := p.channel(ctx, owner, t)
	if err != nil {
		return nil, err
	}
	if c.Key.Reveal() == "" {
		return nil, domain.ErrNoBalance
	}
	b, adapter, err := p.reader.Balance(ctx, c)
	p.persistBalanceAdapter(ctx, t, c, adapter)
	return b, err
}

func (p *Probe) persistBalanceAdapter(ctx context.Context, t ProbeTarget, c ProbeChannel, adapter string) {
	if t.Draft != nil || t.Key.Reveal() != "" || c.HasPreset || adapter == "" || c.Channel.BalanceAdapter() != "" {
		return
	}
	v, err := domain.ParseBalanceAdapter(adapter)
	if err != nil {
		slog.WarnContext(ctx, "model: ignoring invalid balance adapter",
			"channel", c.Channel.ID(), "adapter", adapter, "err", err)
		return
	}
	if err := p.repo.SetBalanceAdapter(ctx, t.Scope, c.Channel.ID(), c.Channel.Version(), v); err != nil {
		slog.WarnContext(ctx, "model: persist balance adapter failed",
			"channel", c.Channel.ID(), "adapter", v, "err", err)
	}
}

// Models is a saved channel's model list (the native remote-models route): the
// probe's list, or the *domain.ProbeError it could not be read for.
func (p *Probe) Models(ctx context.Context, owner kernel.OwnerID, scope domain.Scope, id domain.ChannelID) ([]domain.ChannelModel, error) {
	res, err := p.Probe(ctx, owner, ProbeTarget{Scope: scope, Channel: id})
	if err != nil {
		return nil, err
	}
	if res.ModelsError != nil {
		return nil, res.ModelsError
	}
	return res.Models, nil
}

// channel resolves t into what is read, with its key, and where from.
func (p *Probe) channel(ctx context.Context, owner kernel.OwnerID, t ProbeTarget) (ProbeChannel, error) {
	c, key, err := p.target(ctx, t)
	if err != nil {
		return ProbeChannel{}, err
	}
	tg := TargetOf(c.Location(), owner, nil)
	if !domain.MayReleaseKey(domain.Candidate{Location: c.Location()}, SendFrom(tg)) {
		return ProbeChannel{}, ErrKeyRelease
	}
	preset, ok := domain.MatchPreset(c.BaseURL())
	return ProbeChannel{Channel: c, Key: key, Preset: preset, HasPreset: ok, DetectFormats: t.Draft != nil && !ok,
		Target: tg, Header: ChannelHeader(c.BaseURL(), p.opts.Site)}, nil
}

func (p *Probe) target(ctx context.Context, t ProbeTarget) (*domain.Channel, kernel.Secret, error) {
	if t.Draft != nil {
		c, err := p.draft(ctx, t.Scope, *t.Draft)
		return c, t.Draft.Key, err
	}
	if t.Channel == "" {
		return nil, kernel.Secret{}, ErrNotFound
	}
	c, err := p.repo.Get(ctx, t.Scope, t.Channel)
	if err != nil {
		return nil, kernel.Secret{}, err
	}
	if c.State() == domain.StateDeleted {
		return nil, kernel.Secret{}, ErrNotFound
	}
	key := t.Key
	if key.Reveal() == "" && c.HasKey() {
		if key, err = p.creds.Resolve(ctx, c.CredBinding(), c.Ref()); err != nil {
			return nil, kernel.Secret{}, err
		}
	}
	return c, key, nil
}

// draft builds the channel d describes by the rules a new channel follows,
// without storing it: base URL, formats (openai when none), endpoints and
// location, and a machine of the caller's.
func (p *Probe) draft(ctx context.Context, scope domain.Scope, d ProbeDraft) (*domain.Channel, error) {
	if err := checkMachine(ctx, p.machines, scope, d.Location); err != nil {
		return nil, err
	}
	fs := d.Formats
	if len(fs) == 0 {
		fs = []domain.Format{domain.FormatOpenAI}
	}
	c, err := domain.NewChannel(domain.ChannelID(MintID("draft")), scope, "", d.BaseURL, primaryFormat(fs),
		d.Location, domain.NoCredential(), nil)
	if err != nil {
		return nil, err
	}
	if err := c.SetFormats(fs); err != nil {
		return nil, err
	}
	if len(d.Endpoints) > 0 {
		if err := c.SetEndpoints(d.Endpoints); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// primaryFormat is the first servable format, or openai when none is.
func primaryFormat(fs []domain.Format) domain.Format {
	for _, f := range fs {
		if domain.Servable(f) {
			return f
		}
	}
	return domain.FormatOpenAI
}
