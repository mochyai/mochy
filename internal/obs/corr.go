// Package obs provides process-wide observability primitives: W3C trace
// context and span tracing, context correlation propagation for structured
// logging, and pure-stdlib Prometheus metrics.
package obs

import (
	"context"
	"log/slog"
	"sync/atomic"
)

// Correlation carries trace, span, run, work-item, owner, and tree identifiers
// attached to a context so logs emitted anywhere in a call tree share the same
// fields.
type Correlation struct {
	TraceID  string
	SpanID   string
	RunID    string
	WorkItem string
	OwnerID  string
	TreeID   string
}

type corrKey struct{}

type corrMeta struct {
	runID    string
	workItem string
	ownerID  string
	treeID   string
}

type ownerSlotKey struct{}

// OwnerSlot holds an authenticated owner ID discovered by inner middleware so
// outer HTTP request spans and error/slow logs can record it.
type OwnerSlot struct {
	v atomic.Pointer[string]
}

// WithOwnerSlot attaches a fresh OwnerSlot to ctx and returns both.
func WithOwnerSlot(ctx context.Context) (context.Context, *OwnerSlot) {
	if ctx == nil {
		ctx = context.Background()
	}
	s := &OwnerSlot{}
	return context.WithValue(ctx, ownerSlotKey{}, s), s
}

// set records the first non-empty ownerID in s so an outer HTTP request keeps
// its authenticated caller identity even if an inner domain call scopes its
// own context to another owner, while unauthenticated routes (such as webhooks)
// still record the resolved owner once discovered.
func (s *OwnerSlot) set(ownerID string) {
	if s == nil || ownerID == "" {
		return
	}
	v := ownerID
	s.v.CompareAndSwap(nil, &v)
}

// Get returns the stored owner ID, or "" if unset.
func (s *OwnerSlot) Get() string {
	if s == nil {
		return ""
	}
	if p := s.v.Load(); p != nil {
		return *p
	}
	return ""
}

// WithRun attaches runID to ctx. An empty runID is a no-op.
func WithRun(ctx context.Context, runID string) context.Context {
	if runID == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m, _ := ctx.Value(corrKey{}).(corrMeta)
	m.runID = runID
	return context.WithValue(ctx, corrKey{}, m)
}

// WithWorkItem attaches itemID to ctx. An empty itemID is a no-op.
func WithWorkItem(ctx context.Context, itemID string) context.Context {
	if itemID == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m, _ := ctx.Value(corrKey{}).(corrMeta)
	m.workItem = itemID
	return context.WithValue(ctx, corrKey{}, m)
}

// WithOwner attaches an opaque internal ownerID to ctx and populates any
// enclosing OwnerSlot. An empty ownerID is a no-op.
func WithOwner(ctx context.Context, ownerID string) context.Context {
	if ownerID == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if slot, ok := ctx.Value(ownerSlotKey{}).(*OwnerSlot); ok {
		slot.set(ownerID)
	}
	m, _ := ctx.Value(corrKey{}).(corrMeta)
	m.ownerID = ownerID
	return context.WithValue(ctx, corrKey{}, m)
}

// WithTree attaches an opaque conversation treeID to ctx. An empty treeID is
// a no-op.
func WithTree(ctx context.Context, treeID string) context.Context {
	if treeID == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m, _ := ctx.Value(corrKey{}).(corrMeta)
	m.treeID = treeID
	return context.WithValue(ctx, corrKey{}, m)
}

// CorrelationOf returns the correlation identifiers carried by ctx, combining
// trace/span IDs from SpanContextOf with run, work-item, owner, and tree
// metadata.
func CorrelationOf(ctx context.Context) Correlation {
	if ctx == nil {
		return Correlation{}
	}
	m, _ := ctx.Value(corrKey{}).(corrMeta)
	if m.ownerID == "" {
		if slot, ok := ctx.Value(ownerSlotKey{}).(*OwnerSlot); ok {
			m.ownerID = slot.Get()
		}
	}
	sc := SpanContextOf(ctx)
	return Correlation{
		TraceID:  sc.TraceID,
		SpanID:   sc.SpanID,
		RunID:    m.runID,
		WorkItem: m.workItem,
		OwnerID:  m.ownerID,
		TreeID:   m.treeID,
	}
}

