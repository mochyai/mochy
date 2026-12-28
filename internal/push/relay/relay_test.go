package relay_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/push/apns"
	pushapp "github.com/mochyai/mochy/internal/push/app"
	"github.com/mochyai/mochy/internal/push/domain"
	"github.com/mochyai/mochy/internal/push/relay"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func generateTestP256PEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

type memStore struct {
	mu         sync.Mutex
	devices    map[string]domain.DeviceRegistration
	activities map[string]domain.BranchActivityRegistration
}

func newMemStore() *memStore {
	return &memStore{
		devices:    map[string]domain.DeviceRegistration{},
		activities: map[string]domain.BranchActivityRegistration{},
	}
}

func (m *memStore) devKey(o kernel.OwnerID, d domain.DeviceID) string {
	return string(o) + ":" + string(d)
}

func (m *memStore) actKey(o kernel.OwnerID, b kernel.BranchID, d domain.DeviceID) string {
	return string(o) + ":" + string(b) + ":" + string(d)
}

func (m *memStore) UpsertDevice(_ context.Context, reg domain.DeviceRegistration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.devices[m.devKey(reg.Owner, reg.DeviceID)] = reg
	return nil
}

func (m *memStore) DeleteDevice(_ context.Context, owner kernel.OwnerID, deviceID domain.DeviceID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.devices, m.devKey(owner, deviceID))
	for k, a := range m.activities {
		if a.Owner == owner && a.DeviceID == deviceID {
			delete(m.activities, k)
		}
	}
	return nil
}

func (m *memStore) DeleteDeviceIfToken(_ context.Context, owner kernel.OwnerID, deviceID domain.DeviceID, token domain.DeviceToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.devKey(owner, deviceID)
	if cur, ok := m.devices[k]; ok && cur.DeviceToken == token {
		delete(m.devices, k)
	}
	return nil
}

func (m *memStore) DeleteBySession(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, d := range m.devices {
		if d.SessionID == sessionID {
			delete(m.devices, k)
		}
	}
	for k, a := range m.activities {
		if a.SessionID == sessionID {
			delete(m.activities, k)
		}
	}
	return nil
}

