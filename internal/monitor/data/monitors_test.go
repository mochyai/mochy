package data_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/app"
	monitordata "github.com/mochyai/mochy/internal/monitor/data"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

var migrations = []store.Migrations{monitordata.Migrations()}

var t0 = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

func TestMigrationParity(t *testing.T) {
	matrix.CheckMigrationParity(t, migrations)
}

func TestMonitors(t *testing.T) {
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, store.DB)
		}{
			{"RoundTrip", testRoundTrip},
			{"SecondInsertOfACallFails", testSecondInsertOfACallFails},
			{"MissingIsNotFound", testMissing},
			{"TimesKeepMicroseconds", testTimesKeepMicroseconds},
			{"AdvanceOnlyTheDueTickOfAnActiveRow", testAdvance},
			{"StreamRoundTripsItsZeroTimes", testStreamRoundTrip},
			{"AdvanceAStreamOnlyFromItsCursor", testAdvanceStream},
			{"StopWithinReach", testStop},
			{"EndOnlyAnActiveRow", testEnd},
			{"CountActiveByConversation", testCountActive},
			{"ListActiveThenRecentlyEnded", testList},
			{"PurgeClosedRowsEndedBeforeTheCut", testPurgeEnded},
			{"BackfillWorldIDAndListUnpinnedSandbox", testBackfillWorldID},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, db) })
		}
	})
}

func uniq() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// conv is one user's conversation: a root tree, and a sub-agent's tree
// under it.
type conv struct {
	owner      kernel.OwnerID
	root, sub  kernel.TreeID
	rootBranch kernel.BranchID
}

func newConv() conv {
	u := uniq()
	return conv{owner: kernel.OwnerID("o-" + u), root: kernel.TreeID("t-" + u), sub: kernel.TreeID("ts-" + u),
		rootBranch: kernel.BranchID("b-" + u)}
}

func (c conv) origin(sub bool) domain.Origin {
	o := domain.Origin{Owner: c.owner, Branch: c.rootBranch, Tree: c.root, RootBranch: c.rootBranch, RootTree: c.root,
		Exec: kernel.ExecID("x" + uniq())}
	if sub {
		o.Branch, o.Tree = kernel.BranchID("bs-"+uniq()), c.sub
	}
	return o
}

func intervalMS(d time.Duration) *int64 {
	v := d.Milliseconds()
	return &v
}

func (c conv) monitor(t *testing.T, sub bool, created time.Time) domain.Monitor {
	t.Helper()
	cmd := "gh run list | grep fail"
	m, err := domain.Admit(domain.Request{Description: "watch CI", Prompt: "report", IntervalMS: intervalMS(time.Minute),
		Command: &cmd}, c.origin(sub), created)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// in runs fn on the monitors table in one Tx.
func in[T any](t *testing.T, db store.DB, fn func(r app.Repo) (T, error)) (T, error) {
	t.Helper()
	var out T
	err := db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		v, err := fn(monitordata.Bind(tx))
		if err != nil {
			return err
		}
		tx.OnCommit(func() { out = v })
		return nil
	})
	return out, err
}

// insert writes m in its own Tx and returns it as read back.
func insert(t *testing.T, db store.DB, m domain.Monitor) domain.Monitor {
	t.Helper()
	if _, err := in(t, db, func(r app.Repo) (struct{}, error) { return struct{}{}, r.Insert(m) }); err != nil {
		t.Fatal(err)
	}
	return get(t, db, m.ID)
}

