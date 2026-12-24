//go:build windows

package hostexec

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// bootID is the same on every boot. Records of another boot only need to
// read as not running, and on Windows the start times that identify the
// leader, the shim and the job are absolute (procStart): a pid reused
// after a reboot never matches one recorded before it.
func bootID() (string, error) { return "windows", nil }

// procStart is pid's creation time in 100ns units since 1601, so a reused
// pid reads differently; ok is false when no such process runs.
func procStart(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	if ev, err := windows.WaitForSingleObject(h, 0); err != nil || ev != uint32(windows.WAIT_TIMEOUT) {
		return "", false // exited, its handle kept open by someone
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return "", false
	}
	return strconv.FormatUint(uint64(created.HighDateTime)<<32|uint64(created.LowDateTime), 10), true
}

// shellCandidates prefers PowerShell 7, then Windows PowerShell, by name on
// PATH and then where their installers put them (910e189
// cmd/mochy/shell_windows.go:12-21).
func shellCandidates() []string {
	return []string{
		"pwsh",
		filepath.Join(os.Getenv("ProgramFiles"), `PowerShell\7\pwsh.exe`),
		"powershell",
		filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`),
	}
}

func fallbackShell() string {
	if sh := os.Getenv("ComSpec"); sh != "" {
		return sh
	}
	return "cmd.exe"
}

// nativeArgv runs script in cmd.exe, or in a POSIX shell such as Git Bash;
// not as a login shell, since MSYS profiles change to the home directory.
// /d skips AutoRun commands; cmdLine passes the script to cmd.exe as typed.
func nativeArgv(shell, script string) []string {
	if shellKind(shell) == "cmd" {
		return []string{shell, "/d", "/s", "/c", script}
	}
	return []string{shell, "-c", script}
}

// cmdLine is the command line of argv: cmd.exe's script goes verbatim, as
// cmd.exe does not parse its command line the way arguments are quoted
// (with /s it strips the outer quotes and runs the rest as typed); any
// other argv is quoted as usual ("" leaves that to os/exec).
func cmdLine(argv []string) string {
	if len(argv) == 5 && shellKind(argv[0]) == "cmd" && argv[1] == "/d" && argv[2] == "/s" && argv[3] == "/c" {
		return syscall.EscapeArg(argv[0]) + ` /d /s /c "` + argv[4] + `"`
	}
	return ""
}

// lookPath resolves argv[0] against the Path and PATHEXT of the command's
// env, as Windows resolves a command name. A name with a separator or a
// drive is taken relative to the process directory.
func lookPath(name string, env []string, dir string) (string, error) {
	exts := strings.Split(strings.ToLower(envValue(env, "PATHEXT")), ";")
	if len(exts) == 1 && exts[0] == "" {
		exts = []string{".com", ".exe", ".bat", ".cmd"}
	}
	find := func(p string) (string, bool) {
		if isFile(p) && filepath.Ext(p) != "" {
			return p, true
		}
		for _, e := range exts {
			if e != "" && isFile(p+e) {
				return p + e, true
			}
		}
		return "", false
	}
	if strings.ContainsAny(name, `/\:`) {
		if !filepath.IsAbs(name) {
			name = resolveIn(dir, name)
		}
		if p, ok := find(name); ok {
			return p, nil
		}
		return name, nil
	}
	for _, d := range filepath.SplitList(envValue(env, "PATH")) {
		if d == "" {
			continue
		}
		if p, ok := find(filepath.Join(resolveIn(dir, d), name)); ok {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

// envValue is the last value of key in env, whose names are not case
// sensitive on Windows.
func envValue(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k != "" && strings.EqualFold(k, key) {
			v = val
		}
	}
	return v
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// sharingGrace bounds retrying a record's file that another opener holds
// without sharing: an atomic replace (writeAtomic) holds it for a moment.
const sharingGrace = 2 * time.Second

// openShared opens a record's file for reading without keeping it from
// being replaced or deleted meanwhile, as a Unix open never does.
func openShared(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(sharingGrace); ; time.Sleep(pollEvery) {
		h, err := windows.CreateFile(p, windows.GENERIC_READ,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
			windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			return os.NewFile(uintptr(h), path), nil
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || time.Now().After(deadline) {
			return nil, &os.PathError{Op: "open", Path: path, Err: err}
		}
	}
}

// removeRec removes a process or world record directory, retrying transient
// Windows handle-teardown errors while a just-killed shim finishes closing
// its handles.
func removeRec(path string) error {
	for deadline := time.Now().Add(sharingGrace); ; time.Sleep(pollEvery) {
		err := os.RemoveAll(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if (!errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) &&
			!errors.Is(err, windows.ERROR_ACCESS_DENIED) &&
			!errors.Is(err, windows.ERROR_SHARING_VIOLATION)) || time.Now().After(deadline) {
			return err
		}
	}
}

// metaVersion identifies a large regular file from its stat metadata without
// reading its bytes.
func metaVersion(fi fs.FileInfo) string {
	return fmt.Sprintf("m:%d:%d", fi.Size(), fi.ModTime().UnixNano())
}
