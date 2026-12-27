package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/identity"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/push/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// KindDeliver is the durable work kind name for push delivery.
const KindDeliver = workdomain.KindName(domain.KindDeliverName)

// Deps are the push service's collaborators.
type Deps struct {
	Store    Store
	Sender   Sender
	Work     *workapp.Queue
	Runs     *runapp.Runs
	Branches *actapp.BranchAccess
	Hints    store.Hints
	Clock    kernel.Clock
	Log      *slog.Logger
}

// Service manages device and live-activity push registrations and delivers
// notifications on top-level run endings.
type Service struct {
	d Deps
}

// New builds a push Service.
func New(d Deps) *Service {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d}
}

// RegisterDevice validates and upserts a device push token for owner.
func (s *Service) RegisterDevice(ctx context.Context, owner kernel.OwnerID, sessionID, rawDeviceID, rawPlatform, rawEnv, rawToken string) error {
	deviceID, err := domain.ParseDeviceID(rawDeviceID)
	if err != nil {
		return err
	}
	platform, err := domain.ParsePlatform(rawPlatform)
	if err != nil {
		return err
	}
	env, err := domain.ParseEnvironment(rawEnv)
	if err != nil {
		return err
	}
	token, err := domain.ParseDeviceTokenForPlatform(platform, rawToken)
	if err != nil {
		return err
	}
	return s.d.Store.UpsertDevice(ctx, domain.DeviceRegistration{
		Owner:       owner,
		DeviceID:    deviceID,
		Platform:    platform,
		Environment: env,
		DeviceToken: token,
		SessionID:   sessionID,
		UpdatedAt:   s.d.Clock.Now().UTC(),
	})
}

// UnregisterDevice removes a device push registration and any live-activity
// tokens belonging to that device for owner.
func (s *Service) UnregisterDevice(ctx context.Context, owner kernel.OwnerID, rawDeviceID string) error {
	deviceID, err := domain.ParseDeviceID(rawDeviceID)
	if err != nil {
		return err
	}
	return s.d.Store.DeleteDevice(ctx, owner, deviceID)
}

// RegisterBranchActivity validates and upserts a live-activity token for a
// branch owned by owner.
func (s *Service) RegisterBranchActivity(ctx context.Context, owner kernel.OwnerID, sessionID string, branch kernel.BranchID, rawDeviceID, rawEnv, rawToken string) error {
	if branch == "" {
		return fmt.Errorf("%w: branch id is required", domain.ErrInvalidInput)
	}
	deviceID, err := domain.ParseDeviceID(rawDeviceID)
	if err != nil {
		return err
	}
	env, err := domain.ParseEnvironment(rawEnv)
	if err != nil {
		return err
	}
	token, err := domain.ParseDeviceToken(rawToken)
	if err != nil {
		return err
	}
	if s.d.Branches != nil {
		exists, err := s.d.Branches.Exists(ctx, owner, branch)
		if err != nil {
			return err
		}
		if !exists {
			return domain.ErrNotFound
		}
	}
	return s.d.Store.UpsertBranchActivity(ctx, domain.BranchActivityRegistration{
		Owner:         owner,
		Branch:        branch,
		DeviceID:      deviceID,
		Environment:   env,
		ActivityToken: token,
		SessionID:     sessionID,
		UpdatedAt:     s.d.Clock.Now().UTC(),
	})
}

const maxSummaryRunes = 140

type deliverPayload struct {
	Owner     kernel.OwnerID          `json:"owner"`
	Branch    kernel.BranchID         `json:"branch"`
	Run       kernel.RunID            `json:"run"`
	Kind      domain.NotificationKind `json:"kind"`
	Summary   string                  `json:"summary,omitempty"`
	StartedAt int64                   `json:"started_at,omitempty"`
}

// OnRunEnded runs inside the run-end transaction when push is enabled. It
// enqueues a durable push.deliver item only for top-level non-subagent runs
// that ended in succeeded or failed and whose owner has registered targets.
func (s *Service) OnRunEnded(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
	if e.Hidden || e.ConfigUnreadable || e.Kind == rundomain.KindDelegated ||
		e.Kind == rundomain.KindCompact {
		return nil
	}

	var (
		isSubagent bool
		reason     string
		startedAt  int64
	)
	outcome := domain.OutcomeFailed
	if e.Succeeded {
		outcome = domain.OutcomeSucceeded
	}
	if s.d.Runs != nil {
		rec, err := s.d.Runs.Bind(tx).Get(ctx, e.Run)
		if err != nil {
			if errors.Is(err, rundomain.ErrRunNotFound) {
				return nil
			}
			return err
		}
		isSubagent = rec.Lineage.Parent != nil
		outcome = mapRunOutcome(rec.Outcome.Status)
		if outcome == domain.OutcomeFailed {
			reason = truncateSummary(rec.Outcome.Reason)
		}
		if !rec.AdmittedAt.IsZero() {
			startedAt = rec.AdmittedAt.Unix()
		}
	}

	kind, ok := domain.ShouldNotifyRun(isSubagent, outcome)
	if !ok {
		return nil
	}
	hasTargets, err := s.d.Store.HasTargetsIn(ctx, tx, e.Owner, e.Branch)
	if err != nil || !hasTargets {
		return err
	}
	payload, err := json.Marshal(deliverPayload{
		Owner:     e.Owner,
		Branch:    e.Branch,
		Run:       e.Run,
		Kind:      kind,
		Summary:   reason,
		StartedAt: startedAt,
	})
	if err != nil {
		return fmt.Errorf("push: encode payload: %w", err)
	}
	_, _, err = s.d.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
		Kind:    KindDeliver,
		Key:     workdomain.DedupeKey("push.deliver:" + string(e.Run) + ":" + string(kind)),
		Payload: payload,
	})
	return err
}

