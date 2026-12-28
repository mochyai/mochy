package apns_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/push/apns"
	"github.com/mochyai/mochy/internal/push/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func generateTestP256PEM(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return key, string(block)
}

func verifyES256JWT(t *testing.T, pub *ecdsa.PublicKey, authHeader, wantKid, wantTeam string) int64 {
	t.Helper()
	tok, ok := strings.CutPrefix(authHeader, "bearer ")
	if !ok {
		t.Fatalf("Authorization = %q, want bearer prefix", authHeader)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt parts = %d, want 3", len(parts))
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "ES256" || hdr.Kid != wantKid {
		t.Fatalf("jwt header = %+v, err=%v", hdr, err)
	}
	clmBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var clm struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}
	if err := json.Unmarshal(clmBytes, &clm); err != nil || clm.Iss != wantTeam {
		t.Fatalf("jwt claims = %+v, err=%v", clm, err)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != 64 {
		t.Fatalf("jwt sig len = %d, err=%v", len(sigBytes), err)
	}
	r := new(big.Int).SetBytes(sigBytes[:32])
	s := new(big.Int).SetBytes(sigBytes[32:])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, sum[:], r, s) {
		t.Fatal("ES256 signature verification failed")
	}
	return clm.Iat
}

func TestAPNSClientHTTP2JWTCachingAndStatusMapping(t *testing.T) {
	key, pemKey := generateTestP256PEM(t)
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clk := logicalclock.New(start)

	var (
		mu       sync.Mutex
		nextCode = http.StatusOK
		nextBody = ""
		lastReq  struct {
			protoMajor int
			path       string
			auth       string
			topic      string
			pushType   string
			body       string
		}
	)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		lastReq.protoMajor = r.ProtoMajor
		lastReq.path = r.URL.Path
		lastReq.auth = r.Header.Get("Authorization")
		lastReq.topic = r.Header.Get("apns-topic")
		lastReq.pushType = r.Header.Get("apns-push-type")
		lastReq.body = string(b)
		code, respBody := nextCode, nextBody
		mu.Unlock()
		w.WriteHeader(code)
		if respBody != "" {
			_, _ = w.Write([]byte(respBody))
		}
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	client, err := apns.New(apns.Config{
		KeyID:              "KEY1234567",
		TeamID:             "TEAM123456",
		BundleID:           "ai.mochy.ios",
		PrivateKeyPEM:      kernel.NewSecret(pemKey),
		ProductionEndpoint: srv.URL,
		SandboxEndpoint:    srv.URL,
	}, clk, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	devTok := domain.DeviceToken(strings.Repeat("ab", 32))
	if err := client.SendAlert(t.Context(), domain.AlertMessage{
		Environment: domain.EnvProduction,
		DeviceToken: devTok,
		Title:       "Chat Title",
		Body:        "Response completed",
		BranchID:    "br-1",
		RunID:       "run-1",
		Kind:        domain.KindRunSucceeded,
	}); err != nil {
		t.Fatalf("SendAlert: %v", err)
	}

	mu.Lock()
	if lastReq.protoMajor != 2 {
		t.Errorf("HTTP proto major = %d, want 2 (HTTP/2)", lastReq.protoMajor)
	}
	if lastReq.path != "/3/device/"+string(devTok) || lastReq.topic != "ai.mochy.ios" || lastReq.pushType != "alert" {
		t.Errorf("alert request = %+v", lastReq)
	}
	if !strings.Contains(lastReq.body, `"branch_id":"br-1"`) || !strings.Contains(lastReq.body, `"title":"Chat Title"`) {
		t.Errorf("alert payload = %s", lastReq.body)
	}
	firstAuth := lastReq.auth
	mu.Unlock()

	firstIat := verifyES256JWT(t, &key.PublicKey, firstAuth, "KEY1234567", "TEAM123456")
	if firstIat != start.Unix() {
		t.Fatalf("iat = %d, want %d", firstIat, start.Unix())
	}

	// Within 45 minutes, cached JWT is reused for Live Activity pushes.
	clk.AdvanceTo(start.Add(30 * time.Minute))
	actTok := domain.DeviceToken(strings.Repeat("cd", 32))
	if err := client.SendLiveActivity(t.Context(), domain.LiveActivityMessage{
		Environment:        domain.EnvSandbox,
		ActivityToken:      actTok,
		BranchID:           "br-1",
		Title:              "Chat Title",
		Phase:              domain.PhaseSucceeded,
		StatusText:         "已完成",
		StartedAt:          start.Unix(),
		UpdatedAt:          clk.Now().Unix(),
		HasPendingQuestion: false,
		Event:              "end",
		Timestamp:          clk.Now().Unix(),
	}); err != nil {
		t.Fatalf("SendLiveActivity: %v", err)
	}

	mu.Lock()
	if lastReq.auth != firstAuth {
		t.Fatal("expected cached JWT within 45m window")
	}
	if lastReq.topic != "ai.mochy.ios.push-type.liveactivity" || lastReq.pushType != "liveactivity" {
		t.Errorf("liveactivity headers = %+v", lastReq)
	}
	if !strings.Contains(lastReq.body, `"event":"end"`) {
		t.Errorf("liveactivity payload = %s", lastReq.body)
	}
	mu.Unlock()

	// After 45 minutes, JWT refreshes.
	clk.AdvanceTo(start.Add(46 * time.Minute))
	if err := client.SendAlert(t.Context(), domain.AlertMessage{
		Environment: domain.EnvProduction, DeviceToken: devTok, Title: "T", Body: "B",
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	refreshedAuth := lastReq.auth
	mu.Unlock()
	if refreshedAuth == firstAuth {
		t.Fatal("JWT did not refresh after 45 minutes")
	}
	if iat := verifyES256JWT(t, &key.PublicKey, refreshedAuth, "KEY1234567", "TEAM123456"); iat != start.Add(46*time.Minute).Unix() {
		t.Fatalf("refreshed iat = %d", iat)
	}

	// 410 Gone -> ErrTokenInvalid.
	mu.Lock()
	nextCode, nextBody = http.StatusGone, `{"reason":"Unregistered"}`
	mu.Unlock()
	if err := client.SendAlert(t.Context(), domain.AlertMessage{Environment: domain.EnvProduction, DeviceToken: devTok}); !errors.Is(err, domain.ErrTokenInvalid) {
		t.Fatalf("410 err = %v, want ErrTokenInvalid", err)
	}

	// 400 BadDeviceToken -> ErrTokenInvalid.
	mu.Lock()
	nextCode, nextBody = http.StatusBadRequest, `{"reason":"BadDeviceToken"}`
	mu.Unlock()
	if err := client.SendAlert(t.Context(), domain.AlertMessage{Environment: domain.EnvProduction, DeviceToken: devTok}); !errors.Is(err, domain.ErrTokenInvalid) {
		t.Fatalf("BadDeviceToken err = %v, want ErrTokenInvalid", err)
	}

	// 429 and 503 -> ErrRetryable.
	for _, code := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		mu.Lock()
		nextCode, nextBody = code, `{"reason":"TooManyRequests"}`
		mu.Unlock()
		if err := client.SendAlert(t.Context(), domain.AlertMessage{Environment: domain.EnvProduction, DeviceToken: devTok}); !errors.Is(err, domain.ErrRetryable) {
			t.Fatalf("%d err = %v, want ErrRetryable", code, err)
		}
	}
}

func TestAPNSClientExpiredProviderTokenInvalidatesAndRetries(t *testing.T) {
	key, pemKey := generateTestP256PEM(t)
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clk := logicalclock.New(start)

	var (
		mu       sync.Mutex
		nextCode = http.StatusOK
		nextBody = ""
		auths    []string
	)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		code, body := nextCode, nextBody
		mu.Unlock()
		w.WriteHeader(code)
		if body != "" {
			_, _ = w.Write([]byte(body))
		}
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	client, err := apns.New(apns.Config{
		KeyID:              "KEY1234567",
		TeamID:             "TEAM123456",
		BundleID:           "ai.mochy.ios",
		PrivateKeyPEM:      kernel.NewSecret(pemKey),
		ProductionEndpoint: srv.URL,
		SandboxEndpoint:    srv.URL,
	}, clk, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	devTok := domain.DeviceToken(strings.Repeat("ab", 32))
	msg := domain.AlertMessage{
		Environment: domain.EnvProduction,
		DeviceToken: devTok,
		Title:       "Alert",
		Body:        "Body",
	}

	// Prime the cached provider JWT at t=0.
	if err := client.SendAlert(t.Context(), msg); err != nil {
		t.Fatalf("initial SendAlert: %v", err)
	}

	// Still well inside the 45-minute cache window, APNs rejects the cached JWT with 403 ExpiredProviderToken.
	clk.AdvanceTo(start.Add(2 * time.Minute))
	mu.Lock()
	nextCode, nextBody = http.StatusForbidden, `{"reason":"ExpiredProviderToken"}`
	mu.Unlock()
	err = client.SendAlert(t.Context(), msg)
	if !errors.Is(err, domain.ErrRetryable) {
		t.Fatalf("ExpiredProviderToken err = %v, want ErrRetryable", err)
	}

	// Immediate retry must sign a fresh JWT (at t+2m) instead of reusing the invalidated token, and succeed.
	mu.Lock()
	nextCode, nextBody = http.StatusOK, ""
	mu.Unlock()
	if err := client.SendAlert(t.Context(), msg); err != nil {
		t.Fatalf("retry SendAlert: %v", err)
	}

	mu.Lock()
	gotAuths := append([]string(nil), auths...)
	mu.Unlock()
	if len(gotAuths) != 3 {
		t.Fatalf("requests = %d, want 3", len(gotAuths))
	}
	if gotAuths[1] != gotAuths[0] {
		t.Fatal("expected second call to send cached JWT before invalidation")
	}
	if gotAuths[2] == gotAuths[0] {
		t.Fatal("expected fresh JWT after ExpiredProviderToken invalidation")
	}
	if iat := verifyES256JWT(t, &key.PublicKey, gotAuths[2], "KEY1234567", "TEAM123456"); iat != start.Add(2*time.Minute).Unix() {
		t.Fatalf("refreshed iat = %d, want %d", iat, start.Add(2*time.Minute).Unix())
	}
}

func TestAPNSConfigValidation(t *testing.T) {
	_, pemKey := generateTestP256PEM(t)
	if err := apns.Check(apns.Config{KeyID: "K", TeamID: "T", BundleID: "B", PrivateKeyPEM: kernel.NewSecret(pemKey)}); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for name, cfg := range map[string]apns.Config{
		"missing key id": {TeamID: "T", BundleID: "B", PrivateKeyPEM: kernel.NewSecret(pemKey)},
		"missing team":   {KeyID: "K", BundleID: "B", PrivateKeyPEM: kernel.NewSecret(pemKey)},
		"missing bundle": {KeyID: "K", TeamID: "T", PrivateKeyPEM: kernel.NewSecret(pemKey)},
		"bad pem":        {KeyID: "K", TeamID: "T", BundleID: "B", PrivateKeyPEM: kernel.NewSecret("not-a-pem")},
	} {
		if err := apns.Check(cfg); !errors.Is(err, apns.ErrConfig) {
			t.Errorf("%s: err = %v, want ErrConfig", name, err)
		}
	}
}

func TestSendLiveActivityMatchesSharedFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "live-activity-state.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	type fixtureState struct {
		BranchID           string `json:"branchId"`
		Title              string `json:"title"`
		Phase              string `json:"phase"`
		StatusText         string `json:"statusText"`
		StartedAt          int64  `json:"startedAt"`
		UpdatedAt          int64  `json:"updatedAt"`
		HasPendingQuestion bool   `json:"hasPendingQuestion"`
	}
	type fixtureCase struct {
		Name         string          `json:"name"`
		Event        string          `json:"event"`
		Timestamp    int64           `json:"timestamp"`
		ContentState fixtureState    `json:"content_state"`
		RawState     json.RawMessage `json:"-"`
	}
	var rawCases []struct {
		Name         string          `json:"name"`
		Event        string          `json:"event"`
		Timestamp    int64           `json:"timestamp"`
		ContentState json.RawMessage `json:"content_state"`
	}
	if err := json.Unmarshal(raw, &rawCases); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	if len(rawCases) < 3 {
		t.Fatalf("fixture cases = %d, want at least 3", len(rawCases))
	}

	_, pemKey := generateTestP256PEM(t)
	clk := logicalclock.New(time.Unix(1764590400, 0).UTC())
	var (
		mu       sync.Mutex
		lastBody []byte
	)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		lastBody = b
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	client, err := apns.New(apns.Config{
		KeyID:              "KEY1234567",
		TeamID:             "TEAM123456",
		BundleID:           "ai.mochy.ios",
		PrivateKeyPEM:      kernel.NewSecret(pemKey),
		ProductionEndpoint: srv.URL,
		SandboxEndpoint:    srv.URL,
	}, clk, srv.Client())
	if err != nil {
		t.Fatal(err)
	}

	actTok := domain.DeviceToken(strings.Repeat("ef", 32))
	for _, rc := range rawCases {
		var fc fixtureCase
		fc.Name, fc.Event, fc.Timestamp, fc.RawState = rc.Name, rc.Event, rc.Timestamp, rc.ContentState
		if err := json.Unmarshal(rc.ContentState, &fc.ContentState); err != nil {
			t.Fatalf("%s: unmarshal content_state: %v", fc.Name, err)
		}
		t.Run(fc.Name, func(t *testing.T) {
			err := client.SendLiveActivity(t.Context(), domain.LiveActivityMessage{
				Environment:        domain.EnvProduction,
				ActivityToken:      actTok,
				BranchID:           kernel.BranchID(fc.ContentState.BranchID),
				Title:              fc.ContentState.Title,
				Phase:              domain.LiveActivityPhase(fc.ContentState.Phase),
				StatusText:         fc.ContentState.StatusText,
				StartedAt:          fc.ContentState.StartedAt,
				UpdatedAt:          fc.ContentState.UpdatedAt,
				HasPendingQuestion: fc.ContentState.HasPendingQuestion,
				Event:              fc.Event,
				Timestamp:          fc.Timestamp,
			})
			if err != nil {
				t.Fatalf("SendLiveActivity: %v", err)
			}
			mu.Lock()
			gotRaw := append([]byte(nil), lastBody...)
			mu.Unlock()

			var envelope struct {
				APS struct {
					Timestamp    int64          `json:"timestamp"`
					Event        string         `json:"event"`
					ContentState map[string]any `json:"content-state"`
				} `json:"aps"`
			}
			if err := json.Unmarshal(gotRaw, &envelope); err != nil {
				t.Fatalf("decode sent payload: %v", err)
			}
			if envelope.APS.Event != fc.Event || envelope.APS.Timestamp != fc.Timestamp {
				t.Fatalf("aps header = (%q, %d), want (%q, %d)", envelope.APS.Event, envelope.APS.Timestamp, fc.Event, fc.Timestamp)
			}
			var wantState map[string]any
			if err := json.Unmarshal(fc.RawState, &wantState); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(envelope.APS.ContentState, wantState) {
				t.Fatalf("content-state mismatch:\ngot:  %#v\nwant: %#v", envelope.APS.ContentState, wantState)
			}
		})
	}
}
