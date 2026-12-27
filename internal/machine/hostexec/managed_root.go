//go:build darwin || linux || windows

package hostexec

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/mochyai/mochy/internal/machine/app/localroot"
)

type callIDCtxKey struct{}

func withCallID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, callIDCtxKey{}, id)
}

func callIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(callIDCtxKey{}).(string)
	return id
}

// BindCall forwards an RPC CallID->PermitID binding to the Executor's
// ManagedRoot when configured.
func (e *Executor) BindCall(callID string, id localroot.PermitID) {
	if e != nil && e.managedRoot != nil {
		e.managedRoot.BindCall(callID, id)
	}
}

func (e *Executor) writeManaged(ctx context.Context, full string, r FSWriteReq) (string, bool, error) {
	rel, inside, overlaps := e.managedRoot.MatchesHostPath(full)
	if !overlaps {
		return "", false, nil
	}
	if !inside {
		return "", true, refuse(CodeDenied, "cannot write managed directory root or ancestor")
	}
	e.fmu.Lock()
	defer e.fmu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", true, err
	}
	err := e.managedRoot.WritePermitted(ctx, callIDFromContext(ctx), rel, r.Data, func(rt *os.Root, cleanRel string) (bool, error) {
		return r.Guard.Kind == GuardAbsent, checkGuardInRoot(rt, cleanRel, r.Guard)
	})
	if err != nil {
		return "", true, mapManagedErr(err)
	}
	return versionOf(r.Data), true, nil
}

func (e *Executor) removeManaged(ctx context.Context, full string, r FSRemoveReq) (bool, error) {
	rel, inside, overlaps := e.managedRoot.MatchesHostPath(full)
	if !overlaps {
		return false, nil
	}
	if !inside {
		return true, refuse(CodeDenied, "cannot remove managed directory root or ancestor")
	}
	e.fmu.Lock()
	defer e.fmu.Unlock()
	if err := ctx.Err(); err != nil {
		return true, err
	}
	err := e.managedRoot.RemovePermitted(ctx, callIDFromContext(ctx), rel, func(rt *os.Root, cleanRel string) error {
		fi, err := rt.Lstat(cleanRel)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && r.Guard.Kind == GuardVersion {
				return refuse(CodeConflict, "version changed")
			}
			return fsErr(err)
		}
		if fi.IsDir() {
			return refuse(CodeDenied, "removing directories inside managed root is not permitted")
		}
		return checkGuardInRoot(rt, cleanRel, r.Guard)
	})
	if err != nil {
		return true, mapManagedErr(err)
	}
	return true, nil
}

func checkGuardInRoot(rt *os.Root, rel string, g Guard) error {
	if g.Kind == GuardAny {
		return nil
	}
	cur, exists, err := currentInRoot(rt, rel)
	if err != nil {
		return err
	}
	switch g.Kind {
	case GuardAbsent:
		if exists {
			return refuse(CodeConflict, "file exists")
		}
	case GuardVersion:
		if !exists || cur != g.Version {
			return refuse(CodeConflict, "version changed")
		}
	default:
		return refuse(CodeInvalid, "guard %q", g.Kind)
	}
	return nil
}

func currentInRoot(rt *os.Root, rel string) (string, bool, error) {
	f, err := localroot.OpenFileNoFollow(rt, rel, os.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fsErr(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if !fi.Mode().IsRegular() {
		return "", false, refuse(CodeInvalid, "%s is not a regular file", rel)
	}
	if fi.Size() > contentHashMax {
		return metaVersion(fi), true, nil
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", false, err
	}
	return versionOf(data), true, nil
}

func mapManagedErr(err error) error {
	var re *Error
	if errors.As(err, &re) {
		return re
	}
	switch {
	case errors.Is(err, localroot.ErrPermitDenied):
		return refuse(CodeDenied, "%v", err)
	case errors.Is(err, localroot.ErrConflict), errors.Is(err, localroot.ErrResetBusy):
		return refuse(CodeConflict, "%v", err)
	case errors.Is(err, localroot.ErrInvalidPath):
		return refuse(CodeInvalid, "%v", err)
	case errors.Is(err, fs.ErrNotExist):
		return fsErr(err)
	default:
		return err
	}
}
