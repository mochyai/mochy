package app

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/toolrt"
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
	if !x.sc.PathPolicy.AllowsSpace(toolrt.PathSpaceWorld) {
		return CopyOutput{}, fmt.Errorf("%w: world paths are outside run policy", toolrt.ErrPathDenied)
	}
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
			if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, root.Path); err != nil {
				return CopyOutput{}, err
			}
			it := remotes[0]
			if x.tooLarge(it.entry.Size) {
				return CopyOutput{}, domain.FileTooLargeTransfer(rawSrc, it.entry.Size, x.d.MaxFileSize)
			}
			existed := serr == nil
			wKey := worldKey(x.sc.World)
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
			commitCtx := execenv.WithCommitCheck(x.ctx, func(ctx context.Context, publish func() error) error {
				return x.sc.PathPolicy.CommitAround(ctx, toolrt.WriteCommit{Space: toolrt.PathSpaceWorld, WorldKey: wKey, Target: root.Path}, publish)
			})
			dstVer, err := x.fs.Write(commitCtx, root, data, execenv.Any())
			if err != nil {
				return CopyOutput{}, fmt.Errorf("write %s: %w", root.DisplayPath, err)
			}
			x.stats.record(existed, root.DisplayPath)
			carry(dstVer)
			return x.copyResult(rawSrc, root.DisplayPath), nil
		}
	}

	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, root.Path); err != nil {
		return CopyOutput{}, err
	}
	for _, r := range remotes {
		if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, child(root, r.rel).Path); err != nil {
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
	if trees != nil && (x.sc.PathPolicy == nil || x.sc.PathPolicy.Commit == nil) {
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
			return worldKey(x.sc.World), string(st.Version)
		}
		return "", ""
	})
}

func (x *transfer) listed(root execenv.Target) (map[string]localFile, execenv.Trees, error) {
	locals, truncated, err := x.walkLocal(root, x.hashLimit(), true)
	if err != nil {
		return nil, nil, err
	}
	if truncated {
		return nil, nil, fmt.Errorf("list local files: %w", errListTooLarge)
	}
	tr, _ := x.fs.(execenv.Trees)
	return locals, tr, nil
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

func (x *transfer) streamPull(tr execenv.Trees, root execenv.Target, dest string, items []pullItem) error {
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

func (x *transfer) extractArchive(tr execenv.Trees, root execenv.Target, action string, write func(context.Context, *tar.Writer) error) error {
	ctx, cancel := context.WithCancelCause(x.ctx)
	defer cancel(nil)
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := recovered(func() error { return tr.Extract(ctx, root, pr) })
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

func (x *transfer) batchPull(root execenv.Target, dest string, items []pullItem) error {
	wKey := worldKey(x.sc.World)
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
			commitCtx := execenv.WithCommitCheck(ctx, func(ctx context.Context, publish func() error) error {
				return x.sc.PathPolicy.CommitAround(ctx, toolrt.WriteCommit{Space: toolrt.PathSpaceWorld, WorldKey: wKey, Target: target.Path}, publish)
			})
			if _, err := x.fs.Write(commitCtx, target, data[i], execenv.Any()); err != nil {
				return fmt.Errorf("write into %s: %w", dest, err)
			}
			x.stats.record(it.update, path.Join(dest, it.rel))
			x.progress.add(1, int64(len(data[i])))
		}
		return nil
	})
}

// copyWorldToSpace copies a file or directory from the active World into space:/.
func (x *transfer) copyWorldToSpace(rawSrc, rawDest string, dstRef resourceuri.Parsed) (CopyOutput, error) {
	if !x.sc.PathPolicy.AllowsSpace(toolrt.PathSpaceWorld) {
		return CopyOutput{}, fmt.Errorf("%w: world paths are outside run policy", toolrt.ErrPathDenied)
	}
	t, err := x.resolve(rawSrc)
	if err != nil {
		return CopyOutput{}, err
	}
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathRead, t.Path); err != nil {
		return CopyOutput{}, err
	}
	st, err := x.fs.Stat(x.ctx, t)
	if err != nil {
		return CopyOutput{}, fmt.Errorf("stat %s: %w", rawSrc, err)
	}
	var destDir filesdomain.Path
	if !st.IsDir && dstRef.Dir {
		destDir, err = filesdomain.ParsePath(domain.JoinCloud(dstRef.Path, path.Base(t.Path)))
	} else {
		destDir, err = filesdomain.ParseDir(dstRef.Path)
	}
	if err != nil {
		return CopyOutput{}, err
	}
	if !st.IsDir && destDir.IsRoot() {
		return CopyOutput{}, fmt.Errorf("%w: a file needs a space:/ path", filesdomain.ErrInvalidPath)
	}
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, destDir.String()); err != nil {
		return CopyOutput{}, err
	}
	cloudDest := destDir.String()
	remotes := map[string]filesdomain.EntryView{}
	err = x.d.CloudSpace.Walk(x.ctx, x.sc.Owner, destDir, func(e filesdomain.EntryView) error {
		if st.IsDir != (e.Path == destDir) {
			remotes[e.Path.String()] = e
		}
		return nil
	})
	if err != nil {
		return CopyOutput{}, fmt.Errorf("list space files: %w", err)
	}
	tr, streams := x.fs.(execenv.Trees)
	if streams {
		err = x.streamPush(tr, t, st, cloudDest, remotes)
	}
	if !streams || errors.Is(err, execenv.ErrUnsupported) {
		err = x.batchPush(t, st, cloudDest, remotes)
	}
	if err != nil {
		return CopyOutput{}, err
	}
	if !st.IsDir && x.stats.errors == 0 {
		wKey := worldKey(x.sc.World)
		x.file = carryWitness(x.sc.Owner, x.sc.Files, wKey, t.Path, string(st.Version), destDir.String(), func() (string, string) {
			if ev, serr := x.d.CloudSpace.Stat(x.ctx, x.sc.Owner, destDir); serr == nil {
				return spaceWorldKey(x.ctx, x.d.CloudSpace, x.sc.Owner), string(ev.Token)
			}
			return "", ""
		})
	}
	return x.copyResult(t.DisplayPath, resourceuri.FormatSpace(cloudDest)), nil
}

