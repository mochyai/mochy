// Package app implements background session title summarization, progressive
// re-evaluation, and the main-agent SetSessionTitle use case.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/titles/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const purposeTitleSummary = "title_summary"

// Deps are the concrete lower-context collaborators for titles.
type Deps struct {
	Work          *workapp.Queue
	Conv          *convapp.Service
	SetTitle      convapp.SetTitle
	Lines         *actapp.LineTitles
	Models        *modelapp.Catalog
	ModelSettings *modelapp.Settings
	Router        *modelapp.Router
	Runs          *runapp.Runs
	Log           *slog.Logger
}

// Service schedules and executes session title summarization and handles
// main-agent SetSessionTitle calls.
type Service struct {
	cfg domain.Config
	d   Deps
}

// New builds a titles Service. SetByTool always works regardless of
// cfg.Enabled; background scheduling is active only when
// cfg.Enabled is true.
func New(cfg domain.Config, d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{cfg: cfg, d: d}
}

type summarizePayload struct {
	Owner  kernel.OwnerID  `json:"owner"`
	Branch kernel.BranchID `json:"branch"`
	Run    kernel.RunID    `json:"run"`
}

// ToolResult is the JSON outcome returned to the main agent by SetSessionTitle.
type ToolResult struct {
	Title   string `json:"title"`
	Updated bool   `json:"updated"`
	Reason  string `json:"reason,omitempty"`
}

// OnRunStarted runs after the user input is written, inside admission's Tx.
// It starts the first title summary alongside the foreground response.
func (s *Service) OnRunStarted(ctx context.Context, tx store.Tx, e rundomain.RunStarted) error {
	if !s.cfg.Enabled || e.Hidden || e.Kind != rundomain.KindUser {
		return nil
	}
	// The listing is folded at the end of admission. A new tree has no
	// projection yet, and existing entries still reflect the prior turns.
	if e.Target != rundomain.TargetNewTree {
		if e.Target != rundomain.TargetExisting {
			return nil
		}
		target, ok, err := s.d.Lines.InspectIn(ctx, tx, e.Owner, e.Branch)
		if err != nil || !ok || !target.AutoEligible {
			return err
		}
		if domain.Summarization(target.IsForkedLine, target.LineTurns+1, target.Source, target.CurrentTitle).Timing != domain.SummaryAtRunStart {
			return nil
		}
	}
	return s.enqueueSummary(ctx, tx, e.Owner, e.Branch, e.Run)
}

// OnRunEnded runs strictly inside the run-end transaction. It schedules
// cadence updates after the foreground run has completed.
func (s *Service) OnRunEnded(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
	if !s.cfg.Enabled || e.ConfigUnreadable || e.Hidden || !e.Succeeded || e.Kind != rundomain.KindUser {
		return nil
	}
	target, ok, err := s.d.Lines.InspectIn(ctx, tx, e.Owner, e.Branch)
	if err != nil || !ok || !target.AutoEligible {
		return err
	}
	if domain.Summarization(target.IsForkedLine, target.LineTurns, target.Source, target.CurrentTitle).Timing != domain.SummaryAtRunEnd {
		return nil
	}
	return s.enqueueSummary(ctx, tx, e.Owner, e.Branch, e.Run)
}

func (s *Service) enqueueSummary(ctx context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID, run kernel.RunID) error {
	st, err := s.d.ModelSettings.OwnerSettingsIn(tx, owner)
	if err != nil || !st.TitleSummaryEnabled {
		return err
	}
	payload, err := json.Marshal(summarizePayload{Owner: owner, Branch: branch, Run: run})
	if err != nil {
		return fmt.Errorf("titles: encode payload: %w", err)
	}
	_, _, err = s.d.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
		Kind:    domain.KindSummarize,
		Key:     workdomain.DedupeKey("titles.summarize:" + string(branch)),
		Payload: payload,
	})
	return err
}

var retryCanceled = workdomain.Outcome{Kind: workdomain.OutcomeFailed, Retryable: true, Class: "canceled"}

