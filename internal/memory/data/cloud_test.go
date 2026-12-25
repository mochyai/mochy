package data_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

var migrations = []store.Migrations{memorydata.Migrations(), workdata.Migrations()}

func runMatrix(t *testing.T, fn func(t *testing.T, db store.DB), opts ...matrix.Option) {
	matrix.Run(t, migrations, fn, opts...)
}

// cloud is app.Cloud in memory with the files' token rule: a token is the
// content's hash plus a write counter, "" is absent.
type cloud struct {
	mu      sync.Mutex
	files   map[string][]byte
	tokens  map[string]string
	n       int
	fail    func(op, p string) error
	written []string
}

func newCloud() *cloud { return &cloud{files: map[string][]byte{}, tokens: map[string]string{}} }

// clouds is app.Cloud over one cloud per owner, as the files service keeps
// each owner's space apart: a call for an owner reaches only that owner's
// files.
type clouds struct {
	mu     sync.Mutex
	owners map[kernel.OwnerID]*cloud
}

func newClouds() *clouds { return &clouds{owners: map[kernel.OwnerID]*cloud{}} }

func (c *clouds) of(o kernel.OwnerID) *cloud {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.owners[o] == nil {
		c.owners[o] = newCloud()
	}
	return c.owners[o]
}

func (c *clouds) LocalRoot() string { return "" }

func (c *clouds) List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error) {
	return c.of(o).List(ctx, o)
}

func (c *clouds) Read(ctx context.Context, o kernel.OwnerID, p string) ([]byte, string, error) {
	return c.of(o).Read(ctx, o, p)
}

func (c *clouds) PrepareWrite(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string) (app.CloudWrite, string, error) {
	return c.of(o).PrepareWrite(ctx, o, p, data, expected)
}

func (c *clouds) WriteIf(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string, preCheck func(context.Context) error) error {
	return c.of(o).WriteIf(ctx, o, p, data, expected, preCheck)
}

func (c *clouds) Write(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string) error {
	return c.of(o).Write(ctx, o, p, data, expected)
}

func (c *clouds) Delete(ctx context.Context, o kernel.OwnerID, p string, expected string) error {
	return c.of(o).Delete(ctx, o, p, expected)
}

func (c *clouds) DeleteIf(ctx context.Context, o kernel.OwnerID, p string, expected string, preCheck func(context.Context) error) error {
	return c.of(o).DeleteIf(ctx, o, p, expected, preCheck)
}

func (c *clouds) DeleteIn(ctx context.Context, tx store.Tx, o kernel.OwnerID, p string, expected string) error {
	return c.of(o).DeleteIn(ctx, tx, o, p, expected)
}

func (c *cloud) check(op, p string) error {
	if c.fail != nil {
		return c.fail(op, p)
	}
	return nil
}

func (c *cloud) LocalRoot() string { return "" }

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

func (c *cloud) PrepareWrite(_ context.Context, _ kernel.OwnerID, p string, data []byte, expected string) (app.CloudWrite, string, error) {
	c.mu.Lock()
	if err := c.check("prepare", p); err != nil {
		c.mu.Unlock()
		return nil, "", err
	}
	c.n++
	sum := sha256.Sum256(data)
	tok := fmt.Sprintf("%s-%d", hex.EncodeToString(sum[:4]), c.n)
	c.mu.Unlock()
	body := append([]byte(nil), data...)
	return func(_ context.Context, _ store.Tx) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if err := c.check("write", p); err != nil {
			return err
		}
		if c.tokens[p] == tok {
			return nil
		}
		if c.tokens[p] != expected {
			return app.ErrConflict
		}
		c.files[p], c.tokens[p] = body, tok
		c.written = append(c.written, p)
		return nil
	}, tok, nil
}

func (c *cloud) WriteIf(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string, preCheck func(context.Context) error) error {
	if preCheck != nil {
		if err := preCheck(ctx); err != nil {
			return err
		}
	}
	return c.Write(ctx, o, p, data, expected)
}

func (c *cloud) Write(_ context.Context, _ kernel.OwnerID, p string, data []byte, expected string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.check("write", p); err != nil {
		return err
	}
	if c.tokens[p] != expected {
		return app.ErrConflict
	}
	c.put(p, data)
	c.written = append(c.written, p)
	return nil
}

func (c *cloud) put(p string, data []byte) {
	c.n++
	sum := sha256.Sum256(data)
	c.files[p], c.tokens[p] = data, fmt.Sprintf("%s-%d", hex.EncodeToString(sum[:4]), c.n)
}

func (c *cloud) DeleteIf(ctx context.Context, o kernel.OwnerID, p string, expected string, preCheck func(context.Context) error) error {
	if preCheck != nil {
		if err := preCheck(ctx); err != nil {
			return err
		}
	}
	return c.Delete(ctx, o, p, expected)
}

func (c *cloud) DeleteIn(ctx context.Context, _ store.Tx, o kernel.OwnerID, p string, expected string) error {
	return c.Delete(ctx, o, p, expected)
}

func (c *cloud) Delete(_ context.Context, _ kernel.OwnerID, p string, expected string) error {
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

// sources is app.Sources over branches the test writes. A session written
// through session() belongs to its owner; asking for it as another owner is
// a crossing the service must never make, counted in crossed. Recent lists
// only the asking owner's sessions.
