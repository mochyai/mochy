//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// TestPreviewIsolatedOriginAndSecurityE2E verifies the full preview proxy
// security lifecycle against the real desktop binary: loopback port guard,
// initial path validation, single-use ticket exchange, isolated subdomain host
// dispatch, cookie/authorization stripping, Service-Worker blocking, Origin
// checks on POST and WebSocket, binary WebSocket subprotocol echoing, unknown
// preview host 404 isolation, and immediate revocation.
func TestPreviewIsolatedOriginAndSecurityE2E(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}

	// Local upstream app serving HTTP + raw RFC 6455 WebSocket ("binary" subprotocol).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			serveEchoWS(w, r)
			return
		}
		writeMockJSON(w, http.StatusOK, map[string]any{
			"method": r.Method,
			"path":   r.URL.Path,
			"cookie": r.Header.Get("Cookie"),
			"auth":   r.Header.Get("Authorization"),
		})
	}))
	t.Cleanup(upstream.Close)

	upURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	upPort, err := strconv.Atoi(upURL.Port())
	if err != nil {
		t.Fatal(err)
	}

	d := startDesktop(t, filepath.Join(t.TempDir(), "state"))
	deskURL, err := url.Parse(d.base)
	if err != nil {
		t.Fatal(err)
	}
	selfPort, err := strconv.Atoi(deskURL.Port())
	if err != nil {
		t.Fatal(err)
	}

	// 1. Capabilities reflect desktop preview mode and fail-closed isolation.
	var caps struct {
		PreviewMode        string `json:"preview_mode"`
		IsolationAvailable bool   `json:"isolation_available"`
		StrongIsolation    bool   `json:"strong_isolation"`
	}
	d.call(http.MethodGet, "/api/capabilities", nil, http.StatusOK, &caps)
	if caps.PreviewMode != "isolated_proxy" || caps.IsolationAvailable || caps.StrongIsolation {
		t.Fatalf("desktop capabilities = %+v, want isolated_proxy with isolation=false", caps)
	}

	// Resolve local host machine ID from /api/environment/default.
	var defEnv struct {
		HostID string `json:"host_id"`
	}
	d.call(http.MethodGet, "/api/environment/default", nil, http.StatusOK, &defEnv)
	if defEnv.HostID == "" {
		t.Fatal("desktop /api/environment/default returned empty host_id")
	}

	// 2. Self-port loopback preview and open-redirect initial_path are refused.
	code, _ := d.do(http.MethodPost, "/api/environments/previews", map[string]any{
		"target_kind": "local_host",
		"machine_id":  defEnv.HostID,
		"port":        selfPort,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("self-port preview status = %d, want 400", code)
	}
	code, _ = d.do(http.MethodPost, "/api/environments/previews", map[string]any{
		"target_kind":  "local_host",
		"machine_id":   defEnv.HostID,
		"port":         upPort,
		"initial_path": "//evil.example/steal",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("bad initial_path preview status = %d, want 400", code)
	}

	// 3. Create preview grant for local loopback app and mint single-use ticket.
	var grant struct {
		ID   string `json:"id"`
		Port uint16 `json:"port"`
	}
	d.call(http.MethodPost, "/api/environments/previews", map[string]any{
		"target_kind":  "local_host",
		"machine_id":   defEnv.HostID,
		"port":         upPort,
		"initial_path": "/hello",
		"title":        "Local App",
	}, http.StatusCreated, &grant)

	var ticket struct {
		URL string `json:"url"`
	}
	d.call(http.MethodPost, "/api/environments/previews/"+grant.ID+"/open-ticket", nil, http.StatusOK, &ticket)
	if !strings.Contains(ticket.URL, ".localhost:") || !strings.Contains(ticket.URL, "/_mochy_preview_auth") {
		t.Fatalf("unexpected open-ticket url: %q", ticket.URL)
	}

	// Custom HTTP client routing *.localhost directly to the desktop listener.
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	previewTransport := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, deskURL.Host)
		},
	}
	t.Cleanup(previewTransport.CloseIdleConnections)
	previewHTTP := &http.Client{
		Transport: previewTransport,
		Timeout:   15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 4. First ticket exchange succeeds with 303 + preview cookie + no-referrer.
	resp, err := previewHTTP.Get(ticket.URL)
	if err != nil {
		t.Fatalf("GET ticket url: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("ticket exchange status = %d, want 303", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "/hello" {
		t.Fatalf("ticket exchange Location = %q, want /hello", got)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("ticket exchange Referrer-Policy = %q, want no-referrer", got)
	}
	cookies := resp.Cookies()
	if len(cookies) == 0 {
		t.Fatal("ticket exchange set no preview cookie")
	}
	previewCookie := cookies[0]

	// 5. Replaying the exact same ticket URL fails (single-use).
	replayResp, err := previewHTTP.Get(ticket.URL)
	if err != nil {
		t.Fatalf("replay GET ticket url: %v", err)
	}
	replayResp.Body.Close()
	if replayResp.StatusCode == http.StatusSeeOther || replayResp.StatusCode == http.StatusOK {
		t.Fatalf("replayed ticket unexpectedly succeeded with %d", replayResp.StatusCode)
	}

	parsedTicket, err := url.Parse(ticket.URL)
	if err != nil {
		t.Fatal(err)
	}
	previewOrigin := parsedTicket.Scheme + "://" + parsedTicket.Host

	// 6. Authenticated GET proxies to upstream, strips Mochy cookies & Authorization,
	//    and sets framing + Vary: Service-Worker headers.
	req, err := http.NewRequest(http.MethodGet, previewOrigin+"/hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", previewCookie.Name+"="+previewCookie.Value+"; mochy_session=secret-session; app_pref=ok")
	req.Header.Set("Authorization", "Bearer top-secret-token")
	getResp, err := previewHTTP.Do(req)
	if err != nil {
		t.Fatalf("GET preview /hello: %v", err)
	}
	body, err := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET preview /hello = %d, want 200: %s", getResp.StatusCode, body)
	}
	if !strings.Contains(strings.ToLower(getResp.Header.Get("Vary")), "service-worker") {
		t.Fatalf("Vary header = %q, want Service-Worker", getResp.Header.Get("Vary"))
	}
	if got := getResp.Header.Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("Referrer-Policy = %q, want same-origin", got)
	}
	if got := getResp.Header.Get("X-Robots-Tag"); got != "noindex, nofollow" {
		t.Fatalf("X-Robots-Tag = %q, want noindex, nofollow", got)
	}
	var echoed struct {
		Method string `json:"method"`
		Path   string `json:"path"`
		Cookie string `json:"cookie"`
		Auth   string `json:"auth"`
	}
	if err := json.Unmarshal(body, &echoed); err != nil {
		t.Fatalf("decode echoed upstream response %q: %v", body, err)
	}
	if echoed.Path != "/hello" || echoed.Auth != "" {
		t.Fatalf("upstream saw %+v, want path=/hello and stripped Authorization", echoed)
	}
	if strings.Contains(echoed.Cookie, "mochy_session") || strings.Contains(echoed.Cookie, previewCookie.Name) {
		t.Fatalf("upstream Cookie leaked Mochy/preview cookie: %q", echoed.Cookie)
	}
	if !strings.Contains(echoed.Cookie, "app_pref=ok") {
		t.Fatalf("upstream Cookie dropped app cookie: %q", echoed.Cookie)
	}

	// 7. Service-Worker: script is blocked unconditionally with 403 + Vary: Service-Worker.
	swReq, err := http.NewRequest(http.MethodGet, previewOrigin+"/sw.js", nil)
	if err != nil {
		t.Fatal(err)
	}
	swReq.Header.Set("Service-Worker", "script")
	swReq.AddCookie(previewCookie)
	swResp, err := previewHTTP.Do(swReq)
	if err != nil {
		t.Fatal(err)
	}
	swResp.Body.Close()
	if swResp.StatusCode != http.StatusForbidden {
		t.Fatalf("Service-Worker: script status = %d, want 403", swResp.StatusCode)
	}
	if !strings.Contains(strings.ToLower(swResp.Header.Get("Vary")), "service-worker") {
		t.Fatalf("Service-Worker 403 Vary = %q, want Service-Worker", swResp.Header.Get("Vary"))
	}

	// 8. State-changing POST enforces exact Origin match.
	badPost, err := http.NewRequest(http.MethodPost, previewOrigin+"/mutate", nil)
	if err != nil {
		t.Fatal(err)
	}
	badPost.AddCookie(previewCookie)
	badPost.Header.Set("Origin", "https://evil.example")
	badPostResp, err := previewHTTP.Do(badPost)
	if err != nil {
		t.Fatal(err)
	}
	badPostResp.Body.Close()
	if badPostResp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST with wrong Origin = %d, want 403", badPostResp.StatusCode)
	}

	goodPost, err := http.NewRequest(http.MethodPost, previewOrigin+"/mutate", nil)
	if err != nil {
		t.Fatal(err)
	}
	goodPost.AddCookie(previewCookie)
	goodPost.Header.Set("Origin", previewOrigin)
	goodPostResp, err := previewHTTP.Do(goodPost)
	if err != nil {
		t.Fatal(err)
	}
	goodPostResp.Body.Close()
	if goodPostResp.StatusCode != http.StatusOK {
		t.Fatalf("POST with matching Origin = %d, want 200", goodPostResp.StatusCode)
	}

	// 9. WebSocket enforces Origin and proxies binary subprotocol frames.
	badStatus, _, err := dialRawWS(deskURL.Host, parsedTicket.Host, "/ws", "https://evil.example", previewCookie.Name+"="+previewCookie.Value, "binary", nil)
	if err != nil {
		t.Fatalf("bad-origin WS handshake: %v", err)
	}
	if badStatus != http.StatusForbidden {
		t.Fatalf("WebSocket with wrong Origin status = %d, want 403", badStatus)
	}

	goodStatus, echoedWS, err := dialRawWS(deskURL.Host, parsedTicket.Host, "/ws", previewOrigin, previewCookie.Name+"="+previewCookie.Value, "binary", []byte("ping-bin"))
	if err != nil {
		t.Fatalf("matching-origin WS failed: %v", err)
	}
	if goodStatus != http.StatusSwitchingProtocols || string(echoedWS) != "echo:ping-bin" {
		t.Fatalf("WebSocket result = (%d, %q), want (101, echo:ping-bin)", goodStatus, echoedWS)
	}

	// 10. Unknown preview subdomain NEVER falls through to main Mochy /api/health.
	unknownReq, err := http.NewRequest(http.MethodGet, "http://nonexistent-preview.localhost:"+deskURL.Port()+"/api/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	unknownResp, err := previewHTTP.Do(unknownReq)
	if err != nil {
		t.Fatal(err)
	}
	unknownResp.Body.Close()
	if unknownResp.StatusCode == http.StatusOK {
		t.Fatalf("unknown preview host fell through to /api/health with 200")
	}

	// 11. Revoking the preview immediately rejects subsequent requests on that origin.
	d.call(http.MethodDelete, "/api/environments/previews/"+grant.ID, nil, http.StatusNoContent, nil)
	revReq, err := http.NewRequest(http.MethodGet, previewOrigin+"/hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	revReq.AddCookie(previewCookie)
	revResp, err := previewHTTP.Do(revReq)
	if err != nil {
		t.Fatal(err)
	}
	revResp.Body.Close()
	if revResp.StatusCode == http.StatusOK {
		t.Fatalf("revoked preview still returned 200")
	}
}

// TestE2BSandboxAndIsolatedBoundaryE2E verifies:
//   - No-sandbox server fails closed on isolated tree creation while preserving
//     preset env_policy round-trip.
//   - cmd/server --sandbox=e2b against an in-process E2B+envd mock reports
//     accurate /api/capabilities (e2b, strong isolation, profiles, tiers).
//   - A locked (isolated) branch keeps its lock when the owner mounts a paired
//     machine by hand (204; agent-initiated mounts of unmounted machines are
//     refused by BranchEnv.ApplyApproval, covered in internal/environment/domain),
//     and isolated presets refuse admission on
//     existing personal branches (400).
//   - Environment HTTP lifecycle (create -> list -> sleep -> wake -> delete)
//     drives E2B pause, connect, and delete end to end.
func TestE2BSandboxAndIsolatedBoundaryE2E(t *testing.T) {
	t.Parallel()

	// Part A: No-sandbox server fails closed when an isolated session invokes
	// environment tools and refuses machine mounts while preserving preset
	// env_policy round-trip.
	upNone := fakeoai.New(t,
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{
			ID: "call_iso_none", Name: "exec_command", Arguments: `{"cmd":"echo should-never-run"}`,
		}}},
		fakeoai.Text("blocked"),
	)
	noneSrv := startServer(t, "no-sandbox", sqliteEngine.dsn(t), filepath.Join(t.TempDir(), "state"), append([]string{"--sandbox=none"}, machinesConfig(t, 120)...)...)
	var noneCaps struct {
		Sandboxes          []string `json:"sandboxes"`
		IsolationAvailable bool     `json:"isolation_available"`
		StrongIsolation    bool     `json:"strong_isolation"`
	}
	noneSrv.call(http.MethodGet, "/api/capabilities", nil, http.StatusOK, &noneCaps)
	if noneCaps.IsolationAvailable || noneCaps.StrongIsolation || len(noneCaps.Sandboxes) != 0 {
		t.Fatalf("no-sandbox capabilities = %+v, want empty sandboxes and isolation=false", noneCaps)
	}

	// Preset env_policy round-trips on GET /api/agents/{id}.
	basePreset := noneSrv.configureAt(upNone, "base-none", "shell")
	var baseAgent struct {
		Spec struct {
			Model string `json:"model"`
		} `json:"spec"`
	}
	noneSrv.call(http.MethodGet, "/api/agents/"+basePreset, nil, http.StatusOK, &baseAgent)
	noneSrv.call(http.MethodPost, "/api/agents", map[string]any{
		"id": "iso-none",
		"spec": map[string]any{
			"name":         "Isolated None",
			"instructions": "Untrusted analysis.",
			"model":        baseAgent.Spec.Model,
			"mode":         "agent",
			"tool_groups":  []string{"shell"},
			"skills":       []string{},
			"env_policy":   "isolated",
		},
	}, http.StatusCreated, nil)
	var gotIsoAgent struct {
		Spec struct {
			EnvPolicy string `json:"env_policy"`
		} `json:"spec"`
	}
	noneSrv.call(http.MethodGet, "/api/agents/iso-none", nil, http.StatusOK, &gotIsoAgent)
	if gotIsoAgent.Spec.EnvPolicy != "isolated" {
		t.Fatalf("preset env_policy round-trip = %q, want isolated", gotIsoAgent.Spec.EnvPolicy)
	}

	// Isolated tree without a sandbox fails closed on execution (RUN_ERROR,
	// never running host commands) and refuses machine mounts (403).
	var noneIsoAdm admission
	isoReq := message("iso-none", "try exec without sandbox")
	isoReq["env_policy"] = "isolated"
	noneSrv.call(http.MethodPost, "/api/trees", isoReq, http.StatusAccepted, &noneIsoAdm)
	events := noneSrv.follow(noneIsoAdm, "").toEnd(t)
	if len(events) == 0 || events[len(events)-1].Type != "RUN_ERROR" {
		t.Fatalf("expected terminal RUN_ERROR for isolated run without sandbox, got %+v", events)
	}
	if !strings.Contains(noneSrv.logs(), "isolated conversation requires a sandbox") {
		t.Fatalf("expected fail-closed sandbox refusal in server logs, got:\n%s", noneSrv.logs())
	}
	if got := len(upNone.Requests()); got != 1 {
		t.Fatalf("expected exactly 1 upstream request (tool never ran on host), got %d", got)
	}
	mountByHandOnLockedBranch(t, noneSrv, noneIsoAdm.Branch)

	// Part B: cmd/server --sandbox=e2b against mock E2B+envd.
	mock := newE2BMock(t)
	up := fakeoai.New(t, fakeoai.Text("isolated reply"), fakeoai.Text("personal reply"))
	srv := startServer(t, "e2b", sqliteEngine.dsn(t), filepath.Join(t.TempDir(), "state"),
		"--sandbox=e2b", "--deploy-config", mock.deployConfigFile(t, machinesYAML))

	var caps struct {
		Sandboxes          []string `json:"sandboxes"`
		SandboxProfiles    []string `json:"sandbox_profiles"`
		SandboxTiers       []string `json:"sandbox_tiers"`
		IsolationAvailable bool     `json:"isolation_available"`
		StrongIsolation    bool     `json:"strong_isolation"`
	}
	srv.call(http.MethodGet, "/api/capabilities", nil, http.StatusOK, &caps)
	if !caps.IsolationAvailable || !caps.StrongIsolation {
		t.Fatalf("e2b capabilities = %+v, want isolation_available=true and strong_isolation=true", caps)
	}
	if len(caps.Sandboxes) != 1 || caps.Sandboxes[0] != "e2b" {
		t.Fatalf("e2b capabilities sandboxes = %v, want [e2b]", caps.Sandboxes)
	}
	if len(caps.SandboxProfiles) != 2 || caps.SandboxProfiles[0] != "default" || caps.SandboxProfiles[1] != "heavy" {
		t.Fatalf("e2b capabilities sandbox_profiles = %v, want [default heavy]", caps.SandboxProfiles)
	}
	if len(caps.SandboxTiers) != 1 || caps.SandboxTiers[0] != "standard" {
		t.Fatalf("e2b capabilities sandbox_tiers = %v, want [standard]", caps.SandboxTiers)
	}

	personalPreset := srv.configureAt(up, "personal-e2b")
	var personalAgent struct {
		Spec struct {
			Model string `json:"model"`
		} `json:"spec"`
	}
	srv.call(http.MethodGet, "/api/agents/"+personalPreset, nil, http.StatusOK, &personalAgent)
	srv.call(http.MethodPost, "/api/agents", map[string]any{
		"id": "isolated-e2b",
		"spec": map[string]any{
			"name":         "Isolated E2B",
			"instructions": "Run safely.",
			"model":        personalAgent.Spec.Model,
			"mode":         "chat",
			"tool_groups":  []string{},
			"skills":       []string{},
			"env_policy":   "isolated",
		},
	}, http.StatusCreated, nil)

	// Isolated tree succeeds; the owner's manual mount is still allowed.
	var isoAdm admission
	isoTreeBody := message("isolated-e2b", "hello isolated")
	isoTreeBody["env_policy"] = "isolated"
	srv.call(http.MethodPost, "/api/trees", isoTreeBody, http.StatusAccepted, &isoAdm)
	srv.checkCompleted(isoAdm, srv.follow(isoAdm, "").toEnd(t), "isolated reply")
	mountByHandOnLockedBranch(t, srv, isoAdm.Branch)

	// Personal tree refuses follow-up message using isolated preset (400).
	persAdm := srv.newTree(personalPreset, "hello personal")
	srv.checkCompleted(persAdm, srv.follow(persAdm, "").toEnd(t), "personal reply")
	code, body := srv.do(http.MethodPost, "/api/branches/"+persAdm.Branch+"/messages", message("isolated-e2b", "try mismatch"))
	if code != http.StatusBadRequest {
		t.Fatalf("isolated preset on personal branch status = %d, want 400: %s", code, body)
	}

	// Environment lifecycle over HTTP: create -> list -> sleep -> wake -> delete.
	var created struct {
		ID      string `json:"id"`
		WorldID string `json:"world_id"`
		Trust   string `json:"trust"`
		State   string `json:"state"`
	}
	srv.call(http.MethodPost, "/api/environments", map[string]any{
		"trust":      "isolated",
		"persistent": false,
		"profile":    "default",
	}, http.StatusCreated, &created)
	if created.WorldID == "" || created.Trust != "isolated" || created.State != "running" {
		t.Fatalf("created environment = %+v, want isolated running world", created)
	}
	if st, ok := mock.stateOf(created.ID); !ok || st != "running" {
		t.Fatalf("mock E2B sandbox %q state = (%q, %v), want running", created.ID, st, ok)
	}

	var listed []struct {
		WorldID string `json:"world_id"`
		Trust   string `json:"trust"`
		State   string `json:"state"`
	}
	srv.call(http.MethodGet, "/api/environments", nil, http.StatusOK, &listed)
	found := false
	for _, e := range listed {
		if e.WorldID == created.WorldID && e.Trust == "isolated" && e.State == "running" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("GET /api/environments = %+v, missing created world %q", listed, created.WorldID)
	}

	// Sleep -> pauses E2B sandbox.
	var slept struct {
		State string `json:"state"`
	}
	srv.call(http.MethodPost, "/api/environments/"+created.WorldID+"/sleep", nil, http.StatusOK, &slept)
	if slept.State != "paused" {
		t.Fatalf("after sleep state = %q, want paused", slept.State)
	}
	if st, ok := mock.stateOf(created.ID); !ok || st != "paused" {
		t.Fatalf("mock E2B sandbox %q after sleep = (%q, %v), want paused", created.ID, st, ok)
	}

	// Wake -> connects/resumes E2B sandbox.
	var woken struct {
		State string `json:"state"`
	}
	srv.call(http.MethodPost, "/api/environments/"+created.WorldID+"/wake", nil, http.StatusOK, &woken)
	if woken.State != "running" {
		t.Fatalf("after wake state = %q, want running", woken.State)
	}
	if st, ok := mock.stateOf(created.ID); !ok || st != "running" {
		t.Fatalf("mock E2B sandbox %q after wake = (%q, %v), want running", created.ID, st, ok)
	}

	// Delete destroys E2B sandbox cleanly.
	srv.call(http.MethodDelete, "/api/environments/"+created.WorldID+"?confirm=true", nil, http.StatusNoContent, nil)
	if _, ok := mock.stateOf(created.ID); ok {
		t.Fatalf("mock E2B sandbox %q still exists after DELETE", created.ID)
	}
}

