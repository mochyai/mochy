package httpapi

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLostStreamThroughHostChainIsUnexpectedEOF(t *testing.T) {
	streamMux := http.NewServeMux()
	streamMux.HandleFunc("GET /branches/{id}/events", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"type\":\"RUN_STARTED\",\"runId\":\"lost-run\"}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		panic(http.ErrAbortHandler)
	})
	c := Config{Identity: provider{}, Rest: tag("rest"), Stream: tag("stream"), NativeStream: streamMux, Drain: make(chan struct{})}
	srv := httptest.NewServer(New(c))
	defer srv.Close()
	req := httptest.NewRequest("GET", srv.URL+"/api/branches/branch/events", nil)
	req.RequestURI = ""
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("stream read = %v, body %s", err, b)
	}
	if !strings.Contains(string(b), `"type":"RUN_STARTED"`) || strings.Contains(string(b), "RUN_FINISHED") || strings.Contains(string(b), "RUN_ERROR") {
		t.Fatalf("frames %s", b)
	}
}
