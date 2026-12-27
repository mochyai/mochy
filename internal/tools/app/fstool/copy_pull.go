package fstool

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"strings"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type pullItem struct {
	entry  filesdomain.EntryView
	rel    string
	update bool
}

func pullSize(it pullItem) int64 { return it.entry.Size }

// copySpaceToWorld copies a file or directory from space:/ into the active World.
func (x *transfer) copySpaceToWorld(rawSrc string, srcRef resourceuri.Parsed, dest string) (CopyOutput, error) {
	prefix, err := filesdomain.ParseDir(srcRef.Path)
	if err != nil {
		return CopyOutput{}, err
	}
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, prefix.String()); err != nil {
		return CopyOutput{}, err
	}
	var remotes []pullItem
	err = x.d.CloudSpace.Walk(x.ctx, x.sc.Owner, prefix, func(e filesdomain.EntryView) error {
		if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, e.Path.String()); err != nil {
			return err
		}
		remotes = append(remotes, pullItem{entry: e, rel: domain.PullRel(prefix.String(), e.Path.String())})
		return nil
	})
	if err != nil {
		return CopyOutput{}, fmt.Errorf("list space files: %w", err)
	}
	if len(remotes) == 0 {
		return x.copyResult(rawSrc, dest), nil
	}

	root, err := x.resolve(dest)
	if err != nil {
		return CopyOutput{}, err
	}
	// Single file copied to an explicit file path (not ending with '/' and not an existing dir).
	singleExactFile := len(remotes) == 1 && !srcRef.Dir && remotes[0].entry.Path.String() == prefix.String()
	if singleExactFile && !strings.HasSuffix(dest, "/") {
		st, serr := x.fs.Stat(x.ctx, root)
		if serr != nil && !errors.Is(serr, fs.ErrNotExist) {
			return CopyOutput{}, fmt.Errorf("stat dest %q: %w", dest, serr)
		}
		if errors.Is(serr, fs.ErrNotExist) || !st.IsDir {
			wKey := toolbase.WorldKey(x.sc.World)
			if err := x.sc.PathPolicy.CheckWorld(wKey, toolrt.PathWrite, root.Path); err != nil {
				return CopyOutput{}, err
			}
			if err := x.sc.PathPolicy.CheckWorldSubtreeWrite(wKey, root.Path); err != nil {
				return CopyOutput{}, err
			}
			it := remotes[0]
			if x.tooLarge(it.entry.Size) {
				return CopyOutput{}, domain.FileTooLargeTransfer(rawSrc, it.entry.Size, x.d.MaxFileSize)
			}
			existed := serr == nil
			carry := func(dstVer execenv.Version) {
				sw := spaceWorldKey(x.ctx, x.d.CloudSpace, x.sc.Owner)
				x.file = carryWitness(x.sc.Owner, x.sc.Files, sw, it.entry.Path.String(), string(it.entry.Token), root.Path, func() (string, string) {
					return wKey, string(dstVer)
				})
			}
			if existed && st.Size == it.entry.Size {
				if data, rerr := x.readLocal(x.ctx, root); rerr == nil && filesdomain.HashOf(data) == it.entry.Hash {
					x.stats.same()
					carry(st.Version)
					return x.copyResult(rawSrc, root.DisplayPath), nil
				}
			}
			data, err := x.readRemote(x.ctx, it.entry.Path)
			if err != nil {
				return CopyOutput{}, fmt.Errorf("read %s: %w", rawSrc, err)
			}
			dstVer, err := x.fs.Write(x.ctx, root, data, execenv.Any())
			if err != nil {
				return CopyOutput{}, fmt.Errorf("write %s: %w", root.DisplayPath, err)
			}
			x.stats.record(existed, root.DisplayPath)
			carry(dstVer)
			return x.copyResult(rawSrc, root.DisplayPath), nil
		}
	}

	wKey := toolbase.WorldKey(x.sc.World)
	if err := x.sc.PathPolicy.CheckWorld(wKey, toolrt.PathWrite, root.Path); err != nil {
		return CopyOutput{}, err
	}
	if err := x.sc.PathPolicy.CheckWorldSubtreeWrite(wKey, root.Path); err != nil {
		return CopyOutput{}, err
	}
	for _, r := range remotes {
		if err := x.sc.PathPolicy.CheckWorld(wKey, toolrt.PathWrite, child(root, r.rel).Path); err != nil {
			return CopyOutput{}, err
		}
	}
	locals, trees, err := x.listed(root)
	if err != nil {
		return CopyOutput{}, err
	}
	var todo []pullItem
	var total, same int64
	for _, r := range remotes {
		total += r.entry.Size
		l, ok := locals[r.rel]
		if ok && x.sameAs(l, r.entry) {
			x.stats.same()
			same += r.entry.Size
			continue
		}
		r.update = ok
		todo = append(todo, r)
	}
	if len(todo) == 0 {
		x.carrySinglePullWitness(singleExactFile, remotes, root)
		return x.copyResult(rawSrc, dest), nil
	}
	x.progress = newProgress(x.sc, x.d.Clock, len(remotes), total)
	x.progress.add(x.stats.unchanged, same)
	defer x.progress.finish()
	var items []pullItem
	for _, r := range todo {
		if x.tooLarge(r.entry.Size) {
			x.skip(x.ctx, r, r.entry.Size, fmt.Errorf("%w: %d > %d", filesdomain.ErrTooLarge, r.entry.Size, x.d.MaxFileSize))
			continue
		}
		items = append(items, r)
	}
	if trees != nil {
		err = x.streamPull(trees, root, dest, items)
	} else {
		err = x.batchPull(root, dest, items)
	}
	if err != nil {
		return CopyOutput{}, err
	}
	if x.stats.errors == 0 {
		x.carrySinglePullWitness(singleExactFile, remotes, root)
	}
	return x.copyResult(rawSrc, dest), nil
}

