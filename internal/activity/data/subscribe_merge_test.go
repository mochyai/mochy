package data

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/kernel"
)

func sortedKeys(m map[string][]string) []string {
	return slices.Sorted(maps.Keys(m))
}

func TestMergeSignals(t *testing.T) {
	t.Parallel()

	t.Run("tree and topic merge without resync", func(t *testing.T) {
		got := merge(app.Signal{}, false, app.Signal{Trees: []kernel.TreeID{"t1"}})
		got = merge(got, true, app.Signal{Topics: map[string][]string{"machines": nil}})
		got = merge(got, true, app.Signal{Topics: map[string][]string{"space": nil}})
		got = merge(got, true, app.Signal{Topics: map[string][]string{"space": nil}})
		got = merge(got, true, app.Signal{Trees: []kernel.TreeID{"t2", "t1"}})
		if got.Resync {
			t.Fatalf("unexpected Resync: %+v", got)
		}
		if !slices.Equal(got.Trees, []kernel.TreeID{"t1", "t2"}) {
			t.Fatalf("Trees = %v, want [t1 t2]", got.Trees)
		}
		if !slices.Equal(sortedKeys(got.Topics), []string{"machines", "space"}) {
			t.Fatalf("Topics = %v, want [machines space]", got.Topics)
		}
	})

	t.Run("pref topic all collapses topics while preserving trees", func(t *testing.T) {
		got := merge(app.Signal{}, false, app.Signal{Trees: []kernel.TreeID{"t1"}, Topics: map[string][]string{"machines": nil}})
		got = merge(got, true, app.Signal{Topics: map[string][]string{app.PrefTopicAll: nil}})
		got = merge(got, true, app.Signal{Trees: []kernel.TreeID{"t2"}, Topics: map[string][]string{"space": nil}})
		if got.Resync {
			t.Fatalf("PrefTopicAll must not set Resync: %+v", got)
		}
		if !slices.Equal(got.Trees, []kernel.TreeID{"t1", "t2"}) {
			t.Fatalf("Trees = %v, want [t1 t2]", got.Trees)
		}
		if !slices.Equal(sortedKeys(got.Topics), []string{app.PrefTopicAll}) {
			t.Fatalf("Topics = %v, want [*]", got.Topics)
		}
	})

	t.Run("resync supersedes everything in either order", func(t *testing.T) {
		cur := app.Signal{Trees: []kernel.TreeID{"t1"}, Topics: map[string][]string{"space": nil}}
		if got := merge(cur, true, app.Signal{Resync: true}); !got.Resync || len(got.Trees) != 0 || len(got.Topics) != 0 {
			t.Fatalf("merge(cur, resync) = %+v, want pure Resync", got)
		}
		if got := merge(app.Signal{Resync: true}, true, cur); !got.Resync || len(got.Trees) != 0 || len(got.Topics) != 0 {
			t.Fatalf("merge(resync, cur) = %+v, want pure Resync", got)
		}
	})

	t.Run("initial merge does not alias caller slices or maps", func(t *testing.T) {
		srcTrees := make([]kernel.TreeID, 1, 4)
		srcTrees[0] = "t1"
		srcPaths := make([]string, 1, 4)
		srcPaths[0] = "docs"
		src := app.Signal{Trees: srcTrees, Topics: map[string][]string{"space": srcPaths}}

		sub1 := merge(app.Signal{}, false, src)
		sub2 := merge(app.Signal{}, false, src)
		sub1 = merge(sub1, true, app.Signal{
			Trees:  []kernel.TreeID{"t2"},
			Topics: map[string][]string{"machines": nil, "space": {"notes"}},
		})

		if !slices.Equal(sub2.Trees, []kernel.TreeID{"t1"}) || !slices.Equal(sortedKeys(sub2.Topics), []string{"space"}) || !slices.Equal(sub2.Topics["space"], []string{"docs"}) {
			t.Fatalf("sub2 mutated through shared backing memory: %+v", sub2)
		}
		if !slices.Equal(sub1.Trees, []kernel.TreeID{"t1", "t2"}) || !slices.Equal(sortedKeys(sub1.Topics), []string{"machines", "space"}) || !slices.Equal(sub1.Topics["space"], []string{"docs", "notes"}) {
			t.Fatalf("sub1 = %+v", sub1)
		}
	})

	t.Run("scoped topic paths merge, collapse with unscoped, and cap at MaxTopicPaths", func(t *testing.T) {
		got := merge(app.Signal{}, false, app.Signal{
			Topics: map[string][]string{"space": {"docs"}},
		})
		got = merge(got, true, app.Signal{
			Topics: map[string][]string{"space": {".agents/memories", "docs"}, "machines": nil},
		})
		if !slices.Equal(got.Topics["space"], []string{".agents/memories", "docs"}) {
			t.Fatalf("merged paths = %v, want [.agents/memories docs]", got.Topics["space"])
		}
		if paths, ok := got.Topics["machines"]; !ok || paths != nil {
			t.Fatalf("unscoped topic unexpectedly had paths: %+v", got.Topics)
		}

		// Merging an unscoped hint for the same topic collapses it to nil (unscoped).
		collapsed := merge(got, true, app.Signal{Topics: map[string][]string{"space": nil}})
		if paths, ok := collapsed.Topics["space"]; !ok || paths != nil {
			t.Fatalf("scoped+unscoped space paths = %+v, want nil", collapsed.Topics)
		}

		// Merging > MaxTopicPaths collapses to nil (unscoped).
		var cur app.Signal
		for i := range app.MaxTopicPaths + 1 {
			cur = merge(cur, i > 0, app.Signal{
				Topics: map[string][]string{"space": {fmt.Sprintf("d%02d", i)}},
			})
		}
		if paths, ok := cur.Topics["space"]; !ok || paths != nil {
			t.Fatalf("over-cap space paths = %+v, want nil", cur.Topics)
		}

		// PrefTopicAll collapses Topics to {"*": nil}.
		all := merge(got, true, app.Signal{Topics: map[string][]string{app.PrefTopicAll: nil}})
		if !slices.Equal(sortedKeys(all.Topics), []string{app.PrefTopicAll}) || all.Topics[app.PrefTopicAll] != nil {
			t.Fatalf("PrefTopicAll = %+v, want {* : nil}", all.Topics)
		}
	})
}
