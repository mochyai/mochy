// Package domain is the usage model: one UsageRecord per upstream request,
// its value objects, and the pure rules that turn record changes into
// additive rollup deltas.
package domain

import (
	"cmp"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

var (
	ErrInvalidAttribution = errors.New("usage: invalid attribution")
	ErrInvalidUsage       = errors.New("usage: invalid usage")
	ErrBeginConflict      = errors.New("usage: begin conflicts with recorded attribution")
	ErrNotBegun           = errors.New("usage: request not begun")
	ErrFinishConflict     = errors.New("usage: finish conflicts with recorded finish")
	ErrAttemptMismatch    = errors.New("usage: attempt mismatch")
)

// RequestID is the idempotency key of one request actually sent upstream.
type RequestID = kernel.RequestID

// MaxRequestIDLen bounds a RequestID so it fits the primary key column.
const MaxRequestIDLen = 128

// AttemptID names one attempt as Key#Gen of its lease. Only AttemptIDOf
// produces it.
type AttemptID string

// AttemptIDOf is the single mapping from a lease to an AttemptID; Begin and
// the attempt-end hook both call it, so they always agree.
func AttemptIDOf(ref kernel.LeaseRef) AttemptID {
	return AttemptID(ref.Key + "#" + strconv.FormatInt(ref.Gen, 10))
}

// Lease reverses AttemptIDOf. ok is false when a was not produced by it.
func (a AttemptID) Lease() (ref kernel.LeaseRef, ok bool) {
	i := strings.LastIndexByte(string(a), '#')
	if i <= 0 {
		return kernel.LeaseRef{}, false
	}
	gen, err := strconv.ParseInt(string(a[i+1:]), 10, 64)
	if err != nil || AttemptIDOf(kernel.LeaseRef{Key: string(a[:i]), Gen: gen}) != a {
		return kernel.LeaseRef{}, false
	}
	return kernel.LeaseRef{Key: string(a[:i]), Gen: gen}, true
}

// Lineage places a request in the run tree. All empty means no run.
type Lineage struct {
	RunID, RootRunID, ParentRunID kernel.RunID
}

func (l Lineage) validate() error {
	switch {
	case l.RunID == "":
		if l.RootRunID != "" || l.ParentRunID != "" {
			return fmt.Errorf("%w: lineage without run id", ErrInvalidAttribution)
		}
	case l.RootRunID == "":
		return fmt.Errorf("%w: run without root run id", ErrInvalidAttribution)
	case (l.ParentRunID == "") != (l.RootRunID == l.RunID):
		return fmt.Errorf("%w: parent run id must be empty exactly for the root run", ErrInvalidAttribution)
	}
	return nil
}

// Attribution says who and what a request is charged to; immutable after
// Begin.
type Attribution struct {
	LogicalID, SourceID, SourceModel string
	SourceAttempt                    int
	Owner                            kernel.OwnerID
	TreeID                           kernel.TreeID
	BranchID                         kernel.BranchID
	Lineage                          Lineage
	AttemptID                        AttemptID
	Purpose                          string
	CatalogModelID                   string
	ChannelID                        string
	// BalanceID is the optional credit balance key charged for this request;
	// empty charges ChannelID.
	BalanceID     string
	UpstreamModel string
	ThinkingLevel kernel.ThinkingLevel
	// Price is what the request costs on its channel, frozen here.
	Price Price
}

// ChargeChannel returns the balance key admitted and charged for this request:
// BalanceID when set, otherwise ChannelID.
func (a Attribution) ChargeChannel() string { return cmp.Or(a.BalanceID, a.ChannelID) }

// Equal reports whether a and o carry identical attribution fields and frozen price.
func (a Attribution) Equal(o Attribution) bool {
	return a.LogicalID == o.LogicalID && a.SourceID == o.SourceID && a.SourceModel == o.SourceModel &&
		a.SourceAttempt == o.SourceAttempt && a.Owner == o.Owner && a.TreeID == o.TreeID &&
		a.BranchID == o.BranchID && a.Lineage == o.Lineage && a.AttemptID == o.AttemptID &&
		a.Purpose == o.Purpose && a.CatalogModelID == o.CatalogModelID && a.ChannelID == o.ChannelID &&
		a.BalanceID == o.BalanceID && a.UpstreamModel == o.UpstreamModel &&
		a.ThinkingLevel == o.ThinkingLevel && a.Price.Equal(o.Price)
}

// Validate checks the required fields, the lineage shape and the AttemptID.
func (a Attribution) Validate() error {
	for _, f := range []struct{ name, v string }{
		{"owner", string(a.Owner)}, {"purpose", a.Purpose},
		{"catalog model id", a.CatalogModelID}, {"channel id", a.ChannelID},
		{"upstream model", a.UpstreamModel},
	} {
		if f.v == "" {
			return fmt.Errorf("%w: missing %s", ErrInvalidAttribution, f.name)
		}
	}
	if a.BalanceID != "" {
		if len(a.BalanceID) > MaxRequestIDLen {
			return fmt.Errorf("%w: balance id length %d", ErrInvalidAttribution, len(a.BalanceID))
		}
		for i := range len(a.BalanceID) {
			if a.BalanceID[i] < 0x20 || a.BalanceID[i] == 0x7f {
				return fmt.Errorf("%w: invalid balance id", ErrInvalidAttribution)
			}
		}
	}
	if _, ok := a.AttemptID.Lease(); !ok {
		return fmt.Errorf("%w: attempt id %q", ErrInvalidAttribution, a.AttemptID)
	}
	if a.ThinkingLevel != "" {
		if _, err := kernel.ParseThinkingLevel(string(a.ThinkingLevel)); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidAttribution, err)
		}
	}
	if err := a.Price.Validate(); err != nil {
		return err
	}
	return a.Lineage.validate()
}

