package data_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// Admission permits requests already in flight to finish over budget.
// Replayed Begin/Finish and takeover's Interrupt must not multiply charges.
func TestBalanceChargeStorm(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		const owners, requests, grant = 4, 64, 15
		ctx := t.Context()
		u := wire(db)
		var refs [owners][2]kernel.LeaseRef
		for o := range owners {
			for group := range 2 {
				refs[o][group] = acquire(t, db, fmt.Sprintf("storm/%d/%d", o, group))
			}
		}
		input := func(o, i int) app.BeginInput {
			owner := fmt.Sprintf("storm-owner-%d", o)
			ref := refs[o][i%2]
			a := attr(owner, ref)
			a.Price = tenPerToken
			a.Lineage = domain.Lineage{RunID: kernel.RunID(owner), RootRunID: kernel.RunID(owner)}
			return app.BeginInput{RequestID: domain.RequestID(fmt.Sprintf("storm-%d-%d", o, i)),
				Lease: ref, Attribution: a, Metered: &app.Metered{Grant: grant}}
		}

		// All requests enter before any completion, making the maximum
		// in-flight overdraw deterministic instead of scheduler-dependent.
		var wg sync.WaitGroup
		errs := make(chan error, owners*requests)
		for o := range owners {
			for i := range requests {
				wg.Go(func() {
					in := input(o, i)
					err := u.begin.Do(ctx, in)
					if err == nil {
						err = u.begin.Do(ctx, in)
					}
					errs <- err
				})
			}
		}
		wg.Wait()
		for range owners * requests {
			must(t, "concurrent admission and replay", <-errs)
		}
		for o := range owners {
			must(t, "interrupt half the requests", inTx(t, db, func(ctx context.Context, r app.Repos) error {
				return app.NewMarkInterrupted().Do(ctx, r, refs[o][0], t0)
			}))
		}

		for o := range owners {
			for i := range requests {
				wg.Go(func() {
					in := input(o, i)
					fin := app.FinishInput{RequestID: in.RequestID, Usage: known(int64(i%3+1), 2)}
					err := u.finish.Do(ctx, fin)
					if err == nil {
						err = u.finish.Do(ctx, fin)
					}
					if err == nil {
						_, err = app.NewBalance(db, usagedata.Bind).Do(ctx, in.Attribution.Owner, in.Attribution.ChannelID, grant)
					}
					errs <- err
				})
			}
		}
		wg.Wait()
		for range owners * requests {
			must(t, "concurrent finish, replay and balance read", <-errs)
		}

		for o := range owners {
			in := input(o, 0)
			owner, channel := string(in.Attribution.Owner), in.Attribution.ChannelID
			var cost, tokens int64
			for i := range requests {
				rec, _ := get(t, db, string(input(o, i).RequestID))
				if rec == nil {
					t.Fatalf("owner %d request %d missing", o, i)
				}
				s := rec.Snapshot()
				wantUsage := known(int64(i%3+1), 2)
				if s.Status != domain.StatusCompleted || s.Late != (i%2 == 0) || s.Usage != wantUsage {
					t.Fatalf("owner %d request %d = %+v", o, i, s)
				}
				cost += s.Attribution.Price.Cost(s.Usage)
				tokens += s.Usage.Input
			}
			if got := balance(t, db, owner, channel, grant); got != grant-cost {
				t.Fatalf("owner %d balance = %d, want grant %d - charged %d", o, got, grant, cost)
			}
			before := hourly(t, u.st, owner)
			want := app.HourRow{Hour: domain.HourBucket(t0), CatalogModelID: in.Attribution.CatalogModelID,
				ChannelID: channel, Counts: domain.Counts{Completed: requests},
				Tokens: domain.Tokens{Input: tokens, Output: 2 * requests}}
			if !slices.Equal(before, []app.HourRow{want}) {
				t.Fatalf("owner %d rollup = %+v, want %+v", o, before, want)
			}
			in.RequestID = domain.RequestID(fmt.Sprintf("storm-refused-%d", o))
			wantErr(t, "exhausted admission", u.begin.Do(ctx, in), domain.ErrCreditsExhausted)
			if rec, _ := get(t, db, string(in.RequestID)); rec != nil {
				t.Fatal("refused admission left a record")
			}
			if after := hourly(t, u.st, owner); !slices.Equal(after, before) {
				t.Fatalf("refused admission changed views: %+v -> %+v", before, after)
			}
		}
	})
}
