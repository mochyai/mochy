package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"strings"
	"sync"

	"github.com/cloudwego/eino/schema"
	"golang.org/x/sync/errgroup"

	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func copyDesc(hasSpace bool) string {
	lead := "Copy files or directories within the active environment, or copy conversation attachments into the active environment."
	if hasSpace {
		lead = "Copy files or directories within or between the active environment and File Space (space:/), or copy conversation attachments to either destination. Copying between attachments and space:/ needs no machine."
	}
	return lead + "\nSkips files that match in size and SHA-256. Returns counts of new, updated, unchanged and failed files."
}

// CopyOutput is Copy's structured JSON result.
type CopyOutput struct {
	Source         string `json:"source"`
	Dest           string `json:"dest"`
	New            int    `json:"new"`
	Updated        int    `json:"updated"`
	Unchanged      int    `json:"unchanged"`
	Errors         int    `json:"errors,omitempty"`
	Details        string `json:"details,omitempty"`
	CreatedEnvID   string `json:"created_env_id,omitempty"`
	CreatedEnvInfo string `json:"created_env_info,omitempty"`
}

func copyTraits() tool.Traits {
	t := pure(GroupFS, tool.No, tool.Needs{})
	t.Idempotent = tool.No
	t.Yieldable = tool.Yes
	return t
}

func copyTool(d GeneralDeps) outcomeTool {
	hasSpace := d.CloudSpace != nil
	srcDesc := "Source path in the active environment or attachment:/<node_id>/<n>."
	dstDesc := "Destination path in the active environment."
	if hasSpace {
		srcDesc = "Source path in the active environment, space:/<path>, or attachment:/<node_id>/<n>."
		dstDesc = "Destination path in the active environment or space:/<path>."
	}
	return outcomeTool{
		info: info(domain.ToolCopy, copyDesc(hasSpace), map[string]*schema.ParameterInfo{
			"source":               str(srcDesc),
			"dest":                 str(dstDesc),
			domain.RunInBackground: boolean("Start in the background immediately. Use for large transfers."),
		}, "source", "dest"),
		traits: copyTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var in struct {
				Source string `json:"source"`
				Dest   string `json:"dest"`
			}
			if err := decode(args, &in); err != nil {
				return errorOutcome(err), nil
			}
			tr := newTransfer(ctx, d, sc)
			out, err := tr.copy(in.Source, in.Dest)
			if err != nil {
				return settle(ctx, err)
			}
			text, err := resultJSON(out)
			if err != nil {
				return toolrt.Outcome{}, err
			}
			o := textOutcome(text)
			o.Failed = out.Errors > 0
			if out.Errors == 0 {
				o.File = tr.file
			}
			return o, nil
		},
	}
}

func (x *transfer) copy(rawSrc, rawDest string) (CopyOutput, error) {
	if strings.TrimSpace(rawSrc) == "" {
		return CopyOutput{}, errors.New("source is required")
	}
	if strings.TrimSpace(rawDest) == "" {
		return CopyOutput{}, errors.New("dest is required")
	}
	srcRef, err := resourceuri.Parse(rawSrc)
	if err != nil {
		return CopyOutput{}, err
	}
	if resourceuri.HasAttachmentPrefix(rawDest) {
		return CopyOutput{}, errors.New("an attachment:/ reference is read-only and cannot be a Copy destination")
	}
	dstRef, err := resourceuri.Parse(rawDest)
	if err != nil {
		return CopyOutput{}, err
	}

	perms := fsPerms(x.sc, x.d.CloudSpace)
	if srcRef.Kind == resourceuri.KindPath || dstRef.Kind == resourceuri.KindPath {
		if !perms.AllowNativeFS {
			return CopyOutput{}, errNativeFSDenied
		}
	}
	if srcRef.Kind == resourceuri.KindSpace || dstRef.Kind == resourceuri.KindSpace {
		if x.d.CloudSpace == nil {
			return CopyOutput{}, errCloudUnavailable
		}
		if !perms.AllowSpaceFS {
			return CopyOutput{}, errSpaceFSDenied
		}
	}
	if srcRef.Kind == resourceuri.KindAttachment && !perms.AllowAttachments {
		return CopyOutput{}, errors.New("this run does not have permission to access conversation attachments")
	}

	switch {
	case srcRef.Kind == resourceuri.KindAttachment && dstRef.Kind == resourceuri.KindPath:
		return x.copyAttachmentToWorld(rawSrc, srcRef.Attachment, rawDest)
	case srcRef.Kind == resourceuri.KindAttachment && dstRef.Kind == resourceuri.KindSpace:
		return x.copyAttachmentToSpace(rawSrc, srcRef.Attachment, rawDest, dstRef)
	case srcRef.Kind == resourceuri.KindSpace && dstRef.Kind == resourceuri.KindPath:
		return x.copySpaceToWorld(rawSrc, srcRef, rawDest)
	case srcRef.Kind == resourceuri.KindPath && dstRef.Kind == resourceuri.KindSpace:
		return x.copyWorldToSpace(rawSrc, rawDest, dstRef)
	case srcRef.Kind == resourceuri.KindSpace && dstRef.Kind == resourceuri.KindSpace:
		return x.copySpaceToSpace(rawSrc, srcRef, rawDest, dstRef)
	default:
		return x.copyWorldToWorld(rawSrc, rawDest)
	}
}

