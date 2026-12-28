//go:build windows

package hostexec

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A command's tree is a job object: every process the command starts joins
// it, so ending the job reaches grandchildren too. The command starts
// suspended and joins the job before it runs, so no child escapes it. The
// job kills what is left in it once its last handle closes; the shim holds
// one until it exits, as a Unix group's members are swept when the command
// ends. A shim's job is named after the leader's pid and start time, so the
// Executor, even a restarted one, opens it by meta alone.

// killCode is what a command whose job was ended exits with: Windows has
// no signals, so the job ends with the code a shell reports for SIGKILL,
// and the exit reads as KILL.
const killCode = 128 + 9

func signalOf(st *os.ProcessState) (string, bool) {
	if st.ExitCode() == killCode {
		return "KILL", true
	}
	return "", false
}

var (
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procOpenJobObject = kernel32.NewProc("OpenJobObjectW")
)

// Access rights of a job object, from <winnt.h>.
const (
	jobObjectQuery     = 0x0004
	jobObjectTerminate = 0x0008
)

// basicAccounting is JOBOBJECT_BASIC_ACCOUNTING_INFORMATION.
type basicAccounting struct {
	TotalUserTime, TotalKernelTime, ThisPeriodUserTime, ThisPeriodKernelTime   int64
	TotalPageFaults, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses uint32
}

func jobName(pid int, start string) string {
	return `Local\mochy-hostexec-` + strconv.Itoa(pid) + "-" + start
}

func openJob(name string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	h, _, err := procOpenJobObject.Call(uintptr(access), 0, uintptr(unsafe.Pointer(p)))
	if h == 0 {
		return 0, err
	}
	return windows.Handle(h), nil
}

// owns reports whether m's job still has a process running. The job's name
// carries the leader's start time, so a reused pid never opens it.
func (m meta) owns() bool {
	if m.Start == "" {
		return false
	}
	job, err := openJob(jobName(m.PGID, m.Start), jobObjectQuery)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(job)
	return active(job)
}

// signal ends m's job whatever s is (Windows has no polite stop for a
// command without a console window) and waits, at most shimGone, for the
// job to count no process. A process leaves that count before the kernel
// closes its handles, so files it held may still be open (createOut).
func (m meta) signal(stop) {
	if m.Start == "" {
		return
	}
	job, err := openJob(jobName(m.PGID, m.Start), jobObjectQuery|jobObjectTerminate)
	if err != nil {
		return
	}
	defer windows.CloseHandle(job)
	_ = windows.TerminateJobObject(job, killCode)
	for deadline := time.Now().Add(shimGone); active(job) && time.Now().Before(deadline); {
		time.Sleep(pollEvery)
	}
}

func active(job windows.Handle) bool {
	var info basicAccounting
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	return err == nil && info.ActiveProcesses > 0
}

// killShim kills m's shim, which then writes nothing more; its job handle
// closing ends what is left of the command.
func (m meta) killShim() {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(m.Shim))
	if err != nil {
		return
	}
	_ = windows.TerminateProcess(h, killCode)
	_ = windows.CloseHandle(h)
}

// group is an exec.run command's job.
type group windows.Handle

// startGroup starts cmd in a job of its own, without a console window.
func startGroup(cmd *exec.Cmd) (group, error) {
	detach(cmd)
	job, _, err := startInJob(cmd, false)
	return group(job), err
}

func (g group) signal(stop) { _ = windows.TerminateJobObject(windows.Handle(g), killCode) } // best-effort kill; job may already be gone

func (g group) close() { _ = windows.CloseHandle(windows.Handle(g)) }

// detach gives cmd a console of its own, hidden: a console command opens
// no window, and Ctrl-C on this process's console does not reach it.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, CmdLine: cmdLine(cmd.Args)}
}

// startInJob starts cmd suspended, puts it in a new job (named when named
// is set) and lets it run; it returns the job and the leader's start time.
func startInJob(cmd *exec.Cmd, named bool) (windows.Handle, string, error) {
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		return 0, "", err
	}
	pid := cmd.Process.Pid
	job, start, err := adopt(pid, named)
	if err == nil {
		err = resumeThreads(pid)
	}
	if err != nil {
		if job != 0 {
			_ = windows.TerminateJobObject(job, killCode)
			_ = windows.CloseHandle(job)
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return 0, "", err
	}
	return job, start, nil
}

// adopt puts the suspended process pid in a new job that kills what is
// left in it when its last handle closes.
func adopt(pid int, named bool) (job windows.Handle, start string, err error) {
	var name *uint16
	if named {
		var ok bool
		if start, ok = procStart(pid); !ok {
			return 0, "", os.ErrProcessDone
		}
		if name, err = windows.UTF16PtrFromString(jobName(pid, start)); err != nil {
			return 0, "", err
		}
	}
	if job, err = windows.CreateJobObject(nil, name); err != nil {
		return 0, "", err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err == nil {
		var proc windows.Handle
		if proc, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
			err = windows.AssignProcessToJobObject(job, proc)
			_ = windows.CloseHandle(proc)
		}
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, "", err
	}
	return job, start, nil
}

// resumeThreads resumes the threads of process pid, which os/exec started
// suspended without keeping its thread handle.
func resumeThreads(pid int) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	resumed := 0
	te := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if te.OwnerProcessID != uint32(pid) {
			continue
		}
		th, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
		if err != nil {
			return err
		}
		_, err = windows.ResumeThread(th)
		_ = windows.CloseHandle(th)
		if err != nil {
			return err
		}
		resumed++
	}
	if resumed == 0 {
		return fmt.Errorf("no thread of process %d to resume", pid)
	}
	return nil
}