// Summarize executes one titles.summarize background work attempt. Upstream or
// model failures are logged and completed cleanly so a degraded channel never
// triggers retry storms; only process shutdown/cancellation asks work to retry.
func (s *Service) Summarize(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	var p summarizePayload
	if err := json.Unmarshal(in.Payload, &p); err != nil || p.Owner == "" || p.Branch == "" {
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	st, err := s.d.ModelSettings.OwnerSettings(ctx, p.Owner)
	if err != nil {
		if ctx.Err() != nil {
			return retryCanceled
		}
		s.d.Log.WarnContext(ctx, "titles: load owner settings failed", "owner", p.Owner, "err", err)
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	if !st.TitleSummaryEnabled {
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	target, ok, err := s.d.Lines.Inspect(ctx, p.Owner, p.Branch)
	if err != nil {
		if ctx.Err() != nil {
			return retryCanceled
		}
		s.d.Log.WarnContext(ctx, "titles: inspect line failed", "branch", p.Branch, "err", err)
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	decision := domain.Summarization(target.IsForkedLine, target.LineTurns, target.Source, target.CurrentTitle)
	if !ok || !target.AutoEligible || decision.Timing == domain.SummaryNever {
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	hist, err := s.d.Conv.ReadMessages(ctx, p.Branch)
	if err != nil {
		if errors.Is(err, convdomain.ErrBranchDeleted) || errors.Is(err, convdomain.ErrTreeNotFound) {
			return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
		}
		if ctx.Err() != nil {
			return retryCanceled
		}
		s.d.Log.WarnContext(ctx, "titles: read messages failed", "branch", p.Branch, "err", err)
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	if hist.Kind != wire.BranchUser {
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	excerpts := collectExcerpts(hist.View.Entries, target.FirstTurnNo)
	if len(excerpts) == 0 {
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}

	sysPrompt, userPrompt := domain.BuildPrompt(excerpts, decision.CurrentTitle)

	modelIDs := s.resolveModelCandidates(ctx, p.Owner, p.Branch, p.Run, st.TitleSummaryModel)
	raw, err := s.callSummaryModel(ctx, p.Owner, target.Tree, in.Lease, modelIDs, sysPrompt, userPrompt)
	if err != nil {
		if ctx.Err() != nil {
			return retryCanceled
		}
		s.d.Log.WarnContext(ctx, "titles: model summary failed", "branch", p.Branch, "err", err)
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	title, valid := domain.ParseTitle(raw)
	if !valid || title == target.CurrentTitle {
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	if _, err := s.d.SetTitle.Apply(ctx, p.Owner, p.Branch, convdomain.Title{Text: title, Source: wire.TitleAuto}); err != nil &&
		!errors.Is(err, convdomain.ErrBranchDeleted) && !errors.Is(err, convdomain.ErrBranchNotFound) {
		s.d.Log.WarnContext(ctx, "titles: save title failed", "branch", p.Branch, "err", err)
	}
	return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
}

// SetByTool updates the current conversation's title on behalf of the main
// agent (TitleTool precedence: replaces auto or tool titles, never user titles).
func (s *Service) SetByTool(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, rawTitle string) (ToolResult, error) {
	clean, ok := domain.CleanTitleInput(rawTitle)
	if !ok {
		return ToolResult{}, errors.New("title must be a non-empty short phrase")
	}
	res, err := s.d.SetTitle.Apply(ctx, owner, branch, convdomain.Title{Text: clean, Source: wire.TitleTool})
	if err != nil {
		return ToolResult{}, err
	}
	if res.Blocked {
		return ToolResult{Title: res.Title, Updated: false, Reason: "title was set by the user"}, nil
	}
	return ToolResult{Title: res.Title, Updated: res.Updated}, nil
}

func (s *Service) resolveModelCandidates(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, runID kernel.RunID, preferred string) []modeldomain.ModelID {
	var out []modeldomain.ModelID
	add := func(id modeldomain.ModelID) {
		for _, existing := range out {
			if existing == id {
				return
			}
		}
		out = append(out, id)
	}
	if pref := strings.TrimSpace(preferred); pref != "" {
		if entries, err := s.d.Models.List(ctx, owner); err == nil {
			if entry := modelapp.FindModel(entries, pref); entry != nil && entry.Caps.OutputsText() && entry.Available {
				add(entry.ID)
			}
		}
	}
	if convModel := s.branchModel(ctx, branch, runID); convModel != "" {
		add(convModel)
	}
	if len(out) == 0 {
		add("")
	}
	return out
}

func (s *Service) branchModel(ctx context.Context, branch kernel.BranchID, runID kernel.RunID) modeldomain.ModelID {
	var rec *rundomain.Record
	if runID != "" {
		if r, err := s.d.Runs.Get(ctx, runID); err == nil {
			rec = &r
		}
	}
	if rec == nil {
		if r, err := s.d.Runs.Last(ctx, branch); err == nil {
			rec = r
		}
	}
	if rec == nil || len(rec.Config.Body) == 0 {
		return ""
	}
	cfg, err := agentapp.DecodeRunConfig(rec.Config.Body)
	if err != nil {
		return ""
	}
	return modeldomain.ModelID(cfg.Model)
}

func (s *Service) callSummaryModel(ctx context.Context, owner kernel.OwnerID, tree kernel.TreeID,
	lease kernel.LeaseRef, candidates []modeldomain.ModelID, sysPrompt, userPrompt string) (string, error) {
	var lastErr error
	for _, mid := range candidates {
		msgs, err := s.d.Router.RunInternal(ctx, []*llm.Message{llm.UserMessage(userPrompt)}, modelapp.InternalRun{
			Spec: modelapp.CallSpec{
				Owner:              owner,
				Tree:               tree,
				Lease:              lease,
				Purpose:            purposeTitleSummary,
				Model:              mid,
				Thinking:           kernel.ThinkingOff,
				SuppressImageNotes: true,
			},
			Instruction: sysPrompt,
			Direct:      true,
		})
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return "", err
			}
			continue
		}
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i] != nil && strings.TrimSpace(msgs[i].Content) != "" {
				return msgs[i].Content, nil
			}
		}
		lastErr = errors.New("titles: model returned empty content")
	}
	return "", lastErr
}

func collectExcerpts(entries []wire.PathEntry, minNo int64) []domain.TurnExcerpt {
	var out []domain.TurnExcerpt
	for _, pe := range entries {
		if minNo > 0 && pe.No < minNo {
			continue
		}
		n, ok := pe.Entry.(wire.Node)
		if !ok || n.Superseded {
			continue
		}
		if n.Role != wire.RoleUser && n.Role != wire.RoleAssistant {
			continue
		}
		if n.Role == wire.RoleUser && !convdomain.IsTurn(n) {
			continue
		}
		text := nodeText(n)
		if text == "" {
			continue
		}
		out = append(out, domain.TurnExcerpt{Role: string(n.Role), Text: text})
	}
	return out
}

func nodeText(n wire.Node) string {
	var b strings.Builder
	for _, p := range n.Parts {
		if t, ok := p.(wire.Text); ok && t.Text != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(t.Text)
		}
	}
	return strings.TrimSpace(b.String())
}