// OnQuestionOpened runs inside the inbox ask transaction when push is enabled.
// Each newly opened non-sharing question or mount approval enqueues at most one
// durable push.deliver item (deduped by question ID) when targets exist.
func (s *Service) OnQuestionOpened(ctx context.Context, tx store.Tx, q inboxdomain.Question) error {
	if q.Shares() != "" {
		return nil
	}
	branch := q.RootBranch()
	if branch == "" {
		branch = q.Branch()
	}
	run := q.RootRun()
	if run == "" {
		run = q.Run()
	}
	hasTargets, err := s.d.Store.HasTargetsIn(ctx, tx, q.Owner(), branch)
	if err != nil || !hasTargets {
		return err
	}
	var startedAt int64
	if !q.AskedAt().IsZero() {
		startedAt = q.AskedAt().Unix()
	}
	payload, err := json.Marshal(deliverPayload{
		Owner:     q.Owner(),
		Branch:    branch,
		Run:       run,
		Kind:      domain.KindQuestionPending,
		Summary:   questionSummary(q),
		StartedAt: startedAt,
	})
	if err != nil {
		return fmt.Errorf("push: encode question payload: %w", err)
	}
	_, _, err = s.d.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
		Kind:    KindDeliver,
		Key:     workdomain.DedupeKey("push.deliver:question:" + string(q.ID())),
		Payload: payload,
	})
	return err
}

func mapRunOutcome(st execdomain.Status) domain.RunOutcome {
	switch st {
	case execdomain.Completed:
		return domain.OutcomeSucceeded
	case execdomain.Failed, execdomain.TimedOut:
		return domain.OutcomeFailed
	case execdomain.Cancelled:
		return domain.OutcomeCancelled
	case execdomain.Interrupted:
		return domain.OutcomeInterrupted
	default:
		return domain.OutcomeInterrupted
	}
}

var (
	retryCanceled  = workdomain.Outcome{Kind: workdomain.OutcomeFailed, Retryable: true, Class: "canceled"}
	retryTransient = workdomain.Outcome{Kind: workdomain.OutcomeFailed, Retryable: true, Class: "apns_retryable"}
)

