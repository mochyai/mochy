package fstool

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"path"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func (x *transfer) copyWorldToSpace(rawSrc, rawDest string, dstRef resourceuri.Parsed) (CopyOutput, error) {
	t, err := x.resolve(rawSrc)
	if err != nil {
		return CopyOutput{}, err
	}
	wKey := toolbase.WorldKey(x.sc.World)
	if err := x.sc.PathPolicy.CheckWorld(wKey, toolrt.PathRead, t.Path); err != nil {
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
	if err := x.sc.PathPolicy.CheckSubtreeWrite(toolrt.PathSpaceCloud, destDir.String()); err != nil {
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
	ext, err := x.fs.Extensions(x.ctx)
	if err != nil {
		return CopyOutput{}, err
	}
	if ext.Archiver != nil {
		err = x.streamPush(ext.Archiver, t, st, cloudDest, remotes)
	} else {
		err = x.batchPush(ext.BatchReader, t, st, cloudDest, remotes)
	}
	if err != nil {
		return CopyOutput{}, err
	}
	if !st.IsDir && x.stats.errors == 0 {
		wKey := toolbase.WorldKey(x.sc.World)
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
	if _, err := x.d.CloudSpace.Put(ctx, x.sc.Owner, p, data, domain.UploadMediaType(name, data), check); err != nil {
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

func (x *transfer) streamPush(tr execenv.TreeArchiver, t execenv.Target, st execenv.Info, dest string,
	remotes map[string]filesdomain.EntryView) error {
	rc, err := tr.Archive(x.ctx, t)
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
				if err := x.sc.PathPolicy.CheckWorld(toolbase.WorldKey(x.sc.World), toolrt.PathRead, child(t, rel).Path); err != nil {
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

func (x *transfer) batchPush(br execenv.BatchReader, t execenv.Target, st execenv.Info, dest string, remotes map[string]filesdomain.EntryView) error {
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
	hasBatch := br != nil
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
