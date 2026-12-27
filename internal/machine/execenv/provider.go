// Package execenv is the machine provider of execenv.Provisioner: a world
// is an approved directory on a user's machine (or the desktop's own host),
// reached through machine calls to whichever process holds its connection.
package execenv

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
)

// ProviderID is Ref.Provider of every machine world.
const ProviderID = domain.WorldProvider

// Machines is what the provider calls on the machine context.
type Machines interface {
	GetStatus(ctx context.Context, owner kernel.OwnerID, id kernel.MachineID) (domain.StatusView, error)
	Invoke(ctx context.Context, req app.InvokeRequest) iter.Seq2[domain.BodyChunk, error]
	Defer(ctx context.Context, owner kernel.OwnerID, machine kernel.MachineID, id domain.CallID, op domain.Op) error
}

// Provider implements execenv.Provisioner over Machines.
type Provider struct {
	m        Machines
	clock    kernel.Clock
	timeout  time.Duration
	putBytes int64
}

var (
	_ execenv.Provisioner = (*Provider)(nil)
	_ execenv.Deferrer    = (*Provider)(nil)
)

// Driver returns the machine provider descriptor with its supported capabilities.
func (p *Provider) Driver() execenv.Driver {
	return execenv.Driver{
		Provisioner: p,
		Dialer:      p,
		Deferrer:    p,
	}
}

// DefaultCallTimeout bounds one machine call beyond its own wait.
const DefaultCallTimeout = 30 * time.Second

// New returns the provider; timeout bounds each call and defaults when 0.
// maxMessageBytes is the daemon WS message limit (at least proto.MinMessageBytes)
// used to size batched fs.put payloads.
func New(m Machines, clock kernel.Clock, timeout time.Duration, maxMessageBytes int64) *Provider {
	if timeout == 0 {
		timeout = DefaultCallTimeout
	}
	putBytes := min(domain.RelayBodyBudget(maxMessageBytes)-putHeadBudget, maxPutBytes)
	return &Provider{m: m, clock: clock, timeout: timeout, putBytes: putBytes}
}

// WorldKey names the world of an approved mount on a machine.
func WorldKey(machine kernel.MachineID, mount string) execenv.WorldKey {
	return execenv.WorldKey(string(machine) + "/" + mount)
}

func splitKey(key execenv.WorldKey) (kernel.MachineID, error) {
	id, mount, ok := strings.Cut(string(key), "/")
	if !ok || mount == "" {
		return "", fmt.Errorf("machine: world key %q is not <machine>/<mount>", key)
	}
	return kernel.ParseID[kernel.MachineID](id)
}

// Ensure checks that spec.Owner owns the machine, then creates or returns
// the world of key at spec.Root on it.
func (p *Provider) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	id, err := splitKey(key)
	if err != nil {
		return execenv.Ref{}, err
	}
	if _, err := p.status(ctx, spec.Owner, id); err != nil {
		return execenv.Ref{}, err
	}
	h := handle{Owner: spec.Owner, Machine: id, Key: string(key)}
	var res ensureRes
	if err := p.call(ctx, h, opWorldEnsure, ensureReq{Key: h.Key, Root: spec.Root}, &res, 0); err != nil {
		return execenv.Ref{}, err
	}
	h.Inc = res.Inc
	return h.ref(), nil
}

// Inspect reports a live incarnation; the root is never the provider's.
func (p *Provider) Inspect(ctx context.Context, ref execenv.Ref) (execenv.Status, error) {
	if _, _, err := p.check(ctx, ref); err != nil {
		return execenv.Status{}, err
	}
	return execenv.Status{Alive: true, RootOwned: false}, nil
}

// List is unsupported: the server keeps no world rows to list by label,
// and a machine world owns nothing to reclaim (D-machine-app-22).
func (p *Provider) List(context.Context, execenv.Label) ([]execenv.Ref, error) {
	return nil, execenv.ErrUnsupported
}

// Destroy kills the world's processes and deletes its records on the
// machine; the mount's content stays.
func (p *Provider) Destroy(ctx context.Context, ref execenv.Ref) error {
	h, _, err := p.owned(ctx, ref)
	if errors.Is(err, execenv.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return p.call(ctx, h, opWorldDestroy, destroyReq{World: h.world()}, nil, 0)
}

// DeferRelease keeps a release of key for the machine's next connection,
// without reaching it: the stop of a command on a machine that is offline.
func (p *Provider) DeferRelease(ctx context.Context, ref execenv.Ref, key execenv.StartKey) error {
	h, _, err := p.owned(ctx, ref)
	if err != nil {
		return err
	}
	return process{&world{p: p, h: h}}.deferRelease(ctx, key)
}

func (p *Provider) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	h, st, err := p.check(ctx, ref)
	if err != nil {
		return nil, err
	}
	caps := execenv.Capabilities{FS: st.Capabilities.FS, Process: st.Capabilities.Process}
	return &world{p: p, h: h, caps: caps, proto: st.ProtocolVersion, windows: st.Meta.OS == "windows"}, nil
}

// owned decodes ref and re-checks its owner against the machine's.
func (p *Provider) owned(ctx context.Context, ref execenv.Ref) (handle, domain.StatusView, error) {
	if ref.Provider != ProviderID {
		return handle{}, domain.StatusView{}, execenv.ErrNotFound
	}
	h, err := parseHandle(ref.Handle)
	if err != nil {
		return handle{}, domain.StatusView{}, execenv.ErrNotFound
	}
	st, err := p.status(ctx, h.Owner, h.Machine)
	return h, st, err
}

// check is owned plus a confirmation that the incarnation still exists.
func (p *Provider) check(ctx context.Context, ref execenv.Ref) (handle, domain.StatusView, error) {
	h, st, err := p.owned(ctx, ref)
	if err != nil {
		return handle{}, domain.StatusView{}, err
	}
	if err := p.call(ctx, h, opWorldEnsure, ensureReq{Key: h.Key, Check: h.Inc}, nil, 0); err != nil {
		return handle{}, domain.StatusView{}, err
	}
	return h, st, nil
}

// status maps a machine the owner does not own, or a revoked one, to
// ErrNotFound.
func (p *Provider) status(ctx context.Context, owner kernel.OwnerID, id kernel.MachineID) (domain.StatusView, error) {
	st, err := p.m.GetStatus(ctx, owner, id)
	if err != nil {
		return st, mapErr(err)
	}
	if st.Presence == domain.PresenceRevoked {
		return st, fmt.Errorf("%w: machine revoked", execenv.ErrNotFound)
	}
	return st, nil
}
