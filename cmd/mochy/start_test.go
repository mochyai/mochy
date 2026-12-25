package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

const (
	testVerifyURL  = "https://devops.example.com/chat/settings/devices?pair=s3cr3t-token"
	testDevicesURL = "https://devops.example.com/chat/settings/devices"
)

var confirmedAliceViaLink = pollReply{http.StatusOK, proto.PairPollResponse{
	Status: proto.PairConfirmed, AccountLabel: "alice@example.com", MachineName: "laptop", ConfirmedVia: proto.PairViaLink,
}}

// captureStdout returns a func that reads what was printed so far.
func captureStdout(t *testing.T) func() string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = f
	t.Cleanup(func() { os.Stdout = old; f.Close() })
	return func() string {
		data, _ := os.ReadFile(f.Name())
		return string(data)
	}
}

// recordBrowser makes openBrowser succeed and remember the URL it got.
func recordBrowser(t *testing.T) *[]string {
	t.Helper()
	var opened []string
	openBrowser = func(url string) error { opened = append(opened, url); return nil }
	return &opened
}

// --- pairing through the browser ---

func TestPair_LinkConfirmationSkipsPrompt(t *testing.T) {
	dir := setupPair(t, "") // nothing to read: a prompt would refuse
	out := captureStdout(t)
	var opened []string
	var redirectLocation string
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	openBrowser = func(u string) error {
		opened = append(opened, u)
		resp, err := noRedirect.Get(u)
		if err != nil {
			return err
		}
		resp.Body.Close()
		redirectLocation = resp.Header.Get("Location")
		return nil
	}
	s := &fakePairServer{expiresIn: 600, verifyURL: testVerifyURL, devicesURL: testDevicesURL, pollReplies: []pollReply{confirmedAliceViaLink}}
	url := s.start(t)
	if _, _, err := pair(context.Background(), url, pairOptions{}); err != nil {
		t.Fatal(err)
	}
	assertPairedAs(t, dir, url)
	if len(opened) != 1 || !strings.HasPrefix(opened[0], "http://127.0.0.1:") || strings.Contains(opened[0], "s3cr3t-token") {
		t.Fatalf("browser opened %v, want single-use loopback redirector without secret token", opened)
	}
	if redirectLocation != testVerifyURL {
		t.Fatalf("redirect Location = %q, want %q", redirectLocation, testVerifyURL)
	}
	printed := out()
	if strings.Contains(printed, "s3cr3t-token") {
		t.Fatalf("the verify url must never be printed:\n%s", printed)
	}
	if !strings.Contains(printed, "ABCD-EFGH") || !strings.Contains(printed, `account "alice@example.com"`) {
		t.Fatalf("code and account must be shown:\n%s", printed)
	}
}

// A typed code may come from someone who read this screen: still ask.
func TestPair_CodeConfirmationStillPrompts(t *testing.T) {
	for _, via := range []string{proto.PairViaCode, ""} { // "" is a server without links
		dir := setupPair(t, "\n")
		recordBrowser(t)
		reply := pollReply{http.StatusOK, proto.PairPollResponse{Status: proto.PairConfirmed, AccountLabel: "mallory@example.com", MachineName: "laptop", ConfirmedVia: via}}
		s := &fakePairServer{expiresIn: 600, verifyURL: testVerifyURL, pollReplies: []pollReply{reply}}
		if _, _, err := pair(context.Background(), s.start(t), pairOptions{}); err == nil || !strings.Contains(err.Error(), "cancelled") {
			t.Fatalf("via %q: pair = %v, want the prompt to refuse", via, err)
		}
		if s.finalized.Load() != 0 {
			t.Fatalf("via %q: refused pairing must not finalize", via)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("via %q: left files %v", via, entries)
		}
	}
}

func TestPair_LinkConfirmationStillChecksAccount(t *testing.T) {
	setupPair(t, "")
	recordBrowser(t)
	s := &fakePairServer{expiresIn: 600, verifyURL: testVerifyURL, pollReplies: []pollReply{confirmedAliceViaLink}}
	if _, _, err := pair(context.Background(), s.start(t), pairOptions{account: "bob@example.com"}); err == nil || !strings.Contains(err.Error(), "expected") {
		t.Fatalf("pair = %v", err)
	}
	if s.finalized.Load() != 0 {
		t.Fatal("mismatched account must not finalize")
	}
}

