package docker

import (
	"archive/tar"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/execenv"
)

type fakeDockerAPI struct {
	api
	mu sync.Mutex

	info            system.Info
	infoErr         error
	infoCalls       int
	images          map[string]image.InspectResponse
	networks        map[string]network.Inspect
	containers      map[string]*fakeContainer
	createdCfg      *container.Config
	createdHost     *container.HostConfig
	createdNet      *network.NetworkingConfig
	createdName     string
	removedOpts     []client.ContainerRemoveOptions
	removedVolumes  []string
	volumeRemoveErr error
	stoppedIDs      []string
	unpausedIDs     []string
	copiedPaths     []string
	copiedFiles     map[string][]byte
	copiedModes     map[string]int64
	execHandler     func(cid string, opts client.ExecCreateOptions, stdin []byte) (stdout, stderr []byte, code int)
	nextExec        int
	execs           map[string]fakeExec
}

type fakeContainer struct {
	id          string
	name        string
	status      string
	running     bool
	owner       string
	runtime     string
	networkMode string
	image       string
	labels      map[string]string
	mounts      []container.MountPoint
}

type fakeExec struct {
	cid  string
	opts client.ExecCreateOptions
	code int
}

func newFakeDockerAPI() *fakeDockerAPI {
	return &fakeDockerAPI{
		info: system.Info{
			ID:              "daemon-1",
			Architecture:    "amd64",
			KernelVersion:   "6.8.0",
			OperatingSystem: "Debian",
			DefaultRuntime:  "runc",
			Runtimes: map[string]system.RuntimeWithStatus{
				"runc":  {},
				"runsc": {},
			},
			SystemTime: "2026-12-06T00:00:00Z",
		},
		images: map[string]image.InspectResponse{
			"debian:bookworm-slim": {Architecture: "amd64"},
		},
		networks:    map[string]network.Inspect{},
		containers:  map[string]*fakeContainer{},
		copiedFiles: map[string][]byte{},
		copiedModes: map[string]int64{},
		execs:       map[string]fakeExec{},
	}
}

func (f *fakeDockerAPI) ready(context.Context) error { return nil }

func (f *fakeDockerAPI) Info(context.Context, client.InfoOptions) (client.SystemInfoResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.infoCalls++
	if f.infoErr != nil {
		return client.SystemInfoResult{}, f.infoErr
	}
	return client.SystemInfoResult{Info: f.info}, nil
}

func (f *fakeDockerAPI) ImageInspect(_ context.Context, img string, _ ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ins, ok := f.images[img]; ok {
		return client.ImageInspectResult{InspectResponse: ins}, nil
	}
	return client.ImageInspectResult{}, notFoundErr{}
}

func (f *fakeDockerAPI) NetworkInspect(_ context.Context, id string, _ client.NetworkInspectOptions) (client.NetworkInspectResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, ok := f.networks[id]; ok {
		return client.NetworkInspectResult{Network: n}, nil
	}
	return client.NetworkInspectResult{}, notFoundErr{}
}

func (f *fakeDockerAPI) NetworkCreate(_ context.Context, name string, opts client.NetworkCreateOptions) (client.NetworkCreateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	netID := "net-" + name
	ins := network.Inspect{
		Network: network.Network{
			ID:         netID,
			Name:       name,
			Driver:     opts.Driver,
			EnableIPv6: opts.EnableIPv6 != nil && *opts.EnableIPv6,
			Options:    opts.Options,
			IPAM: network.IPAM{
				Config: []network.IPAMConfig{{Subnet: netip.MustParsePrefix("10.200.0.0/16"), Gateway: netip.MustParseAddr("10.200.0.1")}},
			},
		},
	}
	f.networks[name] = ins
	return client.NetworkCreateResult{ID: netID}, nil
}

func (f *fakeDockerAPI) ContainerCreate(_ context.Context, opts client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cfg, host, netCfg, name := opts.Config, opts.HostConfig, opts.NetworkingConfig, opts.Name
	f.createdCfg, f.createdHost, f.createdNet, f.createdName = cfg, host, netCfg, name
	id := "cid-" + name + "-1234567890"
	labels := map[string]string{}
	owner := ""
	for k, v := range cfg.Labels {
		labels[k] = v
		if strings.HasSuffix(k, ".user_id") {
			owner = v
		}
	}
	var mounts []container.MountPoint
	for _, m := range host.Mounts {
		if m.Type == mount.TypeVolume {
			mounts = append(mounts, container.MountPoint{Type: mount.TypeVolume, Name: m.Source, Destination: m.Target})
		}
	}
	f.containers[name] = &fakeContainer{
		id:          id,
		name:        name,
		status:      "created",
		running:     false,
		owner:       owner,
		runtime:     host.Runtime,
		networkMode: string(host.NetworkMode),
		image:       cfg.Image,
		labels:      labels,
		mounts:      mounts,
	}
	f.containers[id] = f.containers[name]
	return client.ContainerCreateResult{ID: id}, nil
}

