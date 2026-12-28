package sql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// Owner-wide settings writes racing each other on PG (SQLite's one writer
// orders them anyway): each succeeds and the result is one of them whole.
func TestSettingsRaces(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{
		{"ConcurrentChannelOrder", concurrentChannelOrder},
		{"ConcurrentResetChannels", concurrentResetChannels},
		{"ConcurrentCatalogChannelLockOrder", concurrentCatalogChannelLockOrder},
		{"ConcurrentModelCreate", concurrentModelCreate},
		{"ConcurrentRoutingPolicy", concurrentRoutingPolicy},
		{"ConcurrentRoutingPolicyAndManualSwitch", concurrentRoutingPolicyAndManualSwitch},
	})
}

const racers = 32

// race runs fn(i) for i < racers at once and fails on any error.
func race(t *testing.T, fn func(i int) error) {
	t.Helper()
	errs := make([]error, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = fn(i) }()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func keyedChannel(t *testing.T, o kernel.OwnerID, key string) *domain.Channel {
	t.Helper()
	c := newChannel(t, domain.OwnerScope(o), key)
	if err := c.SetClientKey(key); err != nil {
		t.Fatal(err)
	}
	return c
}

func concurrentChannelOrder(t *testing.T, db store.DB) {
	o, s := owner(), NewSettings(db)
	keys := []string{"a", "b", "c", "d"}
	for _, k := range keys {
		if err := NewChannels(db).Save(t.Context(), keyedChannel(t, o, k)); err != nil {
			t.Fatal(err)
		}
	}
	orders := make([][]string, racers)
	for i := range orders {
		orders[i] = append(slices.Clone(keys[i%4:]), keys[:i%4]...)
	}
	race(t, func(i int) error { return s.SetChannelOrder(t.Context(), o, orders[i], nil) })
	got, err := s.ChannelOrder(t.Context(), o, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(orders, func(w []string) bool { return slices.Equal(w, got) }) {
		t.Fatalf("order %v is none of the written ones", got)
	}
}

// Each reset stores channels p1 and p2 under fresh ids, places both and
// binds model m1 to its p1: after the race the owner holds one reset's
// set, m1 bound once to its p1.
func concurrentResetChannels(t *testing.T, db store.DB) {
	o, s := owner(), NewSettings(db)
	m := newModel(t, domain.OwnerScope(o), "m1")
	if err := m.SetClientKey("m1"); err != nil {
		t.Fatal(err)
	}
	if err := NewCatalog(db).Save(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	race(t, func(i int) error {
		var chans []*domain.Channel
		var placed []domain.ChannelID
		for _, k := range []string{"p1", "p2"} {
			c, err := domain.NewChannel(domain.ChannelID(fmt.Sprintf("ch_%s_%02d_%s", o, i, k)), domain.OwnerScope(o), k,
				"https://api.example.com/v1", domain.FormatOpenAI, domain.Location{Kind: egressdomain.LocationServer}, domain.NoCredential(), nil)
			if err == nil {
				err = c.SetClientKey(k)
			}
			if err != nil {
				return err
			}
			chans, placed = append(chans, c), append(placed, c.ID())
		}
		return s.ResetChannels(t.Context(), o, chans, placed,
			[]app.ChannelModelBinding{{Channel: chans[0].ID(), Model: "m1", Upstream: "up"}})
	})
	got, err := s.ChannelOrder(t.Context(), o, nil)
	if err != nil || !slices.Equal(got, []string{"p1", "p2"}) {
		t.Fatalf("order %v, %v; want [p1 p2]", got, err)
	}
	p1, err := s.ChannelByKey(t.Context(), domain.OwnerScope(o), "p1")
	if err != nil {
		t.Fatal(err)
	}
	bound, err := NewCatalog(db).Get(t.Context(), domain.OwnerScope(o), m.ID())
	if err != nil {
		t.Fatal(err)
	}
	if bs := bound.Bindings(); len(bs) != 1 || bs[0].Channel != p1.ID() {
		t.Fatalf("m1 bindings %v, want one to %s", bs, p1.ID())
	}
}

// Models created at once each take their own catalog position.
func concurrentModelCreate(t *testing.T, db store.DB) {
	o := owner()
	race(t, func(i int) error {
		return NewCatalog(db).Save(t.Context(), newModel(t, domain.OwnerScope(o), fmt.Sprintf("m%02d", i)))
	})
	var pos []int64
	err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
		rows, err := query.Of(s).Query(`SELECT position FROM model_catalog WHERE owner = ? ORDER BY position`, string(o))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p int64
			if err := rows.Scan(&p); err != nil {
				return err
			}
			pos = append(pos, p)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pos) != racers || len(slices.Compact(slices.Clone(pos))) != racers {
		t.Fatalf("positions %v, want %d distinct", pos, racers)
	}
}

// Concurrent partial routing policy patches on a fresh owner neither lose
// updates nor fail on the NOT NULL manual_channel_switch column.
func concurrentRoutingPolicy(t *testing.T, db store.DB) {
	o, s := owner(), NewSettings(db)
	sticky, slow, auto, hard := 900, 30, true, 240
	patches := []domain.RoutingOverrides{
		{StickyTTLSec: &sticky},
		{SlowTTFTSec: &slow},
		{SlowTTFTAuto: &auto},
		{FirstFrameTimeoutSec: &hard},
	}
	race(t, func(i int) error {
		p := patches[i%len(patches)]
		_, err := s.UpdateRoutingPolicy(t.Context(), o, func(cur domain.RoutingOverrides) (domain.RoutingOverrides, error) {
			return domain.MergeUserRoutingOverrides(cur, p)
		})
		return err
	})
	got, err := s.RoutingPolicy(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if got.StickyTTLSec == nil || *got.StickyTTLSec != sticky ||
		got.SlowTTFTSec == nil || *got.SlowTTFTSec != slow ||
		got.SlowTTFTAuto == nil || *got.SlowTTFTAuto != auto ||
		got.FirstFrameTimeoutSec == nil || *got.FirstFrameTimeoutSec != hard {
		t.Fatalf("after concurrent patches: got %+v, want all 4 fields preserved", got)
	}
	if on, err := s.ManualSwitch(t.Context(), o); err != nil || on {
		t.Fatalf("manual switch = %v, %v; want false", on, err)
	}
}

// Concurrent UpdateRoutingPolicy and SetManualSwitch on a fresh owner preserve
// both columns without lost updates or constraint errors.
func concurrentRoutingPolicyAndManualSwitch(t *testing.T, db store.DB) {
	o, s := owner(), NewSettings(db)
	sticky := 1800
	race(t, func(i int) error {
		if i%2 == 0 {
			return s.SetManualSwitch(t.Context(), o, true)
		}
		_, err := s.UpdateRoutingPolicy(t.Context(), o, func(cur domain.RoutingOverrides) (domain.RoutingOverrides, error) {
			return domain.MergeUserRoutingOverrides(cur, domain.RoutingOverrides{StickyTTLSec: &sticky})
		})
		return err
	})
	on, err := s.ManualSwitch(t.Context(), o)
	if err != nil || !on {
		t.Fatalf("manual switch = %v, %v; want true", on, err)
	}
	got, err := s.RoutingPolicy(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if got.StickyTTLSec == nil || *got.StickyTTLSec != sticky {
		t.Fatalf("routing policy = %+v, want sticky_ttl_sec=%d", got, sticky)
	}
}

// Concurrent Catalog.Save, Catalog.Delete, Channels.Save, and ResetChannels
// on the same owner follow canonical lock order (owner -> sorted channels ->
// catalog) and never deadlock on PG.
func concurrentCatalogChannelLockOrder(t *testing.T, db store.DB) {
	o := owner()
	scope := domain.OwnerScope(o)
	cat, chs, settings := NewCatalog(db), NewChannels(db), NewSettings(db)

	c1 := keyedChannel(t, o, "c1")
	c2 := keyedChannel(t, o, "c2")
	for _, c := range []*domain.Channel{c1, c2} {
		if err := chs.Save(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	shared := newModel(t, scope, "shared")
	if err := shared.Bind(domain.ModelBinding{Channel: c1.ID(), Upstream: "u1"}, scope); err != nil {
		t.Fatal(err)
	}
	if err := shared.Bind(domain.ModelBinding{Channel: c2.ID(), Upstream: "u2"}, scope); err != nil {
		t.Fatal(err)
	}
	if err := cat.Save(t.Context(), shared); err != nil {
		t.Fatal(err)
	}

	// Phase 1: Catalog.Save (reversed binding order), Catalog.Delete, and
	// Channels.Save concurrently on stable channels must all succeed without deadlock.
	race(t, func(i int) error {
		switch i % 3 {
		case 0:
			m := newModel(t, scope, fmt.Sprintf("save-%02d", i))
			if err := m.Bind(domain.ModelBinding{Channel: c2.ID(), Upstream: "u2"}, scope); err != nil {
				return err
			}
			if err := m.Bind(domain.ModelBinding{Channel: c1.ID(), Upstream: "u1"}, scope); err != nil {
				return err
			}
			return cat.Save(t.Context(), m)
		case 1:
			m := newModel(t, scope, fmt.Sprintf("del-%02d", i))
			if err := m.Bind(domain.ModelBinding{Channel: c1.ID(), Upstream: "u1"}, scope); err != nil {
				return err
			}
			if err := m.Bind(domain.ModelBinding{Channel: c2.ID(), Upstream: "u2"}, scope); err != nil {
				return err
			}
			if err := cat.Save(t.Context(), m); err != nil {
				return err
			}
			return cat.Delete(t.Context(), scope, m.ID(), m.Version())
		default:
			c := c1
			if i%2 == 1 {
				c = c2
			}
			loaded, err := chs.Get(t.Context(), scope, c.ID())
			if err != nil {
				return err
			}
			err = chs.Save(t.Context(), loaded)
			if errors.Is(err, app.ErrConflict) {
				return nil
			}
			return err
		}
	})

	// Phase 2: ResetChannels racing Catalog.Save / Catalog.Delete / Channels.Save
	// must never deadlock (domain errors like ErrChannelNotFound / ErrNotFound are
	// expected when ResetChannels replaces channels mid-flight).
	o2 := owner()
	scope2 := domain.OwnerScope(o2)
	baseCh := keyedChannel(t, o2, "p1")
	if err := chs.Save(t.Context(), baseCh); err != nil {
		t.Fatal(err)
	}
	baseSnap := baseCh.Snapshot()
	m2 := newModel(t, scope2, "m2")
	if err := m2.SetClientKey("m2"); err != nil {
		t.Fatal(err)
	}
	if err := cat.Save(t.Context(), m2); err != nil {
		t.Fatal(err)
	}
	race(t, func(i int) error {
		switch i % 3 {
		case 0:
			c, err := domain.NewChannel(domain.ChannelID(fmt.Sprintf("ch_%s_%02d", o2, i)), scope2, "p1",
				"https://api.example.com/v1", domain.FormatOpenAI, domain.Location{Kind: egressdomain.LocationServer}, domain.NoCredential(), nil)
			if err == nil {
				err = c.SetClientKey("p1")
			}
			if err != nil {
				return err
			}
			return settings.ResetChannels(t.Context(), o2, []*domain.Channel{c}, []domain.ChannelID{c.ID()},
				[]app.ChannelModelBinding{{Channel: c.ID(), Model: "m2", Upstream: "up"}})
		case 1:
			m := newModel(t, scope2, fmt.Sprintf("race-m-%02d", i))
			if err := m.Bind(domain.ModelBinding{Channel: baseCh.ID(), Upstream: "u"}, scope2); err != nil {
				return err
			}
			err := cat.Save(t.Context(), m)
			if errors.Is(err, app.ErrNotFound) || errors.Is(err, app.ErrConflict) {
				return nil
			}
			return err
		default:
			err := chs.Save(t.Context(), domain.RestoreChannel(baseSnap))
			if errors.Is(err, app.ErrNotFound) || errors.Is(err, app.ErrConflict) {
				return nil
			}
			return err
		}
	})
}
