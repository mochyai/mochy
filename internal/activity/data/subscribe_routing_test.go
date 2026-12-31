package data_test

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit"
)

type spyHints struct {
	store.Hints
	subCalls atomic.Int64
	ch       chan store.Hint
}

func (s *spyHints) Subscribe(ctx context.Context, _ ...string) <-chan store.Hint {
	s.subCalls.Add(1)
	out := make(chan store.Hint, 16)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case h, ok := <-s.ch:
				if !ok {
					return
				}
				select {
				case out <- h:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out
}

type spyDB struct {
	store.DB
	hints *spyHints
}

func (d spyDB) Hints() store.Hints { return d.hints }

func TestSubscribeRoutesByOwnerOnSingleUpstreamSubscription(t *testing.T) {
	t.Parallel()
	sh := &spyHints{ch: make(chan store.Hint, 32)}
	st := activitydata.New(spyDB{hints: sh})

	ctxA, cancelA := context.WithCancel(t.Context())
	defer cancelA()
	ctxB, cancelB := context.WithCancel(t.Context())
	defer cancelB()

	chA := st.Subscribe(ctxA, "alice")
	chB := st.Subscribe(ctxB, "bob")

	if got := sh.subCalls.Load(); got != 1 {
		t.Fatalf("upstream Hints.Subscribe calls = %d, want 1 shared subscription", got)
	}

	// Send tree hint for alice only.
	pA, _ := json.Marshal(map[string]string{"owner": "alice", "tree": "t-alice"})
	sh.ch <- store.Hint{Topic: activitydata.TreeTopic, Payload: pA}

	select {
	case sig := <-chA:
		if sig.Resync || !slices.Equal(sig.Trees, []kernel.TreeID{"t-alice"}) || len(sig.Topics) != 0 {
			t.Fatalf("alice got %+v", sig)
		}
	case <-time.After(testkit.Patience):
		t.Fatal("alice did not receive tree signal")
	}

	// Send pref hint for bob only, then verify alice did not get bob's signal and bob did not get alice's.
	pB, _ := (kernel.PrefHint{Owner: "bob", Topic: "agent.presets"}).Encode()
	sh.ch <- store.Hint{Topic: kernel.PrefTopic, Payload: pB}

	select {
	case sig := <-chB:
		if sig.Resync || len(sig.Trees) != 0 || len(sig.Topics) != 1 {
			t.Fatalf("bob got %+v, want pref agent.presets", sig)
		}
		if _, ok := sig.Topics["agent.presets"]; !ok {
			t.Fatalf("bob got %+v, want pref agent.presets", sig)
		}
	case <-time.After(testkit.Patience):
		t.Fatal("bob did not receive pref signal")
	}
	select {
	case sig := <-chA:
		t.Fatalf("alice unexpectedly received bob's signal: %+v", sig)
	default:
	}

	// Resync broadcasts to every active owner.
	sh.ch <- store.Hint{Topic: store.ResyncTopic}
	for name, ch := range map[string]<-chan app.Signal{"alice": chA, "bob": chB} {
		select {
		case sig := <-ch:
			if !sig.Resync || len(sig.Trees) != 0 || len(sig.Topics) != 0 {
				t.Fatalf("%s got %+v, want Resync", name, sig)
			}
		case <-time.After(testkit.Patience):
			t.Fatalf("%s did not receive resync", name)
		}
	}

	// Cancel both subscribers and confirm channels close cleanly; then subscribe
	// again and confirm a fresh upstream hub starts.
	cancelA()
	cancelB()
	for name, ch := range map[string]<-chan app.Signal{"alice": chA, "bob": chB} {
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatalf("%s channel stayed open after cancel", name)
			}
		case <-time.After(testkit.Patience):
			t.Fatalf("%s channel did not close", name)
		}
	}

	ctxC, cancelC := context.WithCancel(t.Context())
	defer cancelC()
	chC := st.Subscribe(ctxC, "carol")
	if got := sh.subCalls.Load(); got != 2 {
		t.Fatalf("upstream Hints.Subscribe calls after restart = %d, want 2", got)
	}
	pC, _ := json.Marshal(map[string]string{"owner": "carol", "tree": "t-carol"})
	sh.ch <- store.Hint{Topic: activitydata.TreeTopic, Payload: pC}
	select {
	case sig := <-chC:
		if sig.Resync || !slices.Equal(sig.Trees, []kernel.TreeID{"t-carol"}) || len(sig.Topics) != 0 {
			t.Fatalf("carol got %+v", sig)
		}
	case <-time.After(testkit.Patience):
		t.Fatal("carol did not receive signal after hub restart")
	}
}

func TestSubscribePreservesMixedTreeAndTopicHintsWithoutResync(t *testing.T) {
	t.Parallel()
	sh := &spyHints{ch: make(chan store.Hint, 32)}
	st := activitydata.New(spyDB{hints: sh})

	chAlice := st.Subscribe(t.Context(), "alice")
	chSentinel := st.Subscribe(t.Context(), "sentinel")

	treePayload := func(tree string) []byte {
		b, err := json.Marshal(map[string]string{"owner": "alice", "tree": tree})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	prefPayload := func(owner kernel.OwnerID, topic string) []byte {
		b, err := (kernel.PrefHint{Owner: owner, Topic: topic}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// Push tree + distinct topics + duplicate topic while chAlice is not read,
	// then send a sentinel for another owner to confirm runSubHub drained all of them.
	sh.ch <- store.Hint{Topic: activitydata.TreeTopic, Payload: treePayload("t1")}
	sh.ch <- store.Hint{Topic: kernel.PrefTopic, Payload: prefPayload("alice", "machines")}
	sh.ch <- store.Hint{Topic: kernel.PrefTopic, Payload: prefPayload("alice", "space")}
	sh.ch <- store.Hint{Topic: kernel.PrefTopic, Payload: prefPayload("alice", "space")}
	sh.ch <- store.Hint{Topic: activitydata.TreeTopic, Payload: treePayload("t2")}
	sh.ch <- store.Hint{Topic: kernel.PrefTopic, Payload: prefPayload("sentinel", "done")}

	select {
	case <-chSentinel:
	case <-time.After(testkit.Patience):
		t.Fatal("sentinel did not arrive")
	}

	gotTrees := map[kernel.TreeID]bool{}
	gotTopics := map[string]bool{}
	deadline := time.After(testkit.Patience)
	for len(gotTrees) < 2 || len(gotTopics) < 2 {
		select {
		case sig := <-chAlice:
			if sig.Resync {
				t.Fatalf("mixed tree+topic hints degraded into Resync: %+v", sig)
			}
			for _, tr := range sig.Trees {
				gotTrees[tr] = true
			}
			for tp := range sig.Topics {
				gotTopics[tp] = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for merged hints: trees=%v topics=%v", gotTrees, gotTopics)
		}
	}
	if !gotTrees["t1"] || !gotTrees["t2"] || !gotTopics["machines"] || !gotTopics["space"] {
		t.Fatalf("unexpected merged result: trees=%v topics=%v", gotTrees, gotTopics)
	}
}
