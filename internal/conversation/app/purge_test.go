package app

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// purgeFake is the purge's view of a store: trees of one deleted root
// each, with its log length, and what each call did.
type purgeFake struct {
	Repos
	heads map[kernel.TreeID]kernel.Seq
	calls []string
}

func (f *purgeFake) Purges() PurgeRepo    { return purgeRepoFake{f} }
func (f *purgeFake) Branches() BranchRepo { return purgeMap{f: f} }

type purgeMap struct {
	BranchRepo
	f *purgeFake
}

func (m purgeMap) Map(_ context.Context, t kernel.TreeID) (domain.TreeMap, map[kernel.BranchID]int64, error) {
	r := domain.MapRow{BranchRow: domain.BranchRow{Tree: t, Branch: kernel.BranchID(t), Kind: wire.BranchUser},
		Head: m.f.heads[t], Deleted: true, DeletedAt: time.Unix(1, 0), PurgeAt: time.Unix(2, 0)}
	return domain.NewTreeMap(t, []domain.MapRow{r}), nil, nil
}

type purgeRepoFake struct{ f *purgeFake }

func (p purgeRepoFake) Due(context.Context, time.Time, int) ([]DueTree, error) {
	var out []DueTree
	for _, t := range []kernel.TreeID{"a", "b"} {
		if _, ok := p.f.heads[t]; ok {
			out = append(out, DueTree{Tree: t, Deleted: true})
		}
	}
	return out, nil
}

func (p purgeRepoFake) LockTree(_ context.Context, t kernel.TreeID) (bool, bool, error) {
	_, ok := p.f.heads[t]
	return ok, true, nil
}

func (p purgeRepoFake) Cut(_ context.Context, b kernel.BranchID, keep kernel.Seq, n int) (int, kernel.Seq, []PurgedNode, []string, error) {
	t := kernel.TreeID(b)
	head := p.f.heads[t]
	floor := max(keep, head-kernel.Seq(n))
	p.f.heads[t] = floor
	p.f.calls = append(p.f.calls, fmt.Sprintf("cut %s %d", b, head-floor))
	return int(head - floor), floor, nil, nil, nil
}

func (p purgeRepoFake) Drop(_ context.Context, t kernel.TreeID, bs []kernel.BranchID) error {
	if len(bs) > 0 {
		delete(p.f.heads, t)
		p.f.calls = append(p.f.calls, fmt.Sprintf("drop %s %v", t, bs))
	}
	return nil
}

func (p purgeRepoFake) DropTree(_ context.Context, t kernel.TreeID) error {
	p.f.calls = append(p.f.calls, "drop tree "+string(t))
	return nil
}

func (p purgeRepoFake) Schedule(_ context.Context, ts []domain.PurgeTime) error {
	p.f.calls = append(p.f.calls, fmt.Sprintf("schedule %d", len(ts)))
	return nil
}

func (p purgeRepoFake) PurgeUnusedSnapshots(_ context.Context, _ []string, _ time.Time) (int, error) {
	return 0, nil
}

// One round spends one budget across its trees: the first tree's plan
// finishes and its row goes, the second's is cut short and keeps its
// schedule, untouched but for the cut, until the next round ends it.
func TestPurgeDeletedInSharesItsBudget(t *testing.T) {
	t.Parallel()
	f := &purgeFake{heads: map[kernel.TreeID]kernel.Seq{"a": 800, "b": 400}}
	p, err := PurgeDeletedIn(context.Background(), f, time.Unix(3, 0))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"cut a 800", "drop a [a]", "drop tree a", "schedule 0", "cut b 200"}
	if !reflect.DeepEqual(f.calls, want) || p.Entries != PurgeEntries || p.Trees != 1 {
		t.Fatalf("first round %v, %+v; want %v", f.calls, p, want)
	}
	f.calls = nil
	if p, err = PurgeDeletedIn(context.Background(), f, time.Unix(3, 0)); err != nil {
		t.Fatal(err)
	}
	if want := []string{"cut b 200", "drop b [b]", "drop tree b", "schedule 0"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("second round %v, want %v", f.calls, want)
	}
	f.calls = nil
	if p, err = PurgeDeletedIn(context.Background(), f, time.Unix(3, 0)); err != nil || p.Progress() {
		t.Fatalf("a round with nothing due: %+v %v, calls %v", p, err, f.calls)
	}
}
