package domain

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

func validAttr() Attribution {
	return Attribution{
		Owner: "o1", TreeID: "t1", BranchID: "b1",
		Lineage:   Lineage{RunID: "r1", RootRunID: "r1"},
		AttemptID: AttemptIDOf(kernel.LeaseRef{Key: "exec:e1", Gen: 3}),
		Purpose:   "run", CatalogModelID: "m1", ChannelID: "c1", UpstreamModel: "up-1",
		ThinkingLevel: kernel.ThinkingHigh,
	}
}

func TestAttemptIDRoundTrip(t *testing.T) {
	for _, ref := range []kernel.LeaseRef{
		{Key: "exec:e1", Gen: 1}, {Key: "a#b", Gen: 0}, {Key: "k", Gen: 1 << 40},
	} {
		a := AttemptIDOf(ref)
		got, ok := a.Lease()
		if !ok || got != ref {
			t.Errorf("AttemptIDOf(%v).Lease() = %v, %v", ref, got, ok)
		}
	}
	for _, bad := range []AttemptID{"", "k", "#1", "k#", "k#x", "k#01", "k#+1"} {
		if _, ok := bad.Lease(); ok {
			t.Errorf("%q.Lease() ok, want not", bad)
		}
	}
}

func TestAttributionValidate(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Attribution)
		ok   bool
	}{
		{"valid", func(*Attribution) {}, true},
		{"no tree no run", func(a *Attribution) { a.TreeID, a.BranchID, a.Lineage = "", "", Lineage{} }, true},
		{"no thinking level", func(a *Attribution) { a.ThinkingLevel = "" }, true},
		{"child run", func(a *Attribution) { a.Lineage = Lineage{RunID: "r2", RootRunID: "r1", ParentRunID: "r1"} }, true},
		{"valid balance id", func(a *Attribution) { a.BalanceID = "managed:pool-1" }, true},
		{"max len balance id", func(a *Attribution) { a.BalanceID = strings.Repeat("a", MaxRequestIDLen) }, true},
		{"too long balance id", func(a *Attribution) { a.BalanceID = strings.Repeat("a", MaxRequestIDLen+1) }, false},
		{"nul balance id", func(a *Attribution) { a.BalanceID = "pool\x00x" }, false},
		{"ctrl balance id", func(a *Attribution) { a.BalanceID = "pool\nx" }, false},
		{"del balance id", func(a *Attribution) { a.BalanceID = "pool\x7fx" }, false},
		{"missing owner", func(a *Attribution) { a.Owner = "" }, false},
		{"missing purpose", func(a *Attribution) { a.Purpose = "" }, false},
		{"missing model", func(a *Attribution) { a.CatalogModelID = "" }, false},
		{"missing channel", func(a *Attribution) { a.ChannelID = "" }, false},
		{"missing upstream", func(a *Attribution) { a.UpstreamModel = "" }, false},
		{"forged attempt", func(a *Attribution) { a.AttemptID = "attempt-7" }, false},
		{"bad thinking", func(a *Attribution) { a.ThinkingLevel = "Very Deep" }, false},
		{"root without run", func(a *Attribution) { a.Lineage = Lineage{RootRunID: "r1"} }, false},
		{"run without root", func(a *Attribution) { a.Lineage = Lineage{RunID: "r1"} }, false},
		{"root with parent", func(a *Attribution) { a.Lineage = Lineage{RunID: "r1", RootRunID: "r1", ParentRunID: "r0"} }, false},
		{"child without parent", func(a *Attribution) { a.Lineage = Lineage{RunID: "r2", RootRunID: "r1"} }, false},
	}
	for _, tt := range tests {
		a := validAttr()
		tt.edit(&a)
		err := a.Validate()
		if tt.ok != (err == nil) || (err != nil && !errors.Is(err, ErrInvalidAttribution)) {
			t.Errorf("%s: Validate() = %v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}

func TestTokenUsageValidate(t *testing.T) {
	tests := []struct {
		u  TokenUsage
		ok bool
	}{
		{TokenUsage{}, true},
		{TokenUsage{Known: true}, true},
		{TokenUsage{Known: true, Input: 10, CachedInput: 50, Output: 1}, true}, // inconsistent but accepted
		{TokenUsage{Input: 1}, false},
		{TokenUsage{Reasoning: 1}, false},
		{TokenUsage{Known: true, Output: -1}, false},
	}
	for _, tt := range tests {
		err := tt.u.Validate()
		if tt.ok != (err == nil) || (err != nil && !errors.Is(err, ErrInvalidUsage)) {
			t.Errorf("%+v: Validate() = %v, want ok=%v", tt.u, err, tt.ok)
		}
	}
}

func TestAttributionChargeChannel(t *testing.T) {
	a := validAttr()
	if got := a.ChargeChannel(); got != "c1" {
		t.Fatalf("empty BalanceID: ChargeChannel() = %q, want c1", got)
	}
	a.BalanceID = "managed:pool"
	if got := a.ChargeChannel(); got != "managed:pool" {
		t.Fatalf("set BalanceID: ChargeChannel() = %q, want managed:pool", got)
	}
}

func TestHourBucket(t *testing.T) {
	sh := time.FixedZone("CST", 8*3600)
	in := time.Date(2026, 10, 30, 8, 59, 59, 999, sh)
	want := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
	if got := HourBucket(in); !got.Equal(want) || got.Location() != time.UTC {
		t.Errorf("HourBucket = %v, want %v", got, want)
	}
}