func (x *transfer) carrySinglePullWitness(singleExactFile bool, remotes []pullItem, root execenv.Target) {
	if !singleExactFile || len(remotes) != 1 {
		return
	}
	sw := spaceWorldKey(x.ctx, x.d.CloudSpace, x.sc.Owner)
	dst := child(root, remotes[0].rel)
	x.file = carryWitness(x.sc.Owner, x.sc.Files, sw, remotes[0].entry.Path.String(), string(remotes[0].entry.Token), dst.Path, func() (string, string) {
		if st, err := x.fs.Stat(x.ctx, dst); err == nil {
			return toolbase.WorldKey(x.sc.World), string(st.Version)
		}
		return "", ""
	})
}

func (x *transfer) listed(root execenv.Target) (map[string]localFile, execenv.TreeExtractor, error) {
	locals, truncated, err := x.walkLocal(root, x.hashLimit(), true)
	if err != nil {
		return nil, nil, err
	}
	if truncated {
		return nil, nil, fmt.Errorf("list local files: %w", errListTooLarge)
	}
	ext, err := x.fs.Extensions(x.ctx)
	if err != nil {
		return nil, nil, err
	}
	return locals, ext.Extractor, nil
}

func (x *transfer) skip(ctx context.Context, it pullItem, size int64, err error) {
	if ctx.Err() != nil {
		return
	}
	slog.WarnContext(ctx, "tools: Copy skipped a file", "owner", x.sc.Owner, "path", it.entry.Path, "err", err)
	x.stats.fail()
	x.progress.add(1, size)
}

type fetched struct {
	item   pullItem
	data   []byte
	weight int64
}

func (x *transfer) streamPull(tr execenv.TreeExtractor, root execenv.Target, dest string, items []pullItem) error {
	var written []pullItem
	err := x.extractArchive(tr, root, "write archive", func(ctx context.Context, tw *tar.Writer) error {
		var err error
		written, err = x.writePull(ctx, tw, items)
		return err
	})
	if err != nil {
		return err
	}
	for _, it := range written {
		x.stats.record(it.update, path.Join(dest, it.rel))
	}
	return nil
}

