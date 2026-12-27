package docker

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync/atomic"

	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

// Gate makes every Provider made by Peer see the daemon down while closed,
// as a daemon that refuses connections.
type Gate struct{ down atomic.Bool }

func (g *Gate) Down() { g.down.Store(true) }
func (g *Gate) Up()   { g.down.Store(false) }

// Peer is another Provider on p's daemon, a second server process, whose
// calls go through g.
func Peer(p *Provider, g *Gate) *Provider {
	return newProvider(gated{api: p.cli, g: g}, p.cfg, p.log)
}

// Restart restarts ref's container at once, its processes killed.
func Restart(ctx context.Context, p *Provider, ref execenv.Ref) error {
	timeout := 0
	_, err := p.cli.(interface {
		ContainerRestart(ctx context.Context, id string, options client.ContainerRestartOptions) (client.ContainerRestartResult, error)
	}).ContainerRestart(ctx, ref.Handle, client.ContainerRestartOptions{Timeout: &timeout})
	return err
}

// Exec runs argv in ref's container to completion, for checks from outside
// the contract.
func Exec(ctx context.Context, p *Provider, ref execenv.Ref, argv ...string) (string, int, error) {
	r, err := p.helper(ctx, ref.Handle, argv, nil)
	return string(r.Stdout) + string(r.Stderr), r.Code, err
}

// Process scripts for exercising exact interleavings in a real container.
const (
	RunnerScript  = posix.RunnerScript
	RootScript    = posix.RootScript
	ReleaseScript = posix.ReleaseScript
)

// RecordOf is key's record directory in the container.
func RecordOf(key execenv.StartKey) string { return posix.RecDir(key) }

var errDown = &net.OpError{Op: "dial", Net: "unix", Err: net.ErrClosed}

type gated struct {
	api
	g *Gate
}

func (c gated) check() error {
	if c.g.down.Load() {
		return errDown
	}
	return nil
}

func (c gated) ExecInspect(ctx context.Context, id string, o client.ExecInspectOptions) (client.ExecInspectResult, error) {
	if err := c.check(); err != nil {
		return client.ExecInspectResult{}, err
	}
	return c.api.ExecInspect(ctx, id, o)
}

func (c gated) Events(ctx context.Context, o client.EventsListOptions) client.EventsResult {
	if err := c.check(); err != nil {
		errs := make(chan error, 1)
		errs <- err
		return client.EventsResult{Err: errs}
	}
	return c.api.Events(ctx, o)
}

func (c gated) ContainerCreate(ctx context.Context, o client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	if err := c.check(); err != nil {
		return client.ContainerCreateResult{}, err
	}
	return c.api.ContainerCreate(ctx, o)
}

func (c gated) Info(ctx context.Context, o client.InfoOptions) (client.SystemInfoResult, error) {
	if err := c.check(); err != nil {
		return client.SystemInfoResult{}, err
	}
	return c.api.Info(ctx, o)
}

func (c gated) ContainerStart(ctx context.Context, id string, o client.ContainerStartOptions) (client.ContainerStartResult, error) {
	if err := c.check(); err != nil {
		return client.ContainerStartResult{}, err
	}
	return c.api.ContainerStart(ctx, id, o)
}

func (c gated) ContainerStop(ctx context.Context, id string, o client.ContainerStopOptions) (client.ContainerStopResult, error) {
	if err := c.check(); err != nil {
		return client.ContainerStopResult{}, err
	}
	return c.api.ContainerStop(ctx, id, o)
}

func (c gated) ContainerUnpause(ctx context.Context, id string, o client.ContainerUnpauseOptions) (client.ContainerUnpauseResult, error) {
	if err := c.check(); err != nil {
		return client.ContainerUnpauseResult{}, err
	}
	return c.api.ContainerUnpause(ctx, id, o)
}

func (c gated) ContainerInspect(ctx context.Context, id string, o client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	if err := c.check(); err != nil {
		return client.ContainerInspectResult{}, err
	}
	return c.api.ContainerInspect(ctx, id, o)
}

func (c gated) ContainerRemove(ctx context.Context, id string, o client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	if err := c.check(); err != nil {
		return client.ContainerRemoveResult{}, err
	}
	return c.api.ContainerRemove(ctx, id, o)
}

func (c gated) ContainerList(ctx context.Context, o client.ContainerListOptions) (client.ContainerListResult, error) {
	if err := c.check(); err != nil {
		return client.ContainerListResult{}, err
	}
	return c.api.ContainerList(ctx, o)
}

func (c gated) ExecCreate(ctx context.Context, id string, o client.ExecCreateOptions) (client.ExecCreateResult, error) {
	if err := c.check(); err != nil {
		return client.ExecCreateResult{}, err
	}
	return c.api.ExecCreate(ctx, id, o)
}