func TestPair_NoBrowserPointsToDevicesPage(t *testing.T) {
	setupPair(t, "y\n") // setupPair's browser fails
	out := captureStdout(t)
	s := &fakePairServer{expiresIn: 600, verifyURL: testVerifyURL, devicesURL: testDevicesURL, pollReplies: []pollReply{confirmedAlice}}
	if _, _, err := pair(context.Background(), s.start(t), pairOptions{}); err != nil {
		t.Fatal(err)
	}
	printed := out()
	if !strings.Contains(printed, "Open "+testDevicesURL+" and enter the code") || strings.Contains(printed, "s3cr3t-token") {
		t.Fatalf("want the devices page and no token:\n%s", printed)
	}
}

func TestPair_OldServerNeedsNoBrowser(t *testing.T) {
	setupPair(t, "y\n")
	opened := recordBrowser(t)
	out := captureStdout(t)
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{confirmedAlice}}
	url := s.start(t)
	if _, _, err := pair(context.Background(), url, pairOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(*opened) != 0 {
		t.Fatalf("no verify url, yet opened %v", *opened)
	}
	if !strings.Contains(out(), "Open "+url+" → Settings → Devices") {
		t.Fatal("must explain where to enter the code")
	}
}

func TestPair_CopiesCodeToClipboard(t *testing.T) {
	setupPair(t, "y\n")
	out := captureStdout(t)
	var copied string
	copyToClipboard = func(s string) error { copied = s; return nil }
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{confirmedAlice}}
	if _, _, err := pair(context.Background(), s.start(t), pairOptions{}); err != nil {
		t.Fatal(err)
	}
	if copied != "ABCD-EFGH" || !strings.Contains(out(), "ABCD-EFGH (copied to clipboard)") {
		t.Fatalf("copied %q, printed:\n%s", copied, out())
	}
}

func TestPair_ClipboardFailureIsSilent(t *testing.T) {
	setupPair(t, "y\n") // setupPair's clipboard fails
	out := captureStdout(t)
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{confirmedAlice}}
	if _, _, err := pair(context.Background(), s.start(t), pairOptions{}); err != nil {
		t.Fatalf("a missing clipboard must not stop pairing: %v", err)
	}
	if strings.Contains(out(), "clipboard") {
		t.Fatal("must not claim the code was copied")
	}
}

// --- the bare command ---

type serveCall struct {
	cfg     config
	key     ed25519.PrivateKey
	workDir string
	verbose bool
}

// setupStart stubs the connection itself and the root check.
func setupStart(t *testing.T, answer string) (string, *[]serveCall) {
	t.Helper()
	dir := setupPair(t, answer)
	recordBrowser(t)
	var calls []serveCall
	oldServe, oldPriv := serveFunc, isPrivileged
	serveFunc = func(_ context.Context, cfg *config, key ed25519.PrivateKey, workDir string, verbose bool) error {
		calls = append(calls, serveCall{*cfg, key, workDir, verbose})
		return nil
	}
	isPrivileged = func() bool { return false }
	t.Cleanup(func() { serveFunc, isPrivileged = oldServe, oldPriv })
	return dir, &calls
}

func linkServer(t *testing.T) (*fakePairServer, string) {
	s := &fakePairServer{expiresIn: 600, verifyURL: testVerifyURL, pollReplies: []pollReply{confirmedAliceViaLink}}
	return s, s.start(t)
}

func pairedAt(t *testing.T, server, machineID string) ed25519.PrivateKey {
	t.Helper()
	key, _ := wsclient.NewKey()
	if err := commitPairing(&config{Server: server, MachineID: machineID}, key); err != nil {
		t.Fatal(err)
	}
	return key
}

func saveConfig(cfg *config) error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "config.json"), data, 0o600)
}

