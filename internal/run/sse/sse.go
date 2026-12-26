// Package sse is the native chat AG-UI SSE stream entry of run:
// GET /branches/{id}/events. Every chunk frame carries id "gen.offset", which
// a reconnecting client sends back as Last-Event-ID (or ?cursor=), or passes
// ?from=round to resume from the current in-progress round. ?profile=3 asks
// for AG-UI 1.0 (see profile); without it the stream is profile 2.
package sse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/run/agui"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/runevent"
)

// Config holds the concrete dependencies of the native chat SSE handler.
type Config struct {
	Queries *runapp.Queries
	Exec    *execapp.Service
	Files   *filesapp.Keys
	Models  *modelapp.Catalog
	Clock   kernel.Clock
	Log     *slog.Logger
}

type handler struct {
	queries *runapp.Queries
	exec    *execapp.Service
	files   *filesapp.Keys
	models  *modelapp.Catalog
	clk     kernel.Clock
	log     *slog.Logger
}

// Register adds GET /branches/{id}/events to mux.
func Register(mux *http.ServeMux, c Config) {
	clk := c.Clock
	if clk == nil {
		clk = wallclock.Clock{}
	}
	log := c.Log
	if log == nil {
		log = slog.Default()
	}
	h := &handler{queries: c.Queries, exec: c.Exec, files: c.Files, models: c.Models, clk: clk, log: log}
	mux.HandleFunc("GET /branches/{id}/events", h.events)
}

// ParseCursor parses a Last-Event-ID or ?cursor= string "gen.offset";
// empty returns the zero cursor.
func ParseCursor(s string) (kernel.Cursor, error) {
	if s == "" {
		return kernel.Cursor{}, nil
	}
	g, o, ok := strings.Cut(s, ".")
	gen, gerr := strconv.ParseInt(g, 10, 64)
	off, oerr := strconv.ParseInt(o, 10, 64)
	if !ok || gerr != nil || oerr != nil || gen < 0 || off < 0 {
		return kernel.Cursor{}, fmt.Errorf("%w: %q", execdomain.ErrInvalidCursor, s)
	}
	return kernel.Cursor{Gen: gen, Offset: off}, nil
}

// FormatCursor encodes a chunk cursor as "gen.offset".
func FormatCursor(c kernel.Cursor) string { return fmt.Sprintf("%d.%d", c.Gen, c.Offset) }

type startedMeta struct {
	Thread      string
	Session     string
	Run         string
	Exec        string
	Agent       string
	AgentName   string
	Mode        string
	Kind        string
	Model       string
	ImageParams *runevent.ImageParams
	StartedAt   time.Time
}

type runStartedFrame struct {
	Type            runevent.EventType    `json:"type"`
	ThreadID        string                `json:"threadId"`
	SessionID       string                `json:"sessionId"`
	RunID           string                `json:"runId"`
	ExecID          string                `json:"execId"`
	AgentID         string                `json:"agentId,omitempty"`
	AgentName       string                `json:"agentName,omitempty"`
	Mode            string                `json:"mode,omitempty"`
	RunKind         string                `json:"runKind,omitempty"`
	Model           string                `json:"model,omitempty"`
	ImageParams     *runevent.ImageParams `json:"imageParams,omitempty"`
	StartedAt       time.Time             `json:"startedAt,omitzero"`
	ProtocolVersion string                `json:"protocolVersion"`
	ResumeCursor    string                `json:"resumeCursor,omitempty"`
	LiveCursor      string                `json:"liveCursor,omitempty"`
	RoundAfter      string                `json:"roundAfter,omitempty"`
}

func (m startedMeta) namedPreset() bool {
	return m.Agent != "" && m.Mode != string(agentdomain.ModeChat) && !agentdomain.IsBuiltinID(agentdomain.PresetID(m.Agent))
}

func (m startedMeta) event(p Plan) runStartedFrame {
	ev := runStartedFrame{
		Type:            runevent.RunStarted,
		ThreadID:        m.Thread,
		SessionID:       m.Session,
		RunID:           m.Run,
		ExecID:          m.Exec,
		Mode:            m.Mode,
		RunKind:         m.Kind,
		Model:           m.Model,
		ImageParams:     m.ImageParams,
		StartedAt:       m.StartedAt,
		ProtocolVersion: profile2Version,
		RoundAfter:      string(p.RoundAfter),
	}
	if m.namedPreset() {
		ev.AgentID, ev.AgentName = m.Agent, m.AgentName
	}
	if p.Resumed {
		ev.ResumeCursor = p.ResumeCursor
		if !p.Lost {
			ev.LiveCursor = p.LiveCursor
		}
	}
	return ev
}

