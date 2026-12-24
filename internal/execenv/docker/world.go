package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/sandboxhelper"
)

func (p *Provider) defaultContainerName(key execenv.WorldKey) string {
	sum := sha256.Sum256([]byte(key))
	return p.cfg.LabelPrefix + "-world-" + hex.EncodeToString(sum[:12])
}

func (p *Provider) volumeLabel() string { return p.label("volume") }

// containerName is the container name for (key, spec): caller-supplied opaque
// spec.ContainerName wins when set; otherwise a deterministic hash of key.
func (p *Provider) containerName(key execenv.WorldKey, spec execenv.Spec) string {
	if spec.ContainerName != "" {
		return spec.ContainerName
	}
	return p.defaultContainerName(key)
}

// Ensure returns key's container, creating it when there is none, unpausing it
// when paused, and starting it when stopped. A container of another owner, or
// one with no owner label, is ErrNotFound and is left alone. A broken container
// is replaced unless it is a legacy persistent world without a named volume
// (Persistent && VolumeName == ""); replacement never removes named volumes.
func (p *Provider) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	if spec.Owner == "" {
		return execenv.Ref{}, fmt.Errorf("%w: no owner", execenv.ErrNotFound)
	}
	if err := p.cli.ready(ctx); err != nil {
		return execenv.Ref{}, classify(err)
	}
	name := p.containerName(key, spec)
	var startErr error
	for attempt := range ensureAttempts {
		if attempt > 0 {
			if err := napCtx(ctx, time.Duration(attempt)*100*time.Millisecond); err != nil {
				return execenv.Ref{}, err
			}
		}
		ins, err := p.cli.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
		c := ins.Container
		switch {
		case cerrdefs.IsNotFound(err):
			if err := p.create(ctx, name, key, spec); err != nil && !cerrdefs.IsConflict(err) {
				return execenv.Ref{}, classify(err)
			}
			continue // created, or another caller created it first
		case err != nil:
			return execenv.Ref{}, classify(err)
		case c.Config == nil || c.Config.Labels[p.ownerLabel()] != string(spec.Owner):
			return execenv.Ref{}, fmt.Errorf("%w: world %s belongs to another owner", execenv.ErrNotFound, key)
		}
		if err := p.verifyContainerRuntime(c); err != nil {
			return execenv.Ref{}, err
		}
		if err := p.verifyContainerNetwork(c, spec); err != nil {
			return execenv.Ref{}, err
		}
		ref := execenv.Ref{Provider: p.id, Handle: c.ID}
		switch c.State.Status {
		case container.StateRunning:
			p.flushDeferred(ctx, c.ID)
			return ref, nil
		case container.StatePaused:
			if _, startErr = p.cli.ContainerUnpause(ctx, c.ID, client.ContainerUnpauseOptions{}); startErr == nil {
				p.flushDeferred(ctx, c.ID)
				return ref, nil
			}
			if attempt < ensureAttempts/2 {
				continue
			}
		case container.StateCreated, container.StateExited:
			if _, startErr = p.cli.ContainerStart(ctx, c.ID, client.ContainerStartOptions{}); startErr == nil {
				p.flushDeferred(ctx, c.ID)
				if err := p.runStartupHook(ctx, c.ID, spec.StartupCmd); err != nil {
					return execenv.Ref{}, err
				}
				return ref, nil
			}
			if attempt < ensureAttempts/2 {
				continue // perhaps another caller's start or removal; look again
			}
		case container.StateDead:
		default: // restarting, removing: another hand is on it
			continue
		}
		if spec.Persistent && spec.VolumeName == "" {
			return execenv.Ref{}, fmt.Errorf("%w: persistent world %s without volume cannot be replaced: %v", execenv.ErrUnavailable, key, startErr)
		}
		p.log.WarnContext(ctx, "docker: world does not start, replacing it", "container", c.ID, "state", c.State.Status, "err", startErr)
		if _, err := p.cli.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: false}); err != nil && !cerrdefs.IsNotFound(err) {
			return execenv.Ref{}, classify(err)
		}
		p.forget(c.ID)
	}
	return execenv.Ref{}, fmt.Errorf("%w: world %s did not settle: %v", execenv.ErrUnavailable, key, startErr)
}

