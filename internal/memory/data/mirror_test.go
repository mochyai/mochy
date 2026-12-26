package data_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestDirMirrorManifestSafety(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		mirrorDir := filepath.Join(t.TempDir(), "memories")
		m := memorydata.NewDirMirror(db, memorydata.ReadBinder(db), mirrorDir, "inst-a", f.clock, nil)

		// 1. Empty-dir invariant: 0 cards + missing dir -> dir is NOT created.
		must(t, "sync empty", m.Sync(f.ctx(), f.owner, domain.DefaultScopeID))
		if _, err := os.Stat(mirrorDir); !os.IsNotExist(err) {
			t.Fatalf("empty-dir invariant violated: %v", err)
		}

		// 2. Pre-existing unmanaged file is preserved on sync and Reset.
		unmanagedRel := domain.GlobalCardsPrefix + "unmanaged.md"
		unmanagedPath := filepath.Join(mirrorDir, filepath.FromSlash(unmanagedRel))
		must(t, "mkdir unmanaged", os.MkdirAll(filepath.Dir(unmanagedPath), 0o755))
		must(t, "write unmanaged", os.WriteFile(unmanagedPath, []byte("my personal unmanaged notes\n"), 0o600))

		// Write two DB cards (one colliding with unmanagedRel, one new).
		f.putCard(unmanagedRel, domain.Card{
			ID: "c-u", Title: "DB Copy", Summary: "db copy", Origin: domain.OriginBackground, UpdatedAt: start, Body: "db version",
		})
		managedRel := domain.GlobalCardsPrefix + "managed.md"
		f.putCard(managedRel, domain.Card{
			ID: "c-m", Title: "Managed", Summary: "managed summary", Origin: domain.OriginBackground, UpdatedAt: start, Body: "v1 body",
		})
		must(t, "sync with cards", m.Sync(f.ctx(), f.owner, domain.DefaultScopeID))

		// Unmanaged file must NOT be overwritten; managed file + global/summary.md are written.
		gotUnmanaged, err := os.ReadFile(unmanagedPath)
		must(t, "read unmanaged", err)
		if string(gotUnmanaged) != "my personal unmanaged notes\n" {
			t.Fatalf("unmanaged file overwritten: %q", gotUnmanaged)
		}
		managedPath := filepath.Join(mirrorDir, filepath.FromSlash(managedRel))
		gotManaged, err := os.ReadFile(managedPath)
		must(t, "read managed", err)
		if !strings.Contains(string(gotManaged), "v1 body") {
			t.Fatalf("managed file content = %q", gotManaged)
		}
		summaryPath := filepath.Join(mirrorDir, filepath.FromSlash(domain.GlobalSummaryRelPath))
		if sumBytes, err := os.ReadFile(summaryPath); err != nil || !strings.Contains(string(sumBytes), "Managed") {
			t.Fatalf("mirrored summary = (%q, %v)", sumBytes, err)
		}

		// 3. Ownership mismatch (different install_id or owner) is refused by
		//    BOTH DirMirror.Sync AND LocalSeedSource.ReadAll.
		otherInst := memorydata.NewDirMirror(db, memorydata.ReadBinder(db), mirrorDir, "inst-other", f.clock, nil)
		if err := otherInst.Sync(f.ctx(), f.owner, domain.DefaultScopeID); err == nil {
			t.Fatal("expected ownership mismatch error for different install_id")
		}
		if _, err := (memorydata.LocalSeedSource{Dir: mirrorDir, InstallID: "inst-other"}).ReadAll(f.ctx(), f.owner); err == nil {
			t.Fatal("expected LocalSeedSource to refuse foreign install_id manifest")
		}
		peer := f.peer()
		if err := m.Sync(f.ctx(), peer.owner, domain.DefaultScopeID); err == nil {
			t.Fatal("expected ownership mismatch error for different owner")
		}
		if _, err := (memorydata.LocalSeedSource{Dir: mirrorDir, InstallID: "inst-a"}).ReadAll(f.ctx(), peer.owner); err == nil {
			t.Fatal("expected LocalSeedSource to refuse foreign owner manifest")
		}

		// 4. User-edited mirrored file is preserved on DB update AND on Reset.
		editedRel := domain.GlobalCardsPrefix + "edited.md"
		f.putCard(editedRel, domain.Card{
			ID: "c-e", Title: "Edited", Summary: "edit me", Origin: domain.OriginBackground, UpdatedAt: start, Body: "original",
		})
		must(t, "sync before user edit", m.Sync(f.ctx(), f.owner, domain.DefaultScopeID))
		editedPath := filepath.Join(mirrorDir, filepath.FromSlash(editedRel))
		must(t, "user edits mirrored file", os.WriteFile(editedPath, []byte("user local edit\n"), 0o600))

		// Update DB card -> mirror must NOT clobber user's edit.
		f.putCard(editedRel, domain.Card{
			ID: "c-e", Title: "Edited v2", Summary: "db updated", Origin: domain.OriginBackground, UpdatedAt: start, Body: "db v2 overwrites nothing",
		})
		must(t, "sync after db update", m.Sync(f.ctx(), f.owner, domain.DefaultScopeID))
		if b, err := os.ReadFile(editedPath); err != nil || string(b) != "user local edit\n" {
			t.Fatalf("user-edited file clobbered on DB update: (%q, %v)", b, err)
		}

		// Reset -> managed.md is pruned, edited.md and unmanaged.md survive untouched!
		must(t, "reset", f.svc.Reset(f.ctx(), f.owner))
		must(t, "sync after reset", m.Sync(f.ctx(), f.owner, domain.DefaultScopeID))
		if _, err := os.Stat(managedPath); !os.IsNotExist(err) {
			t.Fatalf("managed card should have been pruned after reset: %v", err)
		}
		if _, err := os.Stat(summaryPath); !os.IsNotExist(err) {
			t.Fatalf("managed summary should have been pruned after reset: %v", err)
		}
		if b, err := os.ReadFile(editedPath); err != nil || string(b) != "user local edit\n" {
			t.Fatalf("user-edited file lost or modified after reset: (%q, %v)", b, err)
		}
		if b, err := os.ReadFile(unmanagedPath); err != nil || string(b) != "my personal unmanaged notes\n" {
			t.Fatalf("unmanaged file lost or modified after reset: (%q, %v)", b, err)
		}
	})
}

