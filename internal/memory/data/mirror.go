package data

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

const mirrorManifestFile = ".mochy-mirror.json"

type mirrorManifest struct {
	Version   int               `json:"version"`
	InstallID string            `json:"install_id"`
	Owner     string            `json:"owner"`
	ScopeID   string            `json:"scope_id"`
	ExportRev int64             `json:"export_rev"`
	Files     map[string]string `json:"files"`
}

// DirMirror performs one-way, manifest-tracked, atomic best-effort export of
// authoritative database cards (and derived summaries) to an optional desktop
// host directory. It serializes DB.Read snapshot capture + disk sync under mu
// (never holding mu inside any DB write transaction), confines all file I/O
// inside os.OpenRoot with explicit symlink and non-regular-file rejection,
// never overwrites or deletes unmanaged or user-edited files, and obeys the
// empty-dir invariant (never creating Dir while there are zero cards).
type DirMirror struct {
	mu        sync.Mutex
	db        store.DB
	read      app.ReadBinder
	dir       string
	installID string
	clock     kernel.Clock
	log       *slog.Logger
}

// NewDirMirror constructs a DirMirror for dir. Passing dir == "" returns nil
// (mirroring disabled cleanly).
func NewDirMirror(db store.DB, read app.ReadBinder, dir, installID string, clock kernel.Clock, log *slog.Logger) *DirMirror {
	if dir == "" {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	return &DirMirror{
		db:        db,
		read:      read,
		dir:       dir,
		installID: installID,
		clock:     clock,
		log:       log,
	}
}

// Sync captures a consistent single-query read-only DB snapshot and converges
// Dir onto it while preserving unmanaged and user-edited files.
func (m *DirMirror) Sync(ctx context.Context, o kernel.OwnerID, scopeID string) error {
	if m == nil || m.dir == "" {
		return nil
	}
	sc := domain.NormalizeScopeID(scopeID)
	m.mu.Lock()
	defer m.mu.Unlock()

	var snap domain.MirrorSnapshot
	if err := m.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		var err error
		snap, err = m.read(sn).ReadMirrorSnapshot(o, sc)
		return err
	}); err != nil {
		return err
	}

	if err := verifyNoSymlinkAncestors(m.dir); err != nil {
		return err
	}

	// Empty-dir invariant: never create Dir when there are zero cards and Dir
	// does not exist yet.
	dirInfo, statErr := os.Lstat(m.dir)
	dirExists := statErr == nil
	if errors.Is(statErr, fs.ErrNotExist) {
		if len(snap.Cards) == 0 {
			return nil
		}
	} else if statErr != nil {
		return wrap("stat mirror dir", statErr)
	} else if dirInfo.Mode()&fs.ModeSymlink != 0 || !dirInfo.IsDir() {
		return fmt.Errorf("memory: mirror root %q is not a real directory", m.dir)
	}

	var now time.Time
	if m.clock != nil {
		now = m.clock.Now().UTC()
	}
	desired := buildDesiredMirrorFiles(snap.Cards, now)

	// Reject case-insensitive path collisions within desired before touching disk.
	lowerDesired := map[string]string{}
	safeDesired := make(map[string][]byte, len(desired))
	for _, rel := range slices.Sorted(maps.Keys(desired)) {
		low := strings.ToLower(rel)
		if first, dup := lowerDesired[low]; dup {
			m.log.WarnContext(ctx, "memory: mirror skipped case-colliding path", "path", rel, "existing", first)
			continue
		}
		lowerDesired[low] = rel
		safeDesired[rel] = desired[rel]
	}

	if !dirExists {
		if len(safeDesired) == 0 {
			return nil
		}
		if err := createDirConfined(m.dir); err != nil {
			return wrap("create mirror dir", err)
		}
	}

	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return wrap("open mirror root", err)
	}
	defer root.Close()

	var prev mirrorManifest
	if dirExists {
		raw, err := readRegularFromRoot(root, mirrorManifestFile)
		if err == nil {
			prev, err = validateMirrorManifest(raw, m.dir, m.installID, o, sc)
			if err != nil {
				return err
			}
			if prev.ExportRev > snap.ExportRev {
				return nil
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return wrap("read mirror manifest", err)
		}
	}
	if prev.Files == nil {
		prev.Files = map[string]string{}
	}

	installID := m.installID
	if installID == "" {
		installID = prev.InstallID
	}
	if installID == "" {
		installID = "local"
	}

	// Track live managed files throughout the sync so an interrupted sync can
	// still persist manifest ownership of files already written/pruned without
	// advancing ExportRev past prev.ExportRev.
	liveFiles := maps.Clone(prev.Files)
	dirty := false
	writeManifest := func(rev int64) error {
		next := mirrorManifest{
			Version:   1,
			InstallID: installID,
			Owner:     string(o),
			ScopeID:   sc,
			ExportRev: rev,
			Files:     liveFiles,
		}
		rawManifest, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return wrap("encode mirror manifest", err)
		}
		rawManifest = append(rawManifest, '\n')
		return atomicWriteInRoot(root, mirrorManifestFile, rawManifest)
	}
	persistPartial := func(syncErr error) error {
		if dirty {
			if merr := writeManifest(prev.ExportRev); merr != nil {
				m.log.WarnContext(ctx, "memory: persist partial mirror manifest", "err", merr)
			}
		}
		return syncErr
	}

	// Step 1: Prune previously managed files no longer in desired (including
	// case-renamed paths such as Foo.md -> foo.md) BEFORE writing new files.
	// Any user-edited file whose on-disk SHA-256 diverges from prev.Files is
	// left untouched and recorded in blockedLower so case-colliding writes do
	// not clobber the user's edits on case-insensitive filesystems.
	blockedLower := map[string]string{}
	for _, oldRel := range slices.Sorted(maps.Keys(prev.Files)) {
		if _, exactKeep := safeDesired[oldRel]; exactKeep {
			continue
		}
		if err := verifySubpathNoSymlinkInRoot(root, oldRel); err != nil {
			blockedLower[strings.ToLower(oldRel)] = oldRel
			continue
		}
		onDisk, rerr := readRegularFromRoot(root, oldRel)
		if errors.Is(rerr, fs.ErrNotExist) {
			delete(liveFiles, oldRel)
			dirty = true
			continue
		}
		if rerr != nil {
			blockedLower[strings.ToLower(oldRel)] = oldRel
			continue
		}
		if sha256Hex(onDisk) != prev.Files[oldRel] {
			// User modified the file: preserve it and release management.
			delete(liveFiles, oldRel)
			dirty = true
			blockedLower[strings.ToLower(oldRel)] = oldRel
			continue
		}
		if err := root.Remove(oldRel); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return persistPartial(wrap("mirror remove "+oldRel, err))
		}
		delete(liveFiles, oldRel)
		dirty = true
		pruneEmptyParentsInRoot(root, filepath.Dir(oldRel))
	}

	// Step 2: Converge desired files onto disk.
	for _, rel := range slices.Sorted(maps.Keys(safeDesired)) {
		if blocker, blocked := blockedLower[strings.ToLower(rel)]; blocked {
			m.log.WarnContext(ctx, "memory: mirror skipped path colliding with preserved user file", "path", rel, "existing", blocker)
			continue
		}
		data := safeDesired[rel]
		newHash := sha256Hex(data)
		if err := verifySubpathNoSymlinkInRoot(root, rel); err != nil {
			m.log.WarnContext(ctx, "memory: mirror skipped symlinked path", "path", rel, "err", err)
			continue
		}
		prevHash, managed := prev.Files[rel]
		onDisk, rerr := readRegularFromRoot(root, rel)
		switch {
		case errors.Is(rerr, fs.ErrNotExist):
			if err := atomicWriteInRoot(root, rel, data); err != nil {
				return persistPartial(wrap("mirror write "+rel, err))
			}
			liveFiles[rel] = newHash
			dirty = true
		case rerr != nil:
			m.log.WarnContext(ctx, "memory: mirror skipped non-regular target", "path", rel, "err", rerr)
		case !managed:
			// Pre-existing unmanaged file: never overwrite or claim ownership.
		case sha256Hex(onDisk) != prevHash:
			// User edited this mirrored file on disk: preserve user's copy and
			// drop management so future syncs/resets never overwrite or delete it.
			delete(liveFiles, rel)
			dirty = true
		default:
			if newHash != prevHash {
				if err := atomicWriteInRoot(root, rel, data); err != nil {
					return persistPartial(wrap("mirror update "+rel, err))
				}
				dirty = true
			}
			liveFiles[rel] = newHash
		}
	}

	if err := writeManifest(snap.ExportRev); err != nil {
		return wrap("write mirror manifest", err)
	}
	return nil
}