// TokenUsage holds the normalized token counts and billable native web search
// query count. Input includes cached input. Known=false means the upstream
// reported nothing; all counts are 0.
type TokenUsage struct {
	Known                                                       bool
	Input, CachedInput, CacheWrite, Output, Reasoning, Searches int64
}

// MaxTokens is the most one token count may say in a live Finish: 2^28,
// about 270M tokens, far past any context window. A count past it is an
// upstream's fault, not usage, and is refused rather than charged. Combined
// with 128-bit intermediate accumulation in Price.Cost, charges stay exact
// and well within int64 for every rate up to MaxPriceRate.
const MaxTokens = 1 << 28

// MaxSearches bounds the billable web search queries reported by a single request.
const MaxSearches = 1_000

func (u TokenUsage) counts() [6]int64 {
	return [6]int64{u.Input, u.CachedInput, u.CacheWrite, u.Output, u.Reasoning, u.Searches}
}

// Validate rejects counts on unknown usage and negative counts. Fields are
// not checked against each other (D-usage-24). It has no upper bound, so a
// stored record always loads back: a row that failed here would fail the
// attempt-end transaction that reads it, over and over. Finish adds MaxTokens.
func (u TokenUsage) Validate() error {
	for _, v := range u.counts() {
		if !u.Known && v != 0 {
			return fmt.Errorf("%w: counts on unknown usage", ErrInvalidUsage)
		}
		if v < 0 {
			return fmt.Errorf("%w: negative count %d", ErrInvalidUsage, v)
		}
	}
	return nil
}

// validateReported is Validate plus the bound on what a live Finish takes.
func (u TokenUsage) validateReported() error {
	if err := u.Validate(); err != nil {
		return err
	}
	for _, v := range [5]int64{u.Input, u.CachedInput, u.CacheWrite, u.Output, u.Reasoning} {
		if v > MaxTokens {
			return fmt.Errorf("%w: count %d above %d", ErrInvalidUsage, v, MaxTokens)
		}
	}
	if u.Searches > MaxSearches {
		return fmt.Errorf("%w: searches %d above %d", ErrInvalidUsage, u.Searches, MaxSearches)
	}
	return nil
}

// Tokens are token sums or token deltas; a delta field may be negative.
type Tokens struct {
	Input, CachedInput, CacheWrite, Output, Reasoning int64
}

// Add returns the field-wise sum.
func (t Tokens) Add(o Tokens) Tokens {
	return Tokens{
		Input: t.Input + o.Input, CachedInput: t.CachedInput + o.CachedInput,
		CacheWrite: t.CacheWrite + o.CacheWrite, Output: t.Output + o.Output,
		Reasoning: t.Reasoning + o.Reasoning,
	}
}

func (t Tokens) sub(o Tokens) Tokens {
	return Tokens{
		Input: t.Input - o.Input, CachedInput: t.CachedInput - o.CachedInput,
		CacheWrite: t.CacheWrite - o.CacheWrite, Output: t.Output - o.Output,
		Reasoning: t.Reasoning - o.Reasoning,
	}
}

// Counted is what u adds to token sums: its counts when Known, else zero.
func (u TokenUsage) Counted() Tokens {
	if !u.Known {
		return Tokens{}
	}
	return Tokens{u.Input, u.CachedInput, u.CacheWrite, u.Output, u.Reasoning}
}

// HourBucket truncates t to its UTC hour (D-usage-8).
func HourBucket(t time.Time) time.Time { return t.UTC().Truncate(time.Hour) }