func (x *transfer) copyResult(src, dest string) CopyOutput {
	s := &x.stats
	out := CopyOutput{
		Source:    src,
		Dest:      dest,
		New:       s.added,
		Updated:   s.updated,
		Unchanged: s.unchanged,
		Errors:    s.errors,
		Details:   domain.TransferDetails(s.details, s.added+s.updated),
	}
	if cw, ok := x.sc.World.(createdWorld); ok {
		if c := cw.Created(); c != nil {
			out.CreatedEnvID = c.ID
			out.CreatedEnvInfo = domain.CreatedEnv{ID: c.ID, WorkDir: c.WorkDir, Image: c.Image}.Info()
		}
	}
	return out
}

// transfer moves files within or across the active World, File Space, and
// conversation attachments. Worlds supporting execenv.Trees stream bulk
// directory transfers as tar archives; others run bounded concurrent batches.
// Every worker goroutine runs through recovered/safeGo so panics fail the
// transfer rather than the process.
type transfer struct {
	ctx      context.Context
	d        GeneralDeps
	sc       toolrt.Scope
	fs       execenv.FS
	stats    syncStats
	progress *progress
	file     *tool.FileState
}

func newTransfer(ctx context.Context, d GeneralDeps, sc toolrt.Scope) *transfer {
	return &transfer{ctx: ctx, d: d, sc: sc}
}

type syncStats struct {
	mu                        sync.Mutex
	added, updated, unchanged int
	errors                    int
	details                   []string
}

func (s *syncStats) record(isUpdate bool, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isUpdate {
		s.updated++
	} else {
		s.added++
	}
	if len(s.details) < domain.MaxDetails {
		s.details = append(s.details, detail)
	}
}

func (s *syncStats) fail() {
	s.mu.Lock()
	s.errors++
	s.mu.Unlock()
}

func (s *syncStats) same() {
	s.mu.Lock()
	s.unchanged++
	s.mu.Unlock()
}

type localFile struct {
	t    execenv.Target
	size int64
	sum  []byte
}

const (
	maxListBytes     = 4 << 20
	batchReadMaxFile = 512 << 10
)

var errListTooLarge = errors.New("too many files to list in one result")

func (x *transfer) resolve(p string) (execenv.Target, error) {
	fsys, err := worldFS(x.sc)
	if err != nil {
		return execenv.Target{}, err
	}
	t, err := fsys.Resolve(x.ctx, p)
	if err != nil {
		return execenv.Target{}, err
	}
	x.fs = x.sc.World.FS()
	return t, nil
}

func (x *transfer) hashLimit() int64 {
	if x.d.MaxFileSize > 0 {
		return x.d.MaxFileSize
	}
	return math.MaxInt64
}