func (m *memStore) ListByOwner(_ context.Context, owner kernel.OwnerID) ([]domain.DeviceRegistration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.DeviceRegistration
	for _, d := range m.devices {
		if d.Owner == owner {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *memStore) UpsertBranchActivity(_ context.Context, reg domain.BranchActivityRegistration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activities[m.actKey(reg.Owner, reg.Branch, reg.DeviceID)] = reg
	return nil
}

func (m *memStore) ListBranchActivities(_ context.Context, owner kernel.OwnerID, branch kernel.BranchID) ([]domain.BranchActivityRegistration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.BranchActivityRegistration
	for _, a := range m.activities {
		if a.Owner == owner && a.Branch == branch {
			out = append(out, a)
		}
	}
	return out, nil
}

func (m *memStore) DeleteBranchActivity(_ context.Context, owner kernel.OwnerID, branch kernel.BranchID, deviceID domain.DeviceID, token domain.DeviceToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.actKey(owner, branch, deviceID)
	if cur, ok := m.activities[k]; ok && cur.ActivityToken == token {
		delete(m.activities, k)
	}
	return nil
}

func (m *memStore) HasTargetsIn(_ context.Context, _ store.Tx, owner kernel.OwnerID, branch kernel.BranchID) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.devices {
		if d.Owner == owner {
			return true, nil
		}
	}
	for _, a := range m.activities {
		if a.Owner == owner && a.Branch == branch {
			return true, nil
		}
	}
	return false, nil
}

type apnsRecord struct {
	protoMajor int
	path       string
	topic      string
	pushType   string
	body       string
}

func TestRelayEndToEndZeroContentDeliveryAndPruning(t *testing.T) {
	start := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	clk := logicalclock.New(start)

	var (
		apnsMu   sync.Mutex
		apnsCode = http.StatusOK
		apnsBody = ""
		apnsReqs []apnsRecord
	)
	apnsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		apnsMu.Lock()
		apnsReqs = append(apnsReqs, apnsRecord{
			protoMajor: r.ProtoMajor,
			path:       r.URL.Path,
			topic:      r.Header.Get("apns-topic"),
			pushType:   r.Header.Get("apns-push-type"),
			body:       string(b),
		})
		code, respBody := apnsCode, apnsBody
		apnsMu.Unlock()
		w.WriteHeader(code)
		if respBody != "" {
			_, _ = w.Write([]byte(respBody))
		}
	}))
	apnsSrv.EnableHTTP2 = true
	apnsSrv.StartTLS()
	defer apnsSrv.Close()

	apnsClient, err := apns.New(apns.Config{
		KeyID:              "KEY1234567",
		TeamID:             "TEAM123456",
		BundleID:           "ai.mochy.ios",
		PrivateKeyPEM:      kernel.NewSecret(generateTestP256PEM(t)),
		ProductionEndpoint: apnsSrv.URL,
		SandboxEndpoint:    apnsSrv.URL,
	}, clk, apnsSrv.Client())
	if err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	relayLog := slog.New(slog.NewTextHandler(&logBuf, nil))
	const bearerSecret = "relay-shared-token-9f2a"
	relayCore := relay.NewHandler(relay.ServerConfig{
		BearerToken: kernel.NewSecret(bearerSecret),
	}, apnsClient, clk, relayLog)

	var (
		wireMu    sync.Mutex
		wirePaths []string
		wireRaw   []string
	)
	relaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		wireMu.Lock()
		wirePaths = append(wirePaths, r.URL.Path)
		wireRaw = append(wireRaw, string(body))
		wireMu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(body))
		relayCore.ServeHTTP(w, r)
	}))
	defer relaySrv.Close()

	relayClient, err := relay.NewClient(relay.ClientConfig{
		EndpointURL: relaySrv.URL, // normalized to /api/push/relay
		BearerToken: kernel.NewSecret(bearerSecret),
	}, relaySrv.Client())
	if err != nil {
		t.Fatal(err)
	}

	st := newMemStore()
	svc := pushapp.New(pushapp.Deps{
		Store:  st,
		Sender: relayClient,
		Clock:  clk,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	owner := kernel.OwnerID("owner-1")
	branch := kernel.BranchID("br-42")
	devTok := domain.DeviceToken(strings.Repeat("ab", 32))
	actTok := domain.DeviceToken(strings.Repeat("cd", 32))
	if err := svc.RegisterDevice(t.Context(), owner, "sess-1", "dev-1", "ios", "production", string(devTok)); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterBranchActivity(t.Context(), owner, "sess-1", branch, "dev-1", "sandbox", string(actTok)); err != nil {
		t.Fatal(err)
	}

	// 1. Question pending: sends alert + live_activity update; secret summary never crosses relay wire.
	const secretQuestion = "Confidential Q4 acquisition terms: approve wire transfer?"
	qPayload, _ := json.Marshal(map[string]any{
		"owner":      owner,
		"branch":     branch,
		"run":        "run-1",
		"kind":       domain.KindQuestionPending,
		"summary":    secretQuestion,
		"started_at": start.Unix() - 15,
	})
	if out := svc.Deliver(t.Context(), workapp.AttemptInput{Payload: qPayload}); out.Kind != workdomain.OutcomeSucceeded {
		t.Fatalf("Deliver(question) = %+v, want succeeded", out)
	}

	wireMu.Lock()
	if len(wirePaths) != 2 || wirePaths[0] != relay.Path || wirePaths[1] != relay.Path {
		t.Fatalf("relay wire paths = %v, want 2x %s", wirePaths, relay.Path)
	}
	for i, raw := range wireRaw {
		if strings.Contains(raw, "Confidential") || strings.Contains(raw, "acquisition") || strings.Contains(raw, "title") || strings.Contains(raw, "body") || strings.Contains(raw, "status_text") {
			t.Fatalf("wire[%d] leaked conversation text or forbidden field: %s", i, raw)
		}
	}
	wireMu.Unlock()

	apnsMu.Lock()
	if len(apnsReqs) != 2 {
		t.Fatalf("apns requests = %d, want 2", len(apnsReqs))
	}
	alertReq, laReq := apnsReqs[0], apnsReqs[1]
	if alertReq.protoMajor != 2 || alertReq.pushType != "alert" || alertReq.path != "/3/device/"+string(devTok) {
		t.Fatalf("alertReq = %+v", alertReq)
	}
	if !strings.Contains(alertReq.body, `"title":"Mochy"`) || !strings.Contains(alertReq.body, `"body":"正在等待你的回复"`) {
		t.Fatalf("alertReq body = %s", alertReq.body)
	}
	if strings.Contains(alertReq.body, "Confidential") {
		t.Fatalf("alertReq leaked secret: %s", alertReq.body)
	}
	if laReq.pushType != "liveactivity" || laReq.topic != "ai.mochy.ios.push-type.liveactivity" {
		t.Fatalf("laReq = %+v", laReq)
	}
	if !strings.Contains(laReq.body, `"event":"update"`) ||
		!strings.Contains(laReq.body, `"title":"Mochy"`) ||
		!strings.Contains(laReq.body, `"phase":"waitingQuestion"`) ||
		!strings.Contains(laReq.body, `"statusText":"正在等待你的回复"`) ||
		!strings.Contains(laReq.body, `"hasPendingQuestion":true`) {
		t.Fatalf("laReq body = %s", laReq.body)
	}
	apnsReqs = nil
	apnsMu.Unlock()

	// Live activity token stays registered after update.
	if acts, _ := st.ListBranchActivities(t.Context(), owner, branch); len(acts) != 1 {
		t.Fatalf("activities after update = %d, want 1", len(acts))
	}

	// Direct client call with sensitive Title / Body / StatusText must also strip them on wire.
	const secretTitle = "Secret Project Title XYZ"
	const secretBody = "Secret Output Body ABC"
	if err := relayClient.SendAlert(t.Context(), domain.AlertMessage{
		Environment: domain.EnvProduction,
		DeviceToken: devTok,
		Title:       secretTitle,
		Body:        secretBody,
		BranchID:    branch,
		RunID:       "run-2",
		Kind:        domain.KindRunFailed,
	}); err != nil {
		t.Fatalf("SendAlert(failed): %v", err)
	}
	wireMu.Lock()
	lastWire := wireRaw[len(wireRaw)-1]
	wireMu.Unlock()
	if strings.Contains(lastWire, secretTitle) || strings.Contains(lastWire, secretBody) {
		t.Fatalf("SendAlert leaked title/body on wire: %s", lastWire)
	}
	apnsMu.Lock()
	if len(apnsReqs) != 1 || !strings.Contains(apnsReqs[0].body, `"body":"运行失败，点击查看详情"`) {
		t.Fatalf("failed alert APNs body = %+v", apnsReqs)
	}
	apnsReqs = nil
	apnsMu.Unlock()

	// 2. Run succeeded: sends alert + live_activity end, and deletes ended live activity token.
	clk.AdvanceTo(start.Add(2 * time.Minute))
	sPayload, _ := json.Marshal(map[string]any{
		"owner":      owner,
		"branch":     branch,
		"run":        "run-1",
		"kind":       domain.KindRunSucceeded,
		"summary":    "Secret summary that must not leak",
		"started_at": start.Unix() - 15,
	})
	if out := svc.Deliver(t.Context(), workapp.AttemptInput{Payload: sPayload}); out.Kind != workdomain.OutcomeSucceeded {
		t.Fatalf("Deliver(succeeded) = %+v, want succeeded", out)
	}
	apnsMu.Lock()
	if len(apnsReqs) != 2 {
		t.Fatalf("succeeded apns reqs = %d, want 2", len(apnsReqs))
	}
	if !strings.Contains(apnsReqs[0].body, `"body":"任务已完成"`) {
		t.Fatalf("succeeded alert = %s", apnsReqs[0].body)
	}
	if !strings.Contains(apnsReqs[1].body, `"event":"end"`) ||
		!strings.Contains(apnsReqs[1].body, `"phase":"succeeded"`) ||
		!strings.Contains(apnsReqs[1].body, `"statusText":"已完成"`) ||
		!strings.Contains(apnsReqs[1].body, `"hasPendingQuestion":false`) {
		t.Fatalf("succeeded live activity = %s", apnsReqs[1].body)
	}
	apnsReqs = nil
	apnsMu.Unlock()

	if acts, _ := st.ListBranchActivities(t.Context(), owner, branch); len(acts) != 0 {
		t.Fatalf("activities after end = %d, want 0", len(acts))
	}

	// 3. APNs 429 & 500 -> relay 502 -> client ErrRetryable -> service retryable outcome,
	//    and device token NEVER appears in relay logs.
	for _, code := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		apnsMu.Lock()
		apnsCode, apnsBody = code, `{"reason":"TooManyRequests"}`
		apnsMu.Unlock()

		out := svc.Deliver(t.Context(), workapp.AttemptInput{Payload: sPayload})
		if out.Kind != workdomain.OutcomeFailed || !out.Retryable {
			t.Fatalf("APNs %d -> Deliver outcome = %+v, want retryable failure", code, out)
		}
	}
	if strings.Contains(logBuf.String(), string(devTok)) || strings.Contains(logBuf.String(), string(actTok)) {
		t.Fatalf("relay logs leaked push token: %s", logBuf.String())
	}

	// 4. APNs 410 Gone -> relay 410 -> client ErrTokenInvalid -> service prunes dead token.
	apnsMu.Lock()
	apnsCode, apnsBody = http.StatusGone, `{"reason":"Unregistered"}`
	apnsMu.Unlock()

	if out := svc.Deliver(t.Context(), workapp.AttemptInput{Payload: sPayload}); out.Kind != workdomain.OutcomeSucceeded {
		t.Fatalf("Deliver(410) = %+v, want succeeded after pruning", out)
	}
	if devs, _ := st.ListByOwner(t.Context(), owner); len(devs) != 0 {
		t.Fatalf("devices after APNs 410 = %d, want 0 (pruned)", len(devs))
	}
}

