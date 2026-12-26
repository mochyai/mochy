package data_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

// seedSections writes a global card and three sections into memory_cards.
func seedSections(f *fx) {
	f.putCard(domain.GlobalCardsPrefix+"global.md", domain.Card{
		ID: "c-global", Title: "Global", Summary: "global fact", Origin: domain.OriginBackground, UpdatedAt: start, Body: "global fact",
	})
	f.putCard("sections/work/cards/work.md", domain.Card{
		ID: "c-work", Title: "Work notes", Summary: "work fact", Origin: domain.OriginBackground, UpdatedAt: start, Body: "work fact",
	})
	f.putCard("sections/home/cards/home.md", domain.Card{
		ID: "c-home", Title: "Home notes", Summary: "home fact", Origin: domain.OriginBackground, UpdatedAt: start, Body: "home fact",
	})
	f.putCard("sections/cards-only/cards/c.md", domain.Card{
		ID: "c-c", Title: "C", Summary: "c fact", Origin: domain.OriginExplicit, UpdatedAt: start, Body: "c fact",
	})
}

// The sections are listed by name, sorted deterministically, with derived summaries.
func TestSectionsListedByName(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		seedSections(f)
		got, err := f.svc.Sections(f.ctx(), f.owner)
		must(t, "sections", err)
		var names []string
		for _, s := range got {
			names = append(names, s.Name)
		}
		if !slices.Equal(names, []string{"cards-only", "home", "work"}) {
			t.Fatalf("sections = %v", names)
		}
		if !strings.Contains(got[2].Summary, "work fact") {
			t.Fatalf("work section summary = %+v", got[2])
		}
	})
}

// The agent's pinned sections that exist load their derived summaries; unknown
// or reserved section names are ignored; a loaded section leaves the list.
func TestEpochLoadsTheAgentsSections(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		seedSections(f)
		epoch := func(sections ...string) string {
			t.Helper()
			frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{
				Owner:          f.owner,
				Tools:          []string{app.ToolMemoryWrite},
				MemorySections: sections,
			})
			must(t, "contribute epoch", err)
			if len(frags) != 1 {
				t.Fatalf("fragments = %q", frags)
			}
			return frags[0]
		}
		plain := epoch()
		if strings.Contains(plain, "### Section:") {
			t.Fatalf("epoch without sections =\n%s", plain)
		}
		for _, n := range []string{"cards-only", "home", "work"} {
			if !strings.Contains(plain, "sections/"+n+"/summary.md") {
				t.Fatalf("section %s not listed:\n%s", n, plain)
			}
		}
		pinned := epoch("work", "gone", "_reserved")
		if !strings.Contains(pinned, "### Section: work\n") || !strings.Contains(pinned, "work fact") {
			t.Fatalf("work summary not loaded:\n%s", pinned)
		}
		if strings.Contains(pinned, "sections/work/summary.md") {
			t.Fatalf("loaded section still listed:\n%s", pinned)
		}
		if strings.Contains(pinned, "gone") || strings.Contains(pinned, "reserved") {
			t.Fatalf("missing or reserved section shown:\n%s", pinned)
		}
		if !strings.Contains(pinned, "sections/home/summary.md") {
			t.Fatalf("unpinned section unlisted:\n%s", pinned)
		}
	})
}

// The epoch tells an agent with MemoryWrite/MemoryDelete how to use Memory*
// tools and shows the sections; one without gets the summaries and a read-only
// sentence without the section list.
func TestEpochGuideFollowsTheReadOnlyTier(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		seedSections(f)
		for _, tc := range []struct {
			tools  []string
			want   string
			listed bool
		}{
			{[]string{app.ToolMemoryWrite}, "Memory card paths:", true},
			{nil, "read-only access to memory summaries", false},
		} {
			frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{
				Owner: f.owner,
				Tools: tc.tools,
			})
			must(t, "contribute epoch", err)
			if len(frags) != 1 || !strings.Contains(frags[0], tc.want) || !strings.Contains(frags[0], "global fact") {
				t.Fatalf("tools %v: epoch = %q, want %q", tc.tools, frags, tc.want)
			}
			if got := strings.Contains(frags[0], "sections/work/summary.md"); got != tc.listed {
				t.Fatalf("tools %v: sections listed %v, want %v:\n%s", tc.tools, got, tc.listed, frags[0])
			}
		}
	})
}

// An empty memory still opens every epoch with its block while the user's
// switch and the deployment's UseMemories are both on: a run with MemoryWrite
// gets the unified guide and empty section list; one without gets the read-only
// sentence alone. Either switch off, no block.
func TestColdStartEpochCarriesTheGuide(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, tc := range []struct{ user, deployment bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
			f := newFx(t, db, func(c *domain.Config) { c.UseMemories = tc.deployment })
			f.enable(tc.user)
			for _, writable := range []bool{true, false} {
				var tools []string
				if writable {
					tools = []string{app.ToolMemoryWrite}
				}
				frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{
					Owner: f.owner,
					Tools: tools,
				})
				must(t, "contribute epoch", err)
				on := tc.user && tc.deployment
				if !on {
					if len(frags) != 0 {
						t.Fatalf("user %v deployment %v: epoch = %q, want none", tc.user, tc.deployment, frags)
					}
					continue
				}
				if len(frags) != 1 {
					t.Fatalf("writable %v: fragments = %q", writable, frags)
				}
				guide, opens := domain.ForegroundAccessGuide(writable)
				want := guide
				if opens {
					want = "## Available Sections\nNo sections yet; background maintenance creates them as topics emerge.\n\n" + guide
				}
				if frags[0] != want {
					t.Fatalf("writable %v: epoch =\n%s\nwant\n%s", writable, frags[0], want)
				}
			}
		}
	})
}

// A chat run contributes an opening epoch without error and is learned from as
// an agent run is.
func TestChatRunHasNoPreRecallAndIsLearned(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		if _, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{Owner: f.owner, MemoryReadOnly: true, GateVerified: true}); err != nil {
			t.Fatalf("ContributeEpoch: %v", err)
		}
		b := kernel.BranchID("b-chat-" + uniq())
		must(t, "end", f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
			return f.svc.OnRunEnded(ctx, tx, rundomain.RunEnded{Run: kernel.RunID("r-" + uniq()), Owner: f.owner, Branch: b,
				Kind: rundomain.KindUser, Succeeded: true})
		}))
		if len(f.live(app.KindMaintain)) != 1 {
			t.Fatalf("chat run not queued for learning")
		}
	})
}

// Writing under a reserved section name such as sections/_global/cards/... is
// rejected by CardService.Write so reserved names can never enter memory_cards.
func TestReservedSectionCardsRejected(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		raw, err := domain.FormatCard(domain.Card{ID: "c-stray", Title: "Stray", Summary: "stray", Origin: domain.OriginExplicit, UpdatedAt: start, Body: "stray"})
		must(t, "format", err)
		if _, err := f.cards.Write(f.ctx(), app.WriteCardReq{
			Owner:   f.owner,
			RelPath: "sections/_global/cards/stray.md",
			Content: string(raw),
		}); err == nil {
			t.Fatal("expected reserved section path to be rejected")
		}
	})
}
