//go:build windows

package hostexec_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
)

// Ports of 910e189 cmd/mochy/proc_windows_test.go onto the Executor's ops.

func powerShell(t *testing.T) string {
	t.Helper()
	for _, c := range []string{"pwsh", "powershell"} {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	t.Skip("no PowerShell")
	return ""
}

func (h *host) startScript(w hostexec.World, key, shell, script string, tty bool) {
	h.t.Helper()
	h.ok(hostexec.OpProcessStart, hostexec.StartReq{World: w, Key: key, Script: script, Shell: shell, TTY: tty}, nil)
}

// ansi matches the escape sequences a pseudoconsole draws with.
var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07|\x1b[=>]`)

// screen is a console's output as text: escapes and carriage returns gone.
func screen(b string) string { return strings.ReplaceAll(ansi.ReplaceAllString(b, ""), "\r", "") }

// waitText waits for text on a terminal record, past what the console
// draws on its own.
func (h *host) waitText(w hostexec.World, key, text string) {
	h.t.Helper()
	var out []byte
	var off int64
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(screen(string(out)), text); {
		if time.Now().After(deadline) {
			h.t.Fatalf("no %q in %q", text, screen(string(out)))
		}
		var res hostexec.ProcReadRes
		h.ok(hostexec.OpProcessRead, hostexec.ProcReadReq{World: w, Key: key, Off: off, Max: 4096, WaitMS: 500}, &res)
		out, off = append(out, res.Data...), res.Next
	}
}

func (h *host) input(w hostexec.World, key, data string) {
	h.t.Helper()
	h.ok(hostexec.OpProcessInput, hostexec.InputReq{World: w, Key: key, Data: []byte(data)}, nil)
}

func (h *host) killKey(w hostexec.World, key string) {
	h.t.Helper()
	h.ok(hostexec.OpProcessKill, hostexec.KillReq{World: w, Key: key, GraceMS: 5000}, nil)
}

// gone waits for the process behind h to end.
func gone(t *testing.T, h windows.Handle, what string) {
	t.Helper()
	if ev, _ := windows.WaitForSingleObject(h, 5000); ev != windows.WAIT_OBJECT_0 {
		t.Fatalf("%s survived", what)
	}
}

func openPid(t *testing.T, pid int) windows.Handle {
	t.Helper()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatalf("open process %d: %v", pid, err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
	return h
}

func TestWindowsShellPicksPowerShellFirst(t *testing.T) {
	powerShell(t)
	x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: "boot"})
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if name := strings.ToLower(filepath.Base(x.Shell())); name != "pwsh.exe" && name != "powershell.exe" {
		t.Fatalf("shell = %q, want PowerShell", x.Shell())
	}
}

func TestWindowsPowerShellPipe(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, _ := h.world()
	h.startScript(w, "p", powerShell(t), `Write-Output "héllo"; [Console]::Error.WriteLine("err"); exit 7`, false)
	out, e := h.readOut(w, "p")
	if e.Code != 7 || !strings.Contains(out, "héllo") || !strings.Contains(out, "err") {
		t.Fatalf("output %q, exit %+v", out, e)
	}
}

// cmd.exe gets the script as typed: quotes, && and its exit code survive.
func TestWindowsCmdPipe(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, _ := h.world()
	h.startScript(w, "c", os.Getenv("ComSpec"), `echo "a b" && echo x>&2 && exit /b 3`, false)
	out, e := h.readOut(w, "c")
	if e.Code != 3 || !strings.Contains(out, `"a b"`) || !strings.Contains(out, "x") {
		t.Fatalf("output %q, exit %+v", out, e)
	}
}

func TestWindowsProcessStartsInWorkDir(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, root := h.world()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.ok(hostexec.OpProcessStart, hostexec.StartReq{World: w, Key: "w", Script: "cd", Dir: "sub"}, nil)
	out, _ := h.readOut(w, "w")
	if got, want := strings.TrimSpace(out), filepath.Join(root, "sub"); !strings.EqualFold(got, want) {
		t.Fatalf("cwd %q, want %q", got, want)
	}
}

// Stopping a command stops what it started: the job holds the whole tree,
// and the first stop already ends it, with no TERM to wait out.
func TestWindowsKillReachesGrandchildren(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, root := h.world()
	pidFile := filepath.Join(root, "pid")
	h.startScript(w, "k", powerShell(t),
		`$p = Start-Process -PassThru -NoNewWindow ping -ArgumentList '-n','100','127.0.0.1'; Set-Content -Path '`+pidFile+`' -Value $p.Id; Wait-Process -Id $p.Id`, false)
	grand := openPid(t, pidIn(t, pidFile))
	began := time.Now()
	h.killKey(w, "k")
	if d := time.Since(began); d > 4*time.Second {
		t.Fatalf("kill took %v: it waited for a TERM Windows does not have", d)
	}
	if _, e := h.readOut(w, "k"); e.Signal != "KILL" {
		t.Fatalf("exit %+v, want KILL", e)
	}
	gone(t, grand, "grandchild")
}

// Without a console Windows has no Ctrl-C to send: Interrupt ends the job.
func TestWindowsInterruptWithoutTerminalKills(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, _ := h.world()
	h.startScript(w, "i", powerShell(t), `"ready"; Start-Sleep 100`, false)
	h.waitText(w, "i", "ready")
	h.ok(hostexec.OpProcessInterrupt, hostexec.KeyReq{World: w, Key: "i"}, nil)
	if _, e := h.readOut(w, "i"); e.Signal != "KILL" {
		t.Fatalf("exit %+v, want KILL", e)
	}
}

func TestWindowsTerminalTakesInput(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, _ := h.world()
	h.startScript(w, "t", powerShell(t),
		`if (-not [Console]::IsInputRedirected) { "on a tty" }; $n = Read-Host "name"; "hello $n"`, true)
	h.input(w, "t", "bob\n")
	out, e := h.readOut(w, "t")
	if s := screen(out); !strings.Contains(s, "on a tty") || !strings.Contains(s, "hello bob") || e.Code != 0 {
		t.Fatalf("output %q, exit %+v", s, e)
	}
	h.input(w, "t", "x") // input after the exit is dropped
}

// The console's output ends when its command exits, with nothing lost: no
// wait for the seal's grace.
func TestWindowsTerminalEndsWithItsCommand(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, _ := h.world()
	start := time.Now()
	h.startScript(w, "e", os.Getenv("ComSpec"), `echo last line && exit /b 3`, true)
	out, e := h.readOut(w, "e")
	if !strings.Contains(screen(out), "last line") || e.Code != 3 {
		t.Fatalf("output %q, exit %+v", screen(out), e)
	}
	if d := time.Since(start); d >= 2*time.Second+time.Second {
		t.Fatalf("took %v: the output outlived the command", d)
	}
}

// Ctrl-C typed on the console interrupts the command, which exits on its
// own rather than being killed; a command reading keys gets it as one.
func TestWindowsTerminalCtrlC(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, _ := h.world()
	ps := powerShell(t)
	h.startScript(w, "i", ps, `"ready"; Start-Sleep 100`, true)
	h.waitText(w, "i", "ready")
	h.input(w, "i", "\x03")
	if out, e := h.readOut(w, "i"); e.Signal == "KILL" {
		t.Fatalf("killed rather than interrupted: %q", screen(out))
	}
	h.startScript(w, "k", ps, `[Console]::TreatControlCAsInput = $true; "ready"; $k = [Console]::ReadKey($true); "key " + [int]$k.KeyChar`, true)
	h.waitText(w, "k", "ready")
	h.input(w, "k", "\x03")
	if out, e := h.readOut(w, "k"); !strings.Contains(screen(out), "key 3") || e.Code != 0 {
		t.Fatalf("output %q, exit %+v", screen(out), e)
	}
}

func TestWindowsTerminalKill(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, _ := h.world()
	h.startScript(w, "s", powerShell(t), `"ready"; Start-Sleep 100`, true)
	h.waitText(w, "s", "ready")
	h.killKey(w, "s")
	if _, e := h.readOut(w, "s"); e.Signal != "KILL" {
		t.Fatalf("exit %+v, want KILL", e)
	}
}

// The old client's console had a fixed size; this client's terminals take one at
// start and on resize.
func TestWindowsTerminalResize(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, _ := h.world()
	h.ok(hostexec.OpProcessStart, hostexec.StartReq{World: w, Key: "r", Shell: powerShell(t), TTY: true, Rows: 24, Cols: 80,
		Script: `"size $([Console]::WindowWidth)x$([Console]::WindowHeight)"; $null = Read-Host; "size $([Console]::WindowWidth)x$([Console]::WindowHeight)"`}, nil)
	h.waitText(w, "r", "size 80x24")
	h.ok(hostexec.OpProcessResize, hostexec.ResizeReq{World: w, Key: "r", Rows: 40, Cols: 100}, nil)
	h.input(w, "r", "\n")
	h.waitText(w, "r", "size 100x40")
}

func TestWindowsExecRun(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, _ := h.world()
	end, res := h.exec(hostexec.ExecReq{World: w, Script: `echo out && echo err>&2 && exit /b 4`}, 20*time.Second)
	if end.Outcome != proto.OutcomeCompleted || res.Exit.Code != 4 || !strings.Contains(string(res.Output), "out") || !strings.Contains(string(res.Output), "err") {
		t.Fatalf("end %+v res %+v %q", end, res, res.Output)
	}
	end, res = h.exec(hostexec.ExecReq{World: w, Argv: []string{"findstr", "x1"}, Stdin: []byte("a\r\nx1\r\nb\r\n")}, 20*time.Second)
	if end.Outcome != proto.OutcomeCompleted || res.Exit.Code != 0 || strings.TrimSpace(string(res.Output)) != "x1" {
		t.Fatalf("stdin: end %+v res %+v %q", end, res, res.Output)
	}
}

func startExec(h *host, r hostexec.ExecReq, timeout time.Duration) string {
	h.t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		h.t.Fatal(err)
	}
	id := callID()
	h.x.Call(proto.Call{ID: id, Kind: hostexec.OpExecRun, Payload: b, Epoch: 1, TimeoutMS: timeout.Milliseconds()})
	return id
}

func finishExec(h *host, id string) (proto.End, hostexec.ExecRes) {
	h.t.Helper()
	end, rep := h.result(id)
	var res hostexec.ExecRes
	if end.Outcome == proto.OutcomeCompleted && rep.Err == nil {
		if err := json.Unmarshal(rep.Result, &res); err != nil {
			h.t.Fatal(err)
		}
	}
	return end, res
}

// The call's timeout ends the job, grandchildren included.
func TestWindowsExecTimeoutKillsTree(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, root := h.world()
	pidFile := filepath.Join(root, "pid")
	ps := powerShell(t)
	id := startExec(h, hostexec.ExecReq{World: w, Argv: []string{ps, "-NoProfile", "-Command",
		`$p = Start-Process -PassThru -NoNewWindow ping -ArgumentList '-n','100','127.0.0.1'; Set-Content -Path '` + pidFile + `' -Value $p.Id; Wait-Process -Id $p.Id`}}, 15*time.Second)
	grand := openPid(t, pidIn(t, pidFile))
	end, _ := finishExec(h, id)
	if end.Outcome != proto.OutcomeTimedOut {
		t.Fatalf("end %+v, want timed out", end)
	}
	gone(t, grand, "grandchild")
}

// A background child holding the output does not hold the call: it ends
// within the wait delay and the job sweeps the child.
func TestWindowsExecBackgroundChildDoesNotHang(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, root := h.world()
	pidFile := filepath.Join(root, "pid")
	goFile := filepath.Join(root, "go")
	ps := powerShell(t)
	start := time.Now()
	id := startExec(h, hostexec.ExecReq{World: w, Argv: []string{ps, "-NoProfile", "-Command",
		`$p = Start-Process -PassThru -NoNewWindow ping -ArgumentList '-n','100','127.0.0.1'; Set-Content -Path '` + pidFile + `' -Value $p.Id; while (-not (Test-Path '` + goFile + `')) { Start-Sleep -Milliseconds 20 }; "done"`}}, 30*time.Second)
	child := openPid(t, pidIn(t, pidFile))
	if err := os.WriteFile(goFile, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	end, res := finishExec(h, id)
	if end.Outcome != proto.OutcomeCompleted || !strings.Contains(string(res.Output), "done") {
		t.Fatalf("end %+v res %+v %q", end, res, res.Output)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("took %v", d)
	}
	gone(t, child, "background child")
}

// A command outlives the Executor that started it: a new one on the same
// state reads it to its end and can still stop its tree.
func TestWindowsCommandSurvivesExecutorRestart(t *testing.T) {
	dir := t.TempDir()
	h := newHost(t, dir, "boot")
	w, _ := h.world()
	h.startScript(w, "s", "", `echo first && ping -n 3 127.0.0.1 >nul && echo second`, false)
	h.waitText(w, "s", "first")
	h.x.Close()
	h2 := newHost(t, dir, "boot")
	if out, e := h2.readOut(w, "s"); !strings.Contains(out, "second") || e.Code != 0 || e.Lost {
		t.Fatalf("output %q exit %+v", out, e)
	}
	h2.startScript(w, "long", "", `ping -n 100 127.0.0.1`, false)
	h2.waitText(w, "long", "127.0.0.1")
	h2.x.Close()
	h3 := newHost(t, dir, "boot")
	h3.killKey(w, "long")
	if _, e := h3.readOut(w, "long"); e.Signal != "KILL" {
		t.Fatalf("exit %+v, want KILL", e)
	}
}

// Release of a running command ends its job and its shim, then forgets it.
func TestWindowsReleaseRunning(t *testing.T) {
	h := newHost(t, t.TempDir(), "boot")
	w, root := h.world()
	pidFile := filepath.Join(root, "pid")
	h.startScript(w, "r", powerShell(t), `Set-Content -Path '`+pidFile+`' -Value $PID; Start-Sleep 100`, false)
	proc := openPid(t, pidIn(t, pidFile))
	h.ok(hostexec.OpProcessRelease, hostexec.KeyReq{World: w, Key: "r"}, nil)
	gone(t, proc, "released command")
	if code := h.refused(hostexec.OpProcessRead, hostexec.ProcReadReq{World: w, Key: "r", Max: 10}); code != hostexec.CodeNoKey {
		t.Fatalf("read after release: %s", code)
	}
}
