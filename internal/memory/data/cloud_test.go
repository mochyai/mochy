package data_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"testing"

	convdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/toolrt"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

var migrations = []store.Migrations{convdata.Migrations(), memorydata.Migrations(), workdata.Migrations()}

func runMatrix(t *testing.T, fn func(t *testing.T, db store.DB), opts ...matrix.Option) {
	matrix.Run(t, migrations, fn, opts...)
}

// cloud is an in-memory app.FileTree with the files' token rule: a token is
// the content's hash plus a write counter, "" is absent.
type cloud struct {
	mu      sync.Mutex
	files   map[string][]byte
	tokens  map[string]string
	n       int
	fail    func(op, p string) error
	written []string
}

func newCloud() *cloud { return &cloud{files: map[string][]byte{}, tokens: map[string]string{}} }

// clouds implements app.FileTree over one cloud per owner, as the files
// service keeps each owner's space apart: a call for an owner reaches only
// that owner's files.
type clouds struct {
	mu     sync.Mutex
	owners map[kernel.OwnerID]*cloud
	db     store.DB
	bind   app.Binder
}

func newClouds() *clouds { return &clouds{owners: map[kernel.OwnerID]*cloud{}} }

func (c *clouds) attach(db store.DB, bind app.Binder) {
	c.mu.Lock()
	c.db, c.bind = db, bind
	c.mu.Unlock()
}

func (c *clouds) of(o kernel.OwnerID) *cloud {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.owners[o] == nil {
		c.owners[o] = newCloud()
	}
	return c.owners[o]
}

func (c *clouds) Root() app.RootSpec {
	return app.RootSpec{
		DisplayRoot: "space:/" + domain.CloudRoot,
		Space:       toolrt.PathSpaceCloud,
		Prefix:      domain.CloudRoot,
		FoldCase:    false,
	}
}

func (c *clouds) EnsureRoot(ctx context.Context, o kernel.OwnerID) error {
	return c.of(o).EnsureRoot(ctx, o)
}

func (c *clouds) List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error) {
	return c.of(o).List(ctx, o)
}

func (c *clouds) Read(ctx context.Context, o kernel.OwnerID, p string) ([]byte, string, error) {
	return c.of(o).Read(ctx, o, p)
}

func (c *clouds) ReadMeta(ctx context.Context, o kernel.OwnerID, p string) (app.ReadResult, error) {
	return c.of(o).ReadMeta(ctx, o, p)
}

func (c *clouds) ReadForEpoch(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, readFn func(context.Context, app.EpochReader) error) error {
	check := func() error {
		if c.db == nil || c.bind == nil {
			return nil
		}
		return c.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			v2 := memorydata.NewV2ReadStore(sn, c.db.Engine())
			sw, err := v2.GetResetSweep(o, scopeID, "")
			if err != nil {
				return err
			}
			if sw.Active {
				return app.ErrConflict
			}
			ep, err := v2.GetResetEpoch(o, scopeID)
			if err != nil {
				return err
			}
			if ep != expectedEpoch {
				return domain.ErrEpochMismatch
			}
			return nil
		})
	}
	if err := check(); err != nil {
		return err
	}
	if err := readFn(ctx, c); err != nil {
		return err
	}
	return check()
}

func (c *clouds) Write(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string, fence app.WriteFence) (string, error) {
	if c.db != nil && c.bind != nil {
		var tok string
		err := c.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			v2 := c.bind(tx).V2
			if err := v2.LockScope(o, fence.ScopeID); err != nil {
				return err
			}
			sw, err := v2.GetResetSweep(o, fence.ScopeID, "")
			if err != nil {
				return err
			}
			if sw.Active {
				return app.ErrConflict
			}
			ep, err := v2.GetResetEpoch(o, fence.ScopeID)
			if err != nil {
				return err
			}
			if ep != fence.ExpectedEpoch {
				return domain.ErrEpochMismatch
			}
			var werr error
			tok, werr = c.of(o).writeTok(p, data, expected)
			return werr
		})
		return tok, err
	}
	return c.of(o).writeTok(p, data, expected)
}

