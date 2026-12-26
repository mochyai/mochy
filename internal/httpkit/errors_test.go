package httpkit_test

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/testkit"
)

// WriteJSON writes the status and the value.
func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	httpkit.WriteJSON(rec, http.StatusAccepted, map[string]int{"n": 1})
	if rec.Code != http.StatusAccepted || rec.Header().Get("Content-Type") != "application/json" || rec.Body.String() != "{\"n\":1}\n" {
		t.Fatalf("got %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

// A value that does not encode is a 500 with the error body, not an empty
// answer under the caller's status.
func TestWriteJSONUnencodable(t *testing.T) {
	logs := testkit.CaptureLogs(t)
	rec := httptest.NewRecorder()
	httpkit.WriteJSON(rec, http.StatusOK, map[string]float64{"avg": math.NaN()})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["error"] != "internal_server_error" || got["message"] != "Internal Server Error" || !strings.Contains(logs.String(), "NaN") {
		t.Fatalf("body %s, err %v, log %s", rec.Body, err, logs)
	}
}

func TestWriteError(t *testing.T) {
	rec := httptest.NewRecorder()
	httpkit.WriteError(rec, http.StatusConflict, "RUN_ACTIVE", "run already active")
	if rec.Code != http.StatusConflict || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["error"] != "RUN_ACTIVE" || got["message"] != "run already active" {
		t.Fatalf("got %v", got)
	}
}

func TestWriteErrorDefaultsEmptyFields(t *testing.T) {
	rec := httptest.NewRecorder()
	httpkit.WriteError(rec, http.StatusNotFound, "", "  ")
	var got httpkit.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Code != "not_found" || got.Message != "Not Found" {
		t.Fatalf("got %+v, want {not_found Not Found}", got)
	}

	recUnknown := httptest.NewRecorder()
	httpkit.WriteError(recUnknown, 599, "custom_code", "")
	var gotUnknown httpkit.ErrorBody
	if err := json.Unmarshal(recUnknown.Body.Bytes(), &gotUnknown); err != nil {
		t.Fatal(err)
	}
	if gotUnknown.Code != "custom_code" || gotUnknown.Message != "error" {
		t.Fatalf("got %+v, want {custom_code error}", gotUnknown)
	}
}

func TestStatusCode(t *testing.T) {
	cases := []struct {
		status int
		want   string
	}{
		{http.StatusBadRequest, "bad_request"},
		{http.StatusUnauthorized, "unauthorized"},
		{http.StatusForbidden, "forbidden"},
		{http.StatusNotFound, "not_found"},
		{http.StatusMethodNotAllowed, "method_not_allowed"},
		{http.StatusConflict, "conflict"},
		{http.StatusGone, "gone"},
		{http.StatusRequestEntityTooLarge, "request_too_large"},
		{http.StatusUnsupportedMediaType, "unsupported_media_type"},
		{http.StatusUnprocessableEntity, "unprocessable_entity"},
		{http.StatusTooManyRequests, "too_many_requests"},
		{http.StatusTeapot, "bad_request"},
		{http.StatusInternalServerError, "internal_error"},
		{http.StatusBadGateway, "bad_gateway"},
		{http.StatusServiceUnavailable, "service_unavailable"},
		{http.StatusGatewayTimeout, "internal_error"},
	}
	for _, tc := range cases {
		if got := httpkit.StatusCode(tc.status); got != tc.want {
			t.Errorf("StatusCode(%d) = %q, want %q", tc.status, got, tc.want)
		}
	}
}
