package sql

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/store"
)

// redoDB runs every write's fn twice, rolling the first run back, as the
// store does after a failure known not to have committed: what fn keeps
// outside the Tx must start over. between runs between the two.
type redoDB struct {
	store.DB
	between func()
}

var errRolledBack = errors.New("first run rolled back")

func (d redoDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return errRolledBack
	}, opts...)
	if !errors.Is(err, errRolledBack) {
		return err
	}
	if d.between != nil {
		d.between()
	}
	return d.DB.InTx(ctx, fn, opts...)
}

func TestSettingsRedo(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{
		{"ChannelOrderRedo", channelOrderRedo},
		{"MaterializeRedo", materializeRedo},
	})
}

// A redone reorder clears the order it is replacing again.
func channelOrderRedo(t *testing.T, db store.DB) {
	o := owner()
	for _, k := range []string{"a", "b"} {
		if err := NewChannels(db).Save(t.Context(), keyedChannel(t, o, k)); err != nil {
			t.Fatal(err)
		}
	}
	s := NewSettings(db)
	if err := s.SetChannelOrder(t.Context(), o, []string{"a", "b"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := NewSettings(redoDB{DB: db}).SetChannelOrder(t.Context(), o, []string{"b", "a"}, nil); err != nil {
		t.Fatalf("redone reorder: %v", err)
	}
	if got, err := s.ChannelOrder(t.Context(), o, nil); err != nil || !slices.Equal(got, []string{"b", "a"}) {
		t.Fatalf("order %v, %v", got, err)
	}
}

// A redone materialization that finds the marker another writer committed
// in between reports that it wrote nothing.
func materializeRedo(t *testing.T, db store.DB) {
	o := owner()
	var other bool
	var otherErr error
	d := redoDB{DB: db, between: func() {
		other, otherErr = NewSettings(db).Materialize(t.Context(), o, app.Seed{})
	}}
	wrote, err := NewSettings(d).Materialize(t.Context(), o, app.Seed{})
	if err != nil || otherErr != nil || !other || wrote {
		t.Fatalf("redone Materialize = %v, %v; the peer's = %v, %v; want false, nil, true, nil", wrote, err, other, otherErr)
	}
}
