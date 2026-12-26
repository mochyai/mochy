package loop

import (
	"context"
	"fmt"
	"slices"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
)

// pending reads the inbox items claimable at a round boundary; what
// waited for a new run was moved into history by the run's admission.
func (a *attempt) pending(ctx context.Context) ([]domain.InputItem, error) {
	items, err := a.d.p.Inputs.Claimable(ctx, a.spec.Branch, inboxdomain.RoundBoundary)
	if err != nil {
		return nil, err
	}
	return inputItemsOf(items), nil
}

func inputItemsOf(items []inboxdomain.Item) []domain.InputItem {
	out := make([]domain.InputItem, len(items))
	for i, it := range items {
		out[i] = domain.InputItem{ID: string(it.ID()), Seq: kernel.Seq(it.Seq())}
	}
	return out
}

// announceAdmitted shows one inbox_delivered per item the run's admission
// moved into history: the delivered user nodes of the run before
// its first own round. Every gen that opens that round shows them again,
// since it voids what the last one showed of it; nothing is stored. The
// attempt owns a alone.
func (a *attempt) announceAdmitted(ctx context.Context) error {
	if a.view.Committed > 0 {
		return nil
	}
	type deliveredInfo struct {
		at        int64
		continues bool
	}
	moved := map[inboxdomain.ItemID]deliveredInfo{}
	for _, e := range a.entries {
		n, isNode := e.Entry.(wire.Node)
		if !isNode {
			continue
		}
		if id, ok := itemOf(n); ok && n.Origin.Run == a.spec.Run {
			moved[id] = deliveredInfo{at: n.Timing.Body.Start, continues: n.ContinuesRun}
		}
	}
	if len(moved) == 0 {
		return nil
	}
	items, err := a.d.p.Inputs.Claimed(ctx, a.spec.Run)
	if err != nil {
		return fmt.Errorf("admitted inputs: %w", err)
	}
	for _, it := range items {
		info, ok := moved[it.ID()]
		if !ok {
			continue
		}
		entry := inboxapp.StreamEntryContinues(it, info.continues)
		entry.ContentAt = info.at
		ev, err := runevent.NewCustom(runevent.InboxDeliveredName, entry)
		if err != nil {
			return err
		}
		a.emit(ev)
	}
	return nil
}

// liveSkills lists the run's selected skills. Context cancellation returns
// context.Cause(ctx) immediately without logging a store outage. When reading
// the skill store fails in whole or in part, the error is logged and resolved
// readable skills are returned alongside the unresolved skill names so the
// caller retains folded summaries only for unresolved names.
func (a *attempt) liveSkills(ctx context.Context) (skills []wire.SkillSummary, unresolved []string, err error) {
	if ctx.Err() != nil {
		return nil, nil, context.Cause(ctx)
	}
	if a.d.p.Catalog == nil || len(a.spec.Config.Selection.Skills) == 0 {
		return nil, nil, nil
	}
	list, missing, listErr := a.d.p.Catalog.ListSkills(ctx, a.spec.Owner, a.spec.Config.Selection.Skills)
	if ctx.Err() != nil {
		return nil, nil, context.Cause(ctx)
	}
	if listErr != nil {
		a.d.log.WarnContext(ctx, "list skills failed; keeping folded summaries for unresolved skills", "run", a.spec.Run, "err", listErr)
		return list, missing, nil
	}
	return list, nil, nil
}

// liveImageModels lists currently available image-generation models for the
// run's owner. On transient catalog errors (ctx still live), loaded is false
// so the caller retains folded summaries rather than emitting spurious removals.
func (a *attempt) liveImageModels(ctx context.Context) (models []wire.ImageModelSummary, loaded bool, err error) {
	if ctx.Err() != nil {
		return nil, false, context.Cause(ctx)
	}
	if a.d.p.ImageModels == nil {
		return nil, true, nil
	}
	entries, listErr := a.d.p.ImageModels.List(ctx, a.spec.Owner)
	if ctx.Err() != nil {
		return nil, false, context.Cause(ctx)
	}
	if listErr != nil {
		a.d.log.WarnContext(ctx, "list image models failed; keeping folded summaries", "run", a.spec.Run, "err", listErr)
		return nil, false, nil
	}
	avail := modelapp.AvailableImageModels(entries)
	if len(avail) == 0 {
		return nil, true, nil
	}
	out := make([]wire.ImageModelSummary, 0, len(avail))
	for i := range avail {
		id := modelapp.ModelDisplayKey(&avail[i])
		name := avail[i].Name
		if name == "" {
			name = id
		}
		out = append(out, wire.ImageModelSummary{
			ID:          id,
			Name:        name,
			Description: avail[i].Description,
		})
	}
	return out, true, nil
}

