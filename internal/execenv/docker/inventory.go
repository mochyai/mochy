package docker

import (
	"context"
	"fmt"
	"time"

	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

var _ execenv.Inventory = (*Provider)(nil)

// Describe is ref's container as the environment list shows it, the old
// runner's Inspect: a container with no owner label is not this backend's
// and reads as missing.
func (p *Provider) Describe(ctx context.Context, ref execenv.Ref) (execenv.Description, error) {
	c, err := p.container(ctx, ref)
	if err != nil {
		return execenv.Description{}, err
	}
	created, _ := time.Parse(time.RFC3339Nano, c.Created) // a zero time when the daemon sends none
	status := string(c.State.Status)
	if c.State.StartedAt != "" && c.State.Running {
		status = "Up since " + c.State.StartedAt
	}
	d := execenv.Description{
		Ref: execenv.Ref{Provider: p.id, Handle: c.ID}, Owner: kernel.OwnerID(c.Config.Labels[p.ownerLabel()]),
		Label: execenv.Label(c.Config.Labels[p.worldLabel()]), Key: execenv.WorldKey(c.Config.Labels[p.keyLabel()]),
		Image: c.Config.Image, State: string(c.State.Status),
		Status: status, WorkDir: p.workDirOf(c.ID, c.Config.WorkingDir), Created: created,
	}
	if c.HostConfig != nil {
		d.Network = string(c.HostConfig.NetworkMode)
		d.Runtime = c.HostConfig.Runtime
		d.NanoCPUs = c.HostConfig.NanoCPUs
		d.MemoryBytes = c.HostConfig.Memory
		if d.NanoCPUs == 0 && c.HostConfig.CPUQuota > 0 && c.HostConfig.CPUPeriod > 0 {
			d.NanoCPUs = int64(float64(c.HostConfig.CPUQuota) / float64(c.HostConfig.CPUPeriod) * 1e9)
		}
	}
	return d, nil
}

// Owned lists owner's containers, stopped ones included.
func (p *Provider) Owned(ctx context.Context, owner kernel.OwnerID) ([]execenv.Description, error) {
	if owner == "" {
		return nil, fmt.Errorf("%w: no owner", execenv.ErrNotFound)
	}
	if err := p.cli.ready(ctx); err != nil {
		return nil, classify(err)
	}
	list, err := p.cli.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", p.ownerLabel()+"="+string(owner)),
	})
	if err != nil {
		return nil, classify(err)
	}
	out := make([]execenv.Description, 0, len(list.Items))
	for _, c := range list.Items {
		workDir := ""
		if s := p.cachedWorkDir(c.ID); s != "" {
			workDir = s
		} else if ins, err := p.cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{}); err == nil && ins.Container.Config != nil {
			workDir = ins.Container.Config.WorkingDir
		}
		out = append(out, execenv.Description{
			Ref: execenv.Ref{Provider: p.id, Handle: c.ID}, Owner: owner, Label: execenv.Label(c.Labels[p.worldLabel()]),
			Key:   execenv.WorldKey(c.Labels[p.keyLabel()]),
			Image: c.Image, State: string(c.State), Status: c.Status, WorkDir: workDir, Network: c.HostConfig.NetworkMode,
			Created: time.Unix(c.Created, 0),
		})
	}
	return out, nil
}

// cachedWorkDir is the work dir a probe found, empty before one.
func (p *Provider) cachedWorkDir(cid string) string {
	s := p.stateOf(cid)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workDir
}

func (p *Provider) workDirOf(cid, image string) string {
	if s := p.cachedWorkDir(cid); s != "" {
		return s
	}
	return image
}
