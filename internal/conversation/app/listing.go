package app

import (
	"context"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Listed is the FactSink that turns conversation's facts into the list
// changes of the writer Tx. The facts carry no commit time, so At is the
// clock's reading when the fact is published.
type Listed struct {
	List  *actapp.Listing
	Clock kernel.Clock
	// Spawn is where a delegated fork came from; only run knows, so only
	// the run admission that forks a delegate branch sets it.
	Spawn func(ctx context.Context) (*actdomain.Spawn, error)
}

func (s Listed) Publish(ctx context.Context, fs ...wire.Fact) error {
	for _, f := range fs {
		out := ListFacts(f, s.Clock.Now())
		if v, ok := f.(wire.BranchForked); ok && s.Spawn != nil && v.Origin == wire.ForkDelegation {
			sp, err := s.Spawn(ctx)
			if err != nil {
				return err
			}
			fork := out[0].(actdomain.BranchForked)
			fork.Spawn = sp
			out[0] = fork
		}
		s.List.Add(out...)
	}
	return nil
}

// ListFacts is f in activity's terms at time at; a fact the list does not
// show is none.
func ListFacts(f wire.Fact, at time.Time) []actdomain.Fact {
	switch v := f.(type) {
	case wire.BranchForked:
		return one(actdomain.BranchForked{Branch: v.Branch, Owner: v.Owner, Tree: v.Tree, Parent: v.Parent,
			ForkAt: v.At, AtNo: v.AtNo, Run: v.Run, Origin: actdomain.Origin(v.Origin), At: at})
	case wire.MessageCommitted:
		return one(actdomain.MessageCommitted{Branch: v.Branch, Head: v.To, Nodes: v.Nodes, At: at})
	case wire.TitleSet:
		return one(actdomain.TitleSet{Branch: v.Branch, Title: v.Text, Source: v.Source})
	case wire.PinSet:
		return one(actdomain.PinSet{Branch: v.Branch, Pinned: v.Pinned})
	case wire.BranchDeleted:
		// Purgeable lists the delegate descendants too; a branch already
		// gone folds into nothing.
		out := []actdomain.Fact{actdomain.BranchDeleted{Branch: v.Branch}}
		for _, b := range v.Purgeable {
			if b != v.Branch {
				out = append(out, actdomain.BranchDeleted{Branch: b})
			}
		}
		return out
	case wire.TreeDeleted:
		return one(actdomain.TreeDeleted{Tree: v.Tree, Owner: v.Owner})
	}
	return nil
}

func one(f actdomain.Fact) []actdomain.Fact { return []actdomain.Fact{f} }
