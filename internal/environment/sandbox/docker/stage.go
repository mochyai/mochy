package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"

	"github.com/moby/moby/client"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/execenv"
)

const (
	helperBinPath   = sandboxhelper.HelperBinPath
	readyMarkerPath = sandboxhelper.ReadyMarkerPath
	deferredDir     = recBase + "/deferred"
)

// tarFileEntry is one regular file or directory written into a container via
// CopyToContainer.
type tarFileEntry struct {
	Name  string
	Mode  int64
	Body  []byte
	IsDir bool
}

func buildTarArchive(entries []tarFileEntry) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{
			Name: strings.TrimPrefix(e.Name, "/"),
			Mode: e.Mode,
		}
		if e.IsDir {
			if !strings.HasSuffix(hdr.Name, "/") {
				hdr.Name += "/"
			}
			hdr.Typeflag = tar.TypeDir
		} else {
			hdr.Size = int64(len(e.Body))
			hdr.Typeflag = tar.TypeReg
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if !e.IsDir && len(e.Body) > 0 {
			if _, err := tw.Write(e.Body); err != nil {
				return nil, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (p *Provider) helperBinary(arch string) ([]byte, bool) {
	return sandboxhelper.FindHelperBinary(p.cfg.HelperDir, arch)
}

// stageBeforeStart copies /etc/machine-id, /var/lib/dbus/machine-id, a sticky
// world-writable /tmp/.mochy-execenv directory (so non-root container users can
// write process records), sandbox-helper (when available on the host), and the
// .ready marker into a newly created container before ContainerStart.
func (p *Provider) stageBeforeStart(ctx context.Context, cid string, spec execenv.Spec, arch string) error {
	if spec.MachineID != "" {
		idBody := []byte(strings.TrimSpace(spec.MachineID) + "\n")
		if err := p.copyFiles(ctx, cid, "/etc", []tarFileEntry{{Name: "machine-id", Mode: 0o444, Body: idBody}}); err != nil {
			return fmt.Errorf("docker: stage /etc/machine-id: %w", err)
		}
		if err := p.copyFiles(ctx, cid, "/var/lib", []tarFileEntry{{Name: "dbus/machine-id", Mode: 0o444, Body: idBody}}); err != nil {
			p.log.DebugContext(ctx, "docker: optional /var/lib/dbus/machine-id copy skipped", "container", cid, "err", err)
		}
	}
	normArch, ok := sandboxhelper.NormalizeArch(arch)
	if !ok {
		return fmt.Errorf("docker: unsupported sandbox architecture %q", arch)
	}
	tmpFiles := []tarFileEntry{
		{Name: ".mochy-execenv/", Mode: 0o1777, IsDir: true},
	}
	if bin, ok := p.helperBinary(normArch); ok {
		tmpFiles = append(tmpFiles, tarFileEntry{Name: ".mochy-execenv/mochy-helper", Mode: 0o755, Body: bin})
	}
	tmpFiles = append(tmpFiles, tarFileEntry{Name: ".mochy-execenv/.ready", Mode: 0o644, Body: []byte("ready\n")})
	if err := p.copyFiles(ctx, cid, "/tmp", tmpFiles); err != nil {
		return fmt.Errorf("docker: stage helper and ready marker: %w", err)
	}
	return nil
}

// ensureHelper copies sandbox-helper into a running container if not already
// present, returning false when the host has no helper binary for the image arch.
func (p *Provider) ensureHelper(ctx context.Context, cid string) (bool, error) {
	s := p.stateOf(cid)
	s.Mu.Lock()
	if s.HelperChecked {
		ok := s.HasHelper
		s.Mu.Unlock()
		return ok, nil
	}
	s.Mu.Unlock()

	if _, err := p.cli.ContainerStatPath(ctx, cid, client.ContainerStatPathOptions{Path: helperBinPath}); err == nil {
		s.Mu.Lock()
		s.HelperChecked, s.HasHelper = true, true
		s.Mu.Unlock()
		return true, nil
	}
	arch := p.containerArch(ctx, cid)
	normArch, ok := sandboxhelper.NormalizeArch(arch)
	if !ok {
		return false, fmt.Errorf("docker: unsupported sandbox architecture %q", arch)
	}
	bin, ok := p.helperBinary(normArch)
	if !ok {
		return false, nil
	}
	if err := p.copyFiles(ctx, cid, "/tmp", []tarFileEntry{
		{Name: ".mochy-execenv/", Mode: 0o1777, IsDir: true},
		{Name: ".mochy-execenv/mochy-helper", Mode: 0o755, Body: bin},
	}); err != nil {
		return false, classify(err)
	}
	s.Mu.Lock()
	s.HelperChecked, s.HasHelper = true, true
	s.Mu.Unlock()
	return true, nil
}

func (p *Provider) containerArch(ctx context.Context, cid string) string {
	if ins, err := p.cli.ContainerInspect(ctx, cid, client.ContainerInspectOptions{}); err == nil && ins.Container.Image != "" {
		if img, ierr := p.cli.ImageInspect(ctx, ins.Container.Image); ierr == nil && img.Architecture != "" {
			return img.Architecture
		}
	}
	if res, err := p.cli.Info(ctx, client.InfoOptions{}); err == nil && res.Info.Architecture != "" {
		return res.Info.Architecture
	}
	return runtime.GOARCH
}

func (p *Provider) copyFiles(ctx context.Context, cid, dstDir string, files []tarFileEntry) error {
	raw, err := buildTarArchive(files)
	if err != nil {
		return err
	}
	_, err = p.cli.CopyToContainer(ctx, cid, client.CopyToContainerOptions{
		DestinationPath:           dstDir,
		Content:                   bytes.NewReader(raw),
		AllowOverwriteDirWithFile: true,
	})
	return err
}

// runStartupHook launches $HOME/.mochy/on-start.sh (if present and executable)
// and spec.StartupCmd (if set) detached in the background on container
// start/wake so long-running user daemons never block Ensure.
func (p *Provider) runStartupHook(ctx context.Context, cid string, startupCmd string) error {
	if _, err := p.sh(ctx, cid, sandboxhelper.StartupHookScript, nil, startupCmd); err != nil {
		if ctx.Err() != nil {
			return err
		}
		p.log.WarnContext(ctx, "docker: startup hook failed", "container", cid, "err", err)
	}
	return nil
}