// loadCompactedSkills batch-loads the live rendered content of skills invoked
// before or at seg.UpTo (most recently invoked first). LoadSkills enforces
// Selection.Skills so revoked or deleted skills are skipped; on transient
// errors the skills that did resolve come back with the error, which is
// logged.
func (a *attempt) loadCompactedSkills(ctx context.Context, timeline []wire.PathEntry, seg *convdomain.SegmentView) ([]domain.CompactedSkill, error) {
	if a.d.p.Catalog == nil || len(a.spec.Config.Selection.Skills) == 0 {
		return nil, nil
	}
	names := domain.CollectCompactedSkillNames(timeline, seg)
	if len(names) == 0 {
		return nil, nil
	}
	loaded, err := a.d.p.Catalog.LoadSkills(ctx, a.spec.Owner, a.spec.Config.Selection.Skills, names)
	if err != nil {
		a.d.log.WarnContext(ctx, "load compacted skills failed; continuing with available skills", "run", a.spec.Run, "err", err)
	}
	if len(loaded) == 0 {
		return nil, err
	}
	out := make([]domain.CompactedSkill, 0, len(loaded))
	for _, s := range loaded {
		if s.Content == "" {
			continue
		}
		out = append(out, domain.CompactedSkill{
			Name:     s.Name,
			BasePath: s.BasePath,
			Content:  s.Content,
		})
	}
	return out, err
}

func (a *attempt) liveCloudSpace(ctx context.Context) (wire.CloudSpaceState, error) {
	if a.d.p.CloudSpace == nil {
		return wire.CloudSpaceState{Available: false}, nil
	}
	id, err := a.d.p.CloudSpace.SpaceID(ctx, a.spec.Owner)
	if err != nil {
		return wire.CloudSpaceState{}, fmt.Errorf("file space id: %w", err)
	}
	return wire.CloudSpaceState{Available: true, SpaceID: id}, nil
}

// activeEpochContributors evaluates every registered EpochContributor inside sn
// (when non-nil) and returns those enabled for this run alongside whether the
// contributor considers the run read-only. A transient error logs a warning
// and returns (nil, false, err) so the caller keeps the current epoch without
// rebaking while hiding unverified memory.
func (a *attempt) activeEpochContributors(ctx context.Context, sn store.Snapshot, tools []string) ([]EpochContributor, bool, error) {
	if len(a.d.epochContrib) == 0 {
		return nil, false, nil
	}
	req := EpochScopeReq{
		Owner:      a.spec.Owner,
		SourceKind: a.spec.SourceKind,
		SourceID:   a.spec.SourceID,
		Tools:      tools,
	}
	var active []EpochContributor
	readOnly := true
	for _, ec := range a.d.epochContrib {
		st, err := ec.EpochEnabled(ctx, sn, req)
		if err != nil {
			a.d.log.WarnContext(ctx, "epoch gate check failed; keeping current epoch state", "run", a.spec.Run, "err", err)
			return nil, false, err
		}
		if st.Enabled {
			active = append(active, ec)
			if !st.ReadOnly {
				readOnly = false
			}
		}
	}
	if len(active) == 0 {
		readOnly = false
	}
	return active, readOnly, nil
}

// shouldHideMemory reports whether memory fragments on folded must be omitted
// from the compiled request: chat mode, gate read error, memory disabled, or a
// memory scope mismatch (sections, guide tier, or guide version changed while
// a rebake is deferred or before compaction opens a new Epoch).
func (a *attempt) shouldHideMemory(folded domain.FoldedState, want domain.MemoryScope, gateErr error) bool {
	if a.spec.Config.Mode == wire.ModeChat || gateErr != nil || !want.Enabled {
		return true
	}
	return !folded.Memory.Equal(want)
}

// epochFragments asks verified-enabled EpochContributors for static system
// fragments to freeze into a newly opened ContextEpoch, setting
// GateVerified=true so each contributor skips re-querying settings. failed
// reports that a contributor errored so the caller clears persisted memory
// scope and avoids rebaking during a sustained outage.
func (a *attempt) epochFragments(ctx context.Context, tools []string, env wire.EnvState, active []EpochContributor) (frags []string, failed bool) {
	if len(active) == 0 {
		return nil, false
	}
	req := EpochReq{
		Owner:          a.spec.Owner,
		Tree:           a.spec.Tree,
		Branch:         a.spec.Branch,
		Run:            a.spec.Run,
		SourceKind:     a.spec.SourceKind,
		SourceID:       a.spec.SourceID,
		Tools:          tools,
		MemorySections: env.MemorySections,
		MemoryReadOnly: env.MemoryReadOnly,
		GateVerified:   true,
	}
	for _, ec := range active {
		got, err := ec.ContributeEpoch(ctx, req)
		if err != nil {
			a.d.log.WarnContext(ctx, "epoch contributor failed; skipped", "run", a.spec.Run, "err", err)
			failed = true
			continue
		}
		frags = append(frags, got...)
	}
	return frags, failed
}

func snapshotToolNames(snaps []wire.ToolSnapshot) []string {
	if len(snaps) == 0 {
		return nil
	}
	names := make([]string, len(snaps))
	for i, s := range snaps {
		names[i] = s.Name
	}
	slices.Sort(names)
	return names
}

func hasToolSnapshot(snaps []wire.ToolSnapshot, name string) bool {
	for _, s := range snaps {
		if s.Name == name {
			return true
		}
	}
	return false
}

func activeToolNames(refs []wire.ToolRef) []string {
	if len(refs) == 0 {
		return nil
	}
	names := make([]string, len(refs))
	for i, ref := range refs {
		names[i] = ref.Name
	}
	slices.Sort(names)
	return names
}