// get reads the monitor id on a read snapshot.
func get(t *testing.T, db store.DB, id domain.ID) domain.Monitor {
	t.Helper()
	var m domain.Monitor
	err := db.Read(context.Background(), func(_ context.Context, h store.Snapshot) (err error) {
		m, err = monitordata.ReadBind(h).Get(id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type changed struct {
	m  domain.Monitor
	ok bool
}

// advance commits m from the clock monitor's tick at tick.
func advance(t *testing.T, db store.DB, m domain.Monitor, tick time.Time) bool {
	t.Helper()
	return advanceFrom(t, db, m, domain.Monitor{NextAt: tick})
}

// advanceFrom commits m from the row's progress in from.
func advanceFrom(t *testing.T, db store.DB, m, from domain.Monitor) bool {
	t.Helper()
	ok, err := in(t, db, func(r app.Repo) (bool, error) { return r.Advance(m, from) })
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func stop(t *testing.T, db store.DB, id domain.ID, rc domain.Reach, now time.Time) (changed, error) {
	t.Helper()
	return in(t, db, func(r app.Repo) (changed, error) {
		m, ok, err := r.Stop(id, rc, now)
		return changed{m, ok}, err
	})
}

func end(t *testing.T, db store.DB, id domain.ID, reason domain.EndReason, now time.Time) (changed, error) {
	t.Helper()
	return in(t, db, func(r app.Repo) (changed, error) {
		m, ok, err := r.End(id, reason, now)
		return changed{m, ok}, err
	})
}

func testRoundTrip(t *testing.T, db store.DB) {
	c := newConv()
	full := c.monitor(t, true, t0)
	full.World.Provider, full.World.Handle = "docker", "c0ffee"
	full.Machine, full.WorldKey = "m-1", "branch/b1"
	full.WorldID, full.ContainerHandle = "world-uuid-1", "ctr-incarnation-1"
	full.LastTickAt, full.LastCheckedAt, full.LastFiredAt = t0.Add(time.Minute), t0.Add(61*time.Second), t0.Add(62*time.Second)
	full.Fires, full.CheckErrors, full.LastEventHash, full.LastError = 3, 2, "abc", "the check was killed"
	full.EndReason, full.EndedAt = domain.EndExpired, t0.Add(time.Hour)
	if got := insert(t, db, full); got != full {
		t.Fatalf("interval monitor read back\n%+v\nwant\n%+v", got, full)
	}
	at := "2026-12-04T18:00:00.250+08:00"
	bare, err := domain.Admit(domain.Request{Description: "remind", Prompt: "check", At: &at}, c.origin(false), t0)
	if err != nil {
		t.Fatal(err)
	}
	got := insert(t, db, bare)
	if got != bare || !got.At.Equal(time.Date(2026, 12, 4, 10, 0, 0, 250e6, time.UTC)) || got.Interval != 0 || !got.Anchor.IsZero() ||
		got.HasCommand() || !got.EndedAt.IsZero() || !got.Active() {
		t.Fatalf("at monitor read back\n%+v\nwant\n%+v", got, bare)
	}
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	rule, o := "0 9 * * 1-5", c.origin(false)
	o.Zone, o.ZoneDefaulted = shanghai, true
	wall, err := domain.Admit(domain.Request{Description: "report", Prompt: "write it", Cron: &rule}, o, t0)
	if err != nil {
		t.Fatal(err)
	}
	// The zone is stored by its name and loaded again; that it was a
	// default is the creating call's only.
	got = insert(t, db, wall)
	want := wall
	want.Zone, want.ZoneDefaulted = got.Zone, false
	if got != want || got.Cron != rule || got.ZoneName() != "Asia/Shanghai" || got.Interval != 0 || !got.At.IsZero() {
		t.Fatalf("cron monitor read back\n%+v\nwant\n%+v", got, want)
	}
	// A stored zone this server does not load reads back by name, so its
	// tick can end it failed and say which.
	// "" and "Local" load as UTC and the host's zone, so they count as
	// not loading too.
	for _, name := range []string{"Gone/Zone", "", "Local"} {
		o = c.origin(false)
		o.Zone = time.FixedZone(name, 0)
		gone, err := domain.Admit(domain.Request{Description: "report", Prompt: "write it", Cron: &rule}, o, t0)
		if err != nil {
			t.Fatal(err)
		}
		got = insert(t, db, gone)
		if got.Zone != nil || got.ZoneUnloaded != name || !strings.Contains(got.Unreadable(), fmt.Sprintf("%q", name)) {
			t.Fatalf("a zone that does not load: %+v", got)
		}
	}
}

// The create use case looks a call up before it inserts; the unique
// create_exec behind it turns a second row of one call into an error,
// whatever its id, and the first row stays as it was.
func testSecondInsertOfACallFails(t *testing.T, db store.DB) {
	c := newConv()
	m := insert(t, db, c.monitor(t, false, t0))
	replay := m
	replay.ID, replay.Description, replay.NextAt = "mother", "another", t0.Add(time.Hour)
	if _, err := in(t, db, func(r app.Repo) (struct{}, error) { return struct{}{}, r.Insert(replay) }); err == nil {
		t.Fatal("a second insert of one call succeeded")
	}
	n, err := in(t, db, func(r app.Repo) (int, error) { return r.CountActive(c.owner, c.root) })
	if err != nil || n != 1 {
		t.Fatalf("active %d, %v", n, err)
	}
	byExec, err := in(t, db, func(r app.Repo) (domain.Monitor, error) { return r.ByExec(m.CreateExec) })
	if err != nil || byExec != m {
		t.Fatalf("by call %+v, %v", byExec, err)
	}
}

func testMissing(t *testing.T, db store.DB) {
	for name, fn := range map[string]func(app.Repo) (domain.Monitor, error){
		"get":     func(r app.Repo) (domain.Monitor, error) { return r.Get("mnone") },
		"by call": func(r app.Repo) (domain.Monitor, error) { return r.ByExec("xnone") },
		"end": func(r app.Repo) (domain.Monitor, error) {
			m, _, err := r.End("mnone", domain.EndFailed, t0)
			return m, err
		},
	} {
		if _, err := in(t, db, fn); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v, want not found", name, err)
		}
	}
	ok, err := in(t, db, func(r app.Repo) (bool, error) {
		return r.Advance(domain.Monitor{ID: "mnone", NextAt: t0}, domain.Monitor{NextAt: t0})
	})
	if err != nil || ok {
		t.Fatalf("advance of a missing row: %v %v", ok, err)
	}
	if _, err := stop(t, db, "mnone", domain.Reach{Owner: "o", Tree: "t"}, t0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stop of a missing row: %v", err)
	}
}

func testTimesKeepMicroseconds(t *testing.T, db store.DB) {
	m := insert(t, db, newConv().monitor(t, false, t0))
	next := m
	next.NextAt = t0.Add(2*time.Minute + 123456789)
	next.LastCheckedAt = t0.Add(time.Minute + 987654321)
	if !advance(t, db, next, m.NextAt) {
		t.Fatal("advance did not match")
	}
	got := get(t, db, m.ID)
	if !got.NextAt.Equal(next.NextAt.Truncate(time.Microsecond)) || !got.LastCheckedAt.Equal(next.LastCheckedAt.Truncate(time.Microsecond)) {
		t.Fatalf("read back %v %v", got.NextAt, got.LastCheckedAt)
	}
	if got.NextAt.Location() != time.UTC {
		t.Fatalf("zone %v", got.NextAt.Location())
	}
	// The condition truncates its argument the same way, so the tick the
	// caller holds still names the row.
	later := got
	later.NextAt = t0.Add(3 * time.Minute)
	if !advance(t, db, later, next.NextAt) {
		t.Fatal("a nanosecond tick did not match its stored value")
	}
}

func testAdvance(t *testing.T, db store.DB) {
	m := insert(t, db, newConv().monitor(t, false, t0))
	tick := m.NextAt
	next := m
	next.NextAt, next.LastTickAt, next.LastCheckedAt = tick.Add(time.Minute), tick, tick.Add(time.Second)
	next.Fires, next.CheckErrors, next.LastEventHash, next.LastError, next.LastFiredAt = 1, 0, "h1", "", tick.Add(time.Second)
	if !advance(t, db, next, tick) {
		t.Fatal("the due tick did not advance")
	}
	if got := get(t, db, m.ID); got != next {
		t.Fatalf("after advance\n%+v\nwant\n%+v", got, next)
	}
	// A redo of the committed tick, or a tick that is not the stored one.
	stale := next
	stale.Fires = 9
	if advance(t, db, stale, tick) {
		t.Fatal("a tick already committed advanced again")
	}
	if advance(t, db, stale, tick.Add(time.Hour)) {
		t.Fatal("a tick that is not due advanced")
	}
	// The tick that ends the row keeps its next_at; its redo still finds
	// nothing to do.
	ended := next
	ended.EndReason, ended.EndedAt, ended.CheckErrors = domain.EndCheckFailing, tick.Add(time.Minute), 5
	if !advance(t, db, ended, next.NextAt) {
		t.Fatal("the ending tick did not advance")
	}
	if advance(t, db, ended, next.NextAt) {
		t.Fatal("an ended row advanced")
	}
	if got := get(t, db, m.ID); got != ended {
		t.Fatalf("after the end\n%+v\nwant\n%+v", got, ended)
	}
}

func testStop(t *testing.T, db store.DB) {
	c := newConv()
	m := insert(t, db, c.monitor(t, true, t0))
	other := c
	other.owner = "o-other"
	for name, rc := range map[string]domain.Reach{
		"another owner":                  {Owner: other.owner, Tree: c.sub},
		"another tree":                   {Owner: c.owner, Tree: "t-other"},
		"the root tree without Root":     {Owner: c.owner, Tree: c.root},
		"its own tree as a conversation": {Owner: c.owner, Tree: c.sub, Root: true},
		"another owner of the same root": {Owner: other.owner, Tree: c.root, Root: true},
	} {
		if _, err := stop(t, db, m.ID, rc, t0); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s: %v, want not found", name, err)
		}
	}
	if got := get(t, db, m.ID); !got.Active() {
		t.Fatalf("a refused stop ended the row: %+v", got)
	}
	at := t0.Add(time.Minute)
	got, err := stop(t, db, m.ID, domain.Reach{Owner: c.owner, Tree: c.sub}, at)
	if err != nil || !got.ok || got.m.EndReason != domain.EndCancelled || !got.m.EndedAt.Equal(at) || !got.m.NextAt.Equal(m.NextAt) {
		t.Fatalf("stop by its tree: %+v %v", got, err)
	}
	again, err := stop(t, db, m.ID, domain.Reach{Owner: c.owner, Tree: c.root, Root: true}, at.Add(time.Hour))
	if err != nil || again.ok || again.m != got.m {
		t.Fatalf("repeated stop by the conversation: %+v %v", again, err)
	}
	if advance(t, db, m, m.NextAt) {
		t.Fatal("a tick advanced a stopped row")
	}
	expired := insert(t, db, c.monitor(t, false, t0))
	if _, err := end(t, db, expired.ID, domain.EndExpired, at); err != nil {
		t.Fatal(err)
	}
	late, err := stop(t, db, expired.ID, domain.Reach{Owner: c.owner, Tree: c.root, Root: true}, at.Add(time.Hour))
	if err != nil || late.ok || late.m.EndReason != domain.EndExpired || !late.m.EndedAt.Equal(at) {
		t.Fatalf("stop of an expired row: %+v %v", late, err)
	}
}

func testEnd(t *testing.T, db store.DB) {
	c := newConv()
	m := insert(t, db, c.monitor(t, false, t0))
	at := t0.Add(time.Minute)
	got, err := end(t, db, m.ID, domain.EndFailed, at)
	if err != nil || !got.ok || got.m.EndReason != domain.EndFailed || !got.m.EndedAt.Equal(at) {
		t.Fatalf("end: %+v %v", got, err)
	}
	again, err := end(t, db, m.ID, domain.EndFailed, at.Add(time.Hour))
	if err != nil || again.ok || again.m != got.m {
		t.Fatalf("second end: %+v %v", again, err)
	}
	stopped := insert(t, db, c.monitor(t, false, t0))
	if _, err := stop(t, db, stopped.ID, domain.Reach{Owner: c.owner, Tree: c.root}, at); err != nil {
		t.Fatal(err)
	}
	late, err := end(t, db, stopped.ID, domain.EndFailed, at.Add(time.Hour))
	if err != nil || late.ok || late.m.EndReason != domain.EndCancelled {
		t.Fatalf("end of a stopped row: %+v %v", late, err)
	}
}

func testCountActive(t *testing.T, db store.DB) {
	c := newConv()
	count := func() int {
		t.Helper()
		n, err := in(t, db, func(r app.Repo) (int, error) { return r.CountActive(c.owner, c.root) })
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("empty conversation counts %d", n)
	}
	insert(t, db, c.monitor(t, false, t0))
	insert(t, db, c.monitor(t, true, t0))
	ended := insert(t, db, c.monitor(t, true, t0))
	if _, err := end(t, db, ended.ID, domain.EndDone, t0); err != nil {
		t.Fatal(err)
	}
	other := newConv()
	other.root = c.root
	insert(t, db, other.monitor(t, false, t0))
	insert(t, db, newConv().monitor(t, false, t0))
	if n := count(); n != 2 {
		t.Fatalf("active %d, want the parent's and the sub-agent's", n)
	}
}

func testList(t *testing.T, db store.DB) {
	c := newConv()
	now := t0.Add(48 * time.Hour)
	since := now.Add(-domain.ListEndedWithin)
	a1 := insert(t, db, c.monitor(t, false, t0.Add(2*time.Minute)))
	a2 := insert(t, db, c.monitor(t, true, t0.Add(time.Minute)))
	old := insert(t, db, c.monitor(t, false, t0))
	e1 := insert(t, db, c.monitor(t, true, t0))
	e2 := insert(t, db, c.monitor(t, false, t0))
	e3 := insert(t, db, c.monitor(t, false, t0))
	for m, at := range map[domain.ID]time.Time{old.ID: since.Add(-time.Second), e1.ID: since, e2.ID: now.Add(-time.Minute), e3.ID: now.Add(-time.Hour)} {
		if _, err := end(t, db, m, domain.EndDone, at); err != nil {
			t.Fatal(err)
		}
	}
	insert(t, db, newConv().monitor(t, false, t0))
	list := func(rc domain.Reach, max int) []domain.ID {
		t.Helper()
		ms, err := in(t, db, func(r app.Repo) ([]domain.Monitor, error) { return r.List(rc, since, max) })
		if err != nil {
			t.Fatal(err)
		}
		var ids []domain.ID
		for _, m := range ms {
			ids = append(ids, m.ID)
		}
		return ids
	}
	for name, c := range map[string]struct {
		got, want []domain.ID
	}{
		"conversation":           {got: list(domain.Reach{Owner: c.owner, Tree: c.root, Root: true}, 20), want: []domain.ID{a2.ID, a1.ID, e2.ID, e3.ID, e1.ID}},
		"conversation, 2 ended":  {got: list(domain.Reach{Owner: c.owner, Tree: c.root, Root: true}, 2), want: []domain.ID{a2.ID, a1.ID, e2.ID, e3.ID}},
		"the root's own tree":    {got: list(domain.Reach{Owner: c.owner, Tree: c.root}, 20), want: []domain.ID{a1.ID, e2.ID, e3.ID}},
		"the sub-agent's tree":   {got: list(domain.Reach{Owner: c.owner, Tree: c.sub}, 20), want: []domain.ID{a2.ID, e1.ID}},
		"another owner":          {got: list(domain.Reach{Owner: "o-other", Tree: c.root, Root: true}, 20)},
		"no ended monitors kept": {got: list(domain.Reach{Owner: c.owner, Tree: c.root, Root: true}, 0), want: []domain.ID{a2.ID, a1.ID}},
	} {
		if len(c.got) != len(c.want) {
			t.Fatalf("%s: %v, want %v", name, c.got, c.want)
		}
		for i := range c.got {
			if c.got[i] != c.want[i] {
				t.Fatalf("%s: %v, want %v", name, c.got, c.want)
			}
		}
	}
}

func purgeEnded(t *testing.T, db store.DB, before time.Time, limit int) int {
	t.Helper()
	n, err := in(t, db, func(r app.Repo) (int, error) { return r.PurgeEnded(before, limit) })
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// gone reports whether the monitor id has no row any more.
func gone(t *testing.T, db store.DB, id domain.ID) bool {
	t.Helper()
	err := db.Read(context.Background(), func(_ context.Context, h store.Snapshot) error {
		_, err := monitordata.ReadBind(h).Get(id)
		return err
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	return errors.Is(err, store.ErrNotFound)
}

// The purge deletes only closed rows that ended strictly before the cut,
// at most limit of them; an active row, one not closed yet and one that
// ended at or after the cut stay.
func testPurgeEnded(t *testing.T, db store.DB) {
	c := newConv()
	// Rows of other tests share the table; a cut far back reaches only
	// this test's rows.
	base := t0.Add(-1000 * 24 * time.Hour)
	cut := base.Add(time.Hour)
	ended := func(at time.Time, closed bool) domain.Monitor {
		m := insert(t, db, c.monitor(t, false, base.Add(-time.Hour)))
		if got, err := end(t, db, m.ID, domain.EndExpired, at); err != nil || !got.ok {
			t.Fatalf("end: %+v %v", got, err)
		}
		if closed {
			if _, err := in(t, db, func(r app.Repo) (struct{}, error) { return struct{}{}, r.MarkClosed(m.ID) }); err != nil {
				t.Fatal(err)
			}
		}
		return m
	}
	due := []domain.Monitor{ended(base, true), ended(base.Add(time.Minute), true)}
	open := ended(base, false)
	atCut, after := ended(cut, true), ended(cut.Add(time.Minute), true)
	active := insert(t, db, c.monitor(t, true, base))

	if n := purgeEnded(t, db, cut, 1); n != 1 || gone(t, db, due[0].ID) == gone(t, db, due[1].ID) {
		t.Fatalf("a purge of 1 deleted %d", n)
	}
	if n := purgeEnded(t, db, cut, 10); n != 1 || !gone(t, db, due[0].ID) || !gone(t, db, due[1].ID) {
		t.Fatalf("the second purge deleted %d", n)
	}
	if n := purgeEnded(t, db, cut, 10); n != 0 {
		t.Fatalf("a purge with nothing due deleted %d", n)
	}
	for _, m := range []domain.Monitor{open, atCut, after, active} {
		if gone(t, db, m.ID) {
			t.Fatalf("%s was purged", m.ID)
		}
	}
}

// stream is a stream monitor of c created at created, with no expiry
// unless expires is set.
func (c conv) stream(t *testing.T, created time.Time, expires *int64) domain.Monitor {
	t.Helper()
	cmd := "tail -f log | grep --line-buffered ERROR"
	m, err := domain.Admit(domain.Request{Description: "watch log", Prompt: "report", Command: &cmd, ExpiresInMS: expires},
		c.origin(false), created)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func testStreamRoundTrip(t *testing.T, db store.DB) {
	c := newConv()
	m := c.stream(t, t0, nil)
	if !m.NextAt.IsZero() || !m.ExpiresAt.IsZero() {
		t.Fatalf("a stream without an expiry admits next %v, expires %v", m.NextAt, m.ExpiresAt)
	}
	if got := insert(t, db, m); got != m || !got.NextAt.IsZero() || !got.ExpiresAt.IsZero() {
		t.Fatalf("read back\n%+v\nwant\n%+v", got, m)
	}
	if got := get(t, db, m.ID); got.Source() != domain.SourceStream {
		t.Fatalf("source %v, want a stream", got.Source())
	}
	ms := domain.MaxExpiry.Milliseconds()
	timed := insert(t, db, c.stream(t, t0, &ms))
	if !timed.ExpiresAt.Equal(t0.Add(domain.MaxExpiry)) || !timed.NextAt.IsZero() {
		t.Fatalf("a stream with an expiry reads back expires %v, next %v", timed.ExpiresAt, timed.NextAt)
	}
}

func testAdvanceStream(t *testing.T, db store.DB) {
	m := insert(t, db, newConv().stream(t, t0, nil))
	next := m
	next.StreamOffset, next.Fires, next.LastFiredAt = 4096, 1, t0.Add(time.Second)
	if !advanceFrom(t, db, next, m) {
		t.Fatal("the delivery from the cursor did not commit")
	}
	if got := get(t, db, m.ID); got != next {
		t.Fatalf("after the delivery\n%+v\nwant\n%+v", got, next)
	}
	// A redo from the old cursor, or a holder that read from elsewhere.
	stale := next
	stale.StreamOffset, stale.Fires = 8192, 9
	if advanceFrom(t, db, stale, m) {
		t.Fatal("a delivery from a cursor already moved committed")
	}
	ended := next
	ended.StreamOffset, ended.EndReason, ended.EndedAt = 5000, domain.EndExited, t0.Add(time.Minute)
	if !advanceFrom(t, db, ended, next) {
		t.Fatal("the last delivery did not commit")
	}
	if advanceFrom(t, db, ended, ended) {
		t.Fatal("an ended stream advanced")
	}
	if got := get(t, db, m.ID); got != ended {
		t.Fatalf("after the end\n%+v\nwant\n%+v", got, ended)
	}
}

func testBackfillWorldID(t *testing.T, db store.DB) {
	c := newConv()
	unpinned := c.stream(t, t0, nil)
	unpinned.World.Provider, unpinned.World.Handle = "docker", "ctr-old"
	unpinned.WorldKey = "branch/b-old"
	unpinned = insert(t, db, unpinned)

	alreadyPinned := c.monitor(t, false, t0)
	alreadyPinned.WorldID, alreadyPinned.ContainerHandle = "w-existing", "ctr-existing"
	alreadyPinned = insert(t, db, alreadyPinned)

	onMachine := c.monitor(t, false, t0)
	onMachine.Machine = "m-paired"
	onMachine = insert(t, db, onMachine)

	var list []domain.Monitor
	err := db.Read(context.Background(), func(_ context.Context, h store.Snapshot) (err error) {
		list, err = monitordata.ListUnpinnedSandbox(h)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range list {
		if m.ID == unpinned.ID {
			found = true
		}
		if m.ID == alreadyPinned.ID || m.ID == onMachine.ID {
			t.Fatalf("unexpected monitor in unpinned list: %s", m.ID)
		}
	}
	if !found {
		t.Fatalf("unpinned monitor %s missing from ListUnpinnedSandbox", unpinned.ID)
	}

	var changed bool
	err = db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		ok, err := monitordata.BackfillWorldID(tx, unpinned.ID, "w-backfilled", "ctr-old")
		if err != nil {
			return err
		}
		tx.OnCommit(func() { changed = ok })
		return nil
	})
	if err != nil || !changed {
		t.Fatalf("BackfillWorldID = %v, %v; want true, nil", changed, err)
	}
	got := get(t, db, unpinned.ID)
	if got.WorldID != "w-backfilled" || got.ContainerHandle != "ctr-old" {
		t.Fatalf("after backfill = world_id=%q handle=%q", got.WorldID, got.ContainerHandle)
	}

	// Second backfill does not overwrite already-populated values.
	var changedAgain bool
	err = db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		ok, err := monitordata.BackfillWorldID(tx, unpinned.ID, "w-other", "ctr-other")
		if err != nil {
			return err
		}
		tx.OnCommit(func() { changedAgain = ok })
		return nil
	})
	if err != nil || changedAgain {
		t.Fatalf("second BackfillWorldID = %v, %v; want false, nil", changedAgain, err)
	}
	got = get(t, db, unpinned.ID)
	if got.WorldID != "w-backfilled" || got.ContainerHandle != "ctr-old" {
		t.Fatalf("overwritten by second backfill: world_id=%q handle=%q", got.WorldID, got.ContainerHandle)
	}
}
