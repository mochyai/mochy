package localfs_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/blobtest"
	"github.com/mochyai/mochy/internal/blob/localfs"
)

// serve opens a Store at root with its Handler mounted on a test server.
func serve(t *testing.T, root string) (*localfs.Store, *httptest.Server) {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s, err := localfs.New(localfs.Config{Root: root, BaseURL: srv.URL + "/blob"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	mux.Handle("/blob/", s.Handler())
	return s, srv
}

func TestContract(t *testing.T) {
	t.Parallel()
	blobtest.RunParallel(t, func(t *testing.T) blobtest.Subject {
		s, srv := serve(t, t.TempDir())
		return blobtest.Subject{Store: s, AckLost: ackLost{s}, Client: srv.Client(), OwnHandler: true, CreateOnly: true}
	})
}

var errAckLost = errors.New("injected failure after link")

// ackLost fails every Put after its link has committed.
type ackLost struct{ *localfs.Store }

func (a ackLost) Put(ctx context.Context, key string, r io.Reader, o blob.PutOpts) (blob.Info, error) {
	if _, err := a.Store.Put(ctx, key, r, o); err != nil {
		return blob.Info{}, err
	}
	return blob.Info{}, errAckLost
}
