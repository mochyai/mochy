package loop

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// PurposeCompaction is the usage purpose of a summary request.
const PurposeCompaction = "compaction"

// ContextCompaction names both the step a compaction runs as and the
// activity that marks where the model's context starts (old
// contextCompaction): one activity per conversation, replaced each time.
const ContextCompaction = "context_compaction"

// ContextStart is the content of the context_compaction activity: the
// first message the model still sees raw (old biz.ContextStart), along with
// the raw summary replacing the prefix before it.
type ContextStart struct {
	MessageID int64  `json:"message_id"`
	UID       string `json:"message_uid,omitempty"`
	Summary   string `json:"summary,omitempty"`
}

// compactionFailure ends the run with Kind when a compaction cannot be
// made; nothing of it was written. Kind is context_overflow, which the old
// client shows as an upstream error with the text bare, as the old system
// ended it; a summary cut short by Finish ends as that cut round would.
type compactionFailure struct {
	Kind   runevent.FailureKind
	Cause  string
	Finish string
}

func (e *compactionFailure) Error() string { return domain.CompactFailure(e.Cause) }

// overflowed records a request refused as too long before any output,
// which is no round: the open round is dropped unshown, and the next
// boundary compacts the path or ends the run (domain.PlanOverflow).
func (a *attempt) overflowed(err error) bool {
	if a.isPureImage() {
		return false
	}
	var ce *modelapp.CallError
	if !errors.As(err, &ce) || ce.Class != modeldomain.FailContextOverflow || ce.MidStream {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closeStream()
	a.round, a.partial, a.got = nil, "", nil
	path := a.path(len(a.entries))
	o := domain.PlanOverflow(path, domain.SegmentAt(path, a.segment), causeText(err))
	a.overflow = &o
	return true
}

// compact summarizes the path before node keep into a segment, so the
// next request shows the summary and the path from keep raw (old
// sessionCompactor.Compact). A summary request that itself overflows
// backs off one completed request at a time, committing a segment of that
// earlier prefix, until the summary of everything before keep fits. A
// failure writes nothing beyond the segments already committed; the
// client sees the step end either way.
func (a *attempt) compact(ctx context.Context, keep int) error {
	if a.isPureImage() {
		return &compactionFailure{Kind: runevent.FailureContextOverflow, Cause: "image generation model does not support context compaction"}
	}
	a.mu.Lock()
	keepEntry := a.entries[keep]
	keepNode, ok := keepEntry.Entry.(wire.Node)
	if !ok {
		ref := keepEntry.Ref
		a.mu.Unlock()
		return fmt.Errorf("loop: compaction keeps from a context entry at %s", wire.FormatRef(ref))
	}
	startedEv, err := runevent.NewCustom(runevent.CompactionStartedName, runevent.CompactionStarted{
		MessageID: keepEntry.No,
		UID:       wire.NodeUID(keepNode),
	})
	if err != nil {
		a.mu.Unlock()
		return fmt.Errorf("encode compaction_started: %w", err)
	}
	a.emit(runevent.NewStepStarted(ContextCompaction), startedEv)
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.emit(runevent.NewStepFinished(ContextCompaction))
		a.mu.Unlock()
	}()
	for cut := keep; ; {
		a.mu.Lock()
		w := a.write()
		a.mu.Unlock()
		summary, err := a.summarize(ctx, cut)
		if f, ok := overflowFailure(err); ok {
			a.mu.Lock()
			path := a.path(len(a.entries))
			cut = domain.PrevCut(path, domain.SegmentAt(path, a.segment), cut)
			a.mu.Unlock()
			if cut < 0 {
				return &compactionFailure{Kind: runevent.FailureContextOverflow, Cause: domain.SummaryOverflow(f)}
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := a.commitSegment(ctx, w, cut, summary, cut == keep); err != nil {
			return err
		}
		if cut == keep {
			a.mu.Lock()
			a.overflow = nil
			a.mu.Unlock()
			return nil
		}
		cut = keep
	}
}

// overflowFailure is the cause of a summary request refused as too long.
func overflowFailure(err error) (string, bool) {
	var ce *modelapp.CallError
	if errors.As(err, &ce) && ce.Class == modeldomain.FailContextOverflow {
		return causeText(err), true
	}
	return "", false
}

// summarize is one summary request over the path before cut: the request
// the run would send up to there, with its own instructions and tools so
// the upstream can reuse the cached prefix, then the compaction prompt
// (old summarizer). It is an internal call (direct): its own Purpose on
// the run's model and lease, no round, nothing streamed; the tools are
// visible, not callable.
func (a *attempt) summarize(ctx context.Context, cut int) (string, error) {
	b, err := a.d.p.Models.Bind(ctx, a.callSpec(PurposeCompaction))
	if err != nil {
		return "", fmt.Errorf("bind model: %w", err)
	}
	if b.Release != nil {
		defer b.Release()
	}
	a.mu.Lock()
	toolNames := slices.Sorted(maps.Keys(a.activeTraits))
	foldedNow := domain.FoldContext(a.timeline())
	a.mu.Unlock()
	liveSpace, spaceErr := a.liveCloudSpace(ctx)
	_, memState, gateErr := a.activeEpochContributors(ctx, nil, toolNames, foldedNow)
	if gateErr == nil && spaceErr != nil {
		gateErr = spaceErr
	}
	a.mu.Lock()
	entries := a.timeline()
	folded := domain.FoldContext(entries)
	wantMem := domain.ResolveMemoryScope(a.spec.Config.Mode, folded, memState.Enabled, a.spec.Config.MemorySections, memState.ReadOnly)
	plan, err := domain.CompileContext(domain.CompileInput{
		Entries:               entries,
		Segment:               a.segment,
		Snapshots:             a.snapshots,
		Cut:                   cut,
		Mode:                  a.spec.Config.Mode,
		HideMemory:            a.shouldHideMemory(folded, wantMem, liveSpace, memState.ResetBusy, memState.StaleFoldedEpoch, gateErr),
		LiveModelInstructions: &a.spec.Config.ModelInstructions,
	})
	a.mu.Unlock()
	if err != nil {
		return "", fmt.Errorf("compile summary context: %w", err)
	}
	a.warmImageSizes(ctx, &plan)
	a.mu.Lock()
	var msgs []*schema.Message
	var base []*schema.Message
	base, _, err = a.materializeWith(&plan, b.LinksImages, true)
	if err == nil {
		if plan.TailModelInstructions != nil {
			base = append(base, msg.DeveloperMessage(domain.TailModelInstructionsReminder(*plan.TailModelInstructions)))
		}
		msgs = append(base, msg.DeveloperMessage(domain.CompactionPrompt))
	}
	a.mu.Unlock()
	if err != nil {
		return "", fmt.Errorf("compile summary context: %w", err)
	}
	toolInfos, err := compiledToolInfos(plan.Tools)
	if err != nil {
		return "", fmt.Errorf("compile summary tools: %w", err)
	}
	var cur einomodel.BaseChatModel = b.Model
	if len(toolInfos) > 0 {
		boundCur, werr := b.Model.WithTools(toolInfos)
		if werr != nil {
			return "", fmt.Errorf("bind summary tools: %w", werr)
		}
		cur = boundCur
	}
	reply, _, _, err := a.callModelStream(ctx, b, cur, msgs, false)
	if err != nil {
		return "", err
	}
	if reply != nil && len(reply.ToolCalls) > 0 {
		return "", &compactionFailure{Kind: runevent.FailureContextOverflow, Cause: "summary request called a tool"}
	}
	return summaryOf(reply)
}

// summaryOf is the handoff a summary reply holds; a reply cut short by its
// finish reason fails as such a round would.
func summaryOf(reply *schema.Message) (string, error) {
	if reply == nil {
		return "", &compactionFailure{Kind: runevent.FailureContextOverflow, Cause: "summary is empty"}
	}
	switch domain.FinishStop(finishOf(reply)) {
	case domain.StopLength:
		return "", &compactionFailure{Kind: runevent.FailureOutputTruncated, Cause: "summary cut short", Finish: finishOf(reply)}
	case domain.StopFiltered:
		return "", &compactionFailure{Kind: runevent.FailureContentFiltered, Cause: "summary cut short", Finish: finishOf(reply)}
	}
	s := domain.SummaryText(reply.Content)
	if s == "" {
		return "", &compactionFailure{Kind: runevent.FailureContextOverflow, Cause: "summary is empty"}
	}
	return s, nil
}

// commitSegment commits summary in place of the path before cut, appended
// after w's head, the one the summary was planned at, and once the last
// segment of a compaction commits (final) shows where the context now
// starts. cut starts a reply, so entries are on both sides of it and the
// one at cut is a node.
func (a *attempt) commitSegment(ctx context.Context, w Write, cut int, summary string, final bool) error {
	a.mu.Lock()
	keep, ok := a.entries[cut].Entry.(wire.Node)
	if !ok {
		ref := a.entries[cut].Ref
		a.mu.Unlock()
		return fmt.Errorf("loop: compaction keeps from a context entry at %s", wire.FormatRef(ref))
	}
	seg := wire.Segment{UpTo: a.entries[cut-1].Ref, Summary: summary}
	cutUID := wire.NodeUID(keep)
	a.mu.Unlock()
	head, no, err := a.d.w.CommitSegment(ctx, w, seg, keep.ID)
	if err != nil {
		return fmt.Errorf("commit segment: %w", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.head = head
	a.segment = &convdomain.SegmentView{ID: wire.FormatRef(wire.NodeRef{Branch: a.spec.Branch, Seq: head}), UpTo: seg.UpTo, Summary: summary}
	if !final {
		return nil
	}
	ev, err := runevent.NewActivitySnapshot(ContextCompaction, ContextCompaction, ContextStart{MessageID: no, UID: cutUID, Summary: summary})
	if err != nil {
		return err
	}
	a.emit(ev)
	return nil
}