func (c *clouds) Delete(ctx context.Context, o kernel.OwnerID, p string, expected string, fence app.WriteFence) error {
	if c.db != nil && c.bind != nil {
		return c.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			v2 := c.bind(tx).V2
			if err := v2.LockScope(o, fence.ScopeID); err != nil {
				return err
			}
			sw, err := v2.GetResetSweep(o, fence.ScopeID, "")
			if err != nil {
				return err
			}
			if sw.Active {
				return app.ErrConflict
			}
			ep, err := v2.GetResetEpoch(o, fence.ScopeID)
			if err != nil {
				return err
			}
			if ep != fence.ExpectedEpoch {
				return domain.ErrEpochMismatch
			}
			return c.of(o).Delete(ctx, o, p, expected, fence)
		})
	}
	return c.of(o).Delete(ctx, o, p, expected, fence)
}

func (c *clouds) PublishSummary(ctx context.Context, req app.SummaryPublishReq) (string, error) {
	cl := c.of(req.Owner)
	if err := cl.check("prepare", req.RelPath); err != nil {
		return "", err
	}
	var newTok string
	apply := func(txCtx context.Context, tx store.Tx) error {
		if req.PreCheck != nil {
			if err := req.PreCheck(txCtx, tx); err != nil {
				return err
			}
		}
		tok, err := cl.writeTok(req.RelPath, []byte(req.NewText), req.FileExpected)
		if err != nil {
			return err
		}
		newTok = tok
		if req.CommitBaseline != nil {
			return req.CommitBaseline(txCtx, tx, newTok)
		}
		return nil
	}
	if c.db == nil || c.bind == nil {
		tok, err := cl.writeTok(req.RelPath, []byte(req.NewText), req.FileExpected)
		return tok, err
	}
	err := c.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		v2 := c.bind(tx).V2
		if err := v2.LockScope(req.Owner, req.ScopeID); err != nil {
			return err
		}
		sw, err := v2.GetResetSweep(req.Owner, req.ScopeID, "")
		if err != nil {
			return err
		}
		if sw.Active {
			return app.ErrConflict
		}
		st, _, err := v2.GetState(req.Owner, req.ScopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != req.ExpectedEpoch {
			return domain.ErrEpochMismatch
		}
		if st.LastTokens[req.RelPath] != req.ObservedBase {
			return app.ErrConflict
		}
		return apply(txCtx, tx)
	})
	return newTok, err
}

func (c *clouds) RemoveSectionSummary(ctx context.Context, req app.SummaryRemoveReq) error {
	if c.db == nil || c.bind == nil {
		return c.of(req.Owner).Delete(ctx, req.Owner, req.RelPath, req.ExpectedFile, app.WriteFence{})
	}
	return c.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		v2 := c.bind(tx).V2
		if err := v2.LockScope(req.Owner, req.ScopeID); err != nil {
			return err
		}
		sw, err := v2.GetResetSweep(req.Owner, req.ScopeID, "")
		if err != nil {
			return err
		}
		if sw.Active {
			return app.ErrConflict
		}
		st, _, err := v2.GetState(req.Owner, req.ScopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != req.ExpectedEpoch {
			return domain.ErrEpochMismatch
		}
		if st.LastTokens[req.RelPath] != req.ObservedBase {
			return app.ErrConflict
		}
		if req.FileExists {
			if derr := c.of(req.Owner).Delete(ctx, req.Owner, req.RelPath, req.ExpectedFile, app.WriteFence{}); derr != nil && !errors.Is(derr, fs.ErrNotExist) {
				return derr
			}
		}
		if err := v2.DeleteSummaryPublishMeta(req.Owner, req.ScopeID, req.RelPath); err != nil {
			return err
		}
		return v2.SaveSummaryState(req.Owner, req.ScopeID, req.ExpectedEpoch, domain.UpdateSingleSummaryBaseline(st, req.RelPath, "", "", true))
	})
}