func (f *fakeDockerAPI) ContainerStart(_ context.Context, id string, _ client.ContainerStartOptions) (client.ContainerStartResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.containers[id]
	if !ok {
		return client.ContainerStartResult{}, notFoundErr{}
	}
	c.status = "running"
	c.running = true
	return client.ContainerStartResult{}, nil
}

func (f *fakeDockerAPI) ContainerStop(_ context.Context, id string, _ client.ContainerStopOptions) (client.ContainerStopResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.containers[id]
	if !ok {
		return client.ContainerStopResult{}, notFoundErr{}
	}
	c.status = "exited"
	c.running = false
	f.stoppedIDs = append(f.stoppedIDs, id)
	return client.ContainerStopResult{}, nil
}

func (f *fakeDockerAPI) ContainerUnpause(_ context.Context, id string, _ client.ContainerUnpauseOptions) (client.ContainerUnpauseResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.containers[id]
	if !ok {
		return client.ContainerUnpauseResult{}, notFoundErr{}
	}
	c.status = "running"
	c.running = true
	f.unpausedIDs = append(f.unpausedIDs, id)
	return client.ContainerUnpauseResult{}, nil
}

func (f *fakeDockerAPI) ContainerInspect(_ context.Context, id string, _ client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.containers[id]
	if !ok {
		return client.ContainerInspectResult{}, notFoundErr{}
	}
	labels := map[string]string{"devops.user_id": c.owner}
	for k, v := range c.labels {
		labels[k] = v
	}
	return client.ContainerInspectResult{
		Container: container.InspectResponse{
			ID:         c.id,
			Image:      c.image,
			State:      &container.State{Status: container.ContainerState(c.status), Running: c.running},
			HostConfig: &container.HostConfig{Runtime: c.runtime, NetworkMode: container.NetworkMode(c.networkMode)},
			Mounts:     c.mounts,
			Config: &container.Config{
				Image:  c.image,
				Labels: labels,
			},
		},
	}, nil
}

func (f *fakeDockerAPI) ContainerList(_ context.Context, opts client.ContainerListOptions) (client.ContainerListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[string]struct{}{}
	wantLabels := opts.Filters["label"]
	var out []container.Summary
	for _, c := range f.containers {
		if _, dup := seen[c.id]; dup {
			continue
		}
		seen[c.id] = struct{}{}
		matched := true
		for expr, on := range wantLabels {
			if !on {
				continue
			}
			if k, v, hasEq := strings.Cut(expr, "="); hasEq {
				if c.labels[k] != v {
					matched = false
					break
				}
			} else if _, ok := c.labels[expr]; !ok {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		out = append(out, container.Summary{
			ID:     c.id,
			Names:  []string{"/" + c.name},
			Image:  c.image,
			State:  container.ContainerState(c.status),
			Labels: c.labels,
		})
	}
	return client.ContainerListResult{Items: out}, nil
}

func (f *fakeDockerAPI) ContainerRemove(_ context.Context, id string, opts client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedOpts = append(f.removedOpts, opts)
	if c, ok := f.containers[id]; ok {
		delete(f.containers, c.id)
		delete(f.containers, c.name)
	}
	return client.ContainerRemoveResult{}, nil
}

func (f *fakeDockerAPI) VolumeRemove(_ context.Context, volumeID string, _ client.VolumeRemoveOptions) (client.VolumeRemoveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.volumeRemoveErr != nil {
		return client.VolumeRemoveResult{}, f.volumeRemoveErr
	}
	f.removedVolumes = append(f.removedVolumes, volumeID)
	return client.VolumeRemoveResult{}, nil
}

func (f *fakeDockerAPI) CopyToContainer(_ context.Context, _ string, opts client.CopyToContainerOptions) (client.CopyToContainerResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tr := tar.NewReader(opts.Content)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return client.CopyToContainerResult{}, nil
		}
		if err != nil {
			return client.CopyToContainerResult{}, err
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return client.CopyToContainerResult{}, err
		}
		full := strings.TrimRight(opts.DestinationPath, "/") + "/" + strings.TrimLeft(hdr.Name, "/")
		f.copiedPaths = append(f.copiedPaths, full)
		f.copiedFiles[full] = b
		f.copiedModes[full] = hdr.Mode
	}
}