// machinesYAML enables paired machines next to another deploy-config section.
const machinesYAML = `server:
  base_url: "http://127.0.0.1"
machines:
  enabled: true
  allow_unauthenticated_loopback: true
  pending_grace_seconds: 120
`

// mountByHandOnLockedBranch pairs a computer and mounts it on a locked
// branch by hand: the owner's own mount is consent itself, so it is accepted,
// shows in the branch environment, and leaves the lock and the focus alone.
func mountByHandOnLockedBranch(t *testing.T, s *proc, branch string) {
	t.Helper()
	pc := pairComputer(t, s)
	code, body := s.do(http.MethodPost, "/api/branches/"+branch+"/environment/mounts", map[string]any{"machine_id": pc.id})
	if code != http.StatusNoContent {
		t.Fatalf("manual mount on locked branch status = %d, want 204: %s", code, body)
	}
	var env struct {
		EnvLocked bool   `json:"env_locked"`
		Trust     string `json:"trust"`
		Focus     struct {
			Kind string `json:"kind"`
		} `json:"focus"`
		Mounts []struct {
			MachineID string `json:"machine_id"`
		} `json:"mounts"`
	}
	s.call(http.MethodGet, "/api/branches/"+branch+"/environment", nil, http.StatusOK, &env)
	if !env.EnvLocked || env.Trust != "isolated" || len(env.Mounts) != 1 || env.Mounts[0].MachineID != pc.id {
		t.Fatalf("branch environment after manual mount = %+v, want locked, isolated, mounting %s", env, pc.id)
	}
	if env.Focus.Kind == "machine" {
		t.Fatalf("manual mount moved the focus onto the machine: %+v", env)
	}
}

