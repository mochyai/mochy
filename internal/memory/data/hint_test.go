package data_test

import (
	"context"
	"testing"
	"time"

	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// heard collects the pref hints delivered before a marker published now:
// hints reach a subscriber in commit order, so every hint of an earlier
// commit is in the result, and a change that published nothing is absent.
func heard(t *testing.T, db store.DB, ch <-chan store.Hint) []actdomain.PrefHint {
	t.Helper()
	var got []actdomain.PrefHint
	for _, h := range storetest.AwaitMarker(t, db, ch, actdomain.PrefTopic) {
		if h.Topic != actdomain.PrefTopic {
			continue
		}
		p, err := actdomain.DecodePrefHint(h.Payload)
		if err != nil {
			t.Fatalf("hint payload %q: %v", h.Payload, err)
		}
		got = append(got, p)
	}
	return got
}

// A real change is heard after commit with the owner and the memory topic;
// a set to the current value writes nothing and publishes nothing.
func testHintOnChangeOnly(t *testing.T, db store.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	a := db
	svc := app.NewSettingsService(db, memorydata.Binder(db))
	o := newOwner()
	ch := storetest.Subscribe(t, ctx, db, actdomain.PrefTopic)

	on := true
	_, err := svc.Set(ctx, kernel.Principal{Owner: o}, &on, nil)
	must(t, "enable", err)
	got := heard(t, db, ch)
	if len(got) != 1 || got[0] != (actdomain.PrefHint{Owner: o, Topic: memorydata.HintTopic}) {
		t.Fatalf("after enable heard %+v; want one {%s %s}", got, o, memorydata.HintTopic)
	}
	_, err = svc.Set(ctx, kernel.Principal{Owner: o}, &on, nil)
	must(t, "enable again", err)
	if got := heard(t, db, ch); len(got) != 0 {
		t.Fatalf("unchanged set published %+v", got)
	}
	if _, v := get(t, a, o); v != 1 {
		t.Fatalf("version = %d after an unchanged set; want 1", v)
	}
}

// memory_enabled is a plain stored switch: Get and SetEnabled need no
// model readiness, and the value is kept while nothing can extract.
func testStoredWithoutReadiness(t *testing.T, db store.DB) {
	ctx := context.Background()
	svc := app.NewSettingsService(db, memorydata.Binder(db))
	p := kernel.Principal{Owner: newOwner()}
	on := true
	got, err := svc.Set(ctx, p, &on, nil)
	must(t, "enable", err)
	if !got.Enabled() {
		t.Fatal("Set(true) returned Off")
	}
	back, err := svc.Get(ctx, p)
	must(t, "get", err)
	if !back.Enabled() {
		t.Fatal("stored switch reads Off")
	}
}
