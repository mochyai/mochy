package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	pushapp "github.com/mochyai/mochy/internal/push/app"
	"github.com/mochyai/mochy/internal/push/domain"
	pushhttp "github.com/mochyai/mochy/internal/push/httpapi"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type memStore struct {
	devices    map[string]domain.DeviceRegistration
	activities map[string]domain.BranchActivityRegistration
}

func (m *memStore) UpsertDevice(_ context.Context, r domain.DeviceRegistration) error {
	m.devices[string(r.Owner)+":"+string(r.DeviceID)] = r
	return nil
}
func (m *memStore) DeleteDevice(_ context.Context, o kernel.OwnerID, d domain.DeviceID) error {
	delete(m.devices, string(o)+":"+string(d))
	return nil
}
func (m *memStore) DeleteDeviceIfToken(context.Context, kernel.OwnerID, domain.DeviceID, domain.DeviceToken) error {
	return nil
}
func (m *memStore) DeleteBySession(context.Context, string) error { return nil }
func (m *memStore) ListByOwner(context.Context, kernel.OwnerID) ([]domain.DeviceRegistration, error) {
	return nil, nil
}
func (m *memStore) UpsertBranchActivity(_ context.Context, r domain.BranchActivityRegistration) error {
	m.activities[string(r.Owner)+":"+string(r.Branch)+":"+string(r.DeviceID)] = r
	return nil
}
func (m *memStore) ListBranchActivities(context.Context, kernel.OwnerID, kernel.BranchID) ([]domain.BranchActivityRegistration, error) {
	return nil, nil
}
func (m *memStore) DeleteBranchActivity(context.Context, kernel.OwnerID, kernel.BranchID, domain.DeviceID, domain.DeviceToken) error {
	return nil
}
func (m *memStore) HasTargetsIn(context.Context, store.Tx, kernel.OwnerID, kernel.BranchID) (bool, error) {
	return false, nil
}

func TestPushHTTPRoutes(t *testing.T) {
	st := &memStore{
		devices:    map[string]domain.DeviceRegistration{},
		activities: map[string]domain.BranchActivityRegistration{},
	}
	clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	svc := pushapp.New(pushapp.Deps{Store: st, Clock: clk})
	mux := http.NewServeMux()
	pushhttp.Register(mux, svc, nil)

	withOwner := func(r *http.Request) *http.Request {
		ctx := identity.WithPrincipal(r.Context(), kernel.Principal{Owner: "o1"})
		ctx = identity.WithExternal(ctx, identity.External{SessionID: "s1"})
		return r.WithContext(ctx)
	}
	tok := strings.Repeat("aa", 32)

	// Unauthenticated -> 401.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/push/devices/d1", strings.NewReader(`{}`)))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauth PUT = %d, want 401", w.Code)
	}

	// PUT device -> 204.
	w = httptest.NewRecorder()
	req := withOwner(httptest.NewRequest(http.MethodPut, "/push/devices/iphone-1", strings.NewReader(`{"platform":"ios","environment":"sandbox","device_token":"`+tok+`"}`)))
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || len(st.devices) != 1 {
		t.Fatalf("PUT device = %d (%s), devices=%d", w.Code, w.Body.String(), len(st.devices))
	}

	// PUT live-activity -> 204.
	w = httptest.NewRecorder()
	req = withOwner(httptest.NewRequest(http.MethodPut, "/push/branches/b1/live-activity", strings.NewReader(`{"device_id":"iphone-1","environment":"sandbox","activity_token":"`+tok+`"}`)))
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || len(st.activities) != 1 {
		t.Fatalf("PUT live-activity = %d (%s), activities=%d", w.Code, w.Body.String(), len(st.activities))
	}

	// PUT android device -> 204.
	w = httptest.NewRecorder()
	androidTok := "fcm_App1:APA91bHun4MxP5egoKMwt2KZFBaFUH-1RYqx.v8_Z09"
	req = withOwner(httptest.NewRequest(http.MethodPut, "/push/devices/android-1", strings.NewReader(`{"platform":"android","environment":"production","device_token":"`+androidTok+`"}`)))
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || len(st.devices) != 2 {
		t.Fatalf("PUT android device = %d (%s), devices=%d", w.Code, w.Body.String(), len(st.devices))
	}

	// Invalid payload -> 400.
	w = httptest.NewRecorder()
	req = withOwner(httptest.NewRequest(http.MethodPut, "/push/devices/iphone-1", strings.NewReader(`{"platform":"web","environment":"sandbox","device_token":"`+tok+`"}`)))
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad platform = %d, want 400", w.Code)
	}

	// DELETE device -> 204.
	w = httptest.NewRecorder()
	req = withOwner(httptest.NewRequest(http.MethodDelete, "/push/devices/iphone-1", nil))
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || len(st.devices) != 1 {
		t.Fatalf("DELETE device = %d, devices=%d", w.Code, len(st.devices))
	}

	// Nil service registers nothing.
	nilMux := http.NewServeMux()
	pushhttp.Register(nilMux, nil, nil)
	w = httptest.NewRecorder()
	nilMux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/push/devices/d1", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("nil svc PUT = %d, want 404", w.Code)
	}
}
