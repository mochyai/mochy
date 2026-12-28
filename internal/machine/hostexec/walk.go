//go:build darwin || linux || windows

package hostexec

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

// WalkReq walks a directory tree on this host in deterministic name-sorted
// depth-first order without following symlinks. MatchRegex (empty = all) is
// compiled as Go RE2 against slash-separated relative paths.
type WalkReq struct {
	World            World    `json:"world"`
	Path             string   `json:"path"`
	MatchRegex       []string `json:"match_regex,omitempty"`
	HashUpTo         int64    `json:"hash_up_to,omitempty"`
	MaxMatches       int      `json:"max_matches,omitempty"`
	MaxBytes         int64    `json:"max_bytes,omitempty"`
	FailOnUnreadable bool     `json:"fail_on_unreadable,omitempty"`
}

type WalkEntry struct {
	Rel     string `json:"rel"`
	Size    int64  `json:"size"`
	ModUnix int64  `json:"mod_ns"`
	SHA256  []byte `json:"sha256,omitempty"`
}

type WalkRes struct {
	Entries   []WalkEntry `json:"entries,omitempty"`
	Truncated bool        `json:"truncated,omitempty"`
}

const (
	// maxWalkReplyBytes bounds the estimated serialized listing size so a
	// huge walk stops with Truncated=true well below the 64 MiB frame cap.
	maxWalkReplyBytes = 8 << 20
	// walkDeadlineMargin reserves time before the wire call deadline to
	// serialize and flush partial results cleanly instead of timing out.
	walkDeadlineMargin = 2 * time.Second
)

type walkSoftCtxKey struct{}

func withWalkSoftCtx(ctx, softCtx context.Context) context.Context {
	return context.WithValue(ctx, walkSoftCtxKey{}, softCtx)
}

func walkSoftCtx(ctx context.Context) context.Context {
	if s, ok := ctx.Value(walkSoftCtxKey{}).(context.Context); ok {
		return s
	}
	return nil
}

func (e *Executor) walk(ctx context.Context, r WalkReq) (WalkRes, error) {
	if err := ctx.Err(); err != nil {
		return WalkRes{}, err
	}
	if _, err := execenv.CompileWalkRegex(r.MatchRegex); err != nil {
		return WalkRes{}, refuse(CodeInvalid, "%v", err)
	}
	_, full, err := e.target(r.World, r.Path)
	if err != nil {
		return WalkRes{}, err
	}
	defer e.managedRoot.RLockIfOverlapping(full)()
	st, err := os.Stat(full)
	if err != nil {
		return WalkRes{}, fsErr(err)
	}
	if !st.IsDir() {
		return WalkRes{}, refuse(CodeInvalid, "%s is not a directory", r.Path)
	}
	maxBytes := r.MaxBytes
	if maxBytes <= 0 || maxBytes > maxWalkReplyBytes {
		maxBytes = maxWalkReplyBytes
	}
	res, err := execenv.WalkHost(ctx, walkSoftCtx(ctx), full, execenv.WalkSpec{
		MatchRegex:       r.MatchRegex,
		HashUpTo:         r.HashUpTo,
		MaxMatches:       r.MaxMatches,
		MaxBytes:         maxBytes,
		FailOnUnreadable: r.FailOnUnreadable,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return WalkRes{}, err
		}
		return WalkRes{}, fsErr(err)
	}
	entries := make([]WalkEntry, len(res.Entries))
	for i, ent := range res.Entries {
		entries[i] = WalkEntry{
			Rel:     ent.Rel,
			Size:    ent.Size,
			ModUnix: ent.ModTime.UnixNano(),
			SHA256:  ent.SHA256,
		}
	}
	return WalkRes{Entries: entries, Truncated: res.Truncated}, nil
}