func (x *transfer) walkLocal(dir execenv.Target, hashUpTo int64, failOnUnreadable bool) (map[string]localFile, bool, error) {
	res, err := x.fs.Walk(x.ctx, dir, execenv.WalkSpec{
		HashUpTo:         hashUpTo,
		MaxBytes:         maxListBytes,
		FailOnUnreadable: failOnUnreadable,
	})
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]localFile{}, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("list local files: %w", err)
	}
	out := make(map[string]localFile, len(res.Entries))
	for _, e := range res.Entries {
		out[e.Rel] = localFile{t: child(dir, e.Rel), size: e.Size, sum: e.SHA256}
	}
	return out, res.Truncated, nil
}

func child(t execenv.Target, rel string) execenv.Target {
	join := func(a string) string { return strings.TrimRight(a, "/") + "/" + rel }
	return execenv.Target{Path: join(t.Path), DisplayPath: join(t.DisplayPath)}
}

func (x *transfer) readLocal(ctx context.Context, t execenv.Target) ([]byte, error) {
	limit := x.d.MaxFileSize
	if limit <= 0 {
		limit = 1<<63 - 2
	}
	data, _, err := execenv.ReadFile(ctx, x.fs, t, limit)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", t.DisplayPath, err)
	}
	if int64(len(data)) > limit {
		return nil, domain.FileTooLargeTransfer(t.DisplayPath, int64(len(data)), x.d.MaxFileSize)
	}
	return data, nil
}

func (x *transfer) sameAs(l localFile, remote filesdomain.EntryView) bool {
	if l.size != remote.Size {
		return false
	}
	sum := l.sum
	if sum == nil {
		data, err := x.readLocal(x.ctx, l.t)
		if err != nil {
			return false
		}
		s := sha256.Sum256(data)
		sum = s[:]
	}
	return bytes.Equal(sum, remote.Hash[:])
}

func (x *transfer) tooLarge(size int64) bool { return x.d.MaxFileSize > 0 && size > x.d.MaxFileSize }

