package data

import (
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/kernel"
)

func TestMergeSignals(t *testing.T) {
	t.Parallel()

	t.Run("tree and topic merge without resync", func(t *testing.T) {
		got := merge(app.Signal{}, false, app.Signal{Trees: []kernel.TreeID{"t1"}})
		got = merge(got, true, app.Signal{Topics: []string{"machines"}})
		got = merge(got, true, app.Signal{Topics: []string{"space"}})
		got = merge(got, true, app.Signal{Topics: []string{"space"}})
		got = merge(got, true, app.Signal{Trees: []kernel.TreeID{"t2", "t1"}})
		if got.Resync {
			t.Fatalf("unexpected Resync: %+v", got)
		}
		if !slices.Equal(got.Trees, []kernel.TreeID{"t1", "t2"}) {
			t.Fatalf("Trees = %v, want [t1 t2]", got.Trees)
		}
		if !slices.Equal(got.Topics, []string{"machines", "space"}) {
			t.Fatalf("Topics = %v, want [machines space]", got.Topics)
		}
	})

	t.Run("pref topic all collapses topics while preserving trees", func(t *testing.T) {
		got := merge(app.Signal{}, false, app.Signal{Trees: []kernel.TreeID{"t1"}, Topics: []string{"machines"}})
		got = merge(got, true, app.Signal{Topics: []string{app.PrefTopicAll}})
		got = merge(got, true, app.Signal{Trees: []kernel.TreeID{"t2"}, Topics: []string{"space"}})
		if got.Resync {
			t.Fatalf("PrefTopicAll must not set Resync: %+v", got)
		}
		if !slices.Equal(got.Trees, []kernel.TreeID{"t1", "t2"}) {
			t.Fatalf("Trees = %v, want [t1 t2]", got.Trees)
		}
		if !slices.Equal(got.Topics, []string{app.PrefTopicAll}) {
			t.Fatalf("Topics = %v, want [*]", got.Topics)
		}
	})

	t.Run("resync supersedes everything in either order", func(t *testing.T) {
		cur := app.Signal{Trees: []kernel.TreeID{"t1"}, Topics: []string{"space"}}
		if got := merge(cur, true, app.Signal{Resync: true}); !got.Resync || len(got.Trees) != 0 || len(got.Topics) != 0 {
			t.Fatalf("merge(cur, resync) = %+v, want pure Resync", got)
		}
		if got := merge(app.Signal{Resync: true}, true, cur); !got.Resync || len(got.Trees) != 0 || len(got.Topics) != 0 {
			t.Fatalf("merge(resync, cur) = %+v, want pure Resync", got)
		}
	})

	t.Run("initial merge does not alias caller slices", func(t *testing.T) {
		srcTrees := make([]kernel.TreeID, 1, 4)
		srcTrees[0] = "t1"
		srcTopics := make([]string, 1, 4)
		srcTopics[0] = "space"
		src := app.Signal{Trees: srcTrees, Topics: srcTopics}

		sub1 := merge(app.Signal{}, false, src)
		sub2 := merge(app.Signal{}, false, src)
		sub1 = merge(sub1, true, app.Signal{Trees: []kernel.TreeID{"t2"}, Topics: []string{"machines"}})

		if !slices.Equal(sub2.Trees, []kernel.TreeID{"t1"}) || !slices.Equal(sub2.Topics, []string{"space"}) {
			t.Fatalf("sub2 mutated through shared backing array: %+v", sub2)
		}
		if !slices.Equal(sub1.Trees, []kernel.TreeID{"t1", "t2"}) || !slices.Equal(sub1.Topics, []string{"space", "machines"}) {
			t.Fatalf("sub1 = %+v", sub1)
		}
	})
}
