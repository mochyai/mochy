package newsys

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// rootKey is a fixed MOCHY_ROOT_KEY (64 hex), shared by every process of a
// run so each can read the channel keys another one stored.
const rootKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// server is one new-server process.
type server struct {
	name  string
	addr  string
	token string
	cmd   *exec.Cmd
	done  chan struct{}
	err   error // the Wait result, once done is closed
	log   string
	pprof string // the --pprof-addr listener a test reads counters from, if any
}

func (s *server) base() string { return "http://" + s.addr + "/api" }

// announcement is the line the server prints on stdout once it serves.
type announcement struct {
	Addr        string `json:"addr"`
	LaunchToken string `json:"launch_token"`
}

// startServer boots bin on dsn with a fresh state dir and waits for the
// announcement and GET /api/health.
func startServer(ctx context.Context, bin, dir, dsn string, extra []string) (*server, error) {
	logPath := filepath.Join(dir, "server.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	args := append([]string{"--form=single", "--dsn", dsn, "--state-dir", filepath.Join(dir, "state"),
		"--listen", "127.0.0.1:0"}, extra...)
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(cleanEnv(), "MOCHY_ROOT_KEY="+rootKey)
	cmd.Stderr = logFile
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		logFile.Close()
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return nil, err
	}
	s := &server{cmd: cmd, done: make(chan struct{}), log: logPath}
	ann := make(chan announcement, 1)
	read := make(chan struct{})
	go func() { readAnnouncement(stdout, logFile, ann); close(read) }()
	// Wait closes the pipe, so it runs only after the reads are done.
	go func() { <-read; s.err = cmd.Wait(); logFile.Close(); close(s.done) }()
	if err := s.ready(ctx, ann, 90*time.Second); err != nil {
		s.kill()
		return nil, err
	}
	return s, nil
}

// readAnnouncement sends the first JSON line with an addr and copies the
// rest of stdout to the log.
func readAnnouncement(r io.Reader, log io.Writer, out chan<- announcement) {
	sc := bufio.NewScanner(r)
	sent := false
	for sc.Scan() {
		var a announcement
		if !sent && json.Unmarshal(sc.Bytes(), &a) == nil && a.Addr != "" {
			out <- a
			sent = true
			continue
		}
		fmt.Fprintln(log, sc.Text())
	}
}

func (s *server) ready(ctx context.Context, ann <-chan announcement, timeout time.Duration) error {
	deadline := time.After(timeout)
	select {
	case a := <-ann:
		s.addr, s.token = a.Addr, a.LaunchToken
	case <-s.done:
		return fmt.Errorf("newsys: exited during start (%v), log %s", s.err, s.log)
	case <-ctx.Done():
		return ctx.Err()
	case <-deadline:
		return fmt.Errorf("newsys: no announcement after %s, log %s", timeout, s.log)
	}
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.base()+"/health", nil)
		req.Header.Set("Authorization", "Bearer "+s.token)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-s.done:
			return fmt.Errorf("newsys: exited during start (%v), log %s", s.err, s.log)
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("newsys: not healthy after %s, log %s", timeout, s.log)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *server) signal(sig syscall.Signal) {
	select {
	case <-s.done:
	default:
		_ = syscall.Kill(-s.cmd.Process.Pid, sig)
	}
}

func (s *server) kill() {
	s.signal(syscall.SIGKILL)
	<-s.done
}

// raceReport is the race detector's report in the server's log, or nil.
func (s *server) raceReport() error { return raceError(s.log) }

// Goroutines is a server's goroutine count from its pprof listener, read
// from the "goroutine profile: total N" line.
func Goroutines(addr string) (int, error) {
	if addr == "" {
		return 0, fmt.Errorf("no pprof listener")
	}
	resp, err := http.Get("http://" + addr + "/debug/pprof/goroutine?debug=1")
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("goroutine profile status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(strings.SplitN(string(raw), "\n", 2)[0])
	if len(fields) == 0 {
		return 0, fmt.Errorf("empty goroutine profile response")
	}
	n, err := strconv.Atoi(fields[len(fields)-1])
	if err != nil {
		return 0, fmt.Errorf("goroutine profile line %q: %w", fields, err)
	}
	return n, nil
}

// cleanEnv drops the MOCHY_* variables the server reads, the old web and
// skill names it also reads, and any proxy, so the harness's own
// environment cannot change what a server does.
func cleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "MOCHY_") || strings.HasPrefix(k, "WEB_") || k == "SKILLS_DIRS" ||
			strings.HasSuffix(strings.ToLower(k), "_proxy") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
