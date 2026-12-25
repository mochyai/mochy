//go:build e2e

package e2e

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity/oidc/oidctest"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// Desktop launched with --headless --mode=web connects its embedded remote
// executor to the configured server, opens no local HTTP server port, runs
// exec_command tool calls through the server, and exits cleanly on SIGINT.
func TestDesktopWebShellHeadlessRemoteExecutor(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}

	dir := t.TempDir()
	srv := startServer(t, "server", "sqlite:"+filepath.Join(dir, "srv-state"), filepath.Join(dir, "srv-state"), machinesConfig(t, 5)...)

	// Pair a fresh Ed25519 key against the real server.
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var start struct {
		PairID string `json:"pair_id"`
		Code   string `json:"code"`
	}
	srv.call(http.MethodPost, "/api/machine/v1/pair/start", map[string]any{"public_key": []byte(pub), "hostname": "desktop-e2e"}, http.StatusOK, &start)
	srv.call(http.MethodPost, "/api/v1/machines/pair/confirm", map[string]any{"code": start.Code, "name": "desktop-e2e"}, http.StatusOK, nil)
	var fin struct {
		MachineID string `json:"machine_id"`
	}
	sig := ed25519.Sign(key, domain.PairSigningBytes(domain.PairingID(start.PairID), domain.PairActionFinalize))
	srv.call(http.MethodPost, "/api/machine/v1/pair/finalize", map[string]any{"pair_id": start.PairID, "sig": sig}, http.StatusOK, &fin)

	// Seed desktop stateDir with shell.json and pairings/key-<machineID>.
	deskState := filepath.Join(dir, "desktop-state")
	deskHome := filepath.Join(dir, "desktop-home")
	pairDir := filepath.Join(deskState, "pairings")
	for _, d := range []string{deskState, deskHome, pairDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	keyFile := "key-" + fin.MachineID
	if err := os.WriteFile(filepath.Join(pairDir, keyFile), key.Seed(), 0o600); err != nil {
		t.Fatal(err)
	}
	serverURL := "http://" + srv.addr()
	shellCfg, err := json.Marshal(map[string]any{
		"mode":             "web",
		"web_url":          serverURL,
		"executor_enabled": true,
		"pairings": map[string]any{
			serverURL: map[string]any{
				"machine_id": fin.MachineID,
				"name":       "desktop-e2e",
				"key_file":   keyFile,
			},
		},
		"auto_pair_prompted": map[string]bool{serverURL: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deskState, "shell.json"), shellCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	p := spawn(t, "desktop-web", bins.desktop,
		"--state-dir", deskState,
		"--headless",
		"--mode", "web",
		"--web-url", serverURL,
	)
	p.cmd.Env = append(withoutEnv(os.Environ(), "HOME", "ZDOTDIR"), "HOME="+deskHome)
	p.begin()

	eventually(t, "desktop remote executor online", func() bool {
		return srv.online(fin.MachineID) && srv.holds(fin.MachineID)
	})
	if strings.Contains(p.logs(), "desktop: listening on ") {
		t.Fatalf("web-shell mode opened a local listener:\n%s", p.logs())
	}

	up := fakeoai.New(t,
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_sw", Name: "Environment", Arguments: useOnce(fin.MachineID)}}},
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_exec", Name: "exec_command", Arguments: `{"cmd":"echo webshell-$((3*14))"}`}}},
		fakeoai.Text("webshell ok"),
	)
	preset := srv.configure(up, "shell")
	adm := srv.newTree(preset, "run on desktop remote executor")
	es := srv.follow(adm, "").toEnd(t)
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
		t.Fatalf("run ended with %s after %s", end.Raw, types(es))
	}
	if got := text(es); got != "webshell ok" {
		t.Fatalf("final text = %q, want webshell ok", got)
	}
	reqs := up.Requests()
	if len(reqs) != 3 {
		t.Fatalf("upstream calls = %d, want 3", len(reqs))
	}
	if !strings.Contains(string(reqs[2].Body), "webshell-42") {
		t.Fatalf("round 3 lacks remote exec output: %s", reqs[2].Body)
	}

	p.terminate()
	select {
	case <-p.exited:
		if p.err != nil {
			t.Fatalf("desktop-web exit error = %v\n%s", p.err, p.logs())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("desktop-web did not exit cleanly\n%s", p.logs())
	}
}

// Desktop launched with --headless (without --mode=web) preserves the local
// headless desktop server behavior even on a brand-new state directory.
func TestDesktopHeadlessDefaultPreservesLocalMode(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	stateDir := filepath.Join(t.TempDir(), "fresh-state")
	d := startDesktop(t, stateDir)
	var caps struct {
		Form string `json:"form"`
	}
	d.call(http.MethodGet, "/capabilities", nil, http.StatusOK, &caps)
	if caps.Form != "desktop" {
		t.Fatalf("capabilities form = %q, want desktop", caps.Form)
	}
	d.terminate()
}

// OIDC desktop browser handoff end-to-end against a real cmd/server:
// POST /api/auth/desktop/start -> System Browser OIDC login + callback ->
// loopback redirect carrying one-time handoff -> Desktop WebView
// GET /api/auth/desktop/complete?handoff=...&verifier=... mints an
// independent HttpOnly Strict session cookie and preserves fragment return_to.
func TestDesktopOIDCBrowserHandoffRoundTrip(t *testing.T) {
	t.Parallel()
	idp := oidctest.New(t, time.Now)
	_, addr := startOIDCServer(t, "oidc-desktop", "sqlite:"+t.TempDir(), idp, "admin-sub")

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal(err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	startBody, err := json.Marshal(map[string]any{
		"loopback_port":  45123,
		"code_challenge": challenge,
		"return_to":      "https://app.example/chat#login-done",
	})
	if err != nil {
		t.Fatal(err)
	}
	startResp, err := http.Post("http://"+addr+"/api/auth/desktop/start", "application/json", bytes.NewReader(startBody))
	if err != nil {
		t.Fatal(err)
	}
	var started struct {
		AuthorizeURL string `json:"authorize_url"`
	}
	if err := json.NewDecoder(startResp.Body).Decode(&started); err != nil {
		startResp.Body.Close()
		t.Fatal(err)
	}
	startResp.Body.Close()
	if startResp.StatusCode != http.StatusOK || started.AuthorizeURL == "" {
		t.Fatalf("POST /api/auth/desktop/start = %d %+v", startResp.StatusCode, started)
	}
	authURL, err := url.Parse(started.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}

	// System browser hits /api/auth/login?desktop_attempt=... on the server.
	loginResp := get(t, "http://"+addr+authURL.RequestURI(), nil)
	if loginResp.StatusCode != http.StatusFound || !strings.HasPrefix(loginResp.Header.Get("Location"), idp.URL()) {
		t.Fatalf("desktop login = %d to %q", loginResp.StatusCode, loginResp.Header.Get("Location"))
	}
	backURL, err := url.Parse(idp.Approve(loginResp.Header.Get("Location"), "desktop-user"))
	if err != nil {
		t.Fatal(err)
	}
	cbResp := get(t, "http://"+addr+backURL.RequestURI(), loginResp.Cookies())
	if cbResp.StatusCode != http.StatusFound {
		t.Fatalf("callback = %d to %q, want 302", cbResp.StatusCode, cbResp.Header.Get("Location"))
	}
	for _, c := range cbResp.Cookies() {
		if c.Name == "mochy_session" {
			t.Fatalf("desktop OIDC callback must not mint a browser mochy_session cookie: %+v", c)
		}
	}
	cbLoc, err := url.Parse(cbResp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if cbLoc.Scheme != "http" || cbLoc.Host != "127.0.0.1:45123" || cbLoc.Path != "/callback" {
		t.Fatalf("callback redirect = %q, want http://127.0.0.1:45123/callback", cbResp.Header.Get("Location"))
	}
	handoff := cbLoc.Query().Get("handoff")
	if handoff == "" {
		t.Fatalf("callback redirect missing handoff: %q", cbResp.Header.Get("Location"))
	}

	// GET /api/auth/desktop/complete with query params must be rejected (405) without consuming handoff.
	completeEndpoint := "http://" + addr + "/api/auth/desktop/complete"
	queryURL := completeEndpoint + "?handoff=" + url.QueryEscape(handoff) + "&verifier=" + url.QueryEscape(verifier)
	if getResp := get(t, queryURL, nil); getResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/auth/desktop/complete = %d, want 405", getResp.StatusCode)
	}

	// POST with query params only and empty body must be rejected (400) without consuming handoff.
	qReq, err := http.NewRequest(http.MethodPost, queryURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	qReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	qResp, err := noRedirect.Do(qReq)
	if err != nil {
		t.Fatal(err)
	}
	qResp.Body.Close()
	if qResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST query-only /api/auth/desktop/complete = %d, want 400", qResp.StatusCode)
	}

	// Desktop WebView POSTs handoff + PKCE verifier in the form body for an independent session cookie.
	postComplete := func() *http.Response {
		t.Helper()
		form := url.Values{"handoff": {handoff}, "verifier": {verifier}}.Encode()
		req, err := http.NewRequest(http.MethodPost, completeEndpoint, strings.NewReader(form))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	compResp := postComplete()
	if compResp.StatusCode != http.StatusSeeOther || compResp.Header.Get("Location") != "https://app.example/chat#login-done" {
		t.Fatalf("complete = %d loc=%q, want 303 to https://app.example/chat#login-done", compResp.StatusCode, compResp.Header.Get("Location"))
	}
	var sessionCookie *http.Cookie
	for _, c := range compResp.Cookies() {
		if c.Name == "mochy_session" && c.MaxAge > 0 && c.HttpOnly && c.SameSite == http.SameSiteStrictMode {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatalf("complete response missing HttpOnly Strict mochy_session cookie: %v", compResp.Cookies())
	}

	// Replaying handoff must be rejected with 400.
	if replayResp := postComplete(); replayResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("replayed handoff = %d, want 400", replayResp.StatusCode)
	}

	// The minted desktop session cookie authenticates API calls on the server.
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/api/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(sessionCookie)
	apiResp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/models with desktop handoff cookie = %d, want 200", apiResp.StatusCode)
	}
}

// Full-stack zero-click auto-pair (POST /api/machines/pair/confirm ->
// FinalizePair -> 1 machine created) and shared CLI + Desktop identity via
// MOCHY_HOME (same MachineID, still 1 machine on server, OS lock handoff
// yields while CLI runs and takes over cleanly when CLI stops).
func TestDesktopZeroClickPairAndSharedCLILockHandoff(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}

	dir := t.TempDir()
	srv := startServer(t, "server", "sqlite:"+filepath.Join(dir, "srv-state"), filepath.Join(dir, "srv-state"), machinesConfig(t, 5)...)
	serverURL := "http://" + srv.addr()

	// 1. Zero-click auto-confirm protocol: StartPair -> POST /api/machines/pair/confirm
	// with token (or code fallback) -> PollPair -> FinalizePair.
	started, err := wsclient.StartPair(t.Context(), nil, serverURL, "e2e")
	if err != nil {
		t.Fatalf("StartPair: %v", err)
	}
	confirmPayload := map[string]any{"code": started.Resp.Code, "name": ""}
	if u, perr := url.Parse(started.Resp.VerifyURL); perr == nil {
		if tok := u.Query().Get("pair"); tok != "" {
			confirmPayload = map[string]any{"token": tok, "name": ""}
		}
	}
	srv.call(http.MethodPost, "/api/machines/pair/confirm", confirmPayload, http.StatusOK, nil)

	poll, err := wsclient.PollPair(t.Context(), nil, started)
	if err != nil || poll.Status != proto.PairConfirmed {
		t.Fatalf("PollPair = (%+v, %v), want confirmed", poll, err)
	}
	fin, err := wsclient.FinalizePair(t.Context(), nil, started)
	if err != nil || fin.MachineID == "" {
		t.Fatalf("FinalizePair = (%+v, %v)", fin, err)
	}

	countMachines := func() int {
		var out struct {
			Machines []struct {
				ID string `json:"id"`
			} `json:"machines"`
		}
		srv.call(http.MethodGet, "/api/v1/machines", nil, http.StatusOK, &out)
		return len(out.Machines)
	}
	if n := countMachines(); n != 1 {
		t.Fatalf("machines count after zero-click pair = %d, want 1", n)
	}

	// 2. Store the finalized pairing in a shared MOCHY_HOME, start real cmd/mochy,
	// then start real cmd/desktop --headless --mode=web with the same MOCHY_HOME.
	sharedHome := filepath.Join(dir, "mochy-home")
	deskState := filepath.Join(dir, "desktop-state")
	deskHome := filepath.Join(dir, "desktop-home")
	for _, d := range []string{sharedHome, deskState, deskHome} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := wsclient.CommitPairing(sharedHome, &wsclient.StoredPairing{
		Server:    serverURL,
		MachineID: fin.MachineID,
		Name:      poll.MachineName,
	}, started.Key); err != nil {
		t.Fatalf("CommitPairing: %v", err)
	}

	connCount := func() int {
		return strings.Count(srv.logs(), `msg="machine: connected" machine_id=`+fin.MachineID+" ")
	}

	cli := spawn(t, "mochy-cli", bins.mochy, "run")
	cli.cmd.Env = append(withoutEnv(os.Environ(), "HOME", "ZDOTDIR", "MOCHY_HOME"), "HOME="+deskHome, "MOCHY_HOME="+sharedHome)
	cli.begin()
	eventually(t, "cmd/mochy online", func() bool {
		return srv.online(fin.MachineID) && connCount() >= 1
	})

	// Launch Desktop with empty stateDir + shared MOCHY_HOME: it must adopt
	// fin.MachineID into shell.json and yield while cmd/mochy holds the lock.
	desk := spawn(t, "desktop-shared", bins.desktop,
		"--state-dir", deskState,
		"--headless",
		"--mode", "web",
		"--web-url", serverURL,
	)
	desk.cmd.Env = append(withoutEnv(os.Environ(), "HOME", "ZDOTDIR", "MOCHY_HOME"), "HOME="+deskHome, "MOCHY_HOME="+sharedHome)
	desk.begin()

	eventually(t, "desktop adopted CLI pairing into shell.json", func() bool {
		raw, err := os.ReadFile(filepath.Join(deskState, "shell.json"))
		if err != nil {
			return false
		}
		return strings.Contains(string(raw), fin.MachineID)
	})
	if n := countMachines(); n != 1 {
		t.Fatalf("machines count while CLI+Desktop share MOCHY_HOME = %d, want 1", n)
	}

	// Stop CLI: Desktop must acquire the OS lock and take over the same MachineID.
	cli.terminate()
	select {
	case <-cli.exited:
	case <-time.After(15 * time.Second):
		t.Fatalf("cmd/mochy did not exit\n%s", cli.logs())
	}

	eventually(t, "desktop took over machine after CLI exit", func() bool {
		return srv.online(fin.MachineID) && connCount() >= 2
	})
	if n := countMachines(); n != 1 {
		t.Fatalf("machines count after Desktop takeover = %d, want 1", n)
	}

	up := fakeoai.New(t,
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_sw", Name: "Environment", Arguments: useOnce(fin.MachineID)}}},
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_exec", Name: "exec_command", Arguments: `{"cmd":"echo handoff-$((6*7))"}`}}},
		fakeoai.Text("handoff ok"),
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_sw2", Name: "Environment", Arguments: useOnce(fin.MachineID)}}},
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_exec2", Name: "exec_command", Arguments: `{"cmd":"echo reverse-yield-$((7*6))"}`}}},
		fakeoai.Text("reverse yield ok"),
	)
	preset := srv.configure(up, "shell")
	adm := srv.newTree(preset, "run after CLI to Desktop handoff")
	es := srv.follow(adm, "").toEnd(t)
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
		t.Fatalf("run ended with %s after %s", end.Raw, types(es))
	}
	if reqs := up.Requests(); len(reqs) != 3 || !strings.Contains(string(reqs[2].Body), "handoff-42") {
		t.Fatalf("unexpected tool output after handoff: %d reqs", len(reqs))
	}

	// 3. Reverse yield: while Desktop holds the lock and is idle, starting a
	// fresh cmd/mochy with the same MOCHY_HOME must yield Desktop cleanly, take
	// over the same MachineID, and Desktop must auto-return once cmd/mochy exits.
	cli2 := spawn(t, "mochy-cli-2", bins.mochy, "run")
	cli2.cmd.Env = append(withoutEnv(os.Environ(), "HOME", "ZDOTDIR", "MOCHY_HOME"), "HOME="+deskHome, "MOCHY_HOME="+sharedHome)
	cli2.begin()
	eventually(t, "second cmd/mochy yielded idle desktop and connected", func() bool {
		return srv.online(fin.MachineID) && connCount() >= 3
	})
	if n := countMachines(); n != 1 {
		t.Fatalf("machines count after CLI yield takeover = %d, want 1", n)
	}

	adm2 := srv.newTree(preset, "run on CLI after yielding Desktop")
	es2 := srv.follow(adm2, "").toEnd(t)
	if end := es2[len(es2)-1]; end.Type != "RUN_FINISHED" {
		t.Fatalf("reverse-yield run ended with %s after %s", end.Raw, types(es2))
	}
	if reqs := up.Requests(); len(reqs) != 6 || !strings.Contains(string(reqs[5].Body), "reverse-yield-42") {
		t.Fatalf("unexpected tool output after reverse yield: %d reqs", len(reqs))
	}

	cli2.terminate()
	select {
	case <-cli2.exited:
	case <-time.After(15 * time.Second):
		t.Fatalf("second cmd/mochy did not exit\n%s", cli2.logs())
	}

	eventually(t, "desktop automatically reconnected after second CLI exited", func() bool {
		return srv.online(fin.MachineID) && connCount() >= 4
	})
	if n := countMachines(); n != 1 {
		t.Fatalf("machines count after Desktop auto-return = %d, want 1", n)
	}

	desk.terminate()
	select {
	case <-desk.exited:
		if desk.err != nil {
			t.Fatalf("desktop-shared exit error = %v\n%s", desk.err, desk.logs())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("desktop-shared did not exit cleanly\n%s", desk.logs())
	}
}