func (x *transfer) writePull(ctx context.Context, tw *tar.Writer, items []pullItem) ([]pullItem, error) {
	const streamDirectThreshold = domain.BulkMemory / 4
	var small, large []pullItem
	if len(items) == 1 {
		large = items
	} else {
		for _, it := range items {
			if it.entry.Size > streamDirectThreshold {
				large = append(large, it)
			} else {
				small = append(small, it)
			}
		}
	}
	now := x.d.Clock.Now()
	var written []pullItem
	var writeErr error
	if len(small) > 0 {
		var prefetchErr error
		sem := semaphore.NewWeighted(domain.BulkMemory)
		results := make(chan fetched)
		readCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		readers, rctx := errgroup.WithContext(readCtx)
		readers.SetLimit(domain.BulkConcurrency)
		go func() {
			defer close(results)
			for _, it := range small {
				w := domain.MemWeight(it.entry.Size)
				if sem.Acquire(rctx, w) != nil {
					break
				}
				safeGo(readers, func() error {
					data, err := x.readRemote(rctx, it.entry.Path)
					if err != nil {
						sem.Release(w)
						x.skip(rctx, it, it.entry.Size, err)
						return nil
					}
					select {
					case results <- fetched{item: it, data: data, weight: w}:
					case <-rctx.Done():
						sem.Release(w)
					}
					return nil
				})
			}
			prefetchErr = readers.Wait()
		}()
		for f := range results {
			if writeErr == nil {
				writeErr = tw.WriteHeader(&tar.Header{Name: f.item.rel, Size: int64(len(f.data)), Mode: 0o644,
					Typeflag: tar.TypeReg, ModTime: now})
				if writeErr == nil {
					_, writeErr = tw.Write(f.data)
				}
				if writeErr == nil {
					written = append(written, f.item)
					x.progress.add(1, int64(len(f.data)))
				} else {
					cancel()
				}
			}
			sem.Release(f.weight)
		}
		if writeErr == nil {
			writeErr = prefetchErr
		}
	}
	for _, it := range large {
		if writeErr != nil || ctx.Err() != nil {
			break
		}
		ev, rc, err := x.d.CloudSpace.Read(ctx, x.sc.Owner, it.entry.Path, 0, -1)
		if err != nil {
			x.skip(ctx, it, it.entry.Size, err)
			continue
		}
		sz := ev.Size
		if sz == 0 && it.entry.Size > 0 {
			sz = it.entry.Size
		}
		if x.tooLarge(sz) {
			rc.Close()
			x.skip(ctx, it, sz, fmt.Errorf("%w: %d > %d", filesdomain.ErrTooLarge, sz, x.d.MaxFileSize))
			continue
		}
		writeErr = writeTarEntry(tw, it.rel, sz, now, rc)
		closeErr := rc.Close()
		if writeErr == nil && closeErr != nil {
			writeErr = closeErr
		}
		if writeErr == nil {
			written = append(written, it)
			x.progress.add(1, sz)
		} else {
			return nil, fmt.Errorf("%s: %w", it.entry.Path, writeErr)
		}
	}
	return written, writeErr
}

func (x *transfer) batchPull(root execenv.Target, dest string, items []pullItem) error {
	return runBatches(x.ctx, domain.SplitBatches(items, pullSize), pullSize, func(ctx context.Context, batch []pullItem) error {
		data := make([][]byte, len(batch))
		got := make([]bool, len(batch))
		readers, rctx := errgroup.WithContext(ctx)
		readers.SetLimit(domain.BulkConcurrency / domain.BatchConcurrency)
		for i, it := range batch {
			safeGo(readers, func() error {
				b, err := x.readRemote(rctx, it.entry.Path)
				if err != nil {
					x.skip(rctx, it, it.entry.Size, err)
					return nil
				}
				data[i], got[i] = b, true
				return nil
			})
		}
		if err := readers.Wait(); err != nil {
			return err
		}
		for i, it := range batch {
			if !got[i] {
				continue
			}
			target := child(root, it.rel)
			if _, err := x.fs.Write(ctx, target, data[i], execenv.Any()); err != nil {
				return fmt.Errorf("write into %s: %w", dest, err)
			}
			x.stats.record(it.update, path.Join(dest, it.rel))
			x.progress.add(1, int64(len(data[i])))
		}
		return nil
	})
}

// copyWorldToSpace copies a file or directory from the active World into space:/.
