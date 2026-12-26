package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	"maps"
	"sync"

	"github.com/cloudwego/eino/schema"

	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// segment is one schedulable unit of a tool batch: either a maximal run of
// consecutive concurrent-safe calls, or a single serial barrier call.
type segment struct {
	after    []chan struct{}
	starts   []ExecStart
	adoptMu  sync.Mutex
	adopted  bool
	adoptErr error
}

// gate tracks one call's segment and completion signal in the active batch.
type gate struct {
	seg  *segment
	done chan struct{}
}

// scheduleBatch partitions keys in call order into alternating concurrent-safe
// segments and single-call serial barriers. Calls absent from declared (when
// non-nil) or activeTraits are scheduled as non-ordinary inactive calls so
// they never create execution records or invoke real tools. Caller holds mu.
func (a *attempt) scheduleBatch(keys []domain.CallKey, declared map[string]bool) []*segment {
	a.gates = make(map[domain.CallKey]*gate, len(keys))
	a.declared = declared
	a.batchKeys = a.batchKeys[:0]
	a.preClosed = map[domain.CallKey]string{}
	a.batchErr = nil

	var (
		segs     []*segment
		curSeg   *segment
		prevDone []chan struct{}
	)
	for _, k := range keys {
		c := a.calls[k]
		a.batchKeys = append(a.batchKeys, k)
		t, active := a.activeTraits[c.Name]
		if declared != nil && !declared[c.Name] {
			active = false
		}
		t = toolsdomain.CallTraits(c.Name, c.Args, t)
		safe := !active || domain.TraitsOf(t).ConcurrentSafe
		done := make(chan struct{})
		var start *ExecStart
		if active && domain.TraitsOf(t).Defers == "" {
			s := ExecStart{Key: k, Exec: a.exec(k), Name: c.Name, Call: c.WireID}
			start = &s
		}
		if safe {
			if curSeg == nil {
				curSeg = &segment{after: prevDone}
				segs = append(segs, curSeg)
				prevDone = nil
			}
			if start != nil {
				curSeg.starts = append(curSeg.starts, *start)
			}
			prevDone = append(prevDone, done)
			a.gates[k] = &gate{seg: curSeg, done: done}
		} else {
			curSeg = nil
			seg := &segment{after: prevDone}
			if start != nil {
				seg.starts = append(seg.starts, *start)
			}
			segs = append(segs, seg)
			prevDone = []chan struct{}{done}
			a.gates[k] = &gate{seg: seg, done: done}
		}
	}
	return segs
}

// prepare schedules the batch, binds the world once when any segment has an
// ordinary call (using policy.World when provided, skipping world resolution
// when policy disallows PathSpaceWorld, else resolving the branch world), and
// adopts only segment 0 upfront so later segments remain unadopted until prior
// barriers settle. policy is pre-resolved lock-free by the caller. Caller holds
// mu.
func (a *attempt) prepare(ctx context.Context, keys []domain.CallKey, declared map[string]bool, policy *toolrt.PathPolicy) error {
	segs := a.scheduleBatch(keys, declared)
	if len(segs) == 0 {
		return nil
	}
	hasOrdinary := false
	for _, seg := range segs {
		if len(seg.starts) > 0 {
			hasOrdinary = true
			break
		}
	}
	switch {
	case !hasOrdinary:
	case policy != nil && policy.World != nil:
		a.world = policy.World
	case policy != nil && !policy.AllowsSpace(toolrt.PathSpaceWorld):
		a.world = nil
	case a.spec.Hidden && policy == nil:
		a.world = nil
	default:
		w, err := resolveWorld(ctx, a.d.p.Worlds, a.spec.Branch)
		if err != nil {
			return fmt.Errorf("resolve world: %w", err)
		}
		a.world = w
	}
	if len(segs[0].starts) > 0 {
		if err := a.adopt(ctx, segs[0].starts); err != nil {
			return err
		}
	}
	// No worker goroutine can see segs[0] before prepare returns, so setting
	// adopted here avoids nesting adoptMu inside a.mu.
	segs[0].adopted = true
	return nil
}

// takeGate removes and returns call k's gate and an idempotent closer for it.
func (a *attempt) takeGate(k domain.CallKey) (*gate, func()) {
	a.mu.Lock()
	g, ok := a.gates[k]
	delete(a.gates, k)
	a.mu.Unlock()
	if !ok {
		return nil, func() {}
	}
	var once sync.Once
	return g, func() { once.Do(func() { close(g.done) }) }
}

