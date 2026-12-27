package fstool

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func (x *transfer) extractArchive(tr execenv.TreeExtractor, root execenv.Target, action string, write func(context.Context, *tar.Writer) error) error {
	ctx, cancel := context.WithCancelCause(x.ctx)
	defer cancel(nil)
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := toolbase.Recovered(func() error { return tr.Extract(ctx, root, pr) })
		if err != nil {
			cancel(fmt.Errorf("copy into environment: %w", err))
		}
		pr.CloseWithError(err)
	}()
	tw := tar.NewWriter(pw)
	err := write(ctx, tw)
	if err == nil {
		err = tw.Close()
	}
	if err != nil {
		cancel(fmt.Errorf("%s: %w", action, err))
	}
	pw.CloseWithError(err)
	<-done
	if err := x.ctx.Err(); err != nil {
		return err
	}
	return context.Cause(ctx)
}

func writeTarEntry(tw *tar.Writer, name string, expectedSize int64, modTime time.Time, rc io.Reader) error {
	if expectedSize < 0 {
		return fmt.Errorf("stream size unknown")
	}
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Size:     expectedSize,
		Mode:     0o644,
		Typeflag: tar.TypeReg,
		ModTime:  modTime,
	}); err != nil {
		return err
	}
	copied, err := io.Copy(tw, rc)
	if err != nil {
		return err
	}
	if copied != expectedSize {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func runBatches[T any](ctx context.Context, batches [][]T, size func(T) int64, do func(context.Context, []T) error) error {
	sem := semaphore.NewWeighted(domain.BulkMemory)
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(domain.BatchConcurrency)
	for _, b := range batches {
		var w int64
		for _, it := range b {
			w += size(it)
		}
		w = domain.MemWeight(w)
		if sem.Acquire(gctx, w) != nil {
			break
		}
		safeGo(g, func() error {
			defer sem.Release(w)
			return do(gctx, b)
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}

func sortedRels[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// readTarEntry reads exactly expected bytes from r without pre-allocating
// based on an untrusted tar header size.
func readTarEntry(r io.Reader, expected int64) ([]byte, error) {
	if expected == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	buf.Grow(int(min(expected, 64<<10)))
	n, err := io.CopyN(&buf, r, expected)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
	if n != expected {
		return nil, io.ErrUnexpectedEOF
	}
	return buf.Bytes(), nil
}
