// Package app holds the monitor use cases and the ports they call.
package app

import (
	"context"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
)

// Reads are the monitors table's reads, on a read snapshot or in a Tx. A
// missing row, or one outside the caller's reach, is store.ErrNotFound. A
// row is deleted only once it is closed and ended a day ago (PurgeEnded).
type Reads interface {
	// ByExec is the monitor the tool call exec created.
	ByExec(exec kernel.ExecID) (domain.Monitor, error)
	Get(id domain.ID) (domain.Monitor, error)
	// List is r's active monitors, oldest first, then at most endedMax of
	// those that ended at or after endedSince, newest first.
	List(r domain.Reach, endedSince time.Time, endedMax int) ([]domain.Monitor, error)
	// CountActive counts the active monitors of one user conversation.
	CountActive(owner kernel.OwnerID, rootTree kernel.TreeID) (int, error)
}

// Repo is the monitors table bound to one Tx: its reads and its writes.
type Repo interface {
	Reads
	// Insert writes m. A monitor of the same create_exec already there is
	// an error: the caller looks the call up first, under its
	// conversation's lock. m's times are UTC whole milliseconds, as
	// domain.Admit makes them, so a read returns the row as given.
	Insert(m domain.Monitor) error
	// Advance commits one tick or one stream delivery: m's progress
	// columns (next_at, last_tick_at, the end, the counters, last_*
	// columns and stream_offset), only while the row is active and its
	// next_at and stream_offset are still from's. false: nothing was
	// written, because a stop, or an earlier commit of the same tick or
	// from the same cursor, came first. On PG the update takes the row
	// lock a stop also takes.
	Advance(m, from domain.Monitor) (bool, error)
	// Stop ends the monitor id within r as cancelled at now if it is
	// active. It returns the row as it is after, and whether this call
	// ended it.
	Stop(id domain.ID, r domain.Reach, now time.Time) (domain.Monitor, bool, error)
	// End ends the monitor id with reason at now if it is active. It
	// returns the row as it is after, and whether this call ended it.
	End(id domain.ID, reason domain.EndReason, now time.Time) (domain.Monitor, bool, error)
	// MarkClosed records that the monitor id's work item has ended and
	// its processes were let go: nothing reads the row or releases from
	// it any more.
	MarkClosed(id domain.ID) error
	// PurgeEnded deletes up to limit closed monitors that ended before
	// before, and returns how many it deleted.
	PurgeEnded(before time.Time, limit int) (int, error)
	// BackfillWorldID fills world_id and/or world_incarnation on an active
	// monitor when currently empty; already-populated or ended rows are
	// untouched and report updated=false.
	BackfillWorldID(id domain.ID, worldID, containerHandle string) (bool, error)
}

// Binder returns the Repo bound to tx; monitor/data's Bind is one.
type Binder func(tx store.Tx) Repo

// ReadBinder returns the Reads of one read snapshot, which takes no write
// lock; monitor/data's ReadBind is one.
type ReadBinder func(h store.Snapshot) Reads

// Targets opens the world a monitor's check command was pinned to, again,
// for the monitor's branch; environment's ResolveWorld is one. A target
// that can never run again is envapp.ErrTargetGone; an offline machine is
// an error matching execenv.ErrOffline.
type Targets interface {
	OpenTarget(ctx context.Context, b kernel.BranchID, t envapp.CallTarget) (execenv.World, error)
}

// Roots finds the user's conversation a branch runs under: the branch and
// tree themselves, or the top of a sub-agent's chain; run's Runs is one.
type Roots interface {
	Root(ctx context.Context, b kernel.BranchID, tree kernel.TreeID) (kernel.BranchID, kernel.TreeID, error)
}

// Notifier puts a notice in a branch's inbox and wakes the branch, in the
// Tx of l, by the rules every queued notice follows; run's Stores is one.
type Notifier interface {
	NotifyIn(ctx context.Context, l *actapp.Listing, n runapp.BranchNotice) error
}

// Zones reads the user's time zone, an IANA name, "" when the user has
// none; identity's Profiles is one.
type Zones interface {
	TimeZone(ctx context.Context, owner kernel.OwnerID) (string, error)
}