func (p *Provider) verifyContainerRuntime(c container.InspectResponse) error {
	actual := ""
	if c.HostConfig != nil {
		actual = strings.TrimSpace(c.HostConfig.Runtime)
	}
	if p.cfg.Runtime != "" {
		if actual != p.cfg.Runtime {
			return fmt.Errorf("%w: container %s runtime %q does not match required %q", execenv.ErrUnavailable, c.ID, actual, p.cfg.Runtime)
		}
		return nil
	}
	p.isoMu.Lock()
	strong := p.isoCache != nil && p.isoCache.report.StrongIsolation
	p.isoMu.Unlock()
	if strong && actual != "" && !IsIsolatingRuntime(actual) {
		return fmt.Errorf("%w: container %s runtime %q does not satisfy strong isolation", execenv.ErrUnavailable, c.ID, actual)
	}
	return nil
}

func (p *Provider) verifyContainerNetwork(c container.InspectResponse, spec execenv.Spec) error {
	want := strings.TrimSpace(spec.NetworkMode)
	if want == "" {
		want = strings.TrimSpace(p.cfg.NetworkMode)
	}
	if !strings.EqualFold(want, "none") {
		return nil
	}
	actual := ""
	if c.HostConfig != nil {
		actual = strings.TrimSpace(string(c.HostConfig.NetworkMode))
	}
	if !strings.EqualFold(actual, "none") {
		return fmt.Errorf("%w: container %s network mode %q does not match required \"none\"", execenv.ErrUnavailable, c.ID, actual)
	}
	return nil
}

// ensureAttempts bounds Ensure's inspections; the pauses between them add
// up to a few seconds.
const ensureAttempts = 8

func napCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// create creates name's container, stages machine-id/helper/.ready before
// starting it, starts it, and runs startup hooks. A name taken meanwhile is
// cerrdefs.IsConflict, which Ensure reads as another caller's container.
func (p *Provider) create(ctx context.Context, name string, key execenv.WorldKey, spec execenv.Spec) error {
	img := spec.Image
	if img == "" {
		img = p.cfg.Image
	}
	if err := p.pull(ctx, img); err != nil {
		return fmt.Errorf("docker: pull %s: %w", img, err)
	}
	res, err := p.cfg.resolveResources(spec)
	if err != nil {
		return err
	}
	capDrop, capAdd, secOpt, err := p.securityConfig(spec.CapabilityTier)
	if err != nil {
		return err
	}

	var imgInfo image.InspectResponse
	if ins, ierr := p.cli.ImageInspect(ctx, img); ierr == nil {
		imgInfo = ins.InspectResponse
	}
	homeDir := resolveHomeDir(imgInfo, spec.HomeDir, p.cfg.WorkDir)
	workDir := p.cfg.WorkDir
	if workDir == "" && spec.HomeDir != "" {
		workDir = spec.HomeDir
	}

	netMode := spec.NetworkMode
	if netMode == "" {
		netMode = p.cfg.NetworkMode
	}
	if netMode == p.cfg.BridgeName && netMode != "" {
		if _, err := p.EnsureBridge(ctx); err != nil {
			return err
		}
	}

	initEnabled := !p.cfg.DisableInit || spec.Init
	pids := res.PidsLimit
	hostCfg := &container.HostConfig{
		Resources: container.Resources{
			Memory:    res.MemoryBytes,
			NanoCPUs:  res.NanoCPUs,
			PidsLimit: &pids,
		},
		ShmSize:     res.ShmSize,
		Init:        &initEnabled,
		Runtime:     p.cfg.Runtime,
		CapDrop:     capDrop,
		CapAdd:      capAdd,
		SecurityOpt: secOpt,
		NetworkMode: container.NetworkMode(netMode),
	}
	if netMode != "none" {
		if dns, err := parseDNSAddrs(p.cfg.DNS); err != nil {
			return err
		} else if len(dns) > 0 {
			hostCfg.DNS = dns
		}
	}
	if spec.VolumeName != "" && homeDir != "" {
		hostCfg.Mounts = append(hostCfg.Mounts, mount.Mount{
			Type:   mount.TypeVolume,
			Source: spec.VolumeName,
			Target: homeDir,
		})
	}

	var netCfg *network.NetworkingConfig
	if spec.MacAddress != "" && netMode != "none" {
		mac, err := net.ParseMAC(spec.MacAddress)
		if err != nil {
			return fmt.Errorf("docker: invalid mac address %q: %w", spec.MacAddress, err)
		}
		epKey := netMode
		if epKey == "" {
			epKey = "bridge"
		}
		netCfg = &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{
				epKey: {MacAddress: network.HardwareAddr(mac)},
			},
		}
	}

	// Derive Hostname strictly from immutable WorldKey so recreating a
	// persistent world with a rotated opaque ContainerName keeps a stable
	// hostname across spec upgrades and crash recovery.
	hostname := stableHostname(p.defaultContainerName(key))
	labels := map[string]string{
		p.ownerLabel(): string(spec.Owner),
		p.worldLabel(): string(spec.Label),
		p.keyLabel():   string(key),
	}
	if spec.VolumeName != "" {
		labels[p.volumeLabel()] = spec.VolumeName
	}
	resp, err := p.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:      img,
			Hostname:   hostname,
			Cmd:        []string{"sleep", "infinity"},
			WorkingDir: workDir,
			Labels:     labels,
		},
		HostConfig:       hostCfg,
		NetworkingConfig: netCfg,
		Name:             name,
	})
	if err != nil {
		return err
	}
	if err := p.stageBeforeStart(ctx, resp.ID, spec, imgInfo.Architecture); err != nil {
		p.log.WarnContext(ctx, "docker: staging failed before start", "container", resp.ID, "err", err)
		if _, rerr := p.cli.ContainerRemove(ctx, resp.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: false}); rerr != nil && !cerrdefs.IsNotFound(rerr) {
			p.log.WarnContext(ctx, "docker: remove failed container after staging error", "container", resp.ID, "err", rerr)
		}
		return err
	}
	if _, err := p.cli.ContainerStart(ctx, resp.ID, client.ContainerStartOptions{}); err != nil {
		p.log.WarnContext(ctx, "docker: a new world did not start", "container", resp.ID, "err", err)
		return nil
	}
	if err := p.runStartupHook(ctx, resp.ID, spec.StartupCmd); err != nil {
		return err
	}
	return nil
}

func (p *Provider) securityConfig(tier string) (capDrop, capAdd, secOpt []string, err error) {
	switch tier {
	case "", TierStandard:
		return []string{"NET_RAW", "MKNOD"}, nil, []string{"no-new-privileges:true"}, nil
	case TierElevated:
		if !p.cfg.AllowElevated {
			return nil, nil, nil, fmt.Errorf("docker: capability tier %q is disabled by server configuration", tier)
		}
		allowed := parseCSV(p.cfg.ElevatedCaps)
		return []string{"NET_RAW", "MKNOD"}, allowed, nil, nil
	default:
		return nil, nil, nil, fmt.Errorf("docker: unknown capability tier %q", tier)
	}
}

func resolveHomeDir(img image.InspectResponse, specHome, cfgWorkDir string) string {
	if strings.HasPrefix(specHome, "/") {
		return specHome
	}
	if img.Config != nil {
		for _, kv := range img.Config.Env {
			if v, ok := strings.CutPrefix(kv, "HOME="); ok && strings.HasPrefix(v, "/") {
				return v
			}
		}
		user := strings.TrimSpace(img.Config.User)
		if user == "" || user == "0" || user == "root" || strings.HasPrefix(user, "0:") || strings.HasPrefix(user, "root:") {
			return "/root"
		}
		if strings.HasPrefix(img.Config.WorkingDir, "/") && img.Config.WorkingDir != "/" {
			return img.Config.WorkingDir
		}
		name, _, _ := strings.Cut(user, ":")
		if name != "" && !isNumericUID(name) {
			return "/home/" + name
		}
	}
	if strings.HasPrefix(cfgWorkDir, "/") && cfgWorkDir != "/" {
		return cfgWorkDir
	}
	return "/root"
}