// waitGate blocks until every call in the previous segment has finished, then
// rechecks ctx cancellation and any earlier batch error.
func (a *attempt) waitGate(ctx context.Context, g *gate) error {
	if g != nil {
		for _, ch := range g.seg.after {
			select {
			case <-ch:
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		}
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	a.mu.Lock()
	err := a.batchErr
	a.mu.Unlock()
	return err
}

// setBatchErr records the first infrastructure error of the batch so
// downstream segments stop instead of running past a failed barrier.
func (a *attempt) setBatchErr(err error) {
	if err == nil {
		return
	}
	a.mu.Lock()
	if a.batchErr == nil {
		a.batchErr = err
	}
	a.mu.Unlock()
}

// adoptSegment lazily adopts the ordinary calls of seg once, serialized by
// seg.adoptMu so concurrent readers in the same segment share one AdoptExecs
// transaction.
func (a *attempt) adoptSegment(ctx context.Context, seg *segment) error {
	if seg == nil {
		return nil
	}
	seg.adoptMu.Lock()
	defer seg.adoptMu.Unlock()
	if seg.adopted {
		return seg.adoptErr
	}
	seg.adoptErr = a.adoptExternal(ctx, seg.starts)
	seg.adopted = true
	return seg.adoptErr
}

// adoptExternal adopts unheld, unclosed executions outside a.mu and records
// their leases.
func (a *attempt) adoptExternal(ctx context.Context, starts []ExecStart) error {
	if len(starts) == 0 {
		return nil
	}
	a.mu.Lock()
	w := a.write()
	var pending []ExecStart
	for _, s := range starts {
		if _, closed := a.preClosed[s.Key]; closed {
			continue
		}
		if _, held := a.execLeases[s.Exec]; !held {
			pending = append(pending, s)
		}
	}
	a.mu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	leases, err := a.d.w.AdoptExecs(ctx, w, pending)
	if err != nil {
		return fmt.Errorf("adopt execs: %w", err)
	}
	a.mu.Lock()
	maps.Copy(a.execLeases, leases)
	a.mu.Unlock()
	return nil
}

// resolveWorld is b's world; a branch with no focus has none.
func resolveWorld(ctx context.Context, r WorldResolver, b kernel.BranchID) (execenv.World, error) {
	w, err := r.Do(ctx, b)
	if errors.Is(err, envdomain.ErrNoFocus) {
		return nil, nil
	}
	return w, err
}

// adopt takes the executions of starts. Caller holds mu.
func (a *attempt) adopt(ctx context.Context, starts []ExecStart) error {
	if len(starts) == 0 {
		return nil
	}
	leases, err := a.d.w.AdoptExecs(ctx, a.write(), starts)
	if err != nil {
		return fmt.Errorf("adopt execs: %w", err)
	}
	maps.Copy(a.execLeases, leases)
	return nil
}

// resultWrite is the result of call k: ending its execution when the
// attempt holds one, and delivering the granted approval it resumed from,
// so that approval stops holding (inbox's AskIn). However that call ends,
// its result carries the approval's settled card and streams its status
// first. Caller holds mu.
func (a *attempt) resultWrite(k domain.CallKey, text string, isError bool, spill *tool.SpillRef) ResultWrite {
	c := a.calls[k]
	n := ResultNode(a.d.newNode(), a.spec.Run, c.WireID, c.Name, text, isError)
	setResult(&n, func(r *wire.ToolResult) { r.Spill = spill })
	s := a.resumed[k]
	n.Display = s.Display
	w := ResultWrite{Key: k, Exec: a.exec(k), WireID: c.WireID, Node: &n, Delivers: s.Child, Status: s.Status}
	if l, ok := a.execLeases[w.Exec]; ok {
		w.Effect, w.ExecLease = EffectEnd, l
	}
	return w
}

// record commits results one Tx at a time and shows them only after.
func (a *attempt) record(ctx context.Context, rs ...ResultWrite) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, err := a.recordLocked(ctx, rs...)
	return err
}

// recordLocked is record with a.mu already held by the caller. Each
// result's display-only metadata commits in its Tx; a result whose display
// is not an object commits without metadata, with a warning.
func (a *attempt) recordLocked(ctx context.Context, rs ...ResultWrite) (Recorded, error) {
	// A copy's original is on the path the attempt has applied; the path
	// is copied and indexed once, and only when a result shows a copy.
	var lookup func(resourceuri.AttachmentRef) (string, bool)
	origin := func(ref resourceuri.AttachmentRef) (string, bool) {
		if lookup == nil {
			lookup = wire.OriginLookup(a.timeline())
		}
		return lookup(ref)
	}
	for i := range rs {
		if rs[i].Node == nil {
			continue
		}
		m, err := resultMetadata(*rs[i].Node, origin)
		if err != nil {
			a.d.log.Warn("tool_result_metadata not written", "run", a.spec.Run, "err", err)
		}
		rs[i].Metadata = m
	}
	rec, err := a.d.w.RecordResults(ctx, a.write(), rs)
	if err != nil {
		return Recorded{}, fmt.Errorf("record results: %w", err)
	}
	a.head = rec.Head
	refs, nos, nodes := rec.Refs, rec.Nos, rec.Nodes
	for _, r := range rs {
		if r.Effect == EffectEnd || r.Effect == EffectBackground {
			delete(a.execLeases, r.Exec)
		}
		if r.Effect == EffectAsk {
			a.dispatched[r.Key] = true
		}
		if r.Node == nil {
			continue
		}
		if len(refs) == 0 || len(nos) == 0 || len(nodes) == 0 {
			return Recorded{}, fmt.Errorf("loop: result %s committed at no ref", r.Node.ID)
		}
		if err := a.apply(refs[0], nos[0], nodes[0], nil); err != nil {
			return Recorded{}, err
		}
		refs, nos, nodes = refs[1:], nos[1:], nodes[1:]
	}
	return rec, nil
}

// backgroundDisplay is display d of a receipt that names task exec, with
// background_task added, as every old receipt carried it; a d that is not
// an object stays as it is (recordLocked reports it).
func backgroundDisplay(d json.RawMessage, exec kernel.ExecID) json.RawMessage {
	// Strings only: the marshal cannot fail.
	task, _ := json.Marshal(map[string]runevent.BackgroundTask{"background_task": {TaskID: string(exec), Status: runevent.TaskRunning}})
	return mergeDisplay(d, task)
}

// mergeDisplay is display d with the keys of extra added over it, as a
// granted approval's card joins what the call it resumed wrote; a d that
// is not a JSON object (including JSON null) stays as it is (recordLocked
// reports it), and an extra that is not an object adds nothing.
func mergeDisplay(d, extra json.RawMessage) json.RawMessage {
	m := map[string]json.RawMessage{}
	if len(d) > 0 {
		if json.Unmarshal(d, &m) != nil || m == nil {
			return d
		}
	}
	if len(extra) == 0 {
		return d
	}
	add := map[string]json.RawMessage{}
	if json.Unmarshal(extra, &add) != nil || add == nil {
		return d
	}
	maps.Copy(m, add)
	// Raw values that already decoded: marshalling them cannot fail.
	out, _ := json.Marshal(m)
	return out
}

// settledWrite is the result of a call its settlement closed: the
// settler's display (a question's card) on the node and its status event
// before the result. A denied approval closes its call the same way.
// Caller holds mu.
func (a *attempt) settledWrite(act domain.Action, text string, isError bool) ResultWrite {
	w := a.resultWrite(act.Key, text, isError, nil)
	if act.Kind == domain.ActSettled || act.Kind == domain.ActDenied {
		w.Node.Display, w.Status = act.Settle.Display, act.Settle.Status
	}
	w.Delivers = act.Settle.Child
	return w
}

// closedQuestion is the display and status of a question the user's stop
// closed: a cancelled card, as the inbox settles it.
func closedQuestion(questionID, wire string) (display, status json.RawMessage) {
	display, _ = json.Marshal(map[string]map[string]string{runevent.AskUserQuestionName: {"status": runevent.QuestionCancelled}})
	status, _ = json.Marshal(runevent.AskUserQuestion{QuestionID: questionID, ToolCallID: wire, Status: runevent.QuestionCancelled})
	return display, status // fixed shapes, always marshal
}

func textOf(r *schema.ToolResult) string {
	if r == nil {
		return ""
	}
	var s string
	for _, p := range r.Parts {
		if p.Type == schema.ToolPartTypeText {
			s += p.Text
		}
	}
	return s
}

type noEmit struct{}

func (noEmit) Progress(kernel.ExecID, tool.Progress) error { return nil }
func (noEmit) Output(kernel.ExecID, []byte) error          { return nil }