func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	b, err := kernel.ParseID[kernel.BranchID](r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	prof, err := parseProfile(q.Get("profile"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	remnant := q.Get("remnant") == "1"
	fromRound := q.Get("from") == "round"
	var cur kernel.Cursor
	var hasCursor bool
	if !fromRound {
		raw := r.Header.Get("Last-Event-ID")
		if raw == "" {
			raw = q.Get("cursor")
		}
		if raw != "" {
			cur, err = ParseCursor(raw)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid cursor")
				return
			}
			hasCursor = true
		}
	}
	var runID kernel.RunID
	if s := q.Get("run"); s != "" {
		runID, err = kernel.ParseID[kernel.RunID](s)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid run id")
			return
		}
	}
	rv, err := h.resolveRun(r.Context(), p, b, runID)
	switch {
	case errors.Is(err, rundomain.ErrRunNotFound):
		writeJSONError(w, http.StatusNotFound, "run not found")
		return
	case err != nil:
		h.log.ErrorContext(r.Context(), "run/sse: resolve run", "branch", b, "err", err)
		writeJSONError(w, http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		return
	}
	follow := func(ctx context.Context, c kernel.Cursor) iter.Seq2[execapp.FollowItem, error] {
		return h.exec.Follow(ctx, p, rv.Exec, c)
	}
	head, herr := h.exec.Head(r.Context(), p, rv.Exec)
	switch {
	case errors.Is(herr, execapp.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "run not found")
		return
	case herr != nil:
		h.log.ErrorContext(r.Context(), "run/sse: read stream head", "exec", rv.Exec, "err", herr)
		writeJSONError(w, http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		return
	}
	plan := Fresh()
	switch {
	case fromRound:
		plan = ResumeRound(head)
	case hasCursor || runID == "":
		plan = ResumeCursor(head, cur)
	}
	if plan.Done {
		writeJSONError(w, http.StatusNotFound, "run not found")
		return
	}
	plan = settle(r.Context(), plan, head, follow)
	meta := h.startedOf(r.Context(), p.Owner, rv)
	if prof == profile2 {
		// Profile 2 is dropped once no client asks for it; these lines count them.
		h.log.InfoContext(r.Context(), "run/sse: profile 2 stream", "branch", b)
	}
	out := newWriter(r.Context(), w, h.clk, prof)
	if out.event("", meta.event(plan)) != nil {
		return
	}
	if plan.Lost {
		return
	}
	ctx := out.Context()
	stopKeepalive := out.Keepalive(httpkit.Keepalive)
	runErr := h.streamRun(ctx, out, p, rv.Exec, meta, plan, remnant, follow)
	stopKeepalive()
	if errors.Is(context.Cause(r.Context()), identity.ErrStreamDeadline) &&
		errors.Is(runErr, context.Canceled) && !errors.Is(runErr, httpkit.ErrWrite) {
		if err := out.event("", runevent.Event{Type: runevent.Custom, Name: StreamResetName}); err != nil {
			h.log.DebugContext(r.Context(), "run/sse: stream reset write failed", "branch", b, "err", err)
		}
		return
	}
	if lost(ctx, runErr) {
		panic(http.ErrAbortHandler)
	}
}

func (h *handler) resolveRun(ctx context.Context, p kernel.Principal, b kernel.BranchID, runID kernel.RunID) (runapp.RunView, error) {
	if runID != "" {
		rv, err := h.queries.GetRun(ctx, p, runID)
		if err != nil {
			return runapp.RunView{}, err
		}
		if rv.Branch != b {
			return runapp.RunView{}, rundomain.ErrRunNotFound
		}
		return rv, nil
	}
	return h.queries.BranchRun(ctx, p, b)
}

func (h *handler) startedOf(ctx context.Context, owner kernel.OwnerID, rv runapp.RunView) startedMeta {
	runID := string(rv.AdmitKey)
	if runID == "" {
		runID = string(rv.ID)
	}
	m := startedMeta{
		Thread:    string(rv.Tree),
		Session:   string(rv.Branch),
		Run:       runID,
		Exec:      string(rv.Exec),
		Mode:      string(rv.Mode),
		Kind:      string(rv.Kind),
		StartedAt: rv.StartedAt,
	}
	if len(rv.Config.Body) == 0 {
		return m
	}
	cfg, err := agentapp.DecodeRunConfig(rv.Config.Body)
	if err != nil {
		h.log.WarnContext(ctx, "run/sse: decode run config", "run", rv.ID, "err", err)
		return m
	}
	m.Agent, m.AgentName, m.Model = string(cfg.Source.ID), cfg.Name, string(cfg.Model)
	if b, ok := agentdomain.FindBuiltin(cfg.Source.ID); ok {
		m.AgentName = b.Spec.Name
	} else if m.AgentName == "" {
		m.AgentName = m.Agent
	}
	if cfg.ImageParams != nil {
		m.ImageParams = runevent.ImageParamsOf(*cfg.ImageParams)
	}
	if h.models != nil && cfg.Model != "" {
		key, err := h.models.RunModelKey(ctx, owner, m.Model)
		if err != nil {
			h.log.WarnContext(ctx, "run/sse: resolve model", "err", err)
		} else {
			m.Model = key
		}
	}
	return m
}

// errNoSeal: the Follow sequence ended before the Seal chunk.
var errNoSeal = errors.New("run/sse: ended before the seal")

func lost(ctx context.Context, err error) bool {
	if errors.Is(context.Cause(ctx), http.ErrServerClosed) {
		return true
	}
	return err != nil && ctx.Err() == nil && !errors.Is(err, httpkit.ErrWrite) && !errors.Is(err, errRestarted)
}

// writer encodes the stream's events in its profile onto the shared SSE
// writer, which bounds each frame by httpkit.WriteTimeout and keeps the
// events and the keepalive frames whole and in order.
type writer struct {
	*httpkit.SSE
	clk     kernel.Clock
	profile profile
}

func newWriter(ctx context.Context, w http.ResponseWriter, clk kernel.Clock, p profile) *writer {
	return &writer{SSE: httpkit.StartSSE(ctx, w, clk), clk: clk, profile: p}
}

// terminal writes the event an execution's outcome ends the stream with. In
// profile 3 a stop is the cancelled outcome; profile 2 reports it as
// RUN_ERROR(cancelled).
func (s *writer) terminal(id string, o execdomain.Outcome, thread, run string) error {
	if s.profile == profile3 && o.Status == execdomain.Cancelled {
		return s.event(id, agui.RunFinished{ThreadID: thread, RunID: run, Outcome: agui.CancelledOutcome{}})
	}
	return s.event(id, Terminal(o, thread, run))
}

// event writes ev, a stored event or RUN_STARTED, as one SSE frame of the
// stream's profile.
func (s *writer) event(id string, ev any) error {
	if s.profile == profile3 {
		return s.event3(id, ev)
	}
	return s.event2(id, ev)
}

func appendEvent3(dst []byte, id string, ev any) ([]byte, error) {
	var e agui.Event
	switch ev := ev.(type) {
	case runStartedFrame:
		e = started3(ev)
	case runevent.Event:
		var err error
		if e, err = event3(ev); err != nil {
			return nil, err
		}
	case agui.Event:
		e = ev
	default:
		return nil, fmt.Errorf("run/sse: no profile 3 form for %T", ev)
	}
	return agui.AppendFrame(dst, id, e)
}

func (s *writer) event3(id string, ev any) error {
	b, err := appendEvent3(nil, id, ev)
	if err != nil {
		return err
	}
	return s.Frame(b)
}

// event2 writes ev as encoding/json does, stamping timestamp via the
// injected clock.
func (s *writer) event2(id string, ev any) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if len(data) < 2 || data[0] != '{' {
		return fmt.Errorf("run/sse: event %T is not a JSON object", ev)
	}
	var b bytes.Buffer
	if id != "" {
		b.WriteString("id: " + id + "\n")
	}
	b.WriteString(`data: {"timestamp":` + strconv.FormatInt(s.clk.Now().UnixMilli(), 10))
	if len(data) > 2 {
		b.WriteByte(',')
	}
	b.Write(data[1:])
	b.WriteString("\n\n")
	return s.Frame(b.Bytes())
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	httpkit.WriteError(w, code, httpkit.StatusCode(code), msg)
}
