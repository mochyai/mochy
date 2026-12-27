package e2b

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/execenv"
)

func (p *Provider) sandboxArch(ctx context.Context, conn sandboxConn) (string, error) {
	if r, err := p.execRun(ctx, conn, "", "uname", []string{"-m"}, nil, 256); err == nil && r.Code == 0 {
		if a := strings.TrimSpace(string(r.Stdout)); a != "" {
			norm, ok := sandboxhelper.NormalizeArch(a)
			if !ok {
				return "", fmt.Errorf("e2b: unsupported sandbox architecture %q", a)
			}
			return norm, nil
		}
	}
	return "amd64", nil
}

// stageSandbox creates the helper dir, best-effort writes /etc/machine-id when
// spec.MachineID is set, installs mochy-helper (failing if HelperDir is
// configured and the binary is missing or upload/chmod fails), and writes
// .ready strictly after staging succeeds.
func (p *Provider) stageSandbox(ctx context.Context, conn sandboxConn, spec execenv.Spec) error {
	if r, err := p.sh(ctx, conn, `mkdir -p -- "$1"`, nil, sandboxhelper.RecBase); err != nil {
		return fmt.Errorf("e2b: create helper dir: %w", err)
	} else if r.Code != 0 {
		return fmt.Errorf("e2b: create helper dir: exit %d: %s", r.Code, strings.TrimSpace(string(r.Stderr)))
	}
	if spec.MachineID != "" {
		body := []byte(strings.TrimSpace(spec.MachineID) + "\n")
		if err := p.envdWriteFile(ctx, conn, "/etc/machine-id", bytes.NewReader(body)); err != nil {
			p.log.DebugContext(ctx, "e2b: optional /etc/machine-id write skipped", "sandbox", conn.sandboxID, "err", err)
		}
	}
	if _, err := p.ensureHelper(ctx, conn); err != nil {
		return fmt.Errorf("e2b: stage mochy-helper: %w", err)
	}
	if err := p.envdWriteFile(ctx, conn, sandboxhelper.ReadyMarkerPath, bytes.NewReader([]byte("ready\n"))); err != nil {
		return fmt.Errorf("e2b: write ready marker: %w", err)
	}
	return nil
}

func (p *Provider) ensureHelper(ctx context.Context, conn sandboxConn) (bool, error) {
	s := p.stateOf(conn.sandboxID)
	s.Mu.Lock()
	if s.HelperChecked {
		ok := s.HasHelper
		s.Mu.Unlock()
		return ok, nil
	}
	s.Mu.Unlock()

	if _, err := p.envdStat(ctx, conn, sandboxhelper.HelperBinPath); err == nil {
		s.Mu.Lock()
		s.HelperChecked, s.HasHelper = true, true
		s.Mu.Unlock()
		return true, nil
	}
	arch, err := p.sandboxArch(ctx, conn)
	if err != nil {
		return false, err
	}
	bin, ok := sandboxhelper.FindHelperBinary(p.cfg.HelperDir, arch)
	if !ok {
		if p.cfg.HelperDir != "" {
			return false, fmt.Errorf("missing required sandbox-helper.%s in %s", arch, p.cfg.HelperDir)
		}
		return false, nil
	}
	if r, err := p.sh(ctx, conn, `mkdir -p -- "$1"`, nil, sandboxhelper.RecBase); err != nil {
		return false, err
	} else if r.Code != 0 {
		return false, fmt.Errorf("mkdir helper dir exited with code %d: %s", r.Code, strings.TrimSpace(string(r.Stderr)))
	}
	if err := p.envdWriteFile(ctx, conn, sandboxhelper.HelperBinPath, bytes.NewReader(bin)); err != nil {
		return false, err
	}
	if r, err := p.execRun(ctx, conn, "", "chmod", []string{"0755", sandboxhelper.HelperBinPath}, nil, 1024); err != nil {
		return false, err
	} else if r.Code != 0 {
		return false, fmt.Errorf("chmod mochy-helper exited with code %d: %s", r.Code, strings.TrimSpace(string(r.Stderr)))
	}
	s.Mu.Lock()
	s.HelperChecked, s.HasHelper = true, true
	s.Mu.Unlock()
	return true, nil
}

func (p *Provider) runStartupHook(ctx context.Context, conn sandboxConn, startupCmd string) error {
	if _, err := p.sh(ctx, conn, sandboxhelper.StartupHookScript, nil, startupCmd); err != nil {
		if ctx.Err() != nil {
			return err
		}
		p.log.WarnContext(ctx, "e2b: startup hook failed", "sandbox", conn.sandboxID, "err", err)
	}
	return nil
}