func (c *clouds) RecoverPendingSummary(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, expectedEpoch int64, p domain.PendingSummaryPublish, _ domain.SummaryPublishMeta, _ bool) (app.SummaryRecoveryOutcome, error) {
	if p.ResetEpoch != expectedEpoch {
		return app.SummaryRecoveryNone, nil
	}
	_, curTok, err := c.Read(ctx, o, relPath)
	curExists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return app.SummaryRecoveryNone, err
	}
	if curExists && curTok == p.TargetToken {
		if err := c.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			v2 := c.bind(tx).V2
			if err := v2.LockScope(o, scopeID); err != nil {
				return err
			}
			st, _, gerr := v2.GetState(o, scopeID)
			if gerr != nil {
				return gerr
			}
			if st.ResetEpoch != expectedEpoch {
				return domain.ErrEpochMismatch
			}
			if cur, ok := st.PendingPublish[relPath]; !ok || cur != p {
				return app.ErrConflict
			}
			return v2.SaveSummaryState(o, scopeID, expectedEpoch, domain.UpdateSingleSummaryBaseline(st, relPath, p.TargetToken, p.TargetText, false))
		}); err != nil {
			return app.SummaryRecoveryNone, err
		}
		return app.SummaryRecoveryCommitted, nil
	}
	if (!curExists && p.FileExpected == "") || (curExists && curTok == p.FileExpected) {
		if err := c.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			v2 := c.bind(tx).V2
			if err := v2.LockScope(o, scopeID); err != nil {
				return err
			}
			st, _, gerr := v2.GetState(o, scopeID)
			if gerr != nil {
				return gerr
			}
			if st.ResetEpoch != expectedEpoch {
				return domain.ErrEpochMismatch
			}
			if cur, ok := st.PendingPublish[relPath]; !ok || cur != p {
				return app.ErrConflict
			}
			tok, werr := c.of(o).writeTok(relPath, []byte(p.TargetText), p.FileExpected)
			if werr != nil {
				return werr
			}
			return v2.SaveSummaryState(o, scopeID, expectedEpoch, domain.UpdateSingleSummaryBaseline(st, relPath, tok, p.TargetText, false))
		}); err != nil {
			return app.SummaryRecoveryNone, err
		}
		return app.SummaryRecoveryCommitted, nil
	}
	return app.SummaryRecoveryHandedToAdmin, nil
}

func (c *clouds) BeginReset(ctx context.Context, o kernel.OwnerID, scopeID string, commitInTx func(context.Context, store.Tx, string, []domain.ResetVictim) (int64, bool, error)) error {
	return c.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		v2 := c.bind(tx).V2
		if err := v2.LockScope(o, scopeID); err != nil {
			return err
		}
		listed, err := c.of(o).List(txCtx, o)
		if err != nil {
			return err
		}
		victims := make([]domain.ResetVictim, 0, len(listed))
		for p, lf := range listed {
			victims = append(victims, domain.ResetVictim{RelPath: p, FileID: lf.FileID, Token: lf.Token})
		}
		_, _, err = commitInTx(txCtx, tx, "", victims)
		return err
	})
}

func (c *clouds) ReconcileResetVictim(ctx context.Context, lease *kernel.LeaseRef, o kernel.OwnerID, scopeID string, expectedEpoch int64, v domain.ResetVictim, settleInTx func(store.Tx) (bool, error)) error {
	var txOpts []store.TxOption
	if lease != nil && lease.Key != "" {
		txOpts = append(txOpts, store.Fenced(*lease))
	}
	return c.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		v2 := c.bind(tx).V2
		if err := v2.LockScope(o, scopeID); err != nil {
			return err
		}
		sw, err := v2.GetResetSweep(o, scopeID, "")
		if err != nil {
			return err
		}
		if !sw.Active || sw.ResetEpoch != expectedEpoch {
			return nil
		}
		cl := c.of(o)
		if err := cl.check("delete", v.RelPath); err != nil {
			return err
		}
		cl.mu.Lock()
		if cl.tokens[v.RelPath] == v.Token {
			delete(cl.files, v.RelPath)
			delete(cl.tokens, v.RelPath)
		}
		cl.mu.Unlock()
		_, err = settleInTx(tx)
		return err
	}, txOpts...)
}

func (c *clouds) WithDispatchBarrier(ctx context.Context, fn func(context.Context, app.EpochReader) error) error {
	return fn(ctx, c)
}

func (c *cloud) check(op, p string) error {
	if c.fail != nil {
		return c.fail(op, p)
	}
	return nil
}