func cloudPath(dest, rel string) (filesdomain.Path, error) {
	return filesdomain.ParsePath(domain.JoinCloud(dest, rel))
}

func (x *transfer) put(ctx context.Context, p filesdomain.Path, name string, data []byte, update bool) error {
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, p.String()); err != nil {
		return err
	}
	check := x.sc.PathPolicy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: p.String()})
	if _, err := spacePut(ctx, x.d.CloudSpace, x.sc.Owner, p, data, domain.UploadMediaType(name, data), check); err != nil {
		return fmt.Errorf("upload %s: %w", resourceuri.FormatSpace(p.String()), err)
	}
	x.stats.record(update, resourceuri.FormatSpace(p.String()))
	x.progress.add(1, int64(len(data)))
	return nil
}

func (x *transfer) pushProgress(t execenv.Target, st execenv.Info) {
	if !st.IsDir {
		x.progress = newProgress(x.sc, x.d.Clock, 1, st.Size)
		return
	}
	locals, truncated, err := x.walkLocal(t, 0, false)
	if err != nil || truncated {
		x.progress = newProgress(x.sc, x.d.Clock, 0, 0)
		return
	}
	var totalBytes int64
	for _, l := range locals {
		totalBytes += l.size
	}
	x.progress = newProgress(x.sc, x.d.Clock, len(locals), totalBytes)
}

func (x *transfer) streamPush(tr execenv.Trees, t execenv.Target, st execenv.Info, dest string,
	remotes map[string]filesdomain.EntryView) error {
	rc, err := tr.Archive(x.ctx, t)
	if errors.Is(err, execenv.ErrUnsupported) {
		return err
	}
	if err != nil {
		return fmt.Errorf("copy from environment: %w", err)
	}
	defer rc.Close()
	x.pushProgress(t, st)
	defer x.progress.finish()
	type seenFile struct {
		path filesdomain.Path
		size int64
		sum  [sha256.Size]byte
	}
	seen := map[string]seenFile{}
	var links []struct {
		path   filesdomain.Path
		target string
	}
	sem := semaphore.NewWeighted(domain.BulkMemory)
	g, gctx := errgroup.WithContext(x.ctx)
	g.SetLimit(domain.BulkConcurrency)
	readErr := func() error {
		r := tar.NewReader(rc)
		for {
			hdr, err := r.Next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return fmt.Errorf("read archive: %w", err)
			}
			if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeLink {
				continue
			}
			rel, ok := domain.ArchiveRel(hdr.Name, st.IsDir)
			if !ok {
				continue
			}
			if st.IsDir {
				if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathRead, child(t, rel).Path); err != nil {
					return err
				}
			}
			p, err := cloudPath(dest, rel)
			if err != nil {
				return fmt.Errorf("upload %s: %w", domain.JoinCloud(dest, rel), err)
			}
			if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, p.String()); err != nil {
				return err
			}
			if hdr.Typeflag == tar.TypeLink {
				links = append(links, struct {
					path   filesdomain.Path
					target string
				}{p, hdr.Linkname})
				continue
			}
			if hdr.Size < 0 {
				return fmt.Errorf("read %s: negative archive entry size %d", hdr.Name, hdr.Size)
			}
			entryLimit := x.d.MaxFileSize
			if entryLimit <= 0 {
				entryLimit = domain.BulkMemory
			}
			if hdr.Size > entryLimit {
				return domain.FileTooLargeTransfer(hdr.Name, hdr.Size, entryLimit)
			}
			w := domain.MemWeight(hdr.Size)
			if sem.Acquire(gctx, w) != nil {
				return nil
			}
			data, err := readTarEntry(r, hdr.Size)
			if err != nil {
				sem.Release(w)
				return fmt.Errorf("read %s: %w", hdr.Name, err)
			}
			sum := sha256.Sum256(data)
			seen[hdr.Name] = seenFile{path: p, size: hdr.Size, sum: sum}
			remote, exists := remotes[p.String()]
			if exists && remote.Size == hdr.Size && remote.Hash == filesdomain.ContentHash(sum) {
				sem.Release(w)
				x.stats.same()
				x.progress.add(1, hdr.Size)
			} else {
				name := hdr.Name
				safeGo(g, func() error {
					defer sem.Release(w)
					return x.put(gctx, p, path.Base(name), data, exists)
				})
			}
			if !st.IsDir {
				return nil
			}
		}
	}()
	uploadErr := g.Wait()
	if readErr != nil {
		return readErr
	}
	if uploadErr != nil {
		return uploadErr
	}
	lg, lctx := errgroup.WithContext(x.ctx)
	lg.SetLimit(domain.BulkConcurrency)
	for _, l := range links {
		src, ok := seen[l.target]
		if !ok {
			continue
		}
		remote, exists := remotes[l.path.String()]
		if exists && remote.Size == src.size && remote.Hash == filesdomain.ContentHash(src.sum) {
			x.stats.same()
			x.progress.add(1, src.size)
			continue
		}
		safeGo(lg, func() error {
			data, err := x.readRemote(lctx, src.path)
			if err != nil {
				return fmt.Errorf("read link target %s: %w", src.path, err)
			}
			return x.put(lctx, l.path, path.Base(l.path.String()), data, exists)
		})
	}
	return lg.Wait()
}

