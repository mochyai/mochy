//go:build darwin || linux || windows

package hostexec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mochyai/mochy/internal/kernel"
)

// worldRec is <dir>/worlds/<hash(key)>/world.json. The root is a directory
// the user approved; the world never owns it.
type worldRec struct {
	Key  string `json:"key"`
	Inc  string `json:"inc"`
	Root string `json:"root"`
}

func hashName(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}

func (e *Executor) worldDir(key string) string {
	return filepath.Join(e.dir, "worlds", hashName(key))
}

func (e *Executor) loadWorld(key string) (worldRec, bool, error) {
	var w worldRec
	b, err := readRecord(filepath.Join(e.worldDir(key), "world.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return w, false, nil
	}
	if err != nil {
		return w, false, err
	}
	return w, true, json.Unmarshal(b, &w)
}

// lookup returns the live world of ref, or CodeWorldGone.
func (e *Executor) lookup(ref World) (worldRec, error) {
	w, ok, err := e.loadWorld(ref.Key)
	if err != nil {
		return w, err
	}
	if !ok || w.Inc != ref.Inc {
		return w, refuse(CodeWorldGone, "world %q", ref.Key)
	}
	return w, nil
}

func (e *Executor) ensure(r EnsureReq) (EnsureRes, error) {
	if r.Key == "" {
		return EnsureRes{}, refuse(CodeInvalid, "world key required")
	}
	e.wmu.Lock()
	defer e.wmu.Unlock()
	w, ok, err := e.loadWorld(r.Key)
	if err != nil {
		return EnsureRes{}, err
	}
	if r.Check != "" {
		if !ok || w.Inc != r.Check {
			return EnsureRes{}, refuse(CodeWorldGone, "world %q", r.Key)
		}
		return EnsureRes{Inc: w.Inc}, nil
	}
	if r.Root == "" {
		r.Root = e.root
	}
	root, err := canonicalRoot(r.Root)
	if err != nil {
		return EnsureRes{}, err
	}
	if ok {
		if w.Root != root {
			return EnsureRes{}, refuse(CodeInvalid, "world %q is bound to another root", r.Key)
		}
		return EnsureRes{Inc: w.Inc}, nil
	}
	w = worldRec{Key: r.Key, Inc: newInc(), Root: root}
	if err := os.MkdirAll(filepath.Join(e.worldDir(r.Key), "procs"), 0o700); err != nil {
		return EnsureRes{}, err
	}
	b, err := json.Marshal(w)
	if err != nil {
		return EnsureRes{}, err
	}
	return EnsureRes{Inc: w.Inc}, writeAtomic(filepath.Join(e.worldDir(r.Key), "world.json"), b)
}

// canonicalRoot requires an existing directory and resolves its symlinks,
// so containment checks compare real paths.
func canonicalRoot(root string) (string, error) {
	if root == "" || !filepath.IsAbs(root) {
		return "", refuse(CodeInvalid, "root %q must be an absolute path", root)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", refuse(CodeInvalid, "root %q: %v", root, err)
	}
	fi, err := os.Stat(real)
	if err != nil || !fi.IsDir() {
		return "", refuse(CodeInvalid, "root %q is not a directory", root)
	}
	return real, nil
}

func newInc() string {
	return kernel.RandomHex(8)
}

// destroy kills every process and terminal of the world and deletes its
// records. The root is left as it is. A gone world is a no-op.
func (e *Executor) destroy(ref World) error {
	e.wmu.Lock()
	defer e.wmu.Unlock()
	if _, err := e.lookup(ref); err != nil {
		var re *Error
		if errors.As(err, &re) {
			return nil
		}
		return err
	}
	dir := e.worldDir(ref.Key)
	lives := map[string]*live{}
	e.pmu.Lock()
	for _, rec := range e.records(dir) {
		lives[rec] = e.live[rec]
		delete(e.live, rec)
	}
	e.pmu.Unlock()
	for rec, l := range lives {
		e.stopRecord(rec, l)
	}
	e.pmu.Lock()
	err := removeRec(dir)
	e.pmu.Unlock()
	e.notify()
	return err
}

// records lists the process record directories of a world directory.
func (e *Executor) records(dir string) []string {
	ents, _ := os.ReadDir(filepath.Join(dir, "procs")) // missing procs dir simply yields zero records
	out := make([]string, 0, len(ents))
	for _, d := range ents {
		out = append(out, filepath.Join(dir, "procs", d.Name()))
	}
	return out
}

// writeAtomic replaces path with b through a sibling temp file.
func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
