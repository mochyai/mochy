// Package domain holds the push context's value types and notification rules.
package domain

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// KindDeliverName is the durable work kind name for push delivery.
const KindDeliverName = "push.deliver"

var (
	// ErrInvalidInput reports a malformed device or live-activity registration.
	ErrInvalidInput = errors.New("push: invalid input")
	// ErrNotFound reports a missing or unowned branch target.
	ErrNotFound = errors.New("push: not found")
	// ErrTokenInvalid reports an APNs token that APNs permanently rejected (410 / BadDeviceToken).
	ErrTokenInvalid = errors.New("push: device token invalid")
	// ErrRetryable reports a transient APNs failure (429 / 5xx / network error).
	ErrRetryable = errors.New("push: retryable delivery error")
)

// DeviceID identifies one client device within an owner's account.
type DeviceID string

// ParseDeviceID validates raw as 1..128 safe ASCII characters [A-Za-z0-9._-].
func ParseDeviceID(raw string) (DeviceID, error) {
	if len(raw) == 0 || len(raw) > 128 {
		return "", fmt.Errorf("%w: device_id must be 1..128 characters", ErrInvalidInput)
	}
	for i := range len(raw) {
		c := raw[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return "", fmt.Errorf("%w: device_id contains invalid characters", ErrInvalidInput)
		}
	}
	return DeviceID(raw), nil
}

// Platform names the push target platform.
type Platform string

const (
	PlatformIOS     Platform = "ios"
	PlatformAndroid Platform = "android"
)

// ParsePlatform validates raw as a supported push platform ("ios" or "android").
func ParsePlatform(raw string) (Platform, error) {
	switch Platform(strings.ToLower(strings.TrimSpace(raw))) {
	case PlatformIOS:
		return PlatformIOS, nil
	case PlatformAndroid:
		return PlatformAndroid, nil
	default:
		return "", fmt.Errorf("%w: unsupported platform", ErrInvalidInput)
	}
}

// Environment names the APNs environment for a token.
type Environment string

const (
	EnvSandbox    Environment = "sandbox"
	EnvProduction Environment = "production"
)

// ParseEnvironment validates raw as "sandbox" or "production".
func ParseEnvironment(raw string) (Environment, error) {
	switch Environment(strings.ToLower(strings.TrimSpace(raw))) {
	case EnvSandbox:
		return EnvSandbox, nil
	case EnvProduction:
		return EnvProduction, nil
	default:
		return "", fmt.Errorf("%w: environment must be sandbox or production", ErrInvalidInput)
	}
}

// DeviceToken is a validated platform push token (lowercase hex for iOS APNs
// and ActivityKit; case-preserved ASCII token for Android).
type DeviceToken string

// ParseDeviceToken validates raw as a hex-encoded APNs token (32..256 hex digits)
// and normalizes it to lowercase.
func ParseDeviceToken(raw string) (DeviceToken, error) {
	s := strings.TrimSpace(raw)
	if len(s) < 32 || len(s) > 256 || len(s)%2 != 0 {
		return "", fmt.Errorf("%w: token must be 32..256 hex characters", ErrInvalidInput)
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", fmt.Errorf("%w: token must be hex encoded", ErrInvalidInput)
	}
	return DeviceToken(strings.ToLower(s)), nil
}

// ParseDeviceTokenForPlatform validates raw according to platform's push token
// syntax. iOS tokens delegate to ParseDeviceToken (32..256 lowercase hex
// digits); Android tokens must be 32..512 case-sensitive ASCII characters in
// [A-Za-z0-9._:-] with exact case preserved.
func ParseDeviceTokenForPlatform(platform Platform, raw string) (DeviceToken, error) {
	switch platform {
	case PlatformIOS:
		return ParseDeviceToken(raw)
	case PlatformAndroid:
		return parseAndroidDeviceToken(raw)
	default:
		return "", fmt.Errorf("%w: unsupported platform", ErrInvalidInput)
	}
}

func parseAndroidDeviceToken(raw string) (DeviceToken, error) {
	s := strings.TrimSpace(raw)
	if len(s) < 32 || len(s) > 512 {
		return "", fmt.Errorf("%w: android token must be 32..512 characters", ErrInvalidInput)
	}
	for i := range len(s) {
		c := s[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == ':' || c == '-'
		if !ok {
			return "", fmt.Errorf("%w: android token contains invalid characters", ErrInvalidInput)
		}
	}
	return DeviceToken(s), nil
}

// DeviceRegistration stores one registered device push token for an owner.
type DeviceRegistration struct {
	Owner       kernel.OwnerID
	DeviceID    DeviceID
	Platform    Platform
	Environment Environment
	DeviceToken DeviceToken
	SessionID   string
	UpdatedAt   time.Time
}

// BranchActivityRegistration stores an ActivityKit live-activity update token
// for one (owner, branch, device) triple.
type BranchActivityRegistration struct {
	Owner         kernel.OwnerID
	Branch        kernel.BranchID
	DeviceID      DeviceID
	Environment   Environment
	ActivityToken DeviceToken
	SessionID     string
	UpdatedAt     time.Time
}

// NotificationKind classifies a push notification trigger.
type NotificationKind string

const (
	KindRunSucceeded    NotificationKind = "run_succeeded"
	KindRunFailed       NotificationKind = "run_failed"
	KindQuestionPending NotificationKind = "question_pending"
)

// RunOutcome is the terminal outcome of a run mapped for push notification rules.
type RunOutcome string

const (
	OutcomeSucceeded   RunOutcome = "succeeded"
	OutcomeFailed      RunOutcome = "failed"
	OutcomeCancelled   RunOutcome = "cancelled"
	OutcomeInterrupted RunOutcome = "interrupted"
)

// ShouldNotifyRun reports whether a completed run triggers a push notification.
// Only top-level non-subagent runs ending in succeeded or failed notify;
// cancelled, interrupted, and subagent runs never notify.
func ShouldNotifyRun(isSubagent bool, status RunOutcome) (NotificationKind, bool) {
	if isSubagent {
		return "", false
	}
	switch status {
	case OutcomeSucceeded:
		return KindRunSucceeded, true
	case OutcomeFailed:
		return KindRunFailed, true
	default:
		return "", false
	}
}

// AlertMessage is a standard user-visible device alert notification.
type AlertMessage struct {
	Platform    Platform
	Environment Environment
	DeviceToken DeviceToken
	Title       string
	Body        string
	BranchID    kernel.BranchID
	RunID       kernel.RunID
	Kind        NotificationKind
}

// LiveActivityPhase matches MochyRunActivityState.phase in MochyCore on iOS.
type LiveActivityPhase string

const (
	PhaseWaitingQuestion LiveActivityPhase = "waitingQuestion"
	PhaseSucceeded       LiveActivityPhase = "succeeded"
	PhaseFailed          LiveActivityPhase = "failed"
)

// LiveActivityMessage is an APNs live-activity update or end push.
type LiveActivityMessage struct {
	Environment        Environment
	ActivityToken      DeviceToken
	BranchID           kernel.BranchID
	Title              string
	Phase              LiveActivityPhase
	StatusText         string
	StartedAt          int64
	UpdatedAt          int64
	HasPendingQuestion bool
	Event              string // "update" or "end"
	Timestamp          int64
}