type uploadItem struct {
	local localFile
	path  filesdomain.Path
}

func uploadSize(it uploadItem) int64 { return it.local.size }

func (x *transfer) batchPush(t execenv.Target, st execenv.Info, dest string, remotes map[string]filesdomain.EntryView) error {
	locals := map[string]localFile{"": {t: t, size: st.Size}}
	if st.IsDir {
		hashUpTo := int64(0)
		if len(remotes) > 0 {
			hashUpTo = x.hashLimit()
		}
		var truncated bool
		var err error
		if locals, truncated, err = x.walkLocal(t, hashUpTo, true); err != nil {
			return err
		}
		if truncated {
			return fmt.Errorf("list local files: %w", errListTooLarge)
		}
	}
	var items []uploadItem
	var total, same int64
	for _, rel := range sortedRels(locals) {
		l := locals[rel]
		if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathRead, l.t.Path); err != nil {
			return err
		}
		if x.tooLarge(l.size) {
			return domain.FileTooLargeTransfer(l.t.DisplayPath, l.size, x.d.MaxFileSize)
		}
		p, err := cloudPath(dest, rel)
		if err != nil {
			return fmt.Errorf("upload %s: %w", domain.JoinCloud(dest, rel), err)
		}
		if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, p.String()); err != nil {
			return err
		}
		total += l.size
		if remote, exists := remotes[p.String()]; exists && l.sum != nil && l.size == remote.Size && bytes.Equal(l.sum, remote.Hash[:]) {
			x.stats.same()
			same += l.size
			continue
		}
		items = append(items, uploadItem{local: l, path: p})
	}
	if len(locals) == 0 {
		return nil
	}
	x.progress = newProgress(x.sc, x.d.Clock, len(locals), total)
	x.progress.add(x.stats.unchanged, same)
	defer x.progress.finish()
	if len(items) == 0 {
		return nil
	}
	uploadData := func(ctx context.Context, it uploadItem, data []byte) error {
		if x.tooLarge(int64(len(data))) {
			return domain.FileTooLargeTransfer(it.local.t.DisplayPath, int64(len(data)), x.d.MaxFileSize)
		}
		remote, exists := remotes[it.path.String()]
		if exists && remote.Size == int64(len(data)) && remote.Hash == filesdomain.HashOf(data) {
			x.stats.same()
			x.progress.add(1, int64(len(data)))
			return nil
		}
		return x.put(ctx, it.path, path.Base(it.local.t.Path), data, exists)
	}
	br, hasBatch := x.fs.(execenv.BatchReader)
	return runBatches(x.ctx, domain.SplitBatches(items, uploadSize), uploadSize, func(ctx context.Context, batch []uploadItem) error {
		var small, rest []uploadItem
		if hasBatch {
			for _, it := range batch {
				if it.local.size <= batchReadMaxFile {
					small = append(small, it)
				} else {
					rest = append(rest, it)
				}
			}
			if len(small) < 2 {
				rest = batch
				small = nil
			}
		} else {
			rest = batch
		}
		var smallData [][]byte
		if len(small) > 0 {
			targets := make([]execenv.Target, len(small))
			for i, it := range small {
				targets[i] = it.local.t
			}
			var err error
			smallData, err = br.ReadFiles(ctx, targets)
			if err != nil {
				return fmt.Errorf("read local files: %w", err)
			}
		}
		g, gctx := errgroup.WithContext(ctx)
		g.SetLimit(domain.BulkConcurrency / domain.BatchConcurrency)
		for i, it := range small {
			data := smallData[i]
			safeGo(g, func() error { return uploadData(gctx, it, data) })
		}
		for _, it := range rest {
			safeGo(g, func() error {
				data, err := x.readLocal(gctx, it.local.t)
				if err != nil {
					return err
				}
				return uploadData(gctx, it, data)
			})
		}
		return g.Wait()
	})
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