func (x *transfer) readRemote(ctx context.Context, p filesdomain.Path) ([]byte, error) {
	entry, rc, err := x.d.CloudSpace.Read(ctx, x.sc.Owner, p, 0, -1)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var r io.Reader = rc
	if limit := x.d.MaxFileSize; limit > 0 && limit < math.MaxInt64 {
		r = io.LimitReader(rc, limit+1)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	size := int64(len(data))
	if x.tooLarge(size) {
		return nil, fmt.Errorf("%w: more than %d bytes", filesdomain.ErrTooLarge, x.d.MaxFileSize)
	}
	if size < entry.Size {
		return nil, io.ErrUnexpectedEOF
	}
	if size > entry.Size {
		return nil, fmt.Errorf("file space file size mismatch: got %d, expected %d", size, entry.Size)
	}
	return data, nil
}

// copySpaceToSpace copies a file or directory within space:/ with zero sandbox
// boot, using O(1) CopyEntry (minting a new file_id sharing object_id) when
// available.
func (x *transfer) copySpaceToSpace(rawSrc string, srcRef resourceuri.Parsed, rawDest string, dstRef resourceuri.Parsed) (CopyOutput, error) {
	if !srcRef.Dir {
		srcPath, err := filesdomain.ParsePath(srcRef.Path)
		if err != nil {
			return CopyOutput{}, err
		}
		if srcEntry, serr := x.d.CloudSpace.Stat(x.ctx, x.sc.Owner, srcPath); serr == nil {
			if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, srcPath.String()); err != nil {
				return CopyOutput{}, err
			}
			var dstPath filesdomain.Path
			if dstRef.Dir {
				dstPath, err = filesdomain.ParsePath(domain.JoinCloud(dstRef.Path, srcPath.Base()))
			} else {
				dstPath, err = filesdomain.ParsePath(dstRef.Path)
			}
			if err != nil {
				return CopyOutput{}, err
			}
			if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, dstPath.String()); err != nil {
				return CopyOutput{}, err
			}
			destURI := resourceuri.FormatSpace(dstPath.String())
			carry := func(tok filesdomain.EntryToken) {
				sw := spaceWorldKey(x.ctx, x.d.CloudSpace, x.sc.Owner)
				x.file = carryWitness(x.sc.Owner, x.sc.Files, sw, srcPath.String(), string(srcEntry.Token), dstPath.String(), func() (string, string) {
					return sw, string(tok)
				})
			}
			if srcPath == dstPath {
				x.stats.same()
				carry(srcEntry.Token)
				return x.copyResult(rawSrc, destURI), nil
			}
			tok, err := x.copyOneSpaceFile(x.ctx, srcEntry, dstPath)
			if err != nil {
				return CopyOutput{}, err
			}
			carry(tok)
			return x.copyResult(rawSrc, destURI), nil
		} else if !errors.Is(serr, filesdomain.ErrNotFound) {
			return CopyOutput{}, fmt.Errorf("stat %s: %w", rawSrc, serr)
		}
	}

	srcDir, err := filesdomain.ParseDir(srcRef.Path)
	if err != nil {
		return CopyOutput{}, err
	}
	dstDir, err := filesdomain.ParseDir(dstRef.Path)
	if err != nil {
		return CopyOutput{}, err
	}
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, srcDir.String()); err != nil {
		return CopyOutput{}, err
	}
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, dstDir.String()); err != nil {
		return CopyOutput{}, err
	}
	if !srcDir.IsRoot() && (dstDir.String() == srcDir.String() || strings.HasPrefix(dstDir.String(), srcDir.String()+"/")) {
		return CopyOutput{}, fmt.Errorf("cannot copy directory %s into itself (%s)", rawSrc, rawDest)
	}

	type item struct {
		src filesdomain.EntryView
		dst filesdomain.Path
	}
	var items []item
	var totalBytes int64
	err = x.d.CloudSpace.Walk(x.ctx, x.sc.Owner, srcDir, func(e filesdomain.EntryView) error {
		if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, e.Path.String()); err != nil {
			return err
		}
		rel := domain.PullRel(srcDir.String(), e.Path.String())
		dp, perr := filesdomain.ParsePath(domain.JoinCloud(dstDir.String(), rel))
		if perr != nil {
			return perr
		}
		if err := x.sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, dp.String()); err != nil {
			return err
		}
		items = append(items, item{src: e, dst: dp})
		totalBytes += e.Size
		return nil
	})
	if err != nil {
		return CopyOutput{}, fmt.Errorf("list space files: %w", err)
	}
	if len(items) == 0 {
		return CopyOutput{}, fmt.Errorf("%s: %w", rawSrc, filesdomain.ErrNotFound)
	}
	x.progress = newProgress(x.sc, x.d.Clock, len(items), totalBytes)
	defer x.progress.finish()

	g, gctx := errgroup.WithContext(x.ctx)
	g.SetLimit(domain.BulkConcurrency)
	for _, it := range items {
		safeGo(g, func() error {
			_, err := x.copyOneSpaceFile(gctx, it.src, it.dst)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return CopyOutput{}, err
	}
	return x.copyResult(rawSrc, resourceuri.FormatSpace(dstDir.String())), nil
}

func (x *transfer) copyOneSpaceFile(ctx context.Context, src filesdomain.EntryView, dst filesdomain.Path) (filesdomain.EntryToken, error) {
	existed := false
	if cur, err := x.d.CloudSpace.Stat(ctx, x.sc.Owner, dst); err == nil {
		existed = true
		if cur.Size == src.Size && cur.Hash == src.Hash {
			x.stats.same()
			x.progress.add(1, src.Size)
			return cur.Token, nil
		}
	} else if !errors.Is(err, filesdomain.ErrNotFound) {
		return "", err
	}
	check := x.sc.PathPolicy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: dst.String()})
	if copier, ok := x.d.CloudSpace.(interface {
		CopyEntry(ctx context.Context, owner kernel.OwnerID, src, dst filesdomain.Path, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	}); ok {
		ev, err := copier.CopyEntry(ctx, x.sc.Owner, src.Path, dst, check)
		if err != nil {
			return "", fmt.Errorf("copy %s to %s: %w", resourceuri.FormatSpace(src.Path.String()), resourceuri.FormatSpace(dst.String()), err)
		}
		x.stats.record(existed, resourceuri.FormatSpace(dst.String()))
		x.progress.add(1, src.Size)
		return ev.Token, nil
	}
	data, err := x.readRemote(ctx, src.Path)
	if err != nil {
		return "", err
	}
	mt := cmp.Or(src.MediaType, domain.UploadMediaType(dst.Base(), data))
	ev, err := spacePut(ctx, x.d.CloudSpace, x.sc.Owner, dst, data, mt, check)
	if err != nil {
		return "", fmt.Errorf("copy %s to %s: %w", resourceuri.FormatSpace(src.Path.String()), resourceuri.FormatSpace(dst.String()), err)
	}
	x.stats.record(existed, resourceuri.FormatSpace(dst.String()))
	x.progress.add(1, int64(len(data)))
	return ev.Token, nil
}

