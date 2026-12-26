//go:build darwin || linux

package hostexec

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

var stopSignals = map[stop]syscall.Signal{stopTerm: syscall.SIGTERM, stopKill: syscall.SIGKILL, stopInt: syscall.SIGINT}

// signal sends s to m's process group.
func (m meta) signal(s stop) { signalGroup(m.PGID, stopSignals[s]) }

// owns reports whether m's group is still the command's: its leader is
// gone, or is the process that started. A pid is not reused while a group
// of that id has members, so a group without its leader is still ours once
// the leader's start time is recorded. A record without one owns nothing.
func (m meta) owns() bool {
	if m.Start == "" || !groupAlive(m.PGID) {
		return false
	}
	at, ok := procStart(m.PGID)
	return !ok || at == m.Start
}

// killShim kills m's shim, which then writes nothing more.
func (m meta) killShim() { _ = syscall.Kill(m.Shim, syscall.SIGKILL) } // best-effort kill; shim may already be gone

// signalGroup ignores ESRCH (gone) and EPERM (macOS answers it for a group
// of zombies).
func signalGroup(pgid int, sig syscall.Signal) {
	if pgid > 0 {
		_ = syscall.Kill(-pgid, sig)
	}
}

// groupAlive reports whether any process of the group can still be
// signalled; a group of zombies only (EPERM on macOS) counts as gone.
func groupAlive(pgid int) bool {
	return pgid > 0 && syscall.Kill(-pgid, 0) == nil
}

// group is an exec.run command's process group.
type group int

// startGroup starts cmd as the leader of a session of its own, hence of a
// group: signals to the group reach every descendant, and this host's
// terminal's Ctrl-C does not reach it.
func startGroup(cmd *exec.Cmd) (group, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	return group(cmd.Process.Pid), nil
}

func (g group) signal(s stop) { signalGroup(int(g), stopSignals[s]) }

// close releases nothing: a group needs no handle.
func (g group) close() {}

// detach keeps a probe or a shim out of this process's session, so its
// exit, terminal and signals do not reach it.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func signalOf(st *os.ProcessState) (string, bool) {
	if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return signalName(ws.Signal()), true
	}
	return "", false
}

var signalNames = map[syscall.Signal]string{
	syscall.SIGHUP: "HUP", syscall.SIGINT: "INT", syscall.SIGQUIT: "QUIT",
	syscall.SIGABRT: "ABRT", syscall.SIGKILL: "KILL", syscall.SIGSEGV: "SEGV",
	syscall.SIGPIPE: "PIPE", syscall.SIGTERM: "TERM", syscall.SIGUSR1: "USR1",
	syscall.SIGUSR2: "USR2",
}

func signalName(s syscall.Signal) string {
	if n, ok := signalNames[s]; ok {
		return n
	}
	return fmt.Sprintf("SIG%d", int(s))
}