// Deliver sends alert notifications to the owner's registered devices and ends
// or updates any registered Live Activities for the branch, pruning tokens
// permanently rejected by APNs.
func (s *Service) Deliver(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	var p deliverPayload
	if err := json.Unmarshal(in.Payload, &p); err != nil || p.Owner == "" || p.Branch == "" {
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}
	devices, err := s.d.Store.ListByOwner(ctx, p.Owner)
	if err != nil {
		if ctx.Err() != nil {
			return retryCanceled
		}
		s.d.Log.WarnContext(ctx, "push: list devices", "owner", p.Owner, "err", err)
		return retryTransient
	}
	activities, err := s.d.Store.ListBranchActivities(ctx, p.Owner, p.Branch)
	if err != nil {
		if ctx.Err() != nil {
			return retryCanceled
		}
		s.d.Log.WarnContext(ctx, "push: list branch activities", "owner", p.Owner, "branch", p.Branch, "err", err)
		return retryTransient
	}
	if len(devices) == 0 && len(activities) == 0 {
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	}

	title := "Mochy"
	if s.d.Branches != nil {
		if t, err := s.d.Branches.BranchTitle(ctx, p.Owner, p.Branch); err == nil && t != "" {
			title = t
		}
	}
	notif := formatNotification(p.Kind, p.Summary)

	var anyRetryable bool
	for _, dev := range devices {
		err := s.d.Sender.SendAlert(ctx, domain.AlertMessage{
			Platform:    dev.Platform,
			Environment: dev.Environment,
			DeviceToken: dev.DeviceToken,
			Title:       title,
			Body:        notif.body,
			BranchID:    p.Branch,
			RunID:       p.Run,
			Kind:        p.Kind,
		})
		switch {
		case err == nil:
		case errors.Is(err, domain.ErrTokenInvalid):
			if derr := s.d.Store.DeleteDeviceIfToken(ctx, p.Owner, dev.DeviceID, dev.DeviceToken); derr != nil {
				s.d.Log.WarnContext(ctx, "push: delete invalid device token", "owner", p.Owner, "device", dev.DeviceID, "err", derr)
			}
		case errors.Is(err, domain.ErrRetryable):
			anyRetryable = true
			s.d.Log.WarnContext(ctx, "push: retryable alert failure", "owner", p.Owner, "device", dev.DeviceID, "err", err)
		default:
			s.d.Log.WarnContext(ctx, "push: permanent alert failure", "owner", p.Owner, "device", dev.DeviceID, "err", err)
		}
	}

	nowUnix := s.d.Clock.Now().Unix()
	startedAt := p.StartedAt
	if startedAt <= 0 {
		startedAt = nowUnix
	}
	for _, act := range activities {
		err := s.d.Sender.SendLiveActivity(ctx, domain.LiveActivityMessage{
			Environment:        act.Environment,
			ActivityToken:      act.ActivityToken,
			BranchID:           p.Branch,
			Title:              title,
			Phase:              notif.phase,
			StatusText:         notif.statusText,
			StartedAt:          startedAt,
			UpdatedAt:          nowUnix,
			HasPendingQuestion: notif.hasPendingQuestion,
			Event:              notif.laEvent,
			Timestamp:          nowUnix,
		})
		switch {
		case err == nil:
			if notif.laEvent == "end" {
				if derr := s.d.Store.DeleteBranchActivity(ctx, p.Owner, p.Branch, act.DeviceID, act.ActivityToken); derr != nil {
					s.d.Log.WarnContext(ctx, "push: delete ended activity token", "owner", p.Owner, "device", act.DeviceID, "err", derr)
				}
			}
		case errors.Is(err, domain.ErrTokenInvalid):
			if derr := s.d.Store.DeleteBranchActivity(ctx, p.Owner, p.Branch, act.DeviceID, act.ActivityToken); derr != nil {
				s.d.Log.WarnContext(ctx, "push: delete invalid activity token", "owner", p.Owner, "device", act.DeviceID, "err", derr)
			}
		case errors.Is(err, domain.ErrRetryable):
			anyRetryable = true
			s.d.Log.WarnContext(ctx, "push: retryable live activity failure", "owner", p.Owner, "device", act.DeviceID, "err", err)
		default:
			s.d.Log.WarnContext(ctx, "push: permanent live activity failure", "owner", p.Owner, "device", act.DeviceID, "err", err)
		}
	}

	if ctx.Err() != nil {
		return retryCanceled
	}
	if anyRetryable {
		return retryTransient
	}
	return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
}

// WatchRevocations subscribes to identity.RevokedHint and deletes device and
// live-activity registrations bound to revoked sessions.
func (s *Service) WatchRevocations(ctx context.Context) {
	if s.d.Hints == nil {
		<-ctx.Done()
		return
	}
	ch := s.d.Hints.Subscribe(ctx, identity.RevokedHint)
	for h := range ch {
		if h.Topic != identity.RevokedHint || len(h.Payload) == 0 {
			continue
		}
		sid := string(h.Payload)
		if err := s.d.Store.DeleteBySession(ctx, sid); err != nil && ctx.Err() == nil {
			s.d.Log.WarnContext(ctx, "push: delete tokens for revoked session", "err", err)
		}
	}
}

type notificationCopy struct {
	body               string
	statusText         string
	phase              domain.LiveActivityPhase
	laEvent            string
	hasPendingQuestion bool
}

func formatNotification(kind domain.NotificationKind, summary string) notificationCopy {
	s := truncateSummary(summary)
	switch kind {
	case domain.KindRunSucceeded:
		body := "已完成"
		if s != "" {
			body = s
		}
		return notificationCopy{
			body:       body,
			statusText: body,
			phase:      domain.PhaseSucceeded,
			laEvent:    "end",
		}
	case domain.KindRunFailed:
		body := "运行失败"
		if s != "" {
			body = "运行失败：" + s
		}
		return notificationCopy{
			body:       body,
			statusText: body,
			phase:      domain.PhaseFailed,
			laEvent:    "end",
		}
	case domain.KindQuestionPending:
		body := "正在等待你的回复"
		if s != "" {
			body = s
		}
		return notificationCopy{
			body:               body,
			statusText:         body,
			phase:              domain.PhaseWaitingQuestion,
			laEvent:            "update",
			hasPendingQuestion: true,
		}
	default:
		return notificationCopy{
			body:       "已完成",
			statusText: "已完成",
			phase:      domain.PhaseSucceeded,
			laEvent:    "end",
		}
	}
}

func questionSummary(q inboxdomain.Question) string {
	in := q.Intent()
	switch in.Kind {
	case inboxdomain.KindQuestion:
		if len(in.Prompts) > 0 {
			return truncateSummary(in.Prompts[0].Text)
		}
	case inboxdomain.KindApproval:
		if in.Approval != nil {
			return truncateSummary(in.Approval.Question)
		}
	}
	return ""
}

func truncateSummary(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxSummaryRunes {
		return s
	}
	return string(runes[:maxSummaryRunes-1]) + "…"
}
