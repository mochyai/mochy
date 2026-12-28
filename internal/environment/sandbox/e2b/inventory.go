package e2b

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

// Describe returns ref's sandbox details, supporting a unique sandbox ID prefix
// when an exact GET returns 404.
func (p *Provider) Describe(ctx context.Context, ref execenv.Ref) (execenv.Description, error) {
	if ref.Provider != p.id || ref.Handle == "" {
		return execenv.Description{}, fmt.Errorf("%w: ref %v", execenv.ErrNotFound, ref)
	}
	detail, err := p.inspectOwned(ctx, ref)
	if err == nil {
		return p.describeListed(detail.listedSandbox), nil
	}
	if !errors.Is(err, execenv.ErrNotFound) {
		return execenv.Description{}, err
	}
	// Prefix lookup fallback when ref.Handle is a short prefix.
	all, lerr := p.listSandboxes(ctx, nil, []string{"running", "paused"}, 100)
	if lerr != nil {
		return execenv.Description{}, lerr
	}
	var matches []listedSandbox
	for _, item := range all {
		if _, ok := item.Metadata[p.ownerLabel()]; !ok {
			continue
		}
		if strings.HasPrefix(item.SandboxID, ref.Handle) {
			matches = append(matches, item)
		}
	}
	if len(matches) != 1 {
		return execenv.Description{}, fmt.Errorf("%w: sandbox %s", execenv.ErrNotFound, ref.Handle)
	}
	return p.describeListed(matches[0]), nil
}

// Owned lists every running or paused sandbox belonging to owner.
func (p *Provider) Owned(ctx context.Context, owner kernel.OwnerID) ([]execenv.Description, error) {
	if owner == "" {
		return nil, fmt.Errorf("%w: no owner", execenv.ErrNotFound)
	}
	items, err := p.listSandboxes(ctx, map[string]string{p.ownerLabel(): string(owner)}, []string{"running", "paused"}, 100)
	if err != nil {
		return nil, err
	}
	out := make([]execenv.Description, 0, len(items))
	for _, item := range items {
		out = append(out, p.describeListed(item))
	}
	return out, nil
}

func (p *Provider) describeListed(sb listedSandbox) execenv.Description {
	created, _ := time.Parse(time.RFC3339Nano, sb.StartedAt) // zero when unset
	status := sb.State
	if sb.State == "running" && sb.StartedAt != "" {
		status = "Up since " + sb.StartedAt
	}
	workDir := ""
	p.mu.Lock()
	if st := p.state[sb.SandboxID]; st != nil {
		st.Mu.Lock()
		workDir = st.WorkDir
		st.Mu.Unlock()
	}
	p.mu.Unlock()
	img := sb.Alias
	if img == "" {
		img = sb.TemplateID
	}
	return execenv.Description{
		Ref:         execenv.Ref{Provider: p.id, Handle: sb.SandboxID},
		Owner:       kernel.OwnerID(sb.Metadata[p.ownerLabel()]),
		Label:       execenv.Label(sb.Metadata[p.worldLabel()]),
		Key:         execenv.WorldKey(sb.Metadata[p.keyLabel()]),
		Image:       img,
		NanoCPUs:    int64(sb.CPUCount) * 1e9,
		MemoryBytes: int64(sb.MemoryMB) << 20,
		State:       sb.State,
		Status:      status,
		WorkDir:     workDir,
		Network:     "e2b",
		Runtime:     "firecracker",
		Created:     created,
	}
}
