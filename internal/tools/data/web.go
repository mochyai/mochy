// Package data stores the tools context's web settings: each owner's
// search and fetch choice (web_settings) and their hosted provider keys
// (web_keys), each key sealed with AES-256-GCM under the web-cred subkey,
// the owner and provider as associated data, so a ciphertext opens only
// for the row it was sealed for and never under another purpose's subkey.
// Its SQL is written once and runs unchanged on both engines; only the
// migrations differ.
package data

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/tools/app/webtool"
	"github.com/mochyai/mochy/internal/tools/domain"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the web settings tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "tools", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// KeySize is the length of the web-cred subkey (AES-256).
const KeySize = 32

// Web implements webtool.WebRepo. It is read-only after New and safe for
// concurrent use.
type Web struct {
	db    store.DB
	keyID string
	aead  cipher.AEAD
}

var _ webtool.WebRepo = (*Web)(nil)

// New seals keys with key, the web-cred subkey of the root key whose id
// is keyID; a key sealed under another root key does not open.
func New(db store.DB, keyID string, key []byte) (*Web, error) {
	if len(key) != KeySize || keyID == "" {
		return nil, fmt.Errorf("tools/data: a %d-byte web-cred key with its id is required", KeySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Web{db: db, keyID: keyID, aead: aead}, nil
}

func (s *Web) Choice(ctx context.Context, owner kernel.OwnerID) (domain.WebSettings, map[string]webtool.StoredKey, error) {
	set := domain.DefaultWeb
	keys := map[string]webtool.StoredKey{}
	found := false
	err := s.db.Read(ctx, func(_ context.Context, h store.Snapshot) error {
		rows, err := query.Of(h).Query(`SELECT s.method, s.model, s.provider, s.fetch_method, s.fetch_provider, k.provider, k.sealed, k.key_id
FROM web_settings s LEFT JOIN web_keys k ON k.owner = s.owner AND (k.provider = s.provider OR k.provider = s.fetch_provider)
WHERE s.owner = ?`, string(owner))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				provider, keyID *string
				sealed          []byte
			)
			if err := rows.Scan(&set.Method, &set.Model, &set.Provider, &set.Fetch, &set.FetchProvider, &provider, &sealed, &keyID); err != nil {
				return err
			}
			found = true
			if provider != nil && keyID != nil {
				keys[*provider] = s.open(owner, *provider, *keyID, sealed)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return domain.WebSettings{}, nil, err
	}
	if !found {
		return domain.DefaultWeb, keys, nil
	}
	return set, keys, nil
}

func (s *Web) View(ctx context.Context, owner kernel.OwnerID) (domain.WebSettings, []string, error) {
	set := domain.DefaultWeb
	saved := []string{}
	err := s.db.Read(ctx, func(_ context.Context, h store.Snapshot) error {
		q := query.Of(h)
		err := q.QueryRow(`SELECT method, model, provider, fetch_method, fetch_provider FROM web_settings WHERE owner = ?`, string(owner)).
			Scan(&set.Method, &set.Model, &set.Provider, &set.Fetch, &set.FetchProvider)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		rows, err := q.Query(`SELECT provider FROM web_keys WHERE owner = ? ORDER BY provider`, string(owner))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				return err
			}
			saved = append(saved, p)
		}
		return rows.Err()
	})
	return set, saved, err
}

// Update writes the settings and then the keys in provider order, so two
// updates of one owner lock rows in the same order.
func (s *Web) Update(ctx context.Context, owner kernel.OwnerID, u webtool.WebUpdate) error {
	providers := make([]string, 0, len(u.Keys))
	sealed := make(map[string][]byte, len(u.Keys))
	for p, k := range u.Keys {
		providers = append(providers, p)
		if k.Reveal() != "" {
			sealed[p] = s.seal(owner, p, k)
		}
	}
	slices.Sort(providers)
	set := u.Settings
	return s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		q := query.Of(tx)
		if _, err := q.Exec(`INSERT INTO web_settings (owner, method, model, provider, fetch_method, fetch_provider) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (owner) DO UPDATE SET method = excluded.method, model = excluded.model, provider = excluded.provider,
	fetch_method = excluded.fetch_method, fetch_provider = excluded.fetch_provider`,
			string(owner), string(set.Method), set.Model, set.Provider, string(set.Fetch), set.FetchProvider); err != nil {
			return err
		}
		for _, p := range providers {
			var err error
			if b, ok := sealed[p]; ok {
				_, err = q.Exec(`INSERT INTO web_keys (owner, provider, sealed, key_id) VALUES (?, ?, ?, ?)
ON CONFLICT (owner, provider) DO UPDATE SET sealed = excluded.sealed, key_id = excluded.key_id`,
					string(owner), p, b, s.keyID)
			} else {
				_, err = q.Exec(`DELETE FROM web_keys WHERE owner = ? AND provider = ?`, string(owner), p)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// seal is nonce||ciphertext of key under the current subkey: the scheme
// model/data/credsealed uses for channel keys (AES-256-GCM, a fresh nonce
// first, the row as length-prefixed associated data), under its own
// subkey and associated-data prefix.
func (s *Web) seal(owner kernel.OwnerID, provider string, key kernel.Secret) []byte {
	nonce := make([]byte, s.aead.NonceSize(), s.aead.NonceSize()+len(key.Reveal())+s.aead.Overhead())
	rand.Read(nonce)
	return s.aead.Seal(nonce, nonce, []byte(key.Reveal()), associatedData(owner, provider))
}

// open is the key in payload; one sealed under another root key, or for
// another row, is unreadable. Nothing of the payload is kept.
func (s *Web) open(owner kernel.OwnerID, provider, keyID string, payload []byte) webtool.StoredKey {
	n := s.aead.NonceSize()
	if keyID != s.keyID || len(payload) < n+s.aead.Overhead() {
		return webtool.StoredKey{Unreadable: true}
	}
	plain, err := s.aead.Open(nil, payload[:n], payload[n:], associatedData(owner, provider))
	if err != nil {
		return webtool.StoredKey{Unreadable: true}
	}
	return webtool.StoredKey{Secret: kernel.NewSecret(string(plain))}
}

// associatedData encodes the row unambiguously: each field is
// length-prefixed, so no two rows share an encoding.
func associatedData(owner kernel.OwnerID, provider string) []byte {
	ad := []byte("mochy/web-cred/v1")
	for _, f := range []string{string(owner), provider} {
		ad = binary.AppendUvarint(ad, uint64(len(f)))
		ad = append(ad, f...)
	}
	return ad
}