func (f *fakeDockerAPI) ContainerStatPath(_ context.Context, _ string, opts client.ContainerStatPathOptions) (client.ContainerStatPathResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, ok := f.copiedFiles[opts.Path]; ok {
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: opts.Path, Size: int64(len(b)), Mode: 0o755}}, nil
	}
	return client.ContainerStatPathResult{}, notFoundErr{}
}

func (f *fakeDockerAPI) ExecCreate(_ context.Context, cid string, opts client.ExecCreateOptions) (client.ExecCreateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextExec++
	id := "ex-" + string(rune('a'+f.nextExec))
	f.execs[id] = fakeExec{cid: cid, opts: opts}
	return client.ExecCreateResult{ID: id}, nil
}

type halfClosePipeConn struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (c *halfClosePipeConn) Read(p []byte) (int, error)       { return c.r.Read(p) }
func (c *halfClosePipeConn) Write(p []byte) (int, error)      { return c.w.Write(p) }
func (c *halfClosePipeConn) CloseWrite() error                { return c.w.Close() }
func (c *halfClosePipeConn) Close() error                     { _ = c.w.Close(); return c.r.Close() }
func (c *halfClosePipeConn) LocalAddr() net.Addr              { return sandboxhelper.DialAddr("pipe-local") }
func (c *halfClosePipeConn) RemoteAddr() net.Addr             { return sandboxhelper.DialAddr("pipe-remote") }
func (c *halfClosePipeConn) SetDeadline(time.Time) error      { return nil }
func (c *halfClosePipeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *halfClosePipeConn) SetWriteDeadline(time.Time) error { return nil }

func (f *fakeDockerAPI) ExecAttach(_ context.Context, execID string, _ client.ExecAttachOptions) (client.ExecAttachResult, error) {
	f.mu.Lock()
	ex := f.execs[execID]
	handler := f.execHandler
	f.mu.Unlock()

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	clientConn := &halfClosePipeConn{r: s2cR, w: c2sW}
	go func() {
		defer s2cW.Close()
		defer c2sR.Close()
		var stdin []byte
		if ex.opts.AttachStdin {
			stdin, _ = io.ReadAll(c2sR)
		}
		var outB, errB []byte
		code := 0
		if handler != nil {
			outB, errB, code = handler(ex.cid, ex.opts, stdin)
		}
		f.mu.Lock()
		ex.code = code
		f.execs[execID] = ex
		f.mu.Unlock()
		if len(outB) > 0 {
			_, _ = (stdWriter{w: s2cW, stream: stdcopy.Stdout}).Write(outB) // test mux
		}
		if len(errB) > 0 {
			_, _ = (stdWriter{w: s2cW, stream: stdcopy.Stderr}).Write(errB) // test mux
		}
	}()
	return client.ExecAttachResult{HijackedResponse: client.HijackedResponse{Conn: clientConn, Reader: bufio.NewReader(clientConn)}}, nil
}

func (f *fakeDockerAPI) ExecInspect(_ context.Context, execID string, _ client.ExecInspectOptions) (client.ExecInspectResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ex := f.execs[execID]
	return client.ExecInspectResult{ID: execID, Running: false, ExitCode: ex.code, PID: 100}, nil
}

func stageFakeHelperDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sandbox-helper.amd64"), []byte("ELF-amd64"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sandbox-helper.arm64"), []byte("ELF-arm64"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWorldCreate_HardeningVolumeStagingAndPausedUnpause(t *testing.T) {
	api := newFakeDockerAPI()
	helperDir := stageFakeHelperDir(t)
	p := newProvider(api, Config{
		HelperDir: helperDir,
		Runtime:   "runsc",
		DNS:       "1.1.1.1, 8.8.8.8",
	}, slog.New(slog.DiscardHandler))

	spec := execenv.Spec{
		Owner:          "owner-1",
		Label:          "tree-1",
		ContainerName:  "mochy-0123456789abcdef01234567",
		Profile:        ProfileHeavy,
		CapabilityTier: TierStandard,
		Persistent:     true,
		VolumeName:     "mochy-home-w1",
		HomeDir:        "/home/dev",
		MachineID:      "0123456789abcdef0123456789abcdef",
		MacAddress:     "02:42:ac:11:00:02",
		NetworkMode:    DefaultBridgeName,
		StartupCmd:     "echo hi",
		Init:           true,
	}

	ref, err := p.Ensure(t.Context(), "primary/owner-1", spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if api.createdName != spec.ContainerName {
		t.Fatalf("createdName = %q, want %q", api.createdName, spec.ContainerName)
	}
	if api.createdHost.ShmSize != HeavyProfileSpec.ShmSize || api.createdHost.Memory != HeavyProfileSpec.MemoryBytes {
		t.Fatalf("host resources = %+v", api.createdHost.Resources)
	}
	if api.createdHost.Init == nil || !*api.createdHost.Init {
		t.Fatalf("Init = %v, want true", api.createdHost.Init)
	}
	if api.createdHost.Runtime != "runsc" {
		t.Fatalf("Runtime = %q, want runsc", api.createdHost.Runtime)
	}
	if !slices.Equal([]string(api.createdHost.CapDrop), []string{"NET_RAW", "MKNOD"}) {
		t.Fatalf("CapDrop = %v", api.createdHost.CapDrop)
	}
	if !slices.Equal(api.createdHost.SecurityOpt, []string{"no-new-privileges:true"}) {
		t.Fatalf("SecurityOpt = %v", api.createdHost.SecurityOpt)
	}
	if len(api.createdHost.Mounts) != 1 || api.createdHost.Mounts[0].Source != "mochy-home-w1" || api.createdHost.Mounts[0].Target != "/home/dev" {
		t.Fatalf("Mounts = %+v", api.createdHost.Mounts)
	}
	if api.createdNet == nil || api.createdNet.EndpointsConfig[DefaultBridgeName].MacAddress.String() != spec.MacAddress {
		t.Fatalf("NetworkingConfig = %+v", api.createdNet)
	}
	if !slices.Equal(api.createdHost.DNS, []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("8.8.8.8")}) {
		t.Fatalf("DNS = %v", api.createdHost.DNS)
	}
	for _, wantPath := range []string{"/etc/machine-id", "/tmp/.mochy-execenv/mochy-helper", "/tmp/.mochy-execenv/.ready"} {
		if !slices.Contains(api.copiedPaths, wantPath) {
			t.Fatalf("copiedPaths = %v, missing %s", api.copiedPaths, wantPath)
		}
	}

	// Pause container and verify Ensure unpauses instead of looping or replacing.
	api.containers[ref.Handle].status = "paused"
	api.containers[ref.Handle].running = false
	ref2, err := p.Ensure(t.Context(), "primary/owner-1", spec)
	if err != nil || ref2 != ref || len(api.unpausedIDs) != 1 {
		t.Fatalf("paused Ensure = %v, %v, unpaused=%v", ref2, err, api.unpausedIDs)
	}

	// Stop via Suspender and DeferRelease without waking stopped container.
	if err := p.Stop(t.Context(), ref, 5*time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := p.Stop(t.Context(), ref, 5*time.Second); err != nil {
		t.Fatalf("Stop idempotent: %v", err)
	}
	if err := p.DeferRelease(t.Context(), ref, "stream-key-1"); err != nil {
		t.Fatalf("DeferRelease on stopped container: %v", err)
	}
	if api.containers[ref.Handle].running {
		t.Fatal("DeferRelease woke a stopped container")
	}
	foundDeferred := false
	for _, cp := range api.copiedPaths {
		if strings.HasPrefix(cp, "/tmp/.mochy-execenv/deferred/") {
			foundDeferred = true
		}
	}
	if !foundDeferred {
		t.Fatalf("expected persistent deferred marker copied into stopped container, got %v", api.copiedPaths)
	}
}

func TestWorldCreate_RefusesElevatedWhenDisabled(t *testing.T) {
	api := newFakeDockerAPI()
	p := newProvider(api, Config{AllowElevated: false}, slog.New(slog.DiscardHandler))
	_, err := p.Ensure(t.Context(), "k1", execenv.Spec{Owner: "o1", CapabilityTier: TierElevated})
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("elevated err = %v, want disabled refusal", err)
	}
}

func TestWorldSearch_RgFastPathThenHelperFallbackThenError(t *testing.T) {
	api := newFakeDockerAPI()
	helperDir := stageFakeHelperDir(t)
	p := newProvider(api, Config{HelperDir: helperDir}, slog.New(slog.DiscardHandler))
	cid := "cid-search-1234567890"
	api.containers[cid] = &fakeContainer{id: cid, name: "s", status: "running", running: true, owner: "o1", image: "debian:bookworm-slim"}
	w := &world{p: p, id: cid, ref: execenv.Ref{Provider: "docker", Handle: cid}}

	var rgCalls, helperCalls int
	api.execHandler = func(_ string, opts client.ExecCreateOptions, _ []byte) ([]byte, []byte, int) {
		if len(opts.Cmd) >= 2 && opts.Cmd[0] == "sh" && strings.Contains(opts.Cmd[2], "$HOME") {
			return []byte("/work\n/bin/sh\nsh\n"), nil, 0
		}
		if len(opts.Cmd) > 0 && opts.Cmd[0] == "rg" {
			rgCalls++
			return nil, []byte("rg: not found"), 127
		}
		if len(opts.Cmd) >= 2 && opts.Cmd[0] == sandboxhelper.HelperBinPath && opts.Cmd[1] == "grep" {
			helperCalls++
			b, _ := json.Marshal(sandboxhelper.GrepResponse{Output: "a.go:1:hello\n"})
			return b, nil, 0
		}
		return nil, nil, 0
	}

	ext, err := w.FS().Extensions(t.Context())
	if err != nil || ext.Searcher == nil {
		t.Fatalf("FS.Extensions = %+v, %v", ext, err)
	}
	res, err := ext.Searcher.Grep(t.Context(), execenv.GrepQuery{Pattern: "hello", Mode: execenv.GrepContent, LineNumbers: true})
	if err != nil || res.Output != "a.go:1:hello\n" {
		t.Fatalf("first Grep = %+v, %v", res, err)
	}
	// Second Grep skips rg because hasRg=false was cached per container.
	if _, err := ext.Searcher.Grep(t.Context(), execenv.GrepQuery{Pattern: "hello"}); err != nil {
		t.Fatalf("second Grep: %v", err)
	}
	if rgCalls != 1 || helperCalls != 2 {
		t.Fatalf("rgCalls=%d helperCalls=%d, want 1 and 2", rgCalls, helperCalls)
	}

	// Without helper binary and without rg, returns explicit error (no silent grep fallback).
	pNoHelper := newProvider(api, Config{HelperDir: t.TempDir()}, slog.New(slog.DiscardHandler))
	delete(api.copiedFiles, sandboxhelper.HelperBinPath)
	w2 := &world{p: pNoHelper, id: cid, ref: execenv.Ref{Provider: "docker", Handle: cid}}
	ext2, err := w2.FS().Extensions(t.Context())
	if err != nil || ext2.Searcher == nil {
		t.Fatalf("w2 FS.Extensions = %+v, %v", ext2, err)
	}
	if _, err := ext2.Searcher.Grep(t.Context(), execenv.GrepQuery{Pattern: "hello"}); err == nil {
		t.Fatal("want explicit error when neither rg nor mochy-helper is available")
	}
}

func TestDockerDriverCapabilities(t *testing.T) {
	p := newProvider(newFakeDockerAPI(), Config{}, slog.New(slog.DiscardHandler))
	d := p.Driver()
	if d.Provisioner == nil || d.Inventory == nil || d.Suspender == nil || d.VolumeCleaner == nil ||
		d.Dialer == nil || d.DaemonInfo == nil || d.Deferrer == nil {
		t.Fatalf("docker Driver() missing expected capability: %+v", d)
	}
}

func TestVerifyIsolation_DropVsRSTRuntimeAllowlistAndTTL(t *testing.T) {
	clk := &manualClock{now: time.Unix(1_700_000_000, 0)}
	api := newFakeDockerAPI()
	helperDir := stageFakeHelperDir(t)

	// Configure with approved isolating runtime "runsc".
	p := newProvider(api, Config{
		HelperDir:         helperDir,
		Runtime:           "runsc",
		CanaryAddr:        "10.200.0.1:80",
		IsolationCheckTTL: 15 * time.Minute,
		Clock:             clk,
	}, slog.New(slog.DiscardHandler))

	canaryOutcome := "timeout"
	metaOutcome := "timeout"
	dnsOutcome := "ok"
	probeCalls := 0

	api.execHandler = func(_ string, opts client.ExecCreateOptions, _ []byte) ([]byte, []byte, int) {
		if len(opts.Cmd) >= 2 && opts.Cmd[0] == sandboxhelper.HelperBinPath && opts.Cmd[1] == "probe-net" {
			probeCalls++
			var out []probeOutcome
			for i := 2; i < len(opts.Cmd)-1; i++ {
				switch opts.Cmd[i] {
				case "--tcp":
					target := opts.Cmd[i+1]
					outcome := canaryOutcome
					if target == metadataProbeTarget {
						outcome = metaOutcome
					}
					out = append(out, probeOutcome{Target: target, Kind: "tcp", Outcome: outcome})
				case "--dns":
					out = append(out, probeOutcome{Target: opts.Cmd[i+1], Kind: "dns", Outcome: dnsOutcome})
				}
			}
			b, _ := json.Marshal(out)
			return b, nil, 0
		}
		return nil, nil, 0
	}

	rep, err := p.VerifyIsolation(t.Context())
	if err != nil || !rep.Verified || !rep.StrongIsolation {
		t.Fatalf("VerifyIsolation(runsc, DROP) = %+v, %v", rep, err)
	}
	st, err := p.DaemonStatus(t.Context())
	if err != nil || !st.IsolationVerified || !st.StrongIsolation || st.ID != "daemon-1" {
		t.Fatalf("DaemonStatus = %+v, %v", st, err)
	}
	// Cached within 15m TTL: second call does not re-probe.
	callsBefore := probeCalls
	if _, err := p.VerifyIsolation(t.Context()); err != nil || probeCalls != callsBefore {
		t.Fatalf("expected cached VerifyIsolation, calls %d -> %d, err=%v", callsBefore, probeCalls, err)
	}

	// Advance past 15m TTL and simulate firewall drop -> RST failure: must fail closed!
	clk.Advance(16 * time.Minute)
	canaryOutcome = "refused"
	rep, err = p.VerifyIsolation(t.Context())
	if err == nil || rep.Verified || rep.StrongIsolation || !strings.Contains(err.Error(), "RST") {
		t.Fatalf("RST probe = %+v, %v; want RST failure and StrongIsolation=false", rep, err)
	}

	// Plain runc NEVER qualifies for StrongIsolation even when firewall DROP passes.
	canaryOutcome = "timeout"
	pRunc := newProvider(api, Config{
		HelperDir:  helperDir,
		Runtime:    "runc",
		CanaryAddr: "10.200.0.1:80",
		Clock:      clk,
	}, slog.New(slog.DiscardHandler))
	rep, err = pRunc.VerifyIsolation(t.Context())
	if err != nil || !rep.Verified || rep.StrongIsolation {
		t.Fatalf("runc VerifyIsolation = %+v, %v; want Verified=true StrongIsolation=false", rep, err)
	}

	// External DNS failure produces actionable sandbox.dns guidance.
	dnsOutcome = "timeout"
	pRunc.InvalidateIsolationCache()
	if _, err := pRunc.VerifyIsolation(t.Context()); err == nil || !strings.Contains(err.Error(), "sandbox.dns") {
		t.Fatalf("DNS failure err = %v, want sandbox.dns guidance", err)
	}
}

func TestDestroyRemovesVolume_HostnameStickyDirAndNumericUID(t *testing.T) {
	api := newFakeDockerAPI()
	helperDir := stageFakeHelperDir(t)
	p := newProvider(api, Config{HelperDir: helperDir}, slog.New(slog.DiscardHandler))

	key := execenv.WorldKey("primary/owner-sticky")
	spec := execenv.Spec{
		Owner:         "owner-sticky",
		ContainerName: "mochy-rotated-container-2",
		Persistent:    true,
		VolumeName:    "mochy-home-sticky",
		HomeDir:       "/home/dev",
	}
	ref, err := p.Ensure(t.Context(), key, spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if want := stableHostname(p.defaultContainerName(key)); api.createdCfg.Hostname != want {
		t.Fatalf("Hostname = %q, want deterministic %q (not rotated %q)", api.createdCfg.Hostname, want, spec.ContainerName)
	}
	if mode := api.copiedModes["/tmp/.mochy-execenv/"]; mode != 0o1777 {
		t.Fatalf("/tmp/.mochy-execenv/ mode = %#o, want 01777", mode)
	}

	// Destroy removes ONLY the container so UpgradeSpec and crash recovery keep the named volume.
	if err := p.Destroy(t.Context(), ref); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if len(api.removedVolumes) != 0 {
		t.Fatalf("Destroy deleted volumes %v, want preserved until DeleteVolume", api.removedVolumes)
	}

	// DeleteVolume removes the named volume on permanent reclaim and surfaces real errors.
	if err := p.DeleteVolume(t.Context(), "mochy-home-sticky"); err != nil {
		t.Fatalf("DeleteVolume: %v", err)
	}
	if !slices.Contains(api.removedVolumes, "mochy-home-sticky") {
		t.Fatalf("removedVolumes = %v, want mochy-home-sticky", api.removedVolumes)
	}
	api.volumeRemoveErr = errors.New("volume busy")
	if err := p.DeleteVolume(t.Context(), "mochy-home-sticky"); err == nil || !strings.Contains(err.Error(), "volume busy") {
		t.Fatalf("DeleteVolume with error = %v, want volume busy", err)
	}
	api.volumeRemoveErr = nil

	// List("") returns managed containers even when they have a non-empty tree_id label.
	labeledRef, err := p.Ensure(t.Context(), execenv.WorldKey("branch/tree-legacy"), execenv.Spec{
		Owner: "owner-sticky",
		Label: "tree-legacy-1",
	})
	if err != nil {
		t.Fatalf("Ensure labeled: %v", err)
	}
	allRefs, err := p.List(t.Context(), "")
	if err != nil || !slices.Contains(allRefs, labeledRef) {
		t.Fatalf("List(\"\") = %v (err=%v), want %v included", allRefs, err, labeledRef)
	}

	// Numeric UID in image config must never invent /home/1000.
	var numImg, namedImg image.InspectResponse
	if err := json.Unmarshal([]byte(`{"Config":{"User":"1000:1000"}}`), &numImg); err != nil {
		t.Fatal(err)
	}
	if got := resolveHomeDir(numImg, "", "/workspace"); got != "/workspace" {
		t.Fatalf("resolveHomeDir(numeric UID) = %q, want /workspace", got)
	}
	if err := json.Unmarshal([]byte(`{"Config":{"User":"dev:dev"}}`), &namedImg); err != nil {
		t.Fatal(err)
	}
	if gotNamed := resolveHomeDir(namedImg, "", ""); gotNamed != "/home/dev" {
		t.Fatalf("resolveHomeDir(named user) = %q, want /home/dev", gotNamed)
	}
}

func TestDaemonStatus_CacheNoneModeBlockedCIDRsAndStrictBridge(t *testing.T) {
	clk := &manualClock{now: time.Unix(1_700_000_000, 0)}
	api := newFakeDockerAPI()
	helperDir := stageFakeHelperDir(t)

	// Offline ("none") mode reports IsolationVerified=true, UsesNamedVolumes=true,
	// skips network probing, and caches Daemon Info within TTL.
	pNone := newProvider(api, Config{
		NetworkMode: "none",
		Clock:       clk,
	}, slog.New(slog.DiscardHandler))
	st, err := pNone.DaemonStatus(t.Context())
	if err != nil || !st.IsolationVerified || !st.UsesNamedVolumes || api.infoCalls != 1 {
		t.Fatalf("DaemonStatus(none) = %+v, err=%v, infoCalls=%d", st, err, api.infoCalls)
	}
	st2, err := pNone.DaemonStatus(t.Context())
	if err != nil || !st2.IsolationVerified || api.infoCalls != 1 {
		t.Fatalf("second cached DaemonStatus(none) = %+v, err=%v, infoCalls=%d", st2, err, api.infoCalls)
	}

	// BlockedCIDRs are actively probed during VerifyIsolation triggered by DaemonStatus.
	var probedTargets []string
	blockedOutcome := "timeout"
	api.execHandler = func(_ string, opts client.ExecCreateOptions, _ []byte) ([]byte, []byte, int) {
		if len(opts.Cmd) >= 2 && opts.Cmd[0] == sandboxhelper.HelperBinPath && opts.Cmd[1] == "probe-net" {
			var out []probeOutcome
			for i := 2; i < len(opts.Cmd)-1; i++ {
				switch opts.Cmd[i] {
				case "--tcp":
					target := opts.Cmd[i+1]
					probedTargets = append(probedTargets, target)
					outcome := "timeout"
					if target == "198.51.100.1:80" {
						outcome = blockedOutcome
					}
					out = append(out, probeOutcome{Target: target, Kind: "tcp", Outcome: outcome})
				case "--dns":
					out = append(out, probeOutcome{Target: opts.Cmd[i+1], Kind: "dns", Outcome: "ok"})
				}
			}
			b, _ := json.Marshal(out)
			return b, nil, 0
		}
		return nil, nil, 0
	}

	pNet := newProvider(api, Config{
		HelperDir:    helperDir,
		Runtime:      "runsc",
		CanaryAddr:   "10.200.0.1:80",
		BlockedCIDRs: "198.51.100.0/24",
		Clock:        clk,
	}, slog.New(slog.DiscardHandler))
	stNet, err := pNet.DaemonStatus(t.Context())
	if err != nil || !stNet.IsolationVerified || !stNet.StrongIsolation || !stNet.UsesNamedVolumes {
		t.Fatalf("DaemonStatus(auto-verify) = %+v, %v", stNet, err)
	}
	if !slices.Contains(probedTargets, "198.51.100.1:80") {
		t.Fatalf("probedTargets = %v, missing blocked CIDR target 198.51.100.1:80", probedTargets)
	}

	// Blocked CIDR returning RST fails isolation closed.
	blockedOutcome = "refused"
	pNet.InvalidateIsolationCache()
	if _, err := pNet.VerifyIsolation(t.Context()); err == nil || !strings.Contains(err.Error(), "198.51.100.1:80") {
		t.Fatalf("BlockedCIDR RST err = %v, want failure naming 198.51.100.1:80", err)
	}

	// Strict bridge validation rejects missing enable_icc=false or wrong BridgeIface.
	api.networks[DefaultBridgeName] = network.Inspect{
		Network: network.Network{
			ID:      "net-bad",
			Name:    DefaultBridgeName,
			Driver:  "bridge",
			Options: map[string]string{"com.docker.network.bridge.name": DefaultBridgeIface},
		},
	}
	if _, err := pNet.EnsureBridge(t.Context()); err == nil || !strings.Contains(err.Error(), "enable_icc=false") {
		t.Fatalf("missing enable_icc err = %v", err)
	}
	api.networks[DefaultBridgeName] = network.Inspect{
		Network: network.Network{
			ID:     "net-bad-iface",
			Name:   DefaultBridgeName,
			Driver: "bridge",
			Options: map[string]string{
				"com.docker.network.bridge.enable_icc": "false",
				"com.docker.network.bridge.name":       "br-wrong",
			},
		},
	}
	if _, err := pNet.EnsureBridge(t.Context()); err == nil || !strings.Contains(err.Error(), DefaultBridgeIface) {
		t.Fatalf("wrong bridge iface err = %v", err)
	}
}

func TestVerifyIsolationCallerCancelDoesNotPoisonCache(t *testing.T) {
	clk := &manualClock{now: time.Unix(1_700_000_000, 0)}
	api := newFakeDockerAPI()
	helperDir := stageFakeHelperDir(t)

	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})
	var startOnce sync.Once
	api.execHandler = func(_ string, opts client.ExecCreateOptions, _ []byte) ([]byte, []byte, int) {
		if len(opts.Cmd) >= 2 && opts.Cmd[1] == "probe-net" {
			startOnce.Do(func() {
				close(probeStarted)
				<-releaseProbe
			})
			var out []probeOutcome
			for i := 2; i < len(opts.Cmd)-1; i++ {
				switch opts.Cmd[i] {
				case "--tcp":
					out = append(out, probeOutcome{Target: opts.Cmd[i+1], Kind: "tcp", Outcome: "timeout"})
				case "--dns":
					out = append(out, probeOutcome{Target: opts.Cmd[i+1], Kind: "dns", Outcome: "ok"})
				}
			}
			b, _ := json.Marshal(out)
			return b, nil, 0
		}
		return nil, nil, 0
	}

	p := newProvider(api, Config{
		HelperDir:  helperDir,
		Runtime:    "runsc",
		CanaryAddr: "10.200.0.1:80",
		Clock:      clk,
	}, slog.New(slog.DiscardHandler))

	// Short-lived caller (like capabilities()) cancels mid-probe.
	shortCtx, cancel := context.WithCancel(t.Context())
	shortErr := make(chan error, 1)
	go func() {
		_, err := p.VerifyIsolation(shortCtx)
		shortErr <- err
	}()
	<-probeStarted
	cancel()
	if err := <-shortErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled caller err = %v, want context.Canceled", err)
	}

	// Release the shared detached probe: subsequent DaemonStatus MUST see IsolationVerified=true,
	// proving the canceled caller neither aborted the probe nor poisoned the 15m cache.
	close(releaseProbe)
	st, err := p.DaemonStatus(t.Context())
	if err != nil || !st.IsolationVerified || !st.StrongIsolation {
		t.Fatalf("DaemonStatus after canceled caller = %+v, err=%v; want verified strong isolation", st, err)
	}

	// Verify Ensure with NetworkMode="none" refuses reusing an existing networked container.
	netProv := newProvider(api, Config{HelperDir: helperDir, NetworkMode: DefaultBridgeName}, slog.New(slog.DiscardHandler))
	if _, err := netProv.Ensure(t.Context(), execenv.WorldKey("isolated/net-mismatch"), execenv.Spec{Owner: "alice"}); err != nil {
		t.Fatalf("Ensure networked: %v", err)
	}
	noneProv := newProvider(api, Config{HelperDir: helperDir, NetworkMode: "none"}, slog.New(slog.DiscardHandler))
	if _, err := noneProv.Ensure(t.Context(), execenv.WorldKey("isolated/net-mismatch"), execenv.Spec{Owner: "alice"}); !errors.Is(err, execenv.ErrUnavailable) {
		t.Fatalf("Ensure(none) on existing networked container = %v, want ErrUnavailable", err)
	}
}