func isNumericUID(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func stableHostname(name string) string {
	if len(name) <= 63 {
		return name
	}
	return name[:63]
}

func parseCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseDNSAddrs(raw string) ([]netip.Addr, error) {
	parts := parseCSV(raw)
	if len(parts) == 0 {
		return nil, nil
	}
	addrs := make([]netip.Addr, 0, len(parts))
	for _, s := range parts {
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("docker: invalid DNS address %q: %w", s, err)
		}
		addrs = append(addrs, addr)
	}
	return addrs, nil
}

func (p *Provider) pull(ctx context.Context, img string) error {
	switch p.cfg.PullPolicy {
	case PullNever:
		return nil
	case PullIfNotPresent:
		if _, err := p.cli.ImageInspect(ctx, img); err == nil {
			return nil
		}
	}
	p.log.InfoContext(ctx, "docker: pulling image", "image", img)
	rc, err := p.cli.ImagePull(ctx, img, client.ImagePullOptions{})
	if err != nil {
		return err
	}
	defer rc.Close()
	_, err = io.Copy(io.Discard, rc)
	return err
}

// container inspects ref's container: a different provider, a missing
// container, one whose ID is not ref's (a later incarnation under the same
// name) and one without the owner label (not this backend's) are
// ErrNotFound. Whether the caller may use it is environment's rule.
func (p *Provider) container(ctx context.Context, ref execenv.Ref) (container.InspectResponse, error) {
	if ref.Provider != p.id || len(ref.Handle) < 12 {
		return container.InspectResponse{}, fmt.Errorf("%w: ref %v", execenv.ErrNotFound, ref)
	}
	if err := p.cli.ready(ctx); err != nil {
		return container.InspectResponse{}, classify(err)
	}
	ins, err := p.cli.ContainerInspect(ctx, ref.Handle, client.ContainerInspectOptions{})
	c := ins.Container
	if cerrdefs.IsNotFound(err) {
		return c, fmt.Errorf("%w: world %s", execenv.ErrNotFound, ref.Handle)
	}
	if err != nil {
		return c, classify(err)
	}
	if !strings.HasPrefix(c.ID, ref.Handle) || c.Config == nil || !hasKey(c.Config.Labels, p.ownerLabel()) {
		return c, fmt.Errorf("%w: world %s", execenv.ErrNotFound, ref.Handle)
	}
	return c, nil
}

func (p *Provider) Inspect(ctx context.Context, ref execenv.Ref) (execenv.Status, error) {
	c, err := p.container(ctx, ref)
	if err != nil {
		return execenv.Status{}, err
	}
	return execenv.Status{Alive: c.State.Running, RootOwned: true}, nil
}

// List returns managed containers matching label, or all managed containers
// across all labels when label is empty.
func (p *Provider) List(ctx context.Context, label execenv.Label) ([]execenv.Ref, error) {
	if err := p.cli.ready(ctx); err != nil {
		return nil, classify(err)
	}
	f := make(client.Filters).Add("label", p.keyLabel())
	if label == "" {
		f.Add("label", p.ownerLabel())
	} else {
		f.Add("label", p.worldLabel()+"="+string(label))
	}
	list, err := p.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: f})
	if err != nil {
		return nil, classify(err)
	}
	refs := make([]execenv.Ref, 0, len(list.Items))
	for _, c := range list.Items {
		refs = append(refs, execenv.Ref{Provider: p.id, Handle: c.ID})
	}
	slices.SortFunc(refs, func(a, b execenv.Ref) int { return strings.Compare(a.Handle, b.Handle) })
	return refs, nil
}