func validateMirrorManifest(raw []byte, dir, installID string, o kernel.OwnerID, sc string) (mirrorManifest, error) {
	var m mirrorManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return mirrorManifest{}, fmt.Errorf("memory: corrupt mirror manifest in %q: %w", dir, err)
	}
	if m.Version != 1 {
		return mirrorManifest{}, fmt.Errorf("memory: unsupported mirror manifest version %d in %q", m.Version, dir)
	}
	if strings.TrimSpace(m.InstallID) == "" || strings.TrimSpace(m.Owner) == "" || strings.TrimSpace(m.ScopeID) == "" {
		return mirrorManifest{}, fmt.Errorf("memory: mirror manifest in %q missing required ownership fields", dir)
	}
	if installID != "" && m.InstallID != installID {
		return mirrorManifest{}, fmt.Errorf("memory: mirror directory %q belongs to another installation (%s != %s)", dir, m.InstallID, installID)
	}
	if m.Owner != string(o) {
		return mirrorManifest{}, fmt.Errorf("memory: mirror directory %q belongs to another owner", dir)
	}
	if m.ScopeID != sc {
		return mirrorManifest{}, fmt.Errorf("memory: mirror directory %q belongs to another scope", dir)
	}
	for rel := range m.Files {
		if err := domain.ValidateRelPath(rel); err != nil {
			return mirrorManifest{}, fmt.Errorf("memory: invalid path %q in mirror manifest: %w", rel, err)
		}
	}
	return m, nil
}

