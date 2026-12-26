package app

import (
	"strings"
	"sync"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// cloudWorldPrefix distinguishes a cloud-space FileState.World ("space:<id>")
// from an execenv.World Ref ("<provider>:<handle>").
const cloudWorldPrefix = "space:"

func cloudWorldKey(spaceID string) string { return cloudWorldPrefix + spaceID }

func isCloudWorld(world string) bool { return strings.HasPrefix(world, cloudWorldPrefix) }

// worldKey names a world in a FileState: the Ref that reopens it, or ""
// for a world that is not addressable.
func worldKey(w execenv.World) string {
	r := w.Ref()
	if r == (execenv.Ref{}) {
		return ""
	}
	return r.Provider + ":" + r.Handle
}

// refOf parses a worldKey; provider ids hold no colon.
func refOf(key string) (execenv.Ref, bool) {
	p, h, ok := strings.Cut(key, ":")
	return execenv.Ref{Provider: p, Handle: h}, ok
}

// fileOp is one path's operation lock, shared by the calls that hold or
// wait for it. Two writes of one round never meet here: Write, Edit and Delete
// are not concurrent-safe, so the run loop runs each after the previous
// call's result has refreshed the read witness.
type fileOp struct {
	mu   sync.Mutex
	refs int
}

// fileOps serialises the file tools' operations on one (world, path)
// across every tool instance in the process. Other processes meet only at
// the write's IfVersion guard.
var fileOps = struct {
	sync.Mutex
	m map[string]*fileOp
}{m: map[string]*fileOp{}}

// lockFile holds the path's operation lock until the returned func is
// called; the entry is dropped with its last holder.
func lockFile(world, path string) func() {
	key := world + "\x00" + domain.CleanPath(path)
	fileOps.Lock()
	op := fileOps.m[key]
	if op == nil {
		op = &fileOp{}
		fileOps.m[key] = op
	}
	op.refs++
	fileOps.Unlock()
	op.mu.Lock()
	return func() {
		op.mu.Unlock()
		fileOps.Lock()
		if op.refs--; op.refs == 0 {
			delete(fileOps.m, key)
		}
		fileOps.Unlock()
	}
}

// seenFiles is the text of the version of each file a file tool last read
// or wrote in this process, so an Edit over an external change can show
// the model what changed since it saw the file. Scoped per (owner, world) so
// tenants cannot evict or read each other's cached file contents; each scope
// holds at most maxSeenFiles entries (FIFO) and at most maxSeenScopes scopes
// are retained in memory.
var seenFiles = struct {
	sync.Mutex
	scopes map[seenScope]*seenBucket
	order  []seenScope
}{scopes: map[seenScope]*seenBucket{}}

const (
	maxSeenFiles  = 256
	maxSeenScopes = 512
)

type seenScope struct {
	owner kernel.OwnerID
	world string
}

type seenBucket struct {
	m     map[string]seenFile
	order []string
}

type seenFile struct {
	version string
	text    domain.SeenText
}

// recordSeen remembers that (owner, world, p) holds normalized text at version.
func recordSeen(owner kernel.OwnerID, world, p, version, text string) {
	scope := seenScope{owner: owner, world: world}
	key := domain.CleanPath(p)
	seenFiles.Lock()
	defer seenFiles.Unlock()
	b, ok := seenFiles.scopes[scope]
	if !ok {
		if len(seenFiles.order) == maxSeenScopes {
			delete(seenFiles.scopes, seenFiles.order[0])
			seenFiles.order = seenFiles.order[1:]
		}
		b = &seenBucket{m: map[string]seenFile{}}
		seenFiles.scopes[scope] = b
		seenFiles.order = append(seenFiles.order, scope)
	}
	if _, exists := b.m[key]; !exists {
		if len(b.order) == maxSeenFiles {
			delete(b.m, b.order[0])
			b.order = b.order[1:]
		}
		b.order = append(b.order, key)
	}
	b.m[key] = seenFile{version: version, text: domain.Seen(text)}
}

// lookupSeen returns the text recorded for (owner, world, p) at version, nil
// when absent.
func lookupSeen(owner kernel.OwnerID, world, p, version string) *domain.SeenText {
	seenFiles.Lock()
	defer seenFiles.Unlock()
	b, ok := seenFiles.scopes[seenScope{owner: owner, world: world}]
	if !ok {
		return nil
	}
	s, ok := b.m[domain.CleanPath(p)]
	if !ok || version == "" || s.version != version {
		return nil
	}
	return &s.text
}

// saw records that the file holds text, normalized, at version v.
func (f worldFile) saw(v execenv.Version, text string) {
	recordSeen(f.owner, f.world, f.t.Path, string(v), text)
}

// seenAt is the text recorded for the file at version v, nil when there is
// none.
func (f worldFile) seenAt(v string) *domain.SeenText {
	return lookupSeen(f.owner, f.world, f.t.Path, v)
}
