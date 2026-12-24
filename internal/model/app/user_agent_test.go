package app_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// Every request model sends a channel names Mochy as its User-Agent, once,
// in every format, over each row's own SDK or client: the chat calls and
// the reads of the channel (its models, its key) alike.
func TestEveryChannelRequestNamesMochy(t *testing.T) {
	t.Parallel()
	for _, format := range canaryFormats {
		t.Run(string(format), func(t *testing.T) {
			runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
				var mu sync.Mutex
				var agents [][]string
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					agents = append(agents, r.Header.Values("User-Agent"))
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					if _, err := w.Write([]byte(`{"error":{"message":"down","type":"api_error","code":500,"status":"UNAVAILABLE"}}`)); err != nil {
						t.Error(err)
					}
				}))
				t.Cleanup(up.Close)
				kind := canaryKinds[slices.IndexFunc(canaryKinds, func(k canaryKind) bool { return k.name == "server" })]
				r := newCanaryRun(t, e, format, kind, up.URL)
				defer r.tr.CloseIdleConnections()
				r.chat()
				mu.Lock()
				chatCount := len(agents)
				mu.Unlock()
				r.read()
				mu.Lock()
				defer mu.Unlock()
				if chatCount == 0 || chatCount == len(agents) {
					t.Fatalf("upstream received %d chat requests and %d probes, want both", chatCount, len(agents)-chatCount)
				}
				for i, ua := range agents {
					if !slices.Equal(ua, []string{"Mochy"}) {
						t.Fatalf("request %d of %d: User-Agent %q, want only Mochy", i+1, len(agents), ua)
					}
				}
			})
		})
	}
}