type stubSender struct {
	mu       sync.Mutex
	err      error
	alerts   []domain.AlertMessage
	laPushes []domain.LiveActivityMessage
}

func (s *stubSender) SendAlert(_ context.Context, msg domain.AlertMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alerts = append(s.alerts, msg)
	return s.err
}

func (s *stubSender) SendLiveActivity(_ context.Context, msg domain.LiveActivityMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.laPushes = append(s.laPushes, msg)
	return s.err
}

func TestRelayHandlerAuthRateLimitAndStrictValidation(t *testing.T) {
	start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	clk := logicalclock.New(start)
	sender := &stubSender{}
	h := relay.NewHandler(relay.ServerConfig{
		BearerToken:   kernel.NewSecret("top-secret-bearer"),
		RatePerMinute: 2,
	}, sender, clk, slog.New(slog.NewTextHandler(io.Discard, nil)))

	validTok := strings.Repeat("12", 32)
	validAlert, _ := json.Marshal(relay.WakeRequest{
		Type:        relay.TypeAlert,
		Environment: "production",
		Token:       validTok,
		BranchID:    "br-1",
		RunID:       "run-1",
		Kind:        string(domain.KindRunSucceeded),
	})

	doReq := func(ip, auth, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, relay.Path, strings.NewReader(body))
		req.RemoteAddr = ip + ":43210"
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Non-POST rejected with 405.
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, relay.Path, nil))
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d, want 405", getRec.Code)
	}

	// Missing / wrong bearer token -> 401.
	if rec := doReq("198.51.100.1", "", string(validAlert)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth = %d, want 401", rec.Code)
	}
	if rec := doReq("198.51.100.1", "Bearer wrong", string(validAlert)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong auth = %d, want 401", rec.Code)
	}

	// Window budget exhausted for 198.51.100.1 -> 429; advancing clock resets window.
	if rec := doReq("198.51.100.1", "Bearer top-secret-bearer", string(validAlert)); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd req in window (limit=2) = %d, want 429", rec.Code)
	}
	clk.AdvanceTo(start.Add(time.Minute))
	if rec := doReq("198.51.100.1", "Bearer top-secret-bearer", string(validAlert)); rec.Code != http.StatusNoContent {
		t.Fatalf("after window reset = %d %s, want 204", rec.Code, rec.Body.String())
	}

	// Strict JSON and validation rejections -> 400 (or 413 for >4 KiB).
	badCases := map[string]struct {
		body     string
		wantCode int
	}{
		"unknown title field": {
			body:     `{"type":"alert","environment":"production","token":"` + validTok + `","branch_id":"br-1","kind":"run_succeeded","title":"smuggled"}`,
			wantCode: http.StatusBadRequest,
		},
		"unknown body field": {
			body:     `{"type":"alert","environment":"production","token":"` + validTok + `","branch_id":"br-1","kind":"run_succeeded","body":"smuggled"}`,
			wantCode: http.StatusBadRequest,
		},
		"trailing json": {
			body:     string(validAlert) + `{"extra":1}`,
			wantCode: http.StatusBadRequest,
		},
		"whitespace in branch_id": {
			body:     `{"type":"alert","environment":"production","token":"` + validTok + `","branch_id":"secret message","kind":"run_succeeded"}`,
			wantCode: http.StatusBadRequest,
		},
		"non-ascii in branch_id": {
			body:     `{"type":"alert","environment":"production","token":"` + validTok + `","branch_id":"分支","kind":"run_succeeded"}`,
			wantCode: http.StatusBadRequest,
		},
		"branch_id too long": {
			body:     `{"type":"alert","environment":"production","token":"` + validTok + `","branch_id":"` + strings.Repeat("a", 129) + `","kind":"run_succeeded"}`,
			wantCode: http.StatusBadRequest,
		},
		"alert with live_activity phase": {
			body:     `{"type":"alert","environment":"production","token":"` + validTok + `","branch_id":"br-1","kind":"run_succeeded","phase":"succeeded"}`,
			wantCode: http.StatusBadRequest,
		},
		"live_activity with alert kind": {
			body:     `{"type":"live_activity","environment":"production","token":"` + validTok + `","branch_id":"br-1","kind":"run_succeeded","phase":"succeeded","event":"end"}`,
			wantCode: http.StatusBadRequest,
		},
		"live_activity invalid event": {
			body:     `{"type":"live_activity","environment":"production","token":"` + validTok + `","branch_id":"br-1","phase":"failed","event":"start"}`,
			wantCode: http.StatusBadRequest,
		},
		"unknown wake type": {
			body:     `{"type":"silent","environment":"production","token":"` + validTok + `","branch_id":"br-1"}`,
			wantCode: http.StatusBadRequest,
		},
		"oversized body": {
			body:     `{"type":"alert","branch_id":"` + strings.Repeat("x", 5000) + `"}`,
			wantCode: http.StatusRequestEntityTooLarge,
		},
	}

	idx := 2
	for name, tc := range badCases {
		ip := "198.51.100." + string(rune('0'+idx%10)) + string(rune('0'+(idx/10)%10))
		idx++
		if rec := doReq(ip, "Bearer top-secret-bearer", tc.body); rec.Code != tc.wantCode {
			t.Errorf("%s: status = %d %s, want %d", name, rec.Code, rec.Body.String(), tc.wantCode)
		}
	}

	// Failed Live Activity copy check.
	laFailed, _ := json.Marshal(relay.WakeRequest{
		Type:        relay.TypeLiveActivity,
		Environment: "production",
		Token:       validTok,
		BranchID:    "br-9",
		Phase:       string(domain.PhaseFailed),
		Event:       "end",
		StartedAt:   start.Unix(),
		UpdatedAt:   start.Unix() + 10,
	})
	if rec := doReq("203.0.113.5", "Bearer top-secret-bearer", string(laFailed)); rec.Code != http.StatusNoContent {
		t.Fatalf("failed live_activity = %d %s, want 204", rec.Code, rec.Body.String())
	}
	sender.mu.Lock()
	if len(sender.laPushes) != 1 || sender.laPushes[0].StatusText != "运行失败" || sender.laPushes[0].Title != "Mochy" || sender.laPushes[0].HasPendingQuestion {
		t.Fatalf("laPushes = %+v", sender.laPushes)
	}
	sender.mu.Unlock()
}

