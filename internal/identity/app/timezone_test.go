package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// SetTimeZone takes a name the server loads and writes it once; reading it
// back by owner gives it, and an owner without an account has none.
func TestSetTimeZoneWritesOnce(t *testing.T) {
	ctx := context.Background()
	e := newProfileEnv(t, localRef, "Ann")
	if got, err := e.u.TimeZone(ctx, "o1"); err != nil || got != "" {
		t.Fatalf("before: %q %v", got, err)
	}
	if err := e.u.SetTimeZone(ctx, e.p, "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	if got, err := e.u.TimeZone(ctx, "o1"); err != nil || got != "Asia/Shanghai" {
		t.Fatalf("after: %q %v", got, err)
	}
	if err := e.u.SetTimeZone(ctx, e.p, "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	if len(e.accounts.saves) != 1 || e.accounts.get(localRef).ver != 2 {
		t.Fatalf("the same zone wrote again: %d saves, v%d", len(e.accounts.saves), e.accounts.get(localRef).ver)
	}
	if got, err := e.u.TimeZone(ctx, "nobody"); err != nil || got != "" {
		t.Fatalf("an owner without an account: %q %v", got, err)
	}
}

// Only a name the embedded tzdata carries is a zone: not "", "Local",
// "posixrules", a path or a name only this host's zoneinfo has.
func TestSetTimeZoneRefuses(t *testing.T) {
	e := newProfileEnv(t, localRef, "Ann")
	for _, bad := range []string{"", "Local", "posixrules", "./Asia/Shanghai", "posix/Asia/Shanghai", "Mars/Olympus", "../../etc/passwd", "Asia/Shanghai "} {
		if err := e.u.SetTimeZone(context.Background(), e.p, bad); !errors.Is(err, domain.ErrInvalidTimeZone) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if len(e.accounts.saves) != 0 {
		t.Fatalf("a refusal wrote %d saves", len(e.accounts.saves))
	}
}

// A write that loses its version race reads again and tries once more;
// losing twice is reported.
func TestSetTimeZoneRetriesOnce(t *testing.T) {
	ctx := context.Background()
	e := newProfileEnv(t, localRef, "Ann")
	e.accounts.racing = 1
	if err := e.u.SetTimeZone(ctx, e.p, "Europe/London"); err != nil {
		t.Fatalf("one lost race: %v", err)
	}
	if got := e.accounts.get(localRef).acc.TimeZone(); got != "Europe/London" {
		t.Fatalf("zone %q", got)
	}
	e.accounts.racing = 2
	if err := e.u.SetTimeZone(ctx, e.p, "America/New_York"); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("two lost races: %v", err)
	}
	if e.accounts.racing != 0 {
		t.Fatalf("%d racing saves left: it tried more than twice", e.accounts.racing)
	}
}

func TestSetTimeZoneHookLifecycle(t *testing.T) {
	ctx := context.Background()
	e := newProfileEnv(t, localRef, "Ann")
	var calls []string
	var fail bool
	e.u.SetTimeZoneHook(func(_ context.Context, _ store.Tx, owner kernel.OwnerID, tz string) error {
		calls = append(calls, string(owner)+":"+tz)
		if fail {
			return errDown
		}
		return nil
	})
	// Retry after one version conflict runs the hook only once on the winning save.
	e.accounts.racing = 1
	if err := e.u.SetTimeZone(ctx, e.p, "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != "o1:Asia/Shanghai" {
		t.Fatalf("calls = %v, want [o1:Asia/Shanghai]", calls)
	}
	// Unchanged time zone does not invoke the hook.
	if err := e.u.SetTimeZone(ctx, e.p, "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("unchanged zone called hook again: %v", calls)
	}
	// Failing hook aborts the save and leaves the previous time zone intact.
	fail = true
	if err := e.u.SetTimeZone(ctx, e.p, "Europe/London"); !errors.Is(err, errDown) {
		t.Fatalf("got err = %v, want errDown", err)
	}
	if got := e.accounts.get(localRef).acc.TimeZone(); got != "Asia/Shanghai" {
		t.Fatalf("zone changed after hook failure: %q", got)
	}
}
