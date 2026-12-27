package wiretest

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/push/relay"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

const token = "test-owner"
const otherToken = "other-owner"

type bearerIdentity struct{}

func (bearerIdentity) ID() string           { return "local" }
func (bearerIdentity) Routes() http.Handler { return nil }
func (bearerIdentity) Authenticate(_ context.Context, r *http.Request) (identity.External, error) {
	switch r.Header.Get("Authorization") {
	case "Bearer " + token:
		return identity.External{Issuer: "test", Subject: "owner"}, nil
	case "Bearer " + otherToken:
		return identity.External{Issuer: "test", Subject: "other"}, nil
	default:
		return identity.External{}, identity.ErrRejected
	}
}

func TestMain(m *testing.M) { os.Exit(matrix.Main(m)) }

// fixedInstall is a desktop's install id.
type fixedInstall string

func (i fixedInstall) InstallID() (string, error) { return string(i), nil }

func sqliteDB(t *testing.T) store.DB {
	t.Helper()
	db, err := sqlite.Open(t.Context(), matrix.Storage(t, store.EngineSQLite, wire.Migrations()), wire.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func assemble(t *testing.T, db store.DB, tune ...func(*domain.RawConfig)) app.Runtime {
	memory := memorydomain.DefaultConfig()
	memory.Enabled = true
	return assembleWith(t, db, wire.Options{
		Memory:   memory,
		Machines: &wire.Machines{},
		Push:     &wire.PushConfig{Relay: &relay.ClientConfig{EndpointURL: "https://relay.example.com"}},
	}, tune...)
}

// assembleWith assembles the stack; tune edits the raw configuration first,
// and the desktop form is assembled as the desktop binary does.
func assembleWith(t *testing.T, db store.DB, opt wire.Options, tune ...func(*domain.RawConfig)) app.Runtime {
	t.Helper()
	blobs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: app.BlobPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := blobs.Close(); err != nil {
			t.Error(err)
		}
	})
	dsn := "sqlite:unused"
	if db.Engine() == store.EnginePG {
		dsn = "postgres://unused"
	}
	raw := domain.RawConfig{Form: domain.FormSingle, DSN: dsn, BlobDir: t.TempDir(), Listen: "127.0.0.1:0", RootKey: kernel.NewSecret("test-root"), Timings: domain.DefaultTimings()}
	for _, f := range tune {
		f(&raw)
	}
	// The desktop's one user is the local subject, the token's owner.
	bin, local := domain.BinaryServer, (*identity.External)(nil)
	var inst app.InstallIDSource
	if raw.Form == domain.FormDesktop {
		bin, local, inst = domain.BinaryDesktop, &identity.External{Issuer: "test", Subject: "owner"}, fixedInstall("desktop-test")
		opt.Push = nil
	}
	cat := app.ProviderCatalog{
		Blob: map[domain.BlobKind]func(domain.RawConfig) (app.BlobProvider, error){domain.BlobLocalFS: func(domain.RawConfig) (app.BlobProvider, error) {
			return app.BlobProvider{Store: blobs, Handler: blobs.Handler()}, nil
		}},
		Identity: map[domain.IdentityKind]func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error){domain.IdentityLocal: func(domain.RawConfig, identity.BuiltinDeps) (app.IdentityProvider, error) {
			return app.IdentityProvider{Provider: bearerIdentity{}, Local: local}, nil
		}},
	}
	plan, err := domain.Plan(bin, raw)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := wire.New(cat, inst, nil, opt).Assemble(t.Context(), plan, db, func() app.Readiness { return app.Readiness{Ready: true, State: string(domain.StateServing)} })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := rt.Drain(ctx); err != nil {
			t.Error(err)
		}
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	})
	return rt
}