// NewLogHandler wraps inner so every top-level log record automatically
// receives trace_id, span_id, run_id, work_item, owner_id, and tree_id from
// ctx when not already present. Returns nil when inner is nil.
func NewLogHandler(inner slog.Handler) slog.Handler {
	if inner == nil {
		return nil
	}
	return &corrHandler{inner: inner}
}

type corrHandler struct {
	inner       slog.Handler
	groupDepth  int
	hasTraceID  bool
	hasSpanID   bool
	hasRunID    bool
	hasWorkItem bool
	hasOwnerID  bool
	hasTreeID   bool
}

func (h *corrHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *corrHandler) Handle(ctx context.Context, r slog.Record) error {
	if h.groupDepth > 0 {
		return h.inner.Handle(ctx, r)
	}
	c := CorrelationOf(ctx)
	if c == (Correlation{}) {
		return h.inner.Handle(ctx, r)
	}
	hasTrace := h.hasTraceID || c.TraceID == ""
	hasSpan := h.hasSpanID || c.SpanID == ""
	hasRun := h.hasRunID || c.RunID == ""
	hasItem := h.hasWorkItem || c.WorkItem == ""
	hasOwner := h.hasOwnerID || c.OwnerID == ""
	hasTree := h.hasTreeID || c.TreeID == ""
	if hasTrace && hasSpan && hasRun && hasItem && hasOwner && hasTree {
		return h.inner.Handle(ctx, r)
	}

	r.Attrs(func(a slog.Attr) bool {
		scanCorrAttr(a, &hasTrace, &hasSpan, &hasRun, &hasItem, &hasOwner, &hasTree)
		return !(hasTrace && hasSpan && hasRun && hasItem && hasOwner && hasTree)
	})
	if hasTrace && hasSpan && hasRun && hasItem && hasOwner && hasTree {
		return h.inner.Handle(ctx, r)
	}

	var extra [6]slog.Attr
	n := 0
	if !hasTrace {
		extra[n] = slog.String("trace_id", c.TraceID)
		n++
	}
	if !hasSpan {
		extra[n] = slog.String("span_id", c.SpanID)
		n++
	}
	if !hasRun {
		extra[n] = slog.String("run_id", c.RunID)
		n++
	}
	if !hasItem {
		extra[n] = slog.String("work_item", c.WorkItem)
		n++
	}
	if !hasOwner {
		extra[n] = slog.String("owner_id", c.OwnerID)
		n++
	}
	if !hasTree {
		extra[n] = slog.String("tree_id", c.TreeID)
		n++
	}

	cloned := r.Clone()
	cloned.AddAttrs(extra[:n]...)
	return h.inner.Handle(ctx, cloned)
}

func (h *corrHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	next := *h
	next.inner = h.inner.WithAttrs(attrs)
	if h.groupDepth == 0 {
		for _, a := range attrs {
			scanCorrAttr(a, &next.hasTraceID, &next.hasSpanID, &next.hasRunID, &next.hasWorkItem, &next.hasOwnerID, &next.hasTreeID)
		}
	}
	return &next
}

func (h *corrHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := *h
	next.inner = h.inner.WithGroup(name)
	next.groupDepth++
	return &next
}

func scanCorrAttr(a slog.Attr, hasTrace, hasSpan, hasRun, hasItem, hasOwner, hasTree *bool) {
	if a.Key == "" {
		if a.Value.Kind() == slog.KindGroup {
			for _, sub := range a.Value.Group() {
				scanCorrAttr(sub, hasTrace, hasSpan, hasRun, hasItem, hasOwner, hasTree)
			}
		}
		return
	}
	switch a.Key {
	case "trace_id":
		*hasTrace = true
	case "span_id":
		*hasSpan = true
	case "run_id":
		*hasRun = true
	case "work_item":
		*hasItem = true
	case "owner_id":
		*hasOwner = true
	case "tree_id":
		*hasTree = true
	}
}
