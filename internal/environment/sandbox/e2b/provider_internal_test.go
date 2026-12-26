package e2b

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEnsureSingleflightFailsClosedOnGetSandboxError(t *testing.T) {
	t.Parallel()
	var getStatus int
	var getBody string
	p, err := New(Config{
		APIKey: kernel.NewSecret("test-key"),
		APIURL: "https://api.e2b.test",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/sandboxes/sb-alice" {
				return &http.Response{
					StatusCode: getStatus,
					Body:       io.NopCloser(strings.NewReader(getBody)),
					Header:     http.Header{"Content-Type": {"application/json"}},
				}, nil
			}
			return nil, errors.New("unexpected request: " + r.Method + " " + r.URL.Path)
		})},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	close(done)
	p.flight["shared-key"] = &ensureCall{
		done: done,
		ref:  execenv.Ref{Provider: ProviderID, Handle: "sb-alice"},
	}

	// 1. Transient getSandbox 500 error must fail closed (never return alice's ref to bob).
	getStatus = http.StatusInternalServerError
	getBody = `{"message":"transient upstream error"}`
	if ref, err := p.Ensure(t.Context(), "shared-key", execenv.Spec{Owner: "bob"}); err == nil || ref.Handle != "" {
		t.Fatalf("transient getSandbox error returned (%+v, %v); must fail closed", ref, err)
	}

	// 2. Owner mismatch from getSandbox returns ErrNotFound.
	getStatus = http.StatusOK
	getBody = `{"sandboxID":"sb-alice","state":"running","envdAccessToken":"tok-1","metadata":{"mochy.user_id":"alice"}}`
	if _, err := p.Ensure(t.Context(), "shared-key", execenv.Spec{Owner: "bob"}); !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("owner mismatch err = %v, want ErrNotFound", err)
	}

	// 3. Matching owner succeeds.
	if ref, err := p.Ensure(t.Context(), "shared-key", execenv.Spec{Owner: "alice"}); err != nil || ref.Handle != "sb-alice" {
		t.Fatalf("matching owner returned (%+v, %v); want sb-alice", ref, err)
	}
}
