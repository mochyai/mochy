// Package data stores capture's consent ledgers on the store seam and
// publishes and reads the account-pref-changed Hint of the consent switch.
// Its SQL is written once and runs unchanged on both engines; only the
// migrations differ.
package data

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/mochyai/mochy/internal/capture/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the capture tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "capture", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// HintTopic is the payload topic of the consent switch: a reader of it
// re-reads capture consent.
const HintTopic = "capture"

func publish(h store.Hints, tx store.Tx, o kernel.OwnerID) error {
	b, err := kernel.PrefHint{Owner: o, Topic: HintTopic}.Encode()
	if err != nil {
		return err
	}
	if err := h.Publish(tx, kernel.PrefTopic, b); err != nil {
		return fmt.Errorf("capture: publish pref hint: %w", err)
	}
	return nil
}

// PrefHints implements app.PrefHints over the pref topic, yielding the owners
// of capture's own hints.
type PrefHints struct{ db store.DB }

var _ app.PrefHints = PrefHints{}

func NewPrefHints(db store.DB) PrefHints { return PrefHints{db: db} }

// Subscribe subscribes at once and closes when ctx ends. A resync after a
// reconnect names no owner: it yields "".
func (p PrefHints) Subscribe(ctx context.Context) <-chan kernel.OwnerID {
	hints := p.db.Hints().Subscribe(ctx, kernel.PrefTopic)
	out := make(chan kernel.OwnerID)
	go func() {
		defer close(out)
		for h := range hints {
			owner, ok := ownerOf(h)
			if !ok {
				continue
			}
			select {
			case out <- owner:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// ownerOf is the owner a hint invalidates: "" for a resync, nothing for
// another context's switch.
func ownerOf(h store.Hint) (kernel.OwnerID, bool) {
	if h.Topic == store.ResyncTopic {
		return "", true
	}
	if h.Topic != kernel.PrefTopic {
		return "", false
	}
	ph, err := kernel.DecodePrefHint(h.Payload)
	if err != nil || ph.Topic != HintTopic || ph.Owner == "" {
		return "", false
	}
	return ph.Owner, true
}
