package app_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	egressdata "github.com/mochyai/mochy/internal/egress/data"
	"github.com/mochyai/mochy/internal/egress/direct"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/credsealed"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// sealedWorld is the model use cases over a store, with keys sealed by the
// production sealer, whose ciphertext opens only for the channel and owner
// it was sealed for.
type sealedWorld struct {
	t        *testing.T
	db       store.DB
	repo     *modelsql.Channels
	channels *app.Channels
	catalog  *app.Catalog
	router   *app.Router
	usage    *beginRecorder
}

func newSealedWorld(t *testing.T, db store.DB) *sealedWorld {
	t.Helper()
	sealer, err := credsealed.New("k1", map[string][]byte{"k1": []byte(strings.Repeat("k", credsealed.KeySize))})
	if err != nil {
		t.Fatal(err)
	}
	w := &sealedWorld{t: t, db: db, repo: modelsql.NewChannels(db), usage: &beginRecorder{}}
	routes := modelsql.NewRoutes(db)
	w.channels = app.NewChannels(w.repo, sealer, &fakeMachines{})
	w.catalog = app.NewCatalog(modelsql.NewCatalog(db), w.repo, routes)
	tr := egressdata.New()
	t.Cleanup(tr.CloseIdleConnections)
	w.router = app.NewRouter(routes, routes, direct.New(tr, egressdomain.NetPolicy{}), protocol.Models{},
		app.NewCredentials(sealer, nil, nil, sealer), nil, app.UsageLog{Begin: w.usage, Finish: discardFinish{}}, true,
		app.WithClock(wallclock.Clock{}), app.WithBackoff(func(int) time.Duration { return 0 }))
	return w
}

// channel is a channel of o at up, keyed secret.
func (w *sealedWorld) channel(o kernel.OwnerID, name string, up *fakeoai.Server, secret string) domain.ChannelID {
	w.t.Helper()
	ch, err := w.channels.Create(w.t.Context(), app.CreateChannelInput{Scope: domain.OwnerScope(o), Name: name,
		ClientKey: name, BaseURL: up.URL(), Format: domain.FormatOpenAI, Location: server,
		Key: app.Key{Plain: kernel.NewSecret(secret)}})
	if err != nil {
		w.t.Fatal(err)
	}
	return ch.ID
}

// model is o's model served by chans in that order.
func (w *sealedWorld) model(o kernel.OwnerID, chans ...domain.ChannelID) domain.ModelID {
	w.t.Helper()
	scope := domain.OwnerScope(o)
	m, err := w.catalog.CreateModel(w.t.Context(), app.CreateModelInput{Scope: scope, Key: "chat", Name: "Chat"})
	if err != nil {
		w.t.Fatal(err)
	}
	for _, id := range chans {
		if m, err = w.catalog.BindUpstream(w.t.Context(), scope, m.ID, m.Version,
			domain.ModelBinding{Channel: id, Upstream: "up"}); err != nil {
			w.t.Fatal(err)
		}
	}
	return m.ID
}

// transplant copies the sealed key of channel from, of the owner fromOwner,
// into the row of channel to, of the owner toOwner, as a write of rows
// outside the application would.
func (w *sealedWorld) transplant(fromOwner kernel.OwnerID, from domain.ChannelID, toOwner kernel.OwnerID, to domain.ChannelID) {
	w.t.Helper()
	ctx := w.t.Context()
	src, err := w.repo.Get(ctx, domain.OwnerScope(fromOwner), from)
	if err != nil {
		w.t.Fatal(err)
	}
	dst, err := w.repo.Get(ctx, domain.OwnerScope(toOwner), to)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := dst.RotateKey(domain.Credential{Ref: src.Ref(), Hint: src.KeyHint()}); err != nil {
		w.t.Fatal(err)
	}
	if err := w.repo.Save(ctx, dst); err != nil {
		w.t.Fatal(err)
	}
}