func buildDesiredMirrorFiles(cards []domain.CardRecord, now time.Time) map[string][]byte {
	out := make(map[string][]byte, len(cards)+2)
	if len(cards) == 0 {
		return out
	}
	bySection := map[string][]domain.CardEntry{}
	stats := make(map[string]domain.CardStats, len(cards))
	for _, rec := range cards {
		out[rec.RelPath] = []byte(rec.RawMarkdown)
		c, err := domain.ParseCard([]byte(rec.RawMarkdown))
		if err != nil {
			continue
		}
		bySection[rec.Section] = append(bySection[rec.Section], domain.CardEntry{
			RelPath: rec.RelPath,
			Card:    c,
			ModTime: rec.UpdatedAt,
		})
		stats[rec.RelPath] = domain.CardStats{
			Owner:      rec.Owner,
			ScopeID:    rec.ScopeID,
			RelPath:    rec.RelPath,
			LastUsedAt: rec.LastUsedAt,
			CreatedAt:  rec.CreatedAt,
		}
	}
	for sec, entries := range bySection {
		selected := domain.SelectActiveCards(entries, stats, now, len(entries))
		if rendered := domain.RenderSummary(selected, domain.SummaryMaxTokens, domain.SummaryMaxLines); rendered != "" {
			out[domain.SummaryRelPathOfSection(sec)] = []byte(rendered)
		}
	}
	return out
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// readRegularFromRoot reads rel inside root while verifying both Lstat (no
// symlink) and f.Stat() (regular file, matching inode) so FIFOs, devices, and
// symlinks are never opened or followed.
func readRegularFromRoot(root *os.Root, rel string) ([]byte, error) {
	lfi, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if lfi.Mode()&fs.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", rel)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ffi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !ffi.Mode().IsRegular() || !os.SameFile(lfi, ffi) {
		return nil, fmt.Errorf("file changed or not regular: %s", rel)
	}
	return io.ReadAll(f)
}

func atomicWriteInRoot(root *os.Root, rel string, data []byte) error {
	dir := filepath.Dir(rel)
	if dir != "." && dir != "" {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmpRel := ".mochy-tmp-" + hex.EncodeToString(rnd[:])
	if dir != "." && dir != "" {
		tmpRel = filepath.ToSlash(filepath.Join(dir, tmpRel))
	}
	f, err := root.OpenFile(tmpRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = root.Remove(tmpRel) // best-effort temp cleanup on failed write
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := root.Rename(tmpRel, rel); err != nil {
		return err
	}
	ok = true
	return nil
}

// verifyNoSymlinkAncestors rejects any existing symlink along dir or its
// ancestor directories (ignoring only macOS's standard root-level /var, /tmp,
// and /etc system aliases so temporary and system home paths remain valid).
func verifyNoSymlinkAncestors(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	clean := filepath.Clean(abs)
	for cur := clean; ; {
		if !isDarwinSystemAlias(cur) {
			fi, err := os.Lstat(cur)
			if err == nil {
				if fi.Mode()&fs.ModeSymlink != 0 {
					return fmt.Errorf("memory: symlink component %q in directory path %q", cur, dir)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

func isDarwinSystemAlias(p string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	return p == "/var" || p == "/tmp" || p == "/etc"
}

// createDirConfined creates dir beneath its deepest existing ancestor using
// os.OpenRoot so no intermediate component can traverse through a symlink.
func createDirConfined(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	clean := filepath.Clean(abs)
	existing := clean
	for {
		fi, err := os.Lstat(existing)
		if err == nil {
			if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
				return fmt.Errorf("memory: parent %q is not a real directory", existing)
			}
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return err
		}
		existing = parent
	}
	if existing == clean {
		return nil
	}
	rel, err := filepath.Rel(existing, clean)
	if err != nil {
		return err
	}
	parentRoot, err := os.OpenRoot(existing)
	if err != nil {
		return err
	}
	defer parentRoot.Close()
	return parentRoot.MkdirAll(filepath.ToSlash(rel), 0o755)
}

func verifySubpathNoSymlinkInRoot(root *os.Root, rel string) error {
	if err := domain.ValidateRelPath(rel); err != nil {
		return err
	}
	cur := ""
	for _, seg := range strings.Split(rel, "/") {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		fi, err := root.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("memory: symlink component in mirror path %q", rel)
		}
	}
	return nil
}

func pruneEmptyParentsInRoot(root *os.Root, dir string) {
	cur := filepath.ToSlash(filepath.Clean(dir))
	for cur != "." && cur != "" && cur != "/" {
		f, err := root.Open(cur)
		if err != nil {
			return
		}
		names, rerr := f.Readdirnames(1)
		_ = f.Close()
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return
		}
		if len(names) > 0 {
			return
		}
		if err := root.Remove(cur); err != nil {
			return
		}
		next := filepath.ToSlash(filepath.Dir(cur))
		if next == cur {
			return
		}
		cur = next
	}
}