// copyWorldToWorld copies a file or directory within the active environment.
func (x *transfer) copyWorldToWorld(rawSrc, rawDest string) (CopyOutput, error) {
	if !x.sc.PathPolicy.AllowsSpace(toolrt.PathSpaceWorld) {
		return CopyOutput{}, fmt.Errorf("%w: world paths are outside run policy", toolrt.ErrPathDenied)
	}
	srcT, err := x.resolve(rawSrc)
	if err != nil {
		return CopyOutput{}, err
	}
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathRead, srcT.Path); err != nil {
		return CopyOutput{}, err
	}
	srcInfo, err := x.fs.Stat(x.ctx, srcT)
	if err != nil {
		return CopyOutput{}, fmt.Errorf("stat %s: %w", rawSrc, err)
	}
	dstT, err := x.resolve(rawDest)
	if err != nil {
		return CopyOutput{}, err
	}
	if !srcInfo.IsDir {
		if strings.HasSuffix(rawDest, "/") {
			dstT = child(dstT, path.Base(srcT.Path))
		} else if dstInfo, derr := x.fs.Stat(x.ctx, dstT); derr == nil && dstInfo.IsDir {
			dstT = child(dstT, path.Base(srcT.Path))
		} else if derr != nil && !errors.Is(derr, fs.ErrNotExist) {
			return CopyOutput{}, fmt.Errorf("stat %s: %w", rawDest, derr)
		}
		if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, dstT.Path); err != nil {
			return CopyOutput{}, err
		}
		wKey := worldKey(x.sc.World)
		if path.Clean(srcT.Path) == path.Clean(dstT.Path) {
			x.stats.same()
			x.file = carryWitness(x.sc.Owner, x.sc.Files, wKey, srcT.Path, string(srcInfo.Version), dstT.Path, func() (string, string) {
				return wKey, string(srcInfo.Version)
			})
			return x.copyResult(srcT.DisplayPath, dstT.DisplayPath), nil
		}
		if x.tooLarge(srcInfo.Size) {
			return CopyOutput{}, domain.FileTooLargeTransfer(srcT.DisplayPath, srcInfo.Size, x.d.MaxFileSize)
		}
		data, err := x.readLocal(x.ctx, srcT)
		if err != nil {
			return CopyOutput{}, err
		}
		existed := false
		if dstInfo, derr := x.fs.Stat(x.ctx, dstT); derr == nil && !dstInfo.IsDir {
			existed = true
			if dstInfo.Size == int64(len(data)) {
				if existing, rerr := x.readLocal(x.ctx, dstT); rerr == nil && bytes.Equal(existing, data) {
					x.stats.same()
					x.file = carryWitness(x.sc.Owner, x.sc.Files, wKey, srcT.Path, string(srcInfo.Version), dstT.Path, func() (string, string) {
						return wKey, string(dstInfo.Version)
					})
					return x.copyResult(srcT.DisplayPath, dstT.DisplayPath), nil
				}
			}
		}
		commitCtx := execenv.WithCommitCheck(x.ctx, func(ctx context.Context, publish func() error) error {
			return x.sc.PathPolicy.CommitAround(ctx, toolrt.WriteCommit{Space: toolrt.PathSpaceWorld, WorldKey: wKey, Target: dstT.Path}, publish)
		})
		dstVer, err := x.fs.Write(commitCtx, dstT, data, execenv.Any())
		if err != nil {
			return CopyOutput{}, fmt.Errorf("write %s: %w", dstT.DisplayPath, err)
		}
		x.stats.record(existed, dstT.DisplayPath)
		x.file = carryWitness(x.sc.Owner, x.sc.Files, wKey, srcT.Path, string(srcInfo.Version), dstT.Path, func() (string, string) {
			return wKey, string(dstVer)
		})
		return x.copyResult(srcT.DisplayPath, dstT.DisplayPath), nil
	}

	// Directory copy within World.
	if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, dstT.Path); err != nil {
		return CopyOutput{}, err
	}
	cleanSrc, cleanDst := path.Clean(srcT.Path), path.Clean(dstT.Path)
	if cleanDst == cleanSrc || strings.HasPrefix(cleanDst, cleanSrc+"/") {
		return CopyOutput{}, fmt.Errorf("cannot copy directory %s into itself (%s)", srcT.DisplayPath, dstT.DisplayPath)
	}
	srcFiles, truncated, err := x.walkLocal(srcT, x.hashLimit(), true)
	if err != nil {
		return CopyOutput{}, err
	}
	if truncated {
		return CopyOutput{}, fmt.Errorf("list local files: %w", errListTooLarge)
	}
	dstFiles, truncated, err := x.walkLocal(dstT, x.hashLimit(), true)
	if err != nil {
		return CopyOutput{}, err
	}
	if truncated {
		return CopyOutput{}, fmt.Errorf("list local files: %w", errListTooLarge)
	}
	rels := sortedRels(srcFiles)
	var totalBytes int64
	for _, rel := range rels {
		sf := srcFiles[rel]
		if x.tooLarge(sf.size) {
			return CopyOutput{}, domain.FileTooLargeTransfer(sf.t.DisplayPath, sf.size, x.d.MaxFileSize)
		}
		if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathRead, sf.t.Path); err != nil {
			return CopyOutput{}, err
		}
		if err := x.sc.PathPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, child(dstT, rel).Path); err != nil {
			return CopyOutput{}, err
		}
		totalBytes += sf.size
	}
	x.progress = newProgress(x.sc, x.d.Clock, len(rels), totalBytes)
	defer x.progress.finish()

	wKey := worldKey(x.sc.World)
	g, gctx := errgroup.WithContext(x.ctx)
	g.SetLimit(domain.BatchConcurrency)
	for _, rel := range rels {
		sf := srcFiles[rel]
		dt := child(dstT, rel)
		df, exists := dstFiles[rel]
		if exists && df.size == sf.size && sf.sum != nil && df.sum != nil && bytes.Equal(sf.sum, df.sum) {
			x.stats.same()
			x.progress.add(1, sf.size)
			continue
		}
		safeGo(g, func() error {
			data, err := x.readLocal(gctx, sf.t)
			if err != nil {
				return err
			}
			if exists && df.size == int64(len(data)) {
				sum := sha256.Sum256(data)
				if df.sum != nil && bytes.Equal(sum[:], df.sum) {
					x.stats.same()
					x.progress.add(1, int64(len(data)))
					return nil
				}
			}
			commitCtx := execenv.WithCommitCheck(gctx, func(ctx context.Context, publish func() error) error {
				return x.sc.PathPolicy.CommitAround(ctx, toolrt.WriteCommit{Space: toolrt.PathSpaceWorld, WorldKey: wKey, Target: dt.Path}, publish)
			})
			if _, err := x.fs.Write(commitCtx, dt, data, execenv.Any()); err != nil {
				return fmt.Errorf("write %s: %w", dt.DisplayPath, err)
			}
			x.stats.record(exists, dt.DisplayPath)
			x.progress.add(1, int64(len(data)))
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return CopyOutput{}, err
	}
	return x.copyResult(srcT.DisplayPath, dstT.DisplayPath), nil
}
