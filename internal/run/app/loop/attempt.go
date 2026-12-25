package loop

import (
	"context"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// callInfo is what dispatching a committed call needs.
type callInfo struct {
	Name, Args, WireID string
}

// attempt is the in-memory state of one Drive. History is read once; after
// that the attempt applies its own commits, and ExpectedSeq catches any
// drift (D-alapp-5). mu serialises every commit and the state it changes,
// so results of parallel calls are recorded one at a time (D-al-7).
type attempt struct {
	d    *Driver
	spec AttemptSpec
	in   DriveInput

	mu  sync.Mutex
	ref domain.AttemptRef
	// apply appends both slices together. Plans index the committed path
	// directly, and renderOne reads the corresponding model message.
	entries       []wire.PathEntry
	entryMessages []*schema.Message
	view          domain.AttemptView
	head          kernel.Seq
	cursor        kernel.Cursor
	segment       *convdomain.SegmentView
	branchKind    wire.BranchKind
	snapshots     map[string]wire.ToolSnapshot
	activeTraits  map[string]tool.Traits
	calls         map[domain.CallKey]callInfo
	byWire        map[string]domain.CallKey
	dispatched    map[domain.CallKey]bool
	// Batch barrier state, reset per batch in scheduleBatch.
	gates     map[domain.CallKey]*gate
	batchKeys []domain.CallKey
	preClosed map[domain.CallKey]string
	batchErr  error
	// Takeover state for calls carried over from an earlier attempt.
	preAdopted map[domain.CallKey]bool
	// resumed is the settled approval each call takeover runs again
	// resumes from: that call's result delivers its question execution
	// and carries its settled card.
	resumed    map[domain.CallKey]domain.Settlement
	execLeases map[kernel.ExecID]kernel.LeaseRef
	delegs     []tool.Deferred
	world      execenv.World
	lastStop   domain.StopReason
	lastFinish string
	// emptyTurn: the last response held nothing and was not committed.
	emptyTurn bool
	// contribSeen is the user turn count at the last boundary contributors
	// were asked, -1 before the attempt's first boundary; pendingContrib
	// holds their uncommitted nodes for a boundary retried on
	// ErrInputsChanged.
	contribSeen    int
	pendingContrib []wire.Node
	// prevPrefix tracks the previous compiled model request's Layer-1 rolling
	// prefix state within this attempt for prefix-invariance verification.
	prevPrefix *domain.PrefixState
	// nextPlan stashes an already-compiled plan when BeforeModelRewriteState
	// returns errToolsChanged so Drive rebuilds the agent without reconciling
	// a second time.
	nextPlan *domain.CompiledPlan
	// lastRound is the run's last committed assistant node.
	lastRound           kernel.NodeID
	lastContentAt       int64
	firstOutputObserved bool
	// overflow is the last request refused as too long, until a
	// compaction answers it.
	overflow *domain.Overflow
	// deferredFail is a channel stop deferred until salvaged tools finish.
	deferredFail error
	// sendNow is the tool batch in progress, nil outside one: a send-now
	// closes it (Batches).
	sendNow <-chan struct{}

	// round is the open model call; got its chunks so far, partial their
	// text.
	round   *domain.Round
	stream  streamState
	partial string
	got     []*schema.Message

	// oversized counts the history images the open round's request left
	// out as too large to inline (materialize); every reply to that request
	// reports it.
	oversized int

	// inFlightImageGen tracks generate_image calls currently executing in this
	// round so concurrent calls see accurate per-run quota before committing.
	inFlightImageGen map[domain.CallKey]bool
	// Cached Stat results for projecting stored images across rounds.
	imageSizes         map[string]int64
	missingImages      map[string]bool
	inlineOnlyImages   map[string]bool
	deletedAttachments map[string]bool

	// Last observed execution environment state from readBoundary (used as
	// fallback if a transient DB read error occurs on a later boundary).
	execEnv *wire.ExecEnvState
}

func (d *Driver) newAttempt(in DriveInput) *attempt {
	return &attempt{d: d, spec: in.Spec, in: in,
		view:               domain.AttemptView{Run: in.Spec.Run, MaxRounds: in.Spec.MaxRounds},
		snapshots:          map[string]wire.ToolSnapshot{},
		activeTraits:       map[string]tool.Traits{},
		calls:              map[domain.CallKey]callInfo{},
		byWire:             map[string]domain.CallKey{},
		dispatched:         map[domain.CallKey]bool{},
		gates:              map[domain.CallKey]*gate{},
		preClosed:          map[domain.CallKey]string{},
		preAdopted:         map[domain.CallKey]bool{},
		resumed:            map[domain.CallKey]domain.Settlement{},
		execLeases:         map[kernel.ExecID]kernel.LeaseRef{},
		inFlightImageGen:   map[domain.CallKey]bool{},
		imageSizes:         map[string]int64{},
		missingImages:      map[string]bool{},
		deletedAttachments: map[string]bool{},
		contribSeen:        -1,
	}
}

// apply folds an entry committed at ref with message number no into the
// attempt. shown is the reply the model gave, for the round's own assistant
// node; nil for every other entry, whose message is converted from it, as a
// later attempt reading it from history converts it. Caller holds mu, or owns
// the attempt alone.
func (a *attempt) apply(ref wire.NodeRef, no int64, e wire.Entry, shown *schema.Message) error {
	n, isNode := e.(wire.Node)
	if shown == nil && isNode {
		m, err := msg.FromWire(a.d.registry, n)
		if err != nil {
			return err
		}
		shown = m.Msg
	}
	if !isNode {
		if text := wire.ContextText(e); text != "" {
			shown = msg.DeveloperMessage(text)
		}
	}
	v, err := a.view.Apply(e)
	if err != nil {
		return err
	}
	a.view, a.emptyTurn = v, false
	a.entries = append(a.entries, wire.PathEntry{Ref: ref, No: no, Entry: e})
	a.entryMessages = append(a.entryMessages, shown)
	if isNode && n.Role == wire.RoleAssistant {
		if n.Origin.Run == a.spec.Run {
			a.lastRound = n.ID
		}
		if n.Superseded {
			return nil
		}
		for i, c := range shown.ToolCalls {
			key := domain.CallKey{Node: n.ID, Ordinal: i}
			a.calls[key] = callInfo{Name: c.Function.Name, Args: c.Function.Arguments, WireID: c.ID}
			a.byWire[c.ID] = key
		}
	}
	return nil
}

// applyAll folds committed entries into the attempt, in order. Caller holds
// mu, or owns the attempt alone.
func (a *attempt) applyAll(entries []wire.PathEntry) error {
	for _, e := range entries {
		if err := a.apply(e.Ref, e.No, e.Entry, nil); err != nil {
			return err
		}
	}
	return nil
}

func (a *attempt) write() Write {
	return Write{Ref: a.ref, Owner: a.spec.Owner, Tree: a.spec.Tree, Branch: a.spec.Branch,
		Exec: a.spec.Exec, RootRun: a.spec.RootRun, RootBranch: a.spec.RootBranch, AdmitKey: a.spec.AdmitKey,
		Expected: a.head, StreamUpTo: a.cursor, Model: a.spec.Config.Model}
}

// emit shows ev on the attempt's stream. Caller holds mu.
func (a *attempt) emit(ev ...runevent.Event) {
	for _, e := range ev {
		if substantive(e) {
			now := a.d.clock.Now()
			if !a.firstOutputObserved && a.lastRound == "" && !a.spec.AdmittedAt.IsZero() {
				a.firstOutputObserved = true
				a.d.metrics.ObserveRunFirstOutput(a.spec.Kind, max(now.Sub(a.spec.AdmittedAt), 0))
			}
			e.ContentAt = now.UnixMilli()
			e.PreviousContentAt = a.lastContentAt
			a.lastContentAt = e.ContentAt
			recordContent(&a.stream.timing, e)
		}
		a.cursor = a.d.w.Emit(a.ref, e)
	}
}

// emitContextState sends the live context_state custom event after an Epoch
// or SetInstructions Delta commits. Caller holds mu (or owns a alone).
func (a *attempt) emitContextState(instructionsHash string, epochHasMemory bool) {
	if instructionsHash == "" {
		return
	}
	ev, err := runevent.NewCustom(ContextStateName, ContextState{
		InstructionsHash: instructionsHash,
		EpochHasMemory:   epochHasMemory,
	})
	if err != nil {
		a.d.log.Warn("context_state not encodable; not sent", "run", a.spec.Run, "err", err)
		return
	}
	a.emit(ev)
}

// emitSkillNotice sends a live context_notice custom event when a committed
// ContextDelta adds, updates, or removes skills. Caller holds mu.
func (a *attempt) emitSkillNotice(entries []wire.PathEntry) {
	for _, pe := range entries {
		d, ok := wire.ContextDeltaOf(pe.Entry)
		if !ok {
			continue
		}
		added, updated, removed, hasSkills := wire.SkillChangesOf(d)
		if !hasSkills {
			continue
		}
		var afterNo int64
		for _, e := range a.entries {
			if e.Ref == pe.Ref {
				break
			}
			if n, ok := e.Entry.(wire.Node); ok && wire.IsNoticeAnchor(n.Role) {
				afterNo = e.No
			}
		}
		ev, err := runevent.NewCustom(runevent.ContextNoticeName, runevent.ContextNotice{
			ID:        wire.ContextNoticeID(pe.Ref),
			Kind:      runevent.ContextNoticeSkillUpdate,
			AfterNo:   afterNo,
			CreatedAt: a.d.clock.Now().UTC().Format(time.RFC3339Nano),
			Skills:    &runevent.SkillChanges{Added: added, Updated: updated, Removed: removed},
			Text:      wire.ContextFrozenText(pe.Entry),
		})
		if err != nil {
			a.d.log.Warn("context_notice not encodable; not sent", "run", a.spec.Run, "err", err)
			continue
		}
		a.emit(ev)
	}
}

// traits returns the active tool traits for this call, falling back to the frozen
// catalog registry when the tool was disabled after an earlier attempt so
// takeover classifies its historical executions accurately. Caller holds mu
// (or owns a alone before concurrent dispatch).
func (a *attempt) traits(c callInfo) domain.ToolTraits {
	name := c.Name
	if t, ok := a.activeTraits[name]; ok {
		return domain.TraitsOf(toolsdomain.CallTraits(name, c.Args, t))
	}
	if a.d.p.Tools != nil {
		if t, ok := a.d.p.Tools.Traits(name); ok {
			return domain.TraitsOf(toolsdomain.CallTraits(name, c.Args, t))
		}
	}
	return domain.ToolTraits{}
}

func (a *attempt) selectTools(policy *toolrt.PathPolicy) ([]wire.ToolSnapshot, map[string]tool.Traits) {
	if !a.spec.Config.Caps.ToolsSupported() || a.d.p.Tools == nil {
		return nil, map[string]tool.Traits{}
	}
	snaps, traits := a.d.p.Tools.Select(a.spec.Owner, a.spec.Config.Selection)
	if traits == nil {
		traits = map[string]tool.Traits{}
	}
	dropEveryRun := a.spec.Hidden
	dropWorld := (a.spec.Hidden && policy == nil) || (policy != nil && (!policy.AllowsSpace(toolrt.PathSpaceWorld) || (policy.World != nil && !policy.World.Capabilities().Process)))
	dropMainOnly := a.spec.ParentRun != "" || a.branchKind == wire.BranchDelegate
	if !dropEveryRun && !dropWorld && !dropMainOnly {
		return snaps, traits
	}
	kept, keptTraits := make([]wire.ToolSnapshot, 0, len(snaps)), make(map[string]tool.Traits, len(traits))
	for _, snap := range snaps {
		tr := traits[snap.Name]
		if dropEveryRun && tr.EveryRun {
			continue
		}
		if dropWorld && tr.Needs.World {
			continue
		}
		if dropMainOnly && tr.MainSessionOnly {
			continue
		}
		kept, keptTraits[snap.Name] = append(kept, snap), tr
	}
	return kept, keptTraits
}

// mergeSnapshots inserts committed CAS snapshots into the attempt's snapshot
// map so Pure Compiler resolves them without re-reading the store. Caller
// holds mu (or owns a alone).
func (a *attempt) mergeSnapshots(snaps []wire.ToolSnapshot) {
	if len(snaps) == 0 {
		return
	}
	if a.snapshots == nil {
		a.snapshots = make(map[string]wire.ToolSnapshot, len(snaps))
	}
	for _, s := range snaps {
		if s.Hash != "" {
			a.snapshots[s.Hash] = s
		}
	}
}

func (a *attempt) exec(k domain.CallKey) kernel.ExecID { return domain.ExecOf(a.spec.Run, k) }

// materialize builds the model request messages from a pure CompiledPlan:
// the instructions as system prompt, optional epoch-frozen ModelInstructions
// as developer prompt, the context snapshot, the summary handoff, then Body.
// One Stage 1 stateless read-time image projection covers the snapshot's own
// images and Body together, so they share the image budget; links is the bound
// model's LinksImages. It also returns how many history images the request
// leaves out as too large to inline. Pure-image runs emit only the admitted
// user message with zero system prompt. Caller holds mu.
func (a *attempt) materialize(p *domain.CompiledPlan, links bool) ([]*schema.Message, int, error) {
	return a.materializeWith(p, links, false)
}

func (a *attempt) materializeWith(p *domain.CompiledPlan, links, disableReadHint bool) ([]*schema.Message, int, error) {
	msgs, oversized, _, err := a.materializeProjected(p, links, disableReadHint)
	return msgs, oversized, err
}

func (a *attempt) materializeProjected(p *domain.CompiledPlan, links, disableReadHint bool) ([]*schema.Message, int, []domain.ProjectedEntry, error) {
	mode := a.projectionMode()
	proj := domain.ProjectContextImages(domain.ImageProjectionInput{
		Mode:                  mode,
		CurrentRun:            a.spec.Run,
		AllowHistoricalAnchor: a.spec.AllowHistoricalAnchor,
		LinksImages:           links,
		DisableReadHint:       disableReadHint,
		HasCloudPull:          a.hasCloudPull(),
		Entries:               a.timeline(),
		Body:                  p.ProjectionBody(),
		ImageSizes:            a.imageSizes,
		MissingImages:         a.missingImages,
		InlineOnlyImages:      a.inlineOnlyImages,
		DeletedAttachments:    a.deletedAttachments,
	})
	if proj.Err != nil {
		return nil, 0, nil, proj.Err
	}
	if mode == domain.ProjectPureImage {
		return a.renderProjected(proj.Entries, -1), 0, proj.Entries, nil
	}
	var out []*schema.Message
	if p.Instructions != "" {
		out = append(out, schema.SystemMessage(p.Instructions))
	}
	if p.ModelInstructions != "" {
		out = append(out, msg.DeveloperMessage(p.ModelInstructions))
	}
	body := proj.Entries
	if s := p.Snapshot; s != nil {
		var own *domain.ProjectedEntry
		if s.Own {
			own, body = &body[0], body[1:]
		}
		m, err := a.snapshotMessage(s, own)
		if err != nil {
			return nil, 0, nil, err
		}
		out = append(out, m)
	}
	if p.Segment != nil {
		out = append(out, schema.UserMessage(domain.Handoff(p.Segment.Summary)))
	}
	out = append(out, a.renderProjected(body, p.HeaderCutIndex)...)
	for _, snap := range p.Tools {
		if snap.Name == toolsdomain.ToolUpdatePlan {
			projectPlanNames(out)
			break
		}
	}
	return out, proj.OversizedCount, proj.Entries, nil
}

// snapshotMessage is the user message of s; own is the projection of the
// snapshot's own parts when it has them. The tail goes after the projected
// parts, so the Extras bound to them stay valid unless the parts changed.
func (a *attempt) snapshotMessage(s *domain.Snapshot, own *domain.ProjectedEntry) (*schema.Message, error) {
	n := s.Node
	switch {
	case own != nil && own.Modified:
		n = own.Node
		n.Extras = a.d.registry.DropPartBound(n.Extras)
	case !s.Own:
		n.Extras = a.d.registry.DropPartBound(n.Extras)
	}
	n.Parts = append(slices.Clip(n.Parts), s.Tail...)
	m, err := msg.FromWire(a.d.registry, n)
	if err != nil {
		return nil, fmt.Errorf("context snapshot: %w", err)
	}
	return m.Msg, nil
}

// checkPrefix verifies Layer-1 rolling prefix invariance against the previous
// compiled request in this attempt (after Stage-1 image projection/eviction)
// and updates prevPrefix. Caller holds mu.
func (a *attempt) checkPrefix(ctx context.Context, p *domain.CompiledPlan, projected []domain.ProjectedEntry) {
	curr := p.ProjectedPrefixState(a.timeline(), projected)
	if a.prevPrefix != nil {
		chk := domain.CheckPrefixDrift(*a.prevPrefix, curr)
		if !chk.Allowed {
			if a.d.onPrefixDrift != nil {
				a.d.onPrefixDrift(PrefixDrift{Run: a.spec.Run, Check: chk})
			} else {
				a.d.log.WarnContext(ctx, "unexpected Layer-1 prefix drift",
					"branch", a.spec.Branch, "run", a.spec.Run, "round", a.view.Committed+1,
					"epoch_id", wire.FormatRef(p.EpochID), "reason", chk.Reason,
					"prev_len", chk.PrevLen, "curr_len", chk.CurrLen,
					"prev_hash", hex.EncodeToString(chk.PrevHash[:]),
					"curr_hash", hex.EncodeToString(chk.CurrHash[:]))
			}
		}
	}
	a.prevPrefix = &curr
}

// context plans the request over the first n timeline entries. Caller
// holds mu.
func (a *attempt) context(n int) domain.ModelContext {
	path := a.path(n)
	return domain.PlanModel(path, a.segment, domain.CurrentEpoch(path))
}

// path is the plan's view of the first n timeline entries. Caller holds mu.
func (a *attempt) path(n int) []domain.PlanItem {
	path := make([]domain.PlanItem, n)
	for i, e := range a.entries[:n] {
		path[i] = domain.PlanItemOf(e)
	}
	return path
}

// timeline returns a read-only view of the committed prefix. Entries
// never change after apply. Cap the slice so an append by a reader cannot
// overwrite a later commit. Caller holds mu or owns the attempt alone.
func (a *attempt) timeline() []wire.PathEntry {
	return slices.Clip(a.entries)
}

// load reads the branch path once and folds its timeline and CAS tool
// snapshots.
func (a *attempt) load(ctx context.Context) error {
	h, err := a.d.p.History.ReadMessages(ctx, a.spec.Branch)
	if err != nil {
		return fmt.Errorf("read history: %w", err)
	}
	a.branchKind = h.Kind
	a.entries = slices.Grow(a.entries, len(h.View.Entries))
	a.entryMessages = slices.Grow(a.entryMessages, len(h.View.Entries))
	for _, e := range h.View.Entries {
		if err := a.apply(e.Ref, e.No, e.Entry, nil); err != nil {
			return fmt.Errorf("fold history: %w", err)
		}
	}
	a.head, a.segment = h.View.Head, h.Segment
	if len(h.Snapshots) > 0 {
		a.snapshots = maps.Clone(h.Snapshots)
	}
	return nil
}

// compiledToolStub wraps a frozen CAS *schema.ToolInfo for adk.ChatModelAgent.
// It never touches live Catalog; execution always routes through loop's
// middleware hooks into attempt.runCall.
type compiledToolStub struct {
	info *schema.ToolInfo
}

func (s compiledToolStub) Info(context.Context) (*schema.ToolInfo, error) {
	return s.info, nil
}

func (s compiledToolStub) InvokableRun(context.Context, string, ...einotool.Option) (string, error) {
	return "", fmt.Errorf("loop: compiled tool stub %q invoked directly", s.info.Name)
}

func compiledTools(snaps []wire.ToolSnapshot) ([]einotool.BaseTool, error) {
	out := make([]einotool.BaseTool, len(snaps))
	for i, snap := range snaps {
		info, err := toolrt.ToolInfoOf(snap)
		if err != nil {
			return nil, fmt.Errorf("decode tool snapshot %q (%s): %w", snap.Name, snap.Hash, err)
		}
		out[i] = compiledToolStub{info: info}
	}
	return out, nil
}