// Symlinked root, symlinked parent ancestor, symlinked card file, symlinked
// manifest, path traversal inside manifest (../), bad manifest version/missing
// ownership fields, case-change Foo.md -> foo.md, Reset during active export,
// and LocalSeedSource read error propagation.
func TestDirMirrorAndSeedSecurityEdges(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		// 1. Symlinked root and symlinked parent ancestor are rejected.
		realBase := t.TempDir()
		realParent := filepath.Join(realBase, "real-parent")
		must(t, "mkdir realParent", os.MkdirAll(realParent, 0o755))
		symParent := filepath.Join(realBase, "sym-parent")
		must(t, "symlink parent", os.Symlink(realParent, symParent))

		f.putCard(domain.GlobalCardsPrefix+"a.md", domain.Card{
			ID: "c-a", Title: "A", Summary: "s", Origin: domain.OriginBackground, UpdatedAt: start, Body: "b",
		})
		if err := memorydata.NewDirMirror(db, memorydata.ReadBinder(db), symParent, "inst-s", f.clock, nil).Sync(f.ctx(), f.owner, domain.DefaultScopeID); err == nil {
			t.Fatal("expected symlink mirror root to be rejected")
		}
		nestedUnderSym := filepath.Join(symParent, "memories")
		if err := memorydata.NewDirMirror(db, memorydata.ReadBinder(db), nestedUnderSym, "inst-s", f.clock, nil).Sync(f.ctx(), f.owner, domain.DefaultScopeID); err == nil {
			t.Fatal("expected symlinked parent ancestor to be rejected")
		}
		if _, err := (memorydata.LocalSeedSource{Dir: nestedUnderSym, InstallID: "inst-s"}).ReadAll(f.ctx(), f.owner); err == nil {
			t.Fatal("expected LocalSeedSource to reject symlinked parent ancestor")
		}

		// 2. Symlinked manifest and manifest with "../" traversal or missing
		//    ownership fields / wrong version are rejected.
		outside := filepath.Join(t.TempDir(), "outside.json")
		must(t, "write outside", os.WriteFile(outside, []byte(`{"version":1,"install_id":"inst-m","owner":"`+string(f.owner)+`","scope_id":"default","export_rev":0,"files":{}}`), 0o600))
		symManifestDir := filepath.Join(t.TempDir(), "sym-manifest")
		must(t, "mkdir symManifestDir", os.MkdirAll(symManifestDir, 0o755))
		must(t, "symlink manifest", os.Symlink(outside, filepath.Join(symManifestDir, ".mochy-mirror.json")))
		if err := memorydata.NewDirMirror(db, memorydata.ReadBinder(db), symManifestDir, "inst-m", f.clock, nil).Sync(f.ctx(), f.owner, domain.DefaultScopeID); err == nil {
			t.Fatal("expected symlinked manifest to be rejected")
		}
		if _, err := (memorydata.LocalSeedSource{Dir: symManifestDir, InstallID: "inst-m"}).ReadAll(f.ctx(), f.owner); err == nil {
			t.Fatal("expected LocalSeedSource to reject symlinked manifest")
		}

		for name, raw := range map[string]string{
			"traversal":     `{"version":1,"install_id":"inst-x","owner":"` + string(f.owner) + `","scope_id":"default","export_rev":0,"files":{"../escape.md":"abc"}}`,
			"empty_install": `{"version":1,"install_id":"","owner":"` + string(f.owner) + `","scope_id":"default","export_rev":0,"files":{}}`,
			"bad_version":   `{"version":2,"install_id":"inst-x","owner":"` + string(f.owner) + `","scope_id":"default","export_rev":0,"files":{}}`,
			"empty_owner":   `{"version":1,"install_id":"inst-x","owner":"","scope_id":"default","export_rev":0,"files":{}}`,
		} {
			badDir := filepath.Join(t.TempDir(), name)
			must(t, "mkdir "+name, os.MkdirAll(badDir, 0o755))
			must(t, "write "+name, os.WriteFile(filepath.Join(badDir, ".mochy-mirror.json"), []byte(raw), 0o600))
			if err := memorydata.NewDirMirror(db, memorydata.ReadBinder(db), badDir, "inst-x", f.clock, nil).Sync(f.ctx(), f.owner, domain.DefaultScopeID); err == nil {
				t.Fatalf("manifest case %s: expected Sync rejection", name)
			}
			if _, err := (memorydata.LocalSeedSource{Dir: badDir, InstallID: "inst-x"}).ReadAll(f.ctx(), f.owner); err == nil {
				t.Fatalf("manifest case %s: expected LocalSeedSource rejection", name)
			}
		}

		// 3. Symlinked card target inside mirror dir is skipped without modifying outside target.
		cardSymDir := filepath.Join(t.TempDir(), "card-sym")
		outsideTarget := filepath.Join(t.TempDir(), "victim.md")
		must(t, "write victim", os.WriteFile(outsideTarget, []byte("untouched\n"), 0o600))
		must(t, "mkdir global cards", os.MkdirAll(filepath.Join(cardSymDir, "global", "cards"), 0o755))
		must(t, "symlink card", os.Symlink(outsideTarget, filepath.Join(cardSymDir, "global", "cards", "a.md")))
		must(t, "sync with symlinked card", memorydata.NewDirMirror(db, memorydata.ReadBinder(db), cardSymDir, "inst-cs", f.clock, nil).Sync(f.ctx(), f.owner, domain.DefaultScopeID))
		if b, err := os.ReadFile(outsideTarget); err != nil || string(b) != "untouched\n" {
			t.Fatalf("symlinked card target modified: (%q, %v)", b, err)
		}

		// 4. Case-change rename (Foo.md -> foo.md) converges cleanly without
		//    pruning the newly written lowercase card.
		caseDir := filepath.Join(t.TempDir(), "case-rename")
		caseMirror := memorydata.NewDirMirror(db, memorydata.ReadBinder(db), caseDir, "inst-case", f.clock, nil)
		fooUpper := domain.GlobalCardsPrefix + "Foo.md"
		fooLower := domain.GlobalCardsPrefix + "foo.md"
		recUpper := f.putCard(fooUpper, domain.Card{
			ID: "c-case", Title: "Case", Summary: "upper", Origin: domain.OriginBackground, UpdatedAt: start, Body: "upper body",
		})
		must(t, "sync upper", caseMirror.Sync(f.ctx(), f.owner, domain.DefaultScopeID))
		must(t, "delete upper", f.cards.Delete(f.ctx(), app.DeleteCardReq{Owner: f.owner, RelPath: fooUpper, ExpectedHash: recUpper.ContentHash}))
		f.putCard(fooLower, domain.Card{
			ID: "c-case", Title: "Case", Summary: "lower", Origin: domain.OriginBackground, UpdatedAt: start, Body: "lower body",
		})
		must(t, "sync lower", caseMirror.Sync(f.ctx(), f.owner, domain.DefaultScopeID))
		gotLower, err := os.ReadFile(filepath.Join(caseDir, filepath.FromSlash(fooLower)))
		must(t, "read lower", err)
		if !strings.Contains(string(gotLower), "lower body") {
			t.Fatalf("case-changed file content = %q, want lower body", gotLower)
		}
		rawM, err := os.ReadFile(filepath.Join(caseDir, ".mochy-mirror.json"))
		must(t, "read case manifest", err)
		var parsed struct {
			Files map[string]string `json:"files"`
		}
		must(t, "unmarshal case manifest", json.Unmarshal(rawM, &parsed))
		if _, hasUpper := parsed.Files[fooUpper]; hasUpper {
			t.Fatalf("manifest still tracks stale upper-case key %s: %+v", fooUpper, parsed.Files)
		}
		if _, hasLower := parsed.Files[fooLower]; !hasLower {
			t.Fatalf("manifest missing lowercase key %s: %+v", fooLower, parsed.Files)
		}

		// 5. Sync barrier: Reset races during active mirror export; the stale
		//    snapshot finishes first, then the post-Reset mirror converges disk
		//    to empty, and a delayed stale snapshot cannot overwrite newer ExportRev.
		raceDir := filepath.Join(t.TempDir(), "reset-race")
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		baseRead := memorydata.ReadBinder(db)
		pausedRead := func(sn store.Snapshot) app.V2ReadRepo {
			return &mirrorPauseRepo{
				V2ReadRepo: baseRead(sn),
				onSnap: func() {
					once.Do(func() {
						close(entered)
						<-release
					})
				},
			}
		}
		raceMirror := memorydata.NewDirMirror(db, pausedRead, raceDir, "inst-race", f.clock, nil)
		done := make(chan error, 1)
		go func() { done <- raceMirror.Sync(f.ctx(), f.owner, domain.DefaultScopeID) }()
		<-entered
		must(t, "reset during active export", f.svc.Reset(f.ctx(), f.owner))
		close(release)
		must(t, "first sync completes", <-done)
		must(t, "post-reset sync converges", raceMirror.Sync(f.ctx(), f.owner, domain.DefaultScopeID))
		if _, err := os.Stat(filepath.Join(raceDir, filepath.FromSlash(fooLower))); !os.IsNotExist(err) {
			t.Fatalf("stale card survived post-reset sync: %v", err)
		}

		// 6. LocalSeedSource propagates read error on unreadable candidate file
		//    instead of silently skipping it.
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			unreadableDir := filepath.Join(t.TempDir(), "unreadable")
			must(t, "mkdir unreadable", os.MkdirAll(filepath.Join(unreadableDir, "global", "cards"), 0o755))
			badFile := filepath.Join(unreadableDir, "global", "cards", "secret.md")
			must(t, "write secret", os.WriteFile(badFile, []byte("cannot read"), 0o000))
			t.Cleanup(func() { _ = os.Chmod(badFile, 0o600) })
			if _, err := (memorydata.LocalSeedSource{Dir: unreadableDir, InstallID: "inst-u"}).ReadAll(f.ctx(), f.owner); err == nil {
				t.Fatal("expected LocalSeedSource to propagate read error on chmod 000 file")
			}
		}
	})
}

type mirrorPauseRepo struct {
	app.V2ReadRepo
	onSnap func()
}

func (r *mirrorPauseRepo) ReadMirrorSnapshot(o kernel.OwnerID, scopeID string) (domain.MirrorSnapshot, error) {
	snap, err := r.V2ReadRepo.ReadMirrorSnapshot(o, scopeID)
	if err == nil && r.onSnap != nil {
		r.onSnap()
	}
	return snap, err
}
