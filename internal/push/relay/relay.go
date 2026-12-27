// Package relay implements a stateless, zero-content push wake relay client
// and HTTP handler. Conversation titles, message bodies, and status prose never
// cross the relay wire: only opaque routing IDs, push tokens, and fixed event
// enums are transmitted, and the relay synthesizes generic wake copy before
// forwarding to APNs.
package relay

import (
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/push/domain"
)

// Path is the default HTTP path where the stateless push wake relay is mounted.
const Path = "/api/push/relay"

const (
	// TypeAlert identifies an APNs alert wake request.
	TypeAlert = "alert"
	// TypeLiveActivity identifies an APNs Live Activity wake request.
	TypeLiveActivity = "live_activity"

	maxBodyBytes = 4096
	maxIDLen     = 128

	wakeTitle = "Mochy"
)

// ErrConfig reports a missing or invalid relay configuration field.
var ErrConfig = errors.New("push relay: invalid config")

// WakeRequest is the strict wire contract between a self-hosted Mochy server
// and a stateless push wake relay. It intentionally omits title, body, summary,
// and status_text fields so conversation content cannot cross the relay.
type WakeRequest struct {
	Type        string `json:"type"`
	Platform    string `json:"platform,omitempty"`
	Environment string `json:"environment"`
	Token       string `json:"token"`
	BranchID    string `json:"branch_id"`
	RunID       string `json:"run_id,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Phase       string `json:"phase,omitempty"`
	Event       string `json:"event,omitempty"`
	StartedAt   int64  `json:"started_at,omitempty"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
}

func validateSafeID(name, raw string, required bool) error {
	if raw == "" {
		if required {
			return fmt.Errorf("%w: %s is required", domain.ErrInvalidInput, name)
		}
		return nil
	}
	if len(raw) > maxIDLen {
		return fmt.Errorf("%w: %s must be at most %d characters", domain.ErrInvalidInput, name, maxIDLen)
	}
	for i := range len(raw) {
		c := raw[i]
		// Restrict to printable non-whitespace ASCII so IDs cannot smuggle
		// control characters or prose.
		if c < 0x21 || c > 0x7e {
			return fmt.Errorf("%w: %s contains invalid characters", domain.ErrInvalidInput, name)
		}
	}
	return nil
}

func synthesizeAlert(req WakeRequest) (domain.AlertMessage, error) {
	if req.Phase != "" || req.Event != "" || req.StartedAt != 0 || req.UpdatedAt != 0 {
		return domain.AlertMessage{}, fmt.Errorf("%w: alert request must not set live_activity fields", domain.ErrInvalidInput)
	}
	platform := domain.PlatformIOS
	if req.Platform != "" {
		var err error
		platform, err = domain.ParsePlatform(req.Platform)
		if err != nil {
			return domain.AlertMessage{}, err
		}
	}
	env, err := domain.ParseEnvironment(req.Environment)
	if err != nil {
		return domain.AlertMessage{}, err
	}
	tok, err := domain.ParseDeviceTokenForPlatform(platform, req.Token)
	if err != nil {
		return domain.AlertMessage{}, err
	}
	if err := validateSafeID("branch_id", req.BranchID, true); err != nil {
		return domain.AlertMessage{}, err
	}
	if err := validateSafeID("run_id", req.RunID, false); err != nil {
		return domain.AlertMessage{}, err
	}
	kind := domain.NotificationKind(req.Kind)
	body, ok := alertWakeBody(kind)
	if !ok {
		return domain.AlertMessage{}, fmt.Errorf("%w: unsupported alert kind", domain.ErrInvalidInput)
	}
	return domain.AlertMessage{
		Platform:    platform,
		Environment: env,
		DeviceToken: tok,
		Title:       wakeTitle,
		Body:        body,
		BranchID:    kernel.BranchID(req.BranchID),
		RunID:       kernel.RunID(req.RunID),
		Kind:        kind,
	}, nil
}

func synthesizeLiveActivity(req WakeRequest, nowUnix int64) (domain.LiveActivityMessage, error) {
	if req.Kind != "" {
		return domain.LiveActivityMessage{}, fmt.Errorf("%w: live_activity request must not set alert kind", domain.ErrInvalidInput)
	}
	env, err := domain.ParseEnvironment(req.Environment)
	if err != nil {
		return domain.LiveActivityMessage{}, err
	}
	tok, err := domain.ParseDeviceToken(req.Token)
	if err != nil {
		return domain.LiveActivityMessage{}, err
	}
	if err := validateSafeID("branch_id", req.BranchID, true); err != nil {
		return domain.LiveActivityMessage{}, err
	}
	if err := validateSafeID("run_id", req.RunID, false); err != nil {
		return domain.LiveActivityMessage{}, err
	}
	phase := domain.LiveActivityPhase(req.Phase)
	statusText, ok := liveActivityWakeStatus(phase)
	if !ok {
		return domain.LiveActivityMessage{}, fmt.Errorf("%w: unsupported live_activity phase", domain.ErrInvalidInput)
	}
	if req.Event != "update" && req.Event != "end" {
		return domain.LiveActivityMessage{}, fmt.Errorf("%w: event must be update or end", domain.ErrInvalidInput)
	}
	if req.StartedAt < 0 || req.UpdatedAt < 0 {
		return domain.LiveActivityMessage{}, fmt.Errorf("%w: timestamps must be non-negative", domain.ErrInvalidInput)
	}
	startedAt := req.StartedAt
	if startedAt == 0 {
		startedAt = nowUnix
	}
	updatedAt := req.UpdatedAt
	if updatedAt == 0 {
		updatedAt = nowUnix
	}
	return domain.LiveActivityMessage{
		Environment:        env,
		ActivityToken:      tok,
		BranchID:           kernel.BranchID(req.BranchID),
		Title:              wakeTitle,
		Phase:              phase,
		StatusText:         statusText,
		StartedAt:          startedAt,
		UpdatedAt:          updatedAt,
		HasPendingQuestion: phase == domain.PhaseWaitingQuestion,
		Event:              req.Event,
		Timestamp:          nowUnix,
	}, nil
}

func alertWakeBody(kind domain.NotificationKind) (string, bool) {
	switch kind {
	case domain.KindRunSucceeded:
		return "任务已完成", true
	case domain.KindRunFailed:
		return "运行失败，点击查看详情", true
	case domain.KindQuestionPending:
		return "正在等待你的回复", true
	default:
		return "", false
	}
}

func liveActivityWakeStatus(phase domain.LiveActivityPhase) (string, bool) {
	switch phase {
	case domain.PhaseSucceeded:
		return "已完成", true
	case domain.PhaseFailed:
		return "运行失败", true
	case domain.PhaseWaitingQuestion:
		return "正在等待你的回复", true
	default:
		return "", false
	}
}