func TestClientConfigValidationAndPathNormalization(t *testing.T) {
	validURLs := []string{
		"https://relay.example.com",
		"https://relay.example.com/",
		"https://relay.example.com/custom/wake",
		"http://127.0.0.1:52538",
		"http://localhost:52538/api/push/relay",
		"http://[::1]:52538/",
	}
	for _, u := range validURLs {
		if err := relay.CheckClientConfig(relay.ClientConfig{EndpointURL: u}); err != nil {
			t.Errorf("CheckClientConfig(%q) = %v, want nil", u, err)
		}
	}

	invalidCfgs := map[string]relay.ClientConfig{
		"empty":                {EndpointURL: ""},
		"non-loopback http":    {EndpointURL: "http://relay.example.com/api/push/relay"},
		"private non-loopback": {EndpointURL: "http://10.0.0.5:8080/api/push/relay"},
		"ftp scheme":           {EndpointURL: "ftp://relay.example.com/api/push/relay"},
		"missing host":         {EndpointURL: "https:///api/push/relay"},
		"userinfo":             {EndpointURL: "https://user:pass@relay.example.com/api/push/relay"},
		"negative timeout":     {EndpointURL: "https://relay.example.com", Timeout: -time.Second},
	}
	for name, cfg := range invalidCfgs {
		if err := relay.CheckClientConfig(cfg); !errors.Is(err, relay.ErrConfig) {
			t.Errorf("%s: CheckClientConfig = %v, want ErrConfig", name, err)
		}
	}

	// Custom path is sent verbatim; root path normalizes to /api/push/relay.
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	for _, tc := range []struct {
		suffix string
		want   string
	}{
		{"", relay.Path},
		{"/", relay.Path},
		{"/custom/wake", "/custom/wake"},
	} {
		c, err := relay.NewClient(relay.ClientConfig{EndpointURL: srv.URL + tc.suffix}, srv.Client())
		if err != nil {
			t.Fatalf("NewClient(%q): %v", tc.suffix, err)
		}
		if err := c.SendAlert(t.Context(), domain.AlertMessage{
			Environment: domain.EnvProduction,
			DeviceToken: domain.DeviceToken(strings.Repeat("aa", 32)),
			BranchID:    "br-1",
			Kind:        domain.KindRunSucceeded,
		}); err != nil {
			t.Fatalf("SendAlert(%q): %v", tc.suffix, err)
		}
		if got := gotPaths[len(gotPaths)-1]; got != tc.want {
			t.Errorf("suffix %q posted to %q, want %q", tc.suffix, got, tc.want)
		}
	}
}