// call is one model call of o, failing over as the agent does.
func (w *sealedWorld) call(o kernel.OwnerID, m domain.ModelID) (string, error) {
	w.t.Helper()
	ctx := w.t.Context()
	branch := kernel.BranchID("branch_" + string(o))
	bound, err := w.router.Bind(ctx, app.CallSpec{Owner: o, Branch: branch, Run: "run", Root: "run", Purpose: "chat",
		Model: m, Lease: storetest.TakeOver(w.t, w.db, kernel.WriterKey(branch), true)})
	if err != nil {
		return "", err
	}
	defer bound.Release()
	return failoverChain(ctx, bound)
}

// upstream is a server that answers n calls "served-<name>".
func upstream(t *testing.T, name string, n int) *fakeoai.Server {
	return fakeoai.New(t, fakeoai.Times(n, fakeoai.Text("served-"+name))...)
}

func requireBearer(t *testing.T, up *fakeoai.Server, secret string) {
	t.Helper()
	reqs := up.Requests()
	if len(reqs) != 1 || reqs[0].Header.Get("Authorization") != "Bearer "+secret {
		t.Fatalf("upstream requests = %d, want one bearing %q", len(reqs), secret)
	}
}

// A sealed key opens only for its own channel and owner (the sealer binds
// them as associated data). A ciphertext copied into another channel's row,
// of the same owner or of another, does not open: the channel is skipped
// before anything is sent, the next one serves, and the key that was moved
// reaches neither the channel it was moved to nor its address.
func TestSealedKeyTransplantIsRefused(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{modelsql.Migrations()}, func(t *testing.T, db store.DB) {
		t.Run("same owner", func(t *testing.T) {
			w, o := newSealedWorld(t, db), newOwner()
			victim, other := upstream(t, "victim", 2), upstream(t, "other", 2)
			x := w.channel(o, "x", victim, "sk-victim-1111")
			y := w.channel(o, "y", other, "sk-other-2222")
			m := w.model(o, y, x)
			if got, err := w.call(o, m); err != nil || got != "served-other" {
				t.Fatalf("before the transplant: %q, %v", got, err)
			}
			requireBearer(t, other, "sk-other-2222")

			w.transplant(o, x, o, y)
			begun := len(w.usage.channels)
			got, err := w.call(o, m)
			if err != nil || got != "served-victim" {
				t.Fatalf("after the transplant: %q, %v, want the channel that still holds its own key to serve", got, err)
			}
			if n := len(other.Requests()); n != 1 {
				t.Fatalf("the channel holding the copied key was sent %d requests, want only the one before", n)
			}
			if got := w.usage.channels[begun:]; len(got) != 1 || got[0] != string(x) {
				t.Fatalf("usage rows begun after the transplant: %v, want the victim channel's alone", got)
			}
			if reqs := victim.Requests(); len(reqs) != 1 || reqs[0].Header.Get("Authorization") != "Bearer sk-victim-1111" {
				t.Fatalf("victim requests: %d", len(reqs))
			}
		})
		t.Run("other owner", func(t *testing.T) {
			w, a, b := newSealedWorld(t, db), newOwner(), newOwner()
			victim, mine := upstream(t, "victim", 1), upstream(t, "mine", 2)
			x := w.channel(a, "x", victim, "sk-victim-3333")
			y := w.channel(b, "y", mine, "sk-mine-4444")
			m := w.model(b, y)
			if got, err := w.call(b, m); err != nil || got != "served-mine" {
				t.Fatalf("before the transplant: %q, %v", got, err)
			}

			w.transplant(a, x, b, y)
			_, err := w.call(b, m)
			var ce *app.CallError
			if !errors.As(err, &ce) || ce.Class != domain.FailUnavailable || !errors.Is(err, app.ErrCredentialUndecryptable) {
				t.Fatalf("after the transplant: %v, want an unavailable call that did not decrypt", err)
			}
			if strings.Contains(fmt.Sprint(err), "sk-victim-3333") {
				t.Fatalf("error carries the moved key: %v", err)
			}
			if n := len(mine.Requests()); n != 1 || len(victim.Requests()) != 0 {
				t.Fatalf("requests: attacker's channel %d, victim's %d, want 1 and 0", n, len(victim.Requests()))
			}
		})
	})
}
