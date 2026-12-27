package data_test

import (
	"context"
	"os"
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

// seedSections writes a global summary and four sections: two with a
// summary, one with a card only, and one under a reserved name.
func seedSections(f *fx) {
	f.putFile(domain.GlobalSummaryRelPath, []byte("- global fact\n"))
	f.putFile("sections/work/summary.md", []byte("# Work notes\n- work fact\n"))
	f.putFile("sections/home/summary.md", []byte("Home notes\n- home fact\n"))
	f.putCard("sections/cards-only/cards/c.md", domain.Card{ID: "c-c", Title: "C", Summary: "c", Origin: "explicit"})
	f.putFile("sections/_reserved/summary.md", []byte("- reserved fact\n"))
}

// The sections are listed by name, each with its summary's first line;
// a name with a leading underscore is no section.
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
		if got[0].Summary != "" || got[1].Description != "Home notes" || got[2].Description != "Work notes" ||
			!strings.Contains(got[2].Summary, "- work fact") {
			t.Fatalf("sections = %+v", got)
		}
	})
}

// The agent's sections that exist load their summaries; the others are
// ignored. A loaded section leaves the list, one without a summary stays.
func TestEpochLoadsTheAgentsSections(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		seedSections(f)
		epoch := func(sections ...string) string {
			t.Helper()
			frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{Owner: f.owner, MemorySections: sections})
			must(t, "contribute epoch", err)
			if len(frags) != 1 {
				t.Fatalf("fragments = %q", frags)
			}
			return frags[0]
		}
		plain := epoch()
		if strings.Contains(plain, "### Section:") || strings.Contains(plain, "_reserved") {
			t.Fatalf("epoch without sections =\n%s", plain)
		}
		for _, n := range []string{"cards-only", "home", "work"} {
			if !strings.Contains(plain, "sections/"+n+"/summary.md") {
				t.Fatalf("section %s not listed:\n%s", n, plain)
			}
		}
		pinned := epoch("work", "gone", "cards-only", "_reserved")
		if !strings.Contains(pinned, "### Section: work\n# Work notes\n- work fact") {
			t.Fatalf("work summary not loaded:\n%s", pinned)
		}
		if strings.Contains(pinned, "sections/work/summary.md") {
			t.Fatalf("loaded section still listed:\n%s", pinned)
		}
		if strings.Contains(pinned, "### Section: cards-only") || !strings.Contains(pinned, "sections/cards-only/summary.md") {
			t.Fatalf("section without a summary loaded or unlisted:\n%s", pinned)
		}
		if strings.Contains(pinned, "gone") || strings.Contains(pinned, "reserved") {
			t.Fatalf("missing or reserved section shown:\n%s", pinned)
		}
		if !strings.Contains(pinned, "sections/home/summary.md") {
			t.Fatalf("unpinned section unlisted:\n%s", pinned)
		}
	})
}

// The epoch tells an agent that can write files where its memory lives and
// shows it the sections; one that cannot gets the summaries and a sentence,
// no list of files it could not open. The default is writable, so an epoch
// from before the tier was kept reads as it did.
func TestEpochGuideFollowsTheReadOnlyTier(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		seedSections(f)
		for _, tc := range []struct {
			readOnly bool
			want     string
			listed   bool
		}{
			{false, "Memory root:", true},
			{true, "cannot open memory files", false},
		} {
			frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{Owner: f.owner, MemoryReadOnly: tc.readOnly})
			must(t, "contribute epoch", err)
			if len(frags) != 1 || !strings.Contains(frags[0], tc.want) || !strings.Contains(frags[0], "- global fact") {
				t.Fatalf("read-only %v: epoch = %q, want %q", tc.readOnly, frags, tc.want)
			}
			if got := strings.Contains(frags[0], "sections/work/summary.md"); got != tc.listed {
				t.Fatalf("read-only %v: sections listed %v, want %v:\n%s", tc.readOnly, got, tc.listed, frags[0])
			}
		}
	})
}

// An empty memory still opens every epoch with its block while the user's
// switch and the deployment's UseMemories are both on: a run that can write
// gets the guide and a list saying there is no section yet, one that cannot
// gets the sentence alone. Either switch off, no block.
func TestColdStartEpochCarriesTheGuide(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, tc := range []struct{ user, deployment bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
			f := newFx(t, db, func(c *domain.Config) { c.UseMemories = tc.deployment })
			f.enable(tc.user)
			for _, readOnly := range []bool{false, true} {
				frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{Owner: f.owner, MemoryReadOnly: readOnly})
				must(t, "contribute epoch", err)
				on := tc.user && tc.deployment
				if !on {
					if len(frags) != 0 {
						t.Fatalf("user %v deployment %v: epoch = %q, want none", tc.user, tc.deployment, frags)
					}
					continue
				}
				if len(frags) != 1 {
					t.Fatalf("read-only %v: fragments = %q", readOnly, frags)
				}
				want := "Long-term memory is on, but this run cannot open memory files with its file tools."
				if !readOnly {
					guide, err := os.ReadFile("../domain/testdata/guide-cloud.txt")
					must(t, "read the pinned guide", err)
					want = "## Available Sections\nNo sections yet; background maintenance creates them as topics emerge.\n\n" + strings.TrimSuffix(string(guide), "\n")
				}
				if frags[0] != want {
					t.Fatalf("read-only %v: epoch =\n%s\nwant\n%s", readOnly, frags[0], want)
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

		if _, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{Owner: f.owner, MemoryReadOnly: true}); err != nil {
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

// A card under a reserved name is no global card: refreshing the summaries
// leaves it out of the global summary and writes no summary for the name.
func TestReservedSectionCardsStayOutOfTheGlobalSummary(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{memorydata.Migrations(), workdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		editPutCards(f, domain.GlobalCardsPrefix, "own")
		editPutCards(f, editSectionCardsPrefix("_global"), "stray")
		refreshAll(f)
		global, ok := f.file(domain.GlobalSummaryRelPath)
		if !ok || !strings.Contains(global, "Title c-own") || strings.Contains(global, "Title c-stray") {
			t.Fatalf("global summary =\n%s", global)
		}
		if _, ok := f.file("sections/_global/summary.md"); ok {
			t.Fatalf("summary written for a reserved name")
		}
	})
}

// When the sections cannot be listed, the epoch still opens with the global
// summary and the guide, but without a list: an empty one would tell the
// model there is no section.
func TestEpochOmitsTheMapWhenSectionsCannotBeListed(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		f.putFile(domain.GlobalSummaryRelPath, []byte("- Likes tea\n"))
		f.cloud.mu.Lock()
		f.cloud.fail = func(op, _ string) error {
			if op == "list" {
				return errMoveInjected
			}
			return nil
		}
		f.cloud.mu.Unlock()
		frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{Owner: f.owner})
		must(t, "contribute epoch", err)
		if len(frags) != 1 || !strings.HasPrefix(frags[0], "- Likes tea\n\nMemory root:") ||
			strings.Contains(frags[0], domain.AvailableSectionsHeading) || strings.Contains(frags[0], domain.NoSectionsLine) {
			t.Fatalf("epoch = %q, want the summary and the guide without a list", frags)
		}
	})
}
