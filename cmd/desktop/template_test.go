//go:build darwin || linux || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/sqlite"
)

var (
	desktopTmplOnce sync.Once
	desktopTmplDir  string
	desktopTmplErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if desktopTmplDir != "" {
		if err := os.RemoveAll(desktopTmplDir); err != nil {
			fmt.Fprintf(os.Stderr, "desktop test: remove sqlite template: %v\n", err)
			code = max(code, 1)
		}
	}
	os.Exit(code)
}

func buildDesktopTemplate() (string, error) {
	dir, err := os.MkdirTemp("", "mochy-desktop-tmpl-")
	if err != nil {
		return "", err
	}
	ctx := context.Background()
	db, err := sqlite.Open(ctx, "sqlite:"+dir, wire.Migrations())
	if err != nil {
		return dir, err
	}
	err = db.Process().Retire(ctx)
	if err == nil {
		err = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`DELETE FROM store_processes`)
			return err
		})
	}
	err = errors.Join(err, db.Close())
	if err != nil {
		return dir, err
	}
	if rerr := os.Remove(filepath.Join(dir, "store.lock")); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return dir, rerr
	}
	return dir, nil
}

// seedMigratedDir populates dir with a fresh copy of a pre-migrated desktop
// SQLite store so tests beyond TestDesktopLifecycle skip redundant DDL while
// starting from an empty database with zero liveness rows.
func seedMigratedDir(t *testing.T, dir string) string {
	t.Helper()
	desktopTmplOnce.Do(func() {
		desktopTmplDir, desktopTmplErr = buildDesktopTemplate()
	})
	if desktopTmplErr != nil {
		t.Fatalf("desktop sqlite template: %v", desktopTmplErr)
	}
	if err := os.CopyFS(dir, os.DirFS(desktopTmplDir)); err != nil {
		t.Fatalf("copy desktop sqlite template: %v", err)
	}
	return dir
}

func migratedTempDir(t *testing.T) string {
	t.Helper()
	return seedMigratedDir(t, t.TempDir())
}

func migratedShortDir(t *testing.T) string {
	t.Helper()
	return seedMigratedDir(t, shortDir(t))
}