func wsAcceptKey(key string) string {
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h[:])
}

func serveEchoWS(w http.ResponseWriter, r *http.Request) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "no hijack", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	accept := wsAcceptKey(strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key")))
	proto := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Protocol"))
	resp := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n"
	if proto != "" {
		resp += "Sec-WebSocket-Protocol: " + proto + "\r\n"
	}
	resp += "\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}
	var hdr [2]byte
	if _, err := io.ReadFull(rw, hdr[:]); err != nil {
		return
	}
	masked := hdr[1]&0x80 != 0
	n := int(hdr[1] & 0x7f)
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(rw, mask[:]); err != nil {
			return
		}
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(rw, payload); err != nil {
		return
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	reply := append([]byte("echo:"), payload...)
	out := append([]byte{hdr[0], byte(len(reply))}, reply...)
	_, _ = rw.Write(out)
	_ = rw.Flush()
}

func dialRawWS(addr, host, path, origin, cookie, subproto string, payload []byte) (int, []byte, error) {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return 0, nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	req := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nOrigin: %s\r\nCookie: %s\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: %s\r\n\r\n",
		path, host, origin, cookie, key, subproto,
	)
	if _, err := conn.Write([]byte(req)); err != nil {
		return 0, nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return 0, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body.Close()
		return resp.StatusCode, nil, nil
	}
	if gotProto := resp.Header.Get("Sec-WebSocket-Protocol"); gotProto != subproto {
		return resp.StatusCode, nil, fmt.Errorf("subprotocol = %q, want %q", gotProto, subproto)
	}
	// Send masked binary frame (opcode 0x02, FIN=1).
	mask := [4]byte{0x12, 0x34, 0x56, 0x78}
	frame := make([]byte, 0, 2+4+len(payload))
	frame = append(frame, 0x82, 0x80|byte(len(payload)))
	frame = append(frame, mask[:]...)
	for i, b := range payload {
		frame = append(frame, b^mask[i%4])
	}
	if _, err := conn.Write(frame); err != nil {
		return resp.StatusCode, nil, err
	}
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return resp.StatusCode, nil, err
	}
	if hdr[0] != 0x82 {
		return resp.StatusCode, nil, fmt.Errorf("opcode byte = 0x%x, want 0x82 (binary)", hdr[0])
	}
	n := int(hdr[1] & 0x7f)
	out := make([]byte, n)
	if _, err := io.ReadFull(br, out); err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, out, nil
}
