package data_test

import (
	"bytes"
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tools/app"
	toolsdata "github.com/mochyai/mochy/internal/tools/data"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func TestMigrationParity(t *testing.T) {
	matrix.CheckMigrationParity(t, []store.Migrations{toolsdata.Migrations()})
}

func TestWeb(t *testing.T) {
	matrix.Run(t, []store.Migrations{toolsdata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, store.DB)
		}{
			{"DefaultWhenNone", testDefaultWhenNone},
			{"UpdateAndRead", testUpdateAndRead},
			{"ClearKey", testClearKey},
			{"NoPlaintext", testNoPlaintext},
			{"OtherKeysCannotOpen", testOtherKeysCannotOpen},
			{"ConcurrentUpdates", testConcurrentUpdates},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, db) })
		}
	})
}

var subkey = bytes.Repeat([]byte{7}, toolsdata.KeySize)

func repo(t *testing.T, db store.DB, keyID string, key []byte) *toolsdata.Web {
	t.Helper()
	r, err := toolsdata.New(db, keyID, key)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func update(t *testing.T, r *toolsdata.Web, o kernel.OwnerID, set domain.WebSettings, keys map[string]string) {
	t.Helper()
	u := app.WebUpdate{Settings: set, Keys: map[string]kernel.Secret{}}
	for p, k := range keys {
		u.Keys[p] = kernel.NewSecret(k)
	}
	must(t, "update", r.Update(context.Background(), o, u))
}

// secret is the stored key of provider in keys, "" when absent.
func secret(keys map[string]app.StoredKey, provider string) string {
	return keys[provider].Secret.Reveal()
}

func testDefaultWhenNone(t *testing.T, db store.DB) {
	r := repo(t, db, "k1", subkey)
	set, keys, err := r.Choice(context.Background(), "nobody")
	if err != nil || set != domain.DefaultWeb || len(keys) != 0 {
		t.Fatalf("Choice = %+v %v %v", set, keys, err)
	}
	set, saved, err := r.View(context.Background(), "nobody")
	if err != nil || set != domain.DefaultWeb || len(saved) != 0 {
		t.Fatalf("View = %+v %v %v", set, saved, err)
	}
}

// Choice reads the settings with the keys of their search and fetch
// providers only; View lists every provider holding a key; a second update
// replaces the first.
func testUpdateAndRead(t *testing.T, db store.DB) {
	r := repo(t, db, "k1", subkey)
	ctx := context.Background()
	first := domain.WebSettings{Method: domain.SearchByProvider, Provider: "exa", Fetch: domain.FetchByProvider, FetchProvider: "jina"}
	update(t, r, "o-read", first, map[string]string{"exa": "ek-1", "brave": "bk-1", "jina": "jk-1"})
	set, keys, err := r.Choice(ctx, "o-read")
	if err != nil || set != first || len(keys) != 2 || secret(keys, "exa") != "ek-1" || secret(keys, "jina") != "jk-1" {
		t.Fatalf("Choice = %+v %v %v", set, keys, err)
	}
	_, saved, err := r.View(ctx, "o-read")
	if err != nil || !reflect.DeepEqual(saved, []string{"brave", "exa", "jina"}) {
		t.Fatalf("View saved = %v %v", saved, err)
	}
	second := domain.WebSettings{Method: domain.SearchByModel, Model: "m", Provider: "tavily", Fetch: domain.FetchDirect}
	update(t, r, "o-read", second, map[string]string{"exa": "ek-2"})
	set, keys, err = r.Choice(ctx, "o-read")
	if err != nil || set != second || len(keys) != 0 {
		t.Fatalf("after replace: %+v %v %v", set, keys, err)
	}
	both := domain.WebSettings{Method: domain.SearchByProvider, Provider: "exa", Fetch: domain.FetchByProvider, FetchProvider: "exa"}
	update(t, r, "o-read", both, nil)
	if _, keys, err = r.Choice(ctx, "o-read"); err != nil || len(keys) != 1 || secret(keys, "exa") != "ek-2" {
		t.Fatalf("one provider for both: %v %v", keys, err)
	}
	if set, _, err := r.Choice(ctx, "o-other"); err != nil || set != domain.DefaultWeb {
		t.Fatalf("another owner sees %+v %v", set, err)
	}
}

func testClearKey(t *testing.T, db store.DB) {
	r := repo(t, db, "k1", subkey)
	set := domain.WebSettings{Method: domain.SearchByProvider, Provider: "brave", Fetch: domain.FetchAuto}
	update(t, r, "o-clear", set, map[string]string{"brave": "bk", "exa": "ek"})
	update(t, r, "o-clear", set, map[string]string{"brave": ""})
	_, keys, err := r.Choice(context.Background(), "o-clear")
	if err != nil || len(keys) != 0 {
		t.Fatalf("cleared key %v %v", keys, err)
	}
	if _, saved, _ := r.View(context.Background(), "o-clear"); !reflect.DeepEqual(saved, []string{"exa"}) {
		t.Fatalf("saved %v", saved)
	}
}

// The table holds no key in the clear.
func testNoPlaintext(t *testing.T, db store.DB) {
	r := repo(t, db, "k1", subkey)
	const secret = "plain-key-that-must-not-appear"
	update(t, r, "o-plain", domain.WebSettings{Method: domain.SearchByProvider, Provider: "tavily", Fetch: domain.FetchAuto},
		map[string]string{"tavily": secret})
	var found bool
	must(t, "scan", db.Read(context.Background(), func(_ context.Context, h store.Snapshot) error {
		rows, err := query.Of(h).Query(`SELECT owner, provider, sealed, key_id FROM web_keys`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o, p, id string
			var sealed []byte
			if err := rows.Scan(&o, &p, &sealed, &id); err != nil {
				return err
			}
			for _, f := range [][]byte{[]byte(o), []byte(p), sealed, []byte(id)} {
				found = found || bytes.Contains(f, []byte(secret))
			}
		}
		return rows.Err()
	}))
	if found {
		t.Fatal("a key is stored in the clear")
	}
}

// A key opens only under the subkey and root key id it was sealed with,
// and only for its own owner and provider; one that does not open is
// unreadable and leaves the other chosen key readable.
func testOtherKeysCannotOpen(t *testing.T, db store.DB) {
	ctx := context.Background()
	set := domain.WebSettings{Method: domain.SearchByProvider, Provider: "exa", Fetch: domain.FetchByProvider, FetchProvider: "jina"}
	update(t, repo(t, db, "k1", subkey), "o-keys", set, map[string]string{"exa": "ek", "jina": "jk"})
	for name, r := range map[string]*toolsdata.Web{
		"another purpose's subkey": repo(t, db, "k1", bytes.Repeat([]byte{9}, toolsdata.KeySize)),
		"another root key":         repo(t, db, "k2", subkey),
	} {
		_, keys, err := r.Choice(ctx, "o-keys")
		if err != nil || !keys["exa"].Unreadable || !keys["jina"].Unreadable || secret(keys, "exa") != "" {
			t.Errorf("%s: keys %v err %v, want both unreadable", name, keys, err)
		}
	}
	r := repo(t, db, "k1", subkey)
	update(t, r, "o-moved", set, map[string]string{"jina": "jk-own"})
	must(t, "move", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`INSERT INTO web_keys (owner, provider, sealed, key_id)
SELECT 'o-moved', provider, sealed, key_id FROM web_keys WHERE owner = 'o-keys' AND provider = 'exa'`)
		return err
	}))
	_, keys, err := r.Choice(ctx, "o-moved")
	if err != nil || !keys["exa"].Unreadable || secret(keys, "jina") != "jk-own" {
		t.Fatalf("a key moved to another owner: keys %v err %v", keys, err)
	}
}

// Updates of one owner from many callers each commit whole; the last one
// stands.
func testConcurrentUpdates(t *testing.T, db store.DB) {
	r := repo(t, db, "k1", subkey)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			p := domain.SearchProviders[i%len(domain.SearchProviders)]
			u := app.WebUpdate{Settings: domain.WebSettings{Method: domain.SearchByProvider, Provider: p, Fetch: domain.FetchAuto},
				Keys: map[string]kernel.Secret{p: kernel.NewSecret("k-" + p), "exa": kernel.NewSecret("ek")}}
			if err := r.Update(context.Background(), "o-race", u); err != nil {
				t.Errorf("update %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	set, keys, err := r.Choice(context.Background(), "o-race")
	if got := secret(keys, set.Provider); err != nil || got != "k-"+set.Provider && !(set.Provider == "exa" && got == "ek") {
		t.Fatalf("Choice = %+v %v %v", set, keys, err)
	}
}
