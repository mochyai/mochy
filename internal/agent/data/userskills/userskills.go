// Package userskills is agent's UserSkills on the owner's cloud space in
// files: one directory per skill holding SKILL.md. Manifest reads are cached
// in-process by immutable EntryView.Token so unchanged skills perform zero
// blob reads across rounds.
package userskills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
)

// userSkillsDir is where an owner's skills live in the cloud space.
const userSkillsDir = ".agents/skills"

// defaultCacheCap bounds the per-instance manifest cache.
const defaultCacheCap = 1024

// MaxSkillFileBytes caps the raw size of a user-uploaded SKILL.md read from
// cloud space so oversized manifests cannot exhaust memory.
const MaxSkillFileBytes = 512 << 10

// skillResourceDirs are the resource directories listed with a skill.
var skillResourceDirs = []string{"scripts", "references", "assets"}

type cacheKey struct {
	owner kernel.OwnerID
	token filesdomain.EntryToken
}

type cachedManifest struct {
	content []byte
	name    agentdomain.SkillName
	parsed  *agentdomain.Skill
}

// Skills lists the owner's skills. A skill's name is the one its SKILL.md
// declares, else its directory's; BasePath is its directory's space
// reference, so the model reads a resource with Read.
type Skills struct {
	listFn func(ctx context.Context, a filesdomain.Actor, dir filesdomain.Path, cursor string, limit int) (filesapp.Listing, error)
	readFn func(ctx context.Context, a filesdomain.Actor, p filesdomain.Path, offset, length int64) (filesdomain.EntryView, io.ReadCloser, error)

	mu       sync.RWMutex
	cache    map[cacheKey]cachedManifest
	ring     []cacheKey
	head     int
	cacheCap int
}

var _ agentapp.UserSkills = (*Skills)(nil)

func New(list *filesapp.ListSpace, read *filesapp.ReadEntry) *Skills {
	s := &Skills{
		cache:    make(map[cacheKey]cachedManifest),
		cacheCap: defaultCacheCap,
	}
	if list != nil {
		s.listFn = list.Do
	}
	if read != nil {
		s.readFn = read.Do
	}
	return s
}

type dirEntry struct {
	file        *agentapp.SkillFile
	token       filesdomain.EntryToken
	hasManifest bool
}

// List reads every skill directory's SKILL.md; of two declaring one name
// the later directory is kept. A SKILL.md that cannot be read is left out
// and its error returned beside the skills that could be read; a failed
// directory listing fails the whole List.
func (u *Skills) List(ctx context.Context, owner kernel.OwnerID) ([]agentapp.SkillFile, error) {
	if u.listFn == nil {
		return nil, nil
	}
	root, err := filesdomain.ParseDir(userSkillsDir)
	if err != nil {
		return nil, err
	}
	byDir := map[string]*dirEntry{}
	var dirs []string
	for cursor := ""; ; {
		l, err := u.listFn(ctx, filesdomain.Actor{Owner: owner}, root, cursor, filesapp.MaxListLimit)
		if err != nil {
			return nil, err
		}
		for _, e := range l.Entries {
			dir, rest, ok := strings.Cut(strings.TrimPrefix(e.Path.String(), userSkillsDir+"/"), "/")
			if !ok {
				continue
			}
			d := byDir[dir]
			if d == nil {
				d = &dirEntry{
					file: &agentapp.SkillFile{BasePath: resourceuri.FormatSpace(userSkillsDir + "/" + dir)},
				}
				byDir[dir] = d
				dirs = append(dirs, dir)
			}
			if rest == "SKILL.md" {
				d.hasManifest = true
				d.token = e.Token
				continue
			}
			if res, _, deeper := strings.Cut(rest, "/"); deeper && slices.Contains(skillResourceDirs, res) {
				d.file.Resources = append(d.file.Resources, rest)
			}
		}
		if cursor = l.Next; cursor == "" {
			break
		}
	}
	var out []agentapp.SkillFile
	var unread []error
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		d := byDir[dir]
		if !d.hasManifest {
			continue
		}
		m, ok, err := u.manifest(ctx, owner, dir, d.token)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			unread = append(unread, fmt.Errorf("read skill %s: %w", dir, err))
			continue
		}
		if !ok {
			continue
		}
		f := *d.file
		f.Content = m.content
		if m.name != "" {
			f.Name = m.name
		} else {
			f.Name = agentdomain.SkillName(dir)
		}
		if m.parsed != nil {
			parsed := *m.parsed
			f.Parsed = &parsed
		}
		out = slices.DeleteFunc(out, func(x agentapp.SkillFile) bool { return x.Name == f.Name })
		out = append(out, f)
	}
	return out, errors.Join(unread...)
}

// manifest returns the SKILL.md of the owner's skill directory dir, serving
// from the immutable EntryView.Token cache when available.
func (u *Skills) manifest(ctx context.Context, owner kernel.OwnerID, dir string, tok filesdomain.EntryToken) (cachedManifest, bool, error) {
	if tok != "" {
		if m, ok := u.getCached(cacheKey{owner: owner, token: tok}); ok {
			return m, true, nil
		}
	}
	if u.readFn == nil {
		return cachedManifest{}, false, nil
	}
	p, err := filesdomain.ParsePath(userSkillsDir + "/" + dir + "/SKILL.md")
	if err != nil {
		return cachedManifest{}, false, nil
	}
	ev, rc, err := u.readFn(ctx, filesdomain.Actor{Owner: owner}, p, 0, filesapp.WholeFile)
	if errors.Is(err, filesdomain.ErrNotFound) {
		return cachedManifest{}, false, nil
	}
	if err != nil {
		return cachedManifest{}, false, err
	}
	defer rc.Close()
	if ev.Size > MaxSkillFileBytes {
		return cachedManifest{}, false, fmt.Errorf("%w: SKILL.md exceeds %d bytes", agentdomain.ErrSkillManifest, MaxSkillFileBytes)
	}
	b, err := io.ReadAll(io.LimitReader(rc, MaxSkillFileBytes+1))
	if err != nil {
		return cachedManifest{}, false, err
	}
	if len(b) > MaxSkillFileBytes {
		return cachedManifest{}, false, fmt.Errorf("%w: SKILL.md exceeds %d bytes", agentdomain.ErrSkillManifest, MaxSkillFileBytes)
	}
	m := cachedManifest{content: b}
	if s, err := agentapp.ParseSkill(agentdomain.SourceUser, b); err == nil {
		m.name = s.Name
		m.parsed = &s
	} else {
		m.name = agentapp.SkillManifestName(b)
	}
	keyTok := ev.Token
	if keyTok == "" {
		keyTok = tok
	}
	u.putCached(cacheKey{owner: owner, token: keyTok}, m)
	return m, true, nil
}

func (u *Skills) getCached(k cacheKey) (cachedManifest, bool) {
	u.mu.RLock()
	m, ok := u.cache[k]
	u.mu.RUnlock()
	return m, ok
}

func (u *Skills) putCached(k cacheKey, v cachedManifest) {
	if u.cacheCap <= 0 || k.token == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.cache == nil {
		u.cache = make(map[cacheKey]cachedManifest)
	}
	if _, exists := u.cache[k]; exists {
		return
	}
	if len(u.ring) < u.cacheCap {
		u.ring = append(u.ring, k)
	} else {
		delete(u.cache, u.ring[u.head])
		u.ring[u.head] = k
		u.head = (u.head + 1) % u.cacheCap
	}
	u.cache[k] = v
}
