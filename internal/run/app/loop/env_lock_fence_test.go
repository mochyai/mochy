package loop_test

import (
	"context"
	"errors"
	"testing"

	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/toolrt"
)

func TestEnvLockPathPolicyLiveFencing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	migs := []store.Migrations{environmentdata.Migrations()}
	db, err := sqlite.Open(ctx, matrix.Storage(t, store.EngineSQLite, migs), migs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})

	repos := environmentdata.New(db)
	binder := environmentdata.Binder(db)
	bEnv := envdomain.NewBranchEnv("b-fence", "o-1", "t-1")
	ver, err := repos.Branches.Save(ctx, bEnv, 0)
	if err != nil {
		t.Fatal(err)
	}

	policy := loop.EnvLockPathPolicy("b-fence", repos.Branches, binder, false)
	if policy == nil {
		t.Fatal("EnvLockPathPolicy returned nil")
	}

	// 1. Unlocked: cloud read, ValidateWrite, and transactional Commit all succeed.
	if err := policy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "Documents/notes.md"); err != nil {
		t.Fatalf("unlocked cloud read = %v", err)
	}
	if _, err := policy.ValidateWrite(ctx, toolrt.WriteValidation{Space: toolrt.PathSpaceCloud, Target: "Documents/notes.md"}); err != nil {
		t.Fatalf("unlocked ValidateWrite = %v", err)
	}
	err = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return policy.Commit(ctx, tx, toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: "Documents/notes.md"}, nil)
	})
	if err != nil {
		t.Fatalf("unlocked Commit = %v", err)
	}

	// 2. Flip env_locked=true live: cloud read STILL succeeds, but ValidateWrite AND Commit fail closed.
	bEnv.SetEnvLocked(true)
	ver, err = repos.Branches.Save(ctx, bEnv, ver)
	if err != nil {
		t.Fatal(err)
	}
	if err := policy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "Documents/notes.md"); err != nil {
		t.Fatalf("locked cloud read = %v, want allowed", err)
	}
	if _, err := policy.ValidateWrite(ctx, toolrt.WriteValidation{Space: toolrt.PathSpaceCloud, Target: "Documents/notes.md"}); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("locked ValidateWrite = %v, want ErrPathDenied", err)
	}
	err = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return policy.Commit(ctx, tx, toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: "Documents/notes.md"}, nil)
	})
	if !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("locked Commit = %v, want ErrPathDenied", err)
	}
	// World writes remain allowed while locked.
	if _, err := policy.ValidateWrite(ctx, toolrt.WriteValidation{Space: toolrt.PathSpaceWorld, Target: "/workspace/a.go"}); err != nil {
		t.Fatalf("locked world ValidateWrite = %v", err)
	}

	// 3. Unlock live: cloud ValidateWrite and Commit succeed again immediately.
	bEnv.SetEnvLocked(false)
	if _, err := repos.Branches.Save(ctx, bEnv, ver); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.ValidateWrite(ctx, toolrt.WriteValidation{Space: toolrt.PathSpaceCloud, Target: "Documents/notes.md"}); err != nil {
		t.Fatalf("re-unlocked ValidateWrite = %v", err)
	}
	err = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return policy.Commit(ctx, tx, toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: "Documents/notes.md"}, nil)
	})
	if err != nil {
		t.Fatalf("re-unlocked Commit = %v", err)
	}
}
