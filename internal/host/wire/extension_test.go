package wire

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/egress"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestExtensionUsesServerEgress(t *testing.T) {
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		plan.Egress.BlockPrivateNetworks = true
		var sender egress.Sender
		opt := Options{Extension: Extension{Build: func(_ context.Context, d ExtensionDeps) (ExtensionRuntime, error) {
			sender = d.Sender
			return ExtensionRuntime{}, nil
		}}}
		s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), opt, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.releaseBlob()
		if sender == nil {
			t.Fatal("missing server sender")
		}
		req := egress.Request{Method: http.MethodGet, URL: "http://127.0.0.1/"}
		if _, err := sender.Send(t.Context(), egress.Target{Location: egress.LocationMachine, Machine: "m"}, req); !errors.Is(err, egressdomain.ErrLocationInvalid) {
			t.Fatalf("extension should have no machine transport: %v", err)
		}
		if _, err := sender.Send(t.Context(), egress.Target{Location: egress.LocationServer}, req); !errors.Is(err, egressdomain.ErrPrivateNetworkBlocked) {
			t.Fatalf("server policy: %v", err)
		}
	})
}
