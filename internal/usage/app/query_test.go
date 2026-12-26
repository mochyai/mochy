package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// Run tree r1 -> r2 -> r3, plus r1 -> r4; one request per run, r3 also in
// another tree. Self, Lineage and Subtree totals follow the tree.
func TestRunAggregation(t *testing.T) {
	ctx := context.Background()
	e := newEnv()
	runs := []struct {
		id           domain.RequestID
		run, parent  kernel.RunID
		input, tokOK int64
	}{
		{"q1", "r1", "", 1, 1},
		{"q2", "r2", "r1", 10, 1},
		{"q3", "r3", "r2", 100, 1},
		{"q4", "r4", "r1", 1000, 0}, // unknown usage: counted, no tokens
	}
	for _, r := range runs {
		in := BeginInput{RequestID: r.id, Lease: lease, Attribution: attr(r.run, "r1", r.parent)}
		if r.id == "q3" {
			in.Attribution.TreeID = "t2"
		}
		e.mustBegin(t, in)
		u := domain.TokenUsage{}
		if r.tokOK == 1 {
			u = domain.TokenUsage{Known: true, Input: r.input, Output: 1}
		}
		if err := e.finish.Do(ctx, finishIn(r.id, u, nil)); err != nil {
			t.Fatal(err)
		}
	}
	q := NewRunUsage(e.db)
	tests := []struct {
		run    kernel.RunID
		scope  domain.Scope
		n      int64
		input  int64
		output int64
	}{
		{"r1", domain.ScopeSelf, 1, 1, 1},
		{"r1", domain.ScopeLineage, 4, 111, 3},
		{"r1", domain.ScopeSubtree, 4, 111, 3},
		{"r2", domain.ScopeSelf, 1, 10, 1},
		{"r2", domain.ScopeLineage, 0, 0, 0}, // r2 is no root
		{"r2", domain.ScopeSubtree, 2, 110, 2},
		{"r3", domain.ScopeSubtree, 1, 100, 1},
		{"r4", domain.ScopeSubtree, 1, 0, 0},
	}
	for _, tt := range tests {
		got, err := q.Do(ctx, "o1", tt.run, tt.scope)
		if err != nil {
			t.Fatal(err)
		}
		if got.Counts != (domain.Counts{Completed: tt.n}) || got.Tokens.Input != tt.input || got.Tokens.Output != tt.output {
			t.Errorf("%s %s = %+v", tt.run, tt.scope, got)
		}
	}
	for _, s := range []domain.Scope{domain.ScopeSelf, domain.ScopeLineage, domain.ScopeSubtree} {
		if other, err := q.Do(ctx, "o2", "r1", s); !errors.Is(err, ErrNotFound) || other != (RunTotals{}) {
			t.Errorf("other owner, %s: %+v %v; want ErrNotFound", s, other, err)
		}
		if _, err := q.Do(ctx, "o1", "r-none", s); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown run, %s: %v; want ErrNotFound", s, err)
		}
	}
	if _, err := NewConversationUsage(e.db).Do(ctx, "o2", "t1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("other owner's tree: %v; want ErrNotFound", err)
	}
	trees, _ := NewConversationUsage(e.db).Do(ctx, "o1", "t1")
	if len(trees) != 1 || trees[0].Counts.Completed != 3 || trees[0].Tokens.Input != 11 {
		t.Errorf("tree t1 = %+v", trees)
	}
	hours, _ := NewOwnerStats(e.db).Do(ctx, "o1", t0.Truncate(time.Hour), t0.Truncate(time.Hour).Add(time.Hour))
	if len(hours) != 1 || hours[0].Counts.Completed != 4 || hours[0].Tokens.Input != 111 {
		t.Errorf("hours = %+v", hours)
	}
}

func TestQueryValidation(t *testing.T) {
	ctx := context.Background()
	db := newFakeDB()
	h := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	stats := NewOwnerStats(db)
	list := NewListRequests(db)
	day := Filter{From: h, To: h.Add(24 * time.Hour)}
	tests := []struct {
		name string
		run  func() error
		ok   bool
	}{
		{"stats ok", func() error { _, err := stats.Do(ctx, "o1", h, h.Add(time.Hour)); return err }, true},
		{"stats 400 days", func() error { _, err := stats.Do(ctx, "o1", h, h.Add(MaxStatsSpan)); return err }, true},
		{"stats over 400 days", func() error { _, err := stats.Do(ctx, "o1", h, h.Add(MaxStatsSpan+time.Hour)); return err }, false},
		{"stats not on hour", func() error { _, err := stats.Do(ctx, "o1", h.Add(time.Minute), h.Add(time.Hour)); return err }, false},
		{"stats empty range", func() error { _, err := stats.Do(ctx, "o1", h, h); return err }, false},
		{"stats no owner", func() error { _, err := stats.Do(ctx, "", h, h.Add(time.Hour)); return err }, false},
		{"tree no owner", func() error { _, err := NewConversationUsage(db).Do(ctx, "", "t1"); return err }, false},
		{"run bad scope", func() error { _, err := NewRunUsage(db).Do(ctx, "o1", "r1", "all"); return err }, false},
		{"list ok", func() error { _, _, err := list.Do(ctx, "o1", day, Cursor{}, MaxRequestsLimit); return err }, true},
		{"list limit 0", func() error { _, _, err := list.Do(ctx, "o1", day, Cursor{}, 0); return err }, false},
		{"list limit 201", func() error { _, _, err := list.Do(ctx, "o1", day, Cursor{}, MaxRequestsLimit+1); return err }, false},
		{"list empty range", func() error { _, _, err := list.Do(ctx, "o1", Filter{From: h, To: h}, Cursor{}, 10); return err }, false},
		{"list no owner", func() error { _, _, err := list.Do(ctx, "", day, Cursor{}, 10); return err }, false},
	}
	for _, tt := range tests {
		err := tt.run()
		if tt.ok != (err == nil) || (err != nil && !errors.Is(err, ErrInvalidQuery)) {
			t.Errorf("%s: %v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}

func TestListRequestsForwardsFilter(t *testing.T) {
	ctx := context.Background()
	h := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	v := &captureRequestsViews{Views: newFakeDB()}
	want := Filter{
		From:      h,
		To:        h.Add(time.Hour),
		Purpose:   "run",
		TreeID:    "t1",
		RunID:     "r1",
		ChannelID: "managed:a",
		Desc:      true,
	}
	if _, _, err := NewListRequests(v).Do(ctx, "o1", want, Cursor{}, 10); err != nil {
		t.Fatal(err)
	}
	if v.gotFilter != want {
		t.Fatalf("forwarded filter = %+v, want %+v", v.gotFilter, want)
	}
}

func TestPositiveCreditedChannelsRejectsEmptyOwner(t *testing.T) {
	if _, err := NewPositiveCreditedChannels(newFakeDB()).Do(context.Background(), nil, ""); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("err = %v, want ErrInvalidQuery", err)
	}
}