// Destroy removes only the container, leaving any named home volume intact so
// spec upgrades and crash recovery can recreate the container against it.
// Permanent world reclamation deletes the volume via DeleteVolume.
func (p *Provider) Destroy(ctx context.Context, ref execenv.Ref) error {
	c, err := p.container(ctx, ref)
	if errors.Is(err, execenv.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := p.cli.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: false}); err != nil && !cerrdefs.IsNotFound(err) {
		return classify(err)
	}
	p.forget(c.ID)
	return nil
}

// DeleteVolume removes a named persistent volume after permanent world reclaim.
func (p *Provider) DeleteVolume(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	if err := p.cli.ready(ctx); err != nil {
		return classify(err)
	}
	if _, err := p.cli.VolumeRemove(ctx, name, client.VolumeRemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("docker: remove volume %s: %w", name, classify(err))
	}
	return nil
}

func (p *Provider) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	c, err := p.container(ctx, ref)
	if err != nil {
		return nil, err
	}
	return &world{p: p, id: c.ID, ref: execenv.Ref{Provider: p.id, Handle: c.ID}}, nil
}

func (p *Provider) AttachTerminal(ctx context.Context, ref execenv.Ref, t execenv.TermSpec) (execenv.Terminal, error) {
	c, err := p.container(ctx, ref)
	if err != nil {
		return nil, err
	}
	return p.attachTerminal(ctx, c.ID, t)
}

// containerState caches what a container's first use probes. Each lock is
// held across its probe, so concurrent first uses probe once.
type containerState struct {
	mu            sync.Mutex
	probed        bool
	workDir       string
	shell         string // bash, zsh or sh; empty when the container has none
	search        sandboxhelper.SearchCache
	helperChecked bool
	hasHelper     bool
}

func (p *Provider) stateOf(cid string) *containerState {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.state[cid]
	if s == nil {
		s = &containerState{}
		p.state[cid] = s
	}
	return s
}

// forget drops what was cached of a removed container.
func (p *Provider) forget(cid string) {
	p.mu.Lock()
	delete(p.state, cid)
	for k, t := range p.ttys {
		if k.cid == cid {
			t.close()
			delete(p.ttys, k)
		}
	}
	p.mu.Unlock()

	p.deferredMu.Lock()
	delete(p.deferred, cid)
	p.deferredMu.Unlock()
}

// probe reads the container's work dir and shell once: the work dir is
// the configured one, else $HOME, else the image's, else /; the shell is
// the first of the image's own family (zsh-first when $SHELL is zsh,
// bash-first otherwise) that the container has.
func (p *Provider) probe(ctx context.Context, cid string) (workDir, shell string, err error) {
	s := p.stateOf(cid)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.probed {
		return s.workDir, s.shell, nil
	}
	r, err := p.sh(ctx, cid, probeScript, nil)
	if err != nil {
		return "", "", err
	}
	lines := strings.Split(strings.TrimRight(string(r.stdout), "\n"), "\n")
	for len(lines) < 2 {
		lines = append(lines, "")
	}
	home, defShell, found := strings.TrimSpace(lines[0]), lines[1], lines[2:]
	s.workDir = p.cfg.WorkDir
	if s.workDir == "" && strings.HasPrefix(home, "/") {
		s.workDir = home
	}
	if s.workDir == "" {
		ins, err := p.cli.ContainerInspect(ctx, cid, client.ContainerInspectOptions{})
		if err != nil {
			return "", "", classify(err)
		}
		if ins.Container.Config != nil && strings.HasPrefix(ins.Container.Config.WorkingDir, "/") {
			s.workDir = ins.Container.Config.WorkingDir
		}
	}
	if s.workDir == "" {
		s.workDir = "/"
	}
	order := []string{"bash", "zsh", "sh"}
	if strings.Contains(defShell, "zsh") {
		order = []string{"zsh", "bash", "sh"}
	}
	for _, sh := range order {
		if slices.Contains(found, sh) {
			s.shell = sh
			break
		}
	}
	s.probed = true
	return s.workDir, s.shell, nil
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}