func (c *cloud) Root() app.RootSpec {
	return app.RootSpec{DisplayRoot: "space:/" + domain.CloudRoot, Space: toolrt.PathSpaceCloud, Prefix: domain.CloudRoot}
}

func (c *cloud) List(context.Context, kernel.OwnerID) (map[string]domain.ListedFile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.check("list", ""); err != nil {
		return nil, err
	}
	out := make(map[string]domain.ListedFile, len(c.tokens))
	for p, tok := range c.tokens {
		out[p] = domain.ListedFile{Token: tok}
	}
	return out, nil
}

func (c *cloud) Read(_ context.Context, _ kernel.OwnerID, p string) ([]byte, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.check("read", p); err != nil {
		return nil, "", err
	}
	b, ok := c.files[p]
	if !ok {
		return nil, "", fs.ErrNotExist
	}
	return b, c.tokens[p], nil
}

func (c *cloud) EnsureRoot(ctx context.Context, _ kernel.OwnerID) error {
	return ctx.Err()
}

func (c *cloud) ReadMeta(ctx context.Context, o kernel.OwnerID, p string) (app.ReadResult, error) {
	b, tok, err := c.Read(ctx, o, p)
	if err != nil {
		return app.ReadResult{}, err
	}
	return app.ReadResult{Data: b, Token: tok}, nil
}

func (c *cloud) ReadForEpoch(ctx context.Context, _ kernel.OwnerID, _ string, _ int64, fn func(context.Context, app.EpochReader) error) error {
	return fn(ctx, c)
}

func (c *cloud) writeTok(p string, data []byte, expected string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.check("write", p); err != nil {
		return "", err
	}
	if c.tokens[p] != expected {
		return "", app.ErrConflict
	}
	tok := c.put(p, data)
	c.written = append(c.written, p)
	return tok, nil
}

func (c *cloud) Write(_ context.Context, _ kernel.OwnerID, p string, data []byte, expected string, _ app.WriteFence) (string, error) {
	return c.writeTok(p, data, expected)
}

func (c *cloud) put(p string, data []byte) string {
	c.n++
	sum := sha256.Sum256(data)
	tok := fmt.Sprintf("%s-%d", hex.EncodeToString(sum[:4]), c.n)
	c.files[p], c.tokens[p] = append([]byte(nil), data...), tok
	return tok
}

func (c *cloud) Delete(_ context.Context, _ kernel.OwnerID, p string, expected string, _ app.WriteFence) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.check("delete", p); err != nil {
		return err
	}
	if _, ok := c.files[p]; !ok {
		return fs.ErrNotExist
	}
	if c.tokens[p] != expected {
		return app.ErrConflict
	}
	delete(c.files, p)
	delete(c.tokens, p)
	return nil
}

func (c *cloud) PublishSummary(ctx context.Context, req app.SummaryPublishReq) (string, error) {
	return c.Write(ctx, req.Owner, req.RelPath, []byte(req.NewText), req.FileExpected, app.WriteFence{})
}

func (c *cloud) RemoveSectionSummary(ctx context.Context, req app.SummaryRemoveReq) error {
	return c.Delete(ctx, req.Owner, req.RelPath, req.ExpectedFile, app.WriteFence{})
}

func (c *cloud) RecoverPendingSummary(context.Context, kernel.OwnerID, string, string, int64, domain.PendingSummaryPublish, domain.SummaryPublishMeta, bool) (app.SummaryRecoveryOutcome, error) {
	return app.SummaryRecoveryNone, nil
}

func (c *cloud) BeginReset(context.Context, kernel.OwnerID, string, func(context.Context, store.Tx, string, []domain.ResetVictim) (int64, bool, error)) error {
	return nil
}

func (c *cloud) ReconcileResetVictim(context.Context, *kernel.LeaseRef, kernel.OwnerID, string, int64, domain.ResetVictim, func(store.Tx) (bool, error)) error {
	return nil
}

func (c *cloud) WithDispatchBarrier(ctx context.Context, fn func(context.Context, app.EpochReader) error) error {
	return fn(ctx, c)
}

// sources is app.Sources over branches the test writes. A session written
// through session() belongs to its owner; asking for it as another owner is
// a crossing the service must never make, counted in crossed. Recent lists
// only the asking owner's sessions.
