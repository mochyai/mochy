package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
)

const defaultStopGraceSeconds = 10

// Stop suspends ref's container gracefully without removing it or its named
// volume so Ensure can wake it again. Stopping an already-stopped container is
// idempotent; a missing or foreign container returns ErrNotFound.
func (p *Provider) Stop(ctx context.Context, ref execenv.Ref, grace time.Duration) error {
	c, err := p.container(ctx, ref)
	if err != nil {
		return err
	}
	if !c.State.Running && c.State.Status != container.StatePaused {
		p.dropContainerTTYs(c.ID)
		return nil
	}
	timeout := defaultStopGraceSeconds
	if grace > 0 {
		timeout = max(int(grace/time.Second), 1)
	}
	if _, err := p.cli.ContainerStop(ctx, c.ID, client.ContainerStopOptions{Timeout: &timeout}); err != nil {
		if cerrdefs.IsNotFound(err) {
			return fmt.Errorf("%w: world %s", execenv.ErrNotFound, ref.Handle)
		}
		return classify(err)
	}
	p.dropContainerTTYs(c.ID)
	return nil
}

func (p *Provider) dropContainerTTYs(cid string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, t := range p.ttys {
		if k.cid == cid {
			t.close()
			delete(p.ttys, k)
		}
	}
}

// DeferRelease records a process key release bound to ref's exact container
// incarnation without waking a stopped container. If the container is already
// running, it releases immediately; if stopped, it persists a deferred release
// marker inside that container via CopyToContainer (which works on stopped
// containers) and flushes it on the next wake. If the container was destroyed
// or replaced by a new incarnation, stale releases drop cleanly.
func (p *Provider) DeferRelease(ctx context.Context, ref execenv.Ref, key execenv.StartKey) error {
	if key == "" {
		return nil
	}
	c, err := p.container(ctx, ref)
	if errors.Is(err, execenv.ErrNotFound) {
		return nil
	}
	if err != nil {
		// Daemon unreachable: keep in memory for this provider instance.
		if errors.Is(err, execenv.ErrUnavailable) && ref.Provider == p.id && len(ref.Handle) >= 12 {
			p.recordDeferred(ref.Handle, key)
			return nil
		}
		return err
	}
	if c.State.Running {
		w := &world{p: p, id: c.ID, ref: execenv.Ref{Provider: p.id, Handle: c.ID}}
		if err := w.Process().Release(ctx, key); err != nil && !gone(err) {
			p.recordDeferred(c.ID, key)
			return p.persistDeferredMarker(ctx, c.ID, key)
		}
		return nil
	}
	p.recordDeferred(c.ID, key)
	return p.persistDeferredMarker(ctx, c.ID, key)
}

func deferredMarkerName(key execenv.StartKey) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

func (p *Provider) recordDeferred(cid string, key execenv.StartKey) {
	p.deferredMu.Lock()
	defer p.deferredMu.Unlock()
	set := p.deferred[cid]
	if set == nil {
		set = map[execenv.StartKey]struct{}{}
		p.deferred[cid] = set
	}
	set[key] = struct{}{}
}

func (p *Provider) takeDeferred(cid string) []execenv.StartKey {
	p.deferredMu.Lock()
	defer p.deferredMu.Unlock()
	set := p.deferred[cid]
	if len(set) == 0 {
		return nil
	}
	keys := make([]execenv.StartKey, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	delete(p.deferred, cid)
	return keys
}

func (p *Provider) persistDeferredMarker(ctx context.Context, cid string, key execenv.StartKey) error {
	name := deferredMarkerName(key)
	err := p.copyFiles(ctx, cid, "/tmp", []tarFileEntry{
		{Name: ".mochy-execenv/deferred/" + name, Mode: 0o600, Body: []byte(rec(key) + "\n")},
	})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return nil
		}
		return classify(err)
	}
	return nil
}

// flushDeferred runs any deferred releases recorded for cid in memory or on
// disk inside cid's /tmp/.mochy-execenv/deferred/ directory after wake.
func (p *Provider) flushDeferred(ctx context.Context, cid string) {
	for _, key := range p.takeDeferred(cid) {
		if _, err := p.sh(ctx, cid, releaseScript, nil, rec(key)); err != nil && !gone(err) {
			p.log.WarnContext(ctx, "docker: flush in-memory deferred release", "container", cid, "key", key, "err", err)
		}
	}
	if _, err := p.sh(ctx, cid, flushDeferredScript, nil, deferredDir); err != nil && !gone(err) {
		p.log.WarnContext(ctx, "docker: flush persisted deferred releases", "container", cid, "err", err)
	}
}

const flushDeferredScript = `dir=$1
[ -d "$dir" ] || exit 0
for f in "$dir"/*; do
  [ -f "$f" ] || continue
  read -r r < "$f" 2>/dev/null || r=""
  rm -f "$f"
  [ -n "$r" ] || continue
  case "$r" in ` + recBase + `/*)
    rm -rf -- "$r" 2>/dev/null || true
  ;; esac
done
exit 0
`
