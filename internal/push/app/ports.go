// Package app holds the push context's use cases and outbound ports.
package app

import (
	"context"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/push/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Store persists device push tokens and branch live-activity tokens.
type Store interface {
	UpsertDevice(ctx context.Context, reg domain.DeviceRegistration) error
	DeleteDevice(ctx context.Context, owner kernel.OwnerID, deviceID domain.DeviceID) error
	DeleteDeviceIfToken(ctx context.Context, owner kernel.OwnerID, deviceID domain.DeviceID, token domain.DeviceToken) error
	DeleteBySession(ctx context.Context, sessionID string) error
	ListByOwner(ctx context.Context, owner kernel.OwnerID) ([]domain.DeviceRegistration, error)
	UpsertBranchActivity(ctx context.Context, reg domain.BranchActivityRegistration) error
	ListBranchActivities(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID) ([]domain.BranchActivityRegistration, error)
	DeleteBranchActivity(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, deviceID domain.DeviceID, token domain.DeviceToken) error
	HasTargetsIn(ctx context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID) (bool, error)
}

// Sender delivers alert and live-activity notifications to an external push
// transport (APNs).
type Sender interface {
	SendAlert(ctx context.Context, msg domain.AlertMessage) error
	SendLiveActivity(ctx context.Context, msg domain.LiveActivityMessage) error
}