func TestStart_NeverPairedNoServer(t *testing.T) {
	_, calls := setupStart(t, "")
	err := start(context.Background(), "", pairOptions{}, runOptions{workDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "--server") || len(*calls) != 0 {
		t.Fatalf("start = %v, calls %d", err, len(*calls))
	}
}

func TestStart_PairsThenRuns(t *testing.T) {
	dir, calls := setupStart(t, "")
	s, url := linkServer(t)
	work := t.TempDir()
	if err := start(context.Background(), url, pairOptions{}, runOptions{workDir: work}); err != nil {
		t.Fatal(err)
	}
	assertPairedAs(t, dir, url)
	if s.finalized.Load() != 1 || len(*calls) != 1 {
		t.Fatalf("finalized %d, served %d", s.finalized.Load(), len(*calls))
	}
	saved, key, _ := loadConfig()
	if c := (*calls)[0]; c.cfg.MachineID != "m-new" || !c.key.Equal(key) || c.workDir != work || saved.MachineID != "m-new" {
		t.Fatalf("served %+v", c)
	}
}

func TestStart_PairedRunsWithoutPairing(t *testing.T) {
	_, calls := setupStart(t, "")
	s, url := linkServer(t)
	key := pairedAt(t, url, "m-old")
	for _, server := range []string{"", url, url + "/"} {
		if err := start(context.Background(), server, pairOptions{}, runOptions{workDir: t.TempDir()}); err != nil {
			t.Fatalf("server %q: %v", server, err)
		}
	}
	if s.starts.Load() != 0 || len(*calls) != 3 || !(*calls)[0].key.Equal(key) || (*calls)[0].cfg.MachineID != "m-old" {
		t.Fatalf("starts %d, calls %+v", s.starts.Load(), *calls)
	}
}

func TestStart_OtherServerPairsAnew(t *testing.T) {
	dir, calls := setupStart(t, "")
	pairedAt(t, "https://old.example.com", "m-old")
	_, url := linkServer(t)
	if err := start(context.Background(), url, pairOptions{}, runOptions{workDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	assertPairedAs(t, dir, url)
	if len(*calls) != 1 || (*calls)[0].cfg.Server != url {
		t.Fatalf("calls %+v", *calls)
	}
}

// After a revoke the config keeps only the server; running again pairs there.
func TestStart_RevokedPairsWithSavedServer(t *testing.T) {
	dir, calls := setupStart(t, "")
	s, url := linkServer(t)
	if err := saveConfig(&config{Server: url}); err != nil {
		t.Fatal(err)
	}
	if err := start(context.Background(), "", pairOptions{}, runOptions{workDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	assertPairedAs(t, dir, url)
	if s.starts.Load() != 1 || len(*calls) != 1 {
		t.Fatalf("starts %d, calls %d", s.starts.Load(), len(*calls))
	}
}

// Whatever would stop the run fails before a pairing is made.
func TestStart_ChecksBeforePairing(t *testing.T) {
	notDir := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(notDir, nil, 0o600)
	tests := []struct {
		name  string
		setup func(t *testing.T)
		popts pairOptions
		ropts runOptions
		want  string
	}{
		{"root", func(*testing.T) { isPrivileged = func() bool { return true } }, pairOptions{}, runOptions{}, "root"},
		{"bad workdir", func(*testing.T) {}, pairOptions{}, runOptions{workDir: notDir}, "not a directory"},
		{"yes without account", func(*testing.T) {}, pairOptions{yes: true}, runOptions{}, "--account"},
		{"already running", func(t *testing.T) {
			lock, err := lockConfig()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { lock.Close() })
		}, pairOptions{}, runOptions{}, "already running"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, calls := setupStart(t, "")
			s, url := linkServer(t)
			tt.setup(t) // the subtest's t: its cleanups run before its temp dir is removed
			if tt.ropts.workDir == "" {
				tt.ropts.workDir = t.TempDir()
			}
			err := start(context.Background(), url, tt.popts, tt.ropts)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("start = %v, want %q", err, tt.want)
			}
			if s.starts.Load() != 0 || len(*calls) != 0 {
				t.Fatalf("paired %d times, served %d", s.starts.Load(), len(*calls))
			}
		})
	}
}

func TestStart_RootAllowedWithFlag(t *testing.T) {
	_, calls := setupStart(t, "")
	isPrivileged = func() bool { return true }
	_, url := linkServer(t)
	if err := start(context.Background(), url, pairOptions{}, runOptions{workDir: t.TempDir(), allowRoot: true}); err != nil || len(*calls) != 1 {
		t.Fatalf("start = %v, calls %d", err, len(*calls))
	}
}

// A broken config is reported, not silently replaced by a new pairing.
func TestStart_BrokenConfigIsAnError(t *testing.T) {
	dir, calls := setupStart(t, "")
	s, url := linkServer(t)
	_ = os.WriteFile(filepath.Join(dir, "config.json"), []byte("{"), 0o600)
	if err := start(context.Background(), url, pairOptions{}, runOptions{workDir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "parse config") {
		t.Fatalf("start = %v", err)
	}
	if s.starts.Load() != 0 || len(*calls) != 0 {
		t.Fatal("must not pair over a broken config")
	}
}

func TestStart_RejectsInsecureServer(t *testing.T) {
	_, calls := setupStart(t, "")
	if err := start(context.Background(), "http://devops.example.com", pairOptions{}, runOptions{workDir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("start = %v", err)
	}
	if len(*calls) != 0 {
		t.Fatal("must not run")
	}
}

// A pairing made while the revoked instance was stopping is not undone.
func TestClearPairing_LeavesNewerPairing(t *testing.T) {
	t.Setenv("MOCHY_HOME", t.TempDir())
	key := pairedAt(t, "https://x.com", "m-new")
	if err := clearPairing("m-old"); err != nil {
		t.Fatal(err)
	}
	cfg, got, err := loadConfig()
	if err != nil || cfg.MachineID != "m-new" || !got.Equal(key) {
		t.Fatalf("newer pairing lost: %+v %v", cfg, err)
	}
}

func TestLoadConfig_NotPaired(t *testing.T) {
	t.Setenv("MOCHY_HOME", t.TempDir())
	cfg, _, err := loadConfig()
	if !errors.Is(err, errNotPaired) || cfg == nil || !strings.Contains(err.Error(), "--server") {
		t.Fatalf("no config: %+v %v", cfg, err)
	}
}

func TestStatus_NotPaired(t *testing.T) {
	t.Setenv("MOCHY_HOME", t.TempDir())
	out := captureStdout(t)
	_ = saveConfig(&config{Server: "https://x.com"})
	if err := status(); err != nil {
		t.Fatal(err)
	}
	got := out()
	if !strings.Contains(got, "https://x.com") || !strings.Contains(got, "(not paired)") || strings.Contains(got, "device") {
		t.Fatalf("status:\n%s", got)
	}
}

func TestStatus_NeverRunShowsOnlyKnownRows(t *testing.T) {
	t.Setenv("MOCHY_HOME", t.TempDir())
	out := captureStdout(t)
	if err := status(); err != nil {
		t.Fatal(err)
	}
	got := out()
	for _, row := range []string{"id", "config", "version"} {
		if !strings.Contains(got, "  "+row+" ") {
			t.Errorf("status lacks %s:\n%s", row, got)
		}
	}
	if strings.Contains(got, "server") || strings.Contains(got, "device") {
		t.Fatalf("status shows empty rows:\n%s", got)
	}
}

func TestStatus_Paired(t *testing.T) {
	t.Setenv("MOCHY_HOME", t.TempDir())
	out := captureStdout(t)
	key, err := wsclient.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := commitPairing(&config{Server: "https://x.com", MachineID: "m-1", Name: "devbox"}, key); err != nil {
		t.Fatal(err)
	}
	if err := status(); err != nil {
		t.Fatal(err)
	}
	got := out()
	for _, want := range []string{"https://x.com", "devbox", "m-1", "version"} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
}

// The prompt is skipped only for the link this process handed to the browser.
func TestPair_LinkWithoutOpenedBrowserStillPrompts(t *testing.T) {
	setupPair(t, "\n") // setupPair's browser fails
	s := &fakePairServer{expiresIn: 600, verifyURL: testVerifyURL, pollReplies: []pollReply{confirmedAliceViaLink}}
	if _, _, err := pair(context.Background(), s.start(t), pairOptions{}); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("pair = %v, want the prompt to refuse", err)
	}
	if s.finalized.Load() != 0 {
		t.Fatal("must not finalize")
	}
}

func TestStart_TellsHowToConnectNextTime(t *testing.T) {
	setupStart(t, "")
	out := captureStdout(t)
	_, url := linkServer(t)
	if err := start(context.Background(), url, pairOptions{}, runOptions{workDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out(), "Next time, just run: mochy") {
		t.Fatalf("missing hint:\n%s", out())
	}
}