func (c gated) ExecStart(ctx context.Context, id string, o client.ExecStartOptions) (client.ExecStartResult, error) {
	if err := c.check(); err != nil {
		return client.ExecStartResult{}, err
	}
	return c.api.ExecStart(ctx, id, o)
}

func (c gated) ExecAttach(ctx context.Context, id string, o client.ExecAttachOptions) (client.ExecAttachResult, error) {
	if err := c.check(); err != nil {
		return client.ExecAttachResult{}, err
	}
	return c.api.ExecAttach(ctx, id, o)
}

func (c gated) ExecResize(ctx context.Context, id string, o client.ExecResizeOptions) (client.ExecResizeResult, error) {
	if err := c.check(); err != nil {
		return client.ExecResizeResult{}, err
	}
	return c.api.ExecResize(ctx, id, o)
}

func (c gated) ContainerStatPath(ctx context.Context, id string, o client.ContainerStatPathOptions) (client.ContainerStatPathResult, error) {
	if err := c.check(); err != nil {
		return client.ContainerStatPathResult{}, err
	}
	return c.api.ContainerStatPath(ctx, id, o)
}

func (c gated) CopyFromContainer(ctx context.Context, id string, o client.CopyFromContainerOptions) (client.CopyFromContainerResult, error) {
	if err := c.check(); err != nil {
		return client.CopyFromContainerResult{}, err
	}
	return c.api.CopyFromContainer(ctx, id, o)
}

func (c gated) CopyToContainer(ctx context.Context, id string, o client.CopyToContainerOptions) (client.CopyToContainerResult, error) {
	if err := c.check(); err != nil {
		return client.CopyToContainerResult{}, err
	}
	return c.api.CopyToContainer(ctx, id, o)
}

func (c gated) ImageInspect(ctx context.Context, img string, o ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	if err := c.check(); err != nil {
		return client.ImageInspectResult{}, err
	}
	return c.api.ImageInspect(ctx, img, o...)
}

func (c gated) ImagePull(ctx context.Context, ref string, o client.ImagePullOptions) (client.ImagePullResponse, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	return c.api.ImagePull(ctx, ref, o)
}

func (c gated) NetworkCreate(ctx context.Context, name string, o client.NetworkCreateOptions) (client.NetworkCreateResult, error) {
	if err := c.check(); err != nil {
		return client.NetworkCreateResult{}, err
	}
	return c.api.NetworkCreate(ctx, name, o)
}

func (c gated) NetworkInspect(ctx context.Context, id string, o client.NetworkInspectOptions) (client.NetworkInspectResult, error) {
	if err := c.check(); err != nil {
		return client.NetworkInspectResult{}, err
	}
	return c.api.NetworkInspect(ctx, id, o)
}

func (c gated) NetworkRemove(ctx context.Context, id string, o client.NetworkRemoveOptions) (client.NetworkRemoveResult, error) {
	if err := c.check(); err != nil {
		return client.NetworkRemoveResult{}, err
	}
	return c.api.NetworkRemove(ctx, id, o)
}

func (c gated) VolumeRemove(ctx context.Context, volumeID string, o client.VolumeRemoveOptions) (client.VolumeRemoveResult, error) {
	if err := c.check(); err != nil {
		return client.VolumeRemoveResult{}, err
	}
	return c.api.VolumeRemove(ctx, volumeID, o)
}

func (c gated) ready(ctx context.Context) error {
	if err := c.check(); err != nil {
		return err
	}
	return c.api.ready(ctx)
}

// Close is a peer's: the client belongs to the Provider Peer was made from.
func (c gated) Close() error { return nil }

// ExecEnded reports whether the runner exec key's record names has ended,
// as dockerd sees it.
func ExecEnded(ctx context.Context, p *Provider, ref execenv.Ref, key execenv.StartKey) (bool, error) {
	r, err := p.helper(ctx, ref.Handle, []string{"cat", posix.RecDir(key) + "/exec"}, nil)
	if err != nil {
		return false, err
	}
	id := strings.TrimSpace(string(r.Stdout))
	if r.Code != 0 || id == "" {
		return false, fmt.Errorf("no exec recorded for %s: %s", key, r.Stderr)
	}
	ins, err := p.cli.ExecInspect(ctx, id, client.ExecInspectOptions{})
	if err != nil {
		return false, err
	}
	return execEnded(ins), nil
}

// Stop stops ref's container at once.
func Stop(ctx context.Context, p *Provider, ref execenv.Ref) error {
	timeout := 0
	_, err := p.cli.(interface {
		ContainerStop(ctx context.Context, id string, options client.ContainerStopOptions) (client.ContainerStopResult, error)
	}).ContainerStop(ctx, ref.Handle, client.ContainerStopOptions{Timeout: &timeout})
	return err
}
