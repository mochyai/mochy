package execenv

import (
	"context"
	"io/fs"
	"time"
)

// World is an opened execution world. It borrows the Provisioner's identity
// and never creates a world itself.
type World interface {
	Capabilities() Capabilities
	FS() FS
	Process() Process
	// Browser returns the world's optional file browser, or (nil, nil) when
	// unsupported. A lazy World may open the world on ctx before reporting it.
	Browser(ctx context.Context) (Browser, error)
	// Ref returns a reference that reopens this world (D-int-24). A lazy
	// World returns the zero Ref until its first successful Ensure. After any
	// successful Process.Start, Ref is non-zero and Provisioner.Open(Ref())
	// opens the same world. A world that is not addressable returns zero.
	Ref() Ref
}

// Capabilities declares which halves a World supports; a missing half
// returns ErrUnsupported from every method.
type Capabilities struct{ FS, Process bool }

// FS describes file operations on an opened World. Ordinary host and sandbox
// worlds write in place (following symlinks, keeping hard links, mode, and
// owner). Confined directory-root worlds (Capabilities{FS: true, Process: false})
// and explicitly configured atomic confined subtrees enforce os.Root path
// containment, reject symlinks, and publish via temporary file plus atomic
// link/rename.
// A relative path starts at the root; an absolute path is used as given.
//
// A missing file is an error matching fs.ErrNotExist, distinct from
// ErrNotFound, which means the world itself is gone.
type FS interface {
	// Resolve only normalizes the path. DisplayPath is relative for a path
	// inside the root and absolute outside it. Only a scratch world confines
	// paths to its root (D-int-31); it returns ErrOutsideRoot.
	Resolve(ctx context.Context, path string) (Target, error)
	Stat(ctx context.Context, t Target) (Info, error)
	// Read returns at most max bytes from off, possibly fewer (one transfer
	// chunk), and the Version of the whole file the bytes were read from.
	// ReadFile loops it.
	Read(ctx context.Context, t Target, off, max int64) ([]byte, Version, error)
	// Write sets the file's content if g holds, creating it 0644 with its
	// missing parent directories. A change made before the check returns
	// ErrVersionConflict.
	Write(ctx context.Context, t Target, data []byte, g Guard) (Version, error)
	Remove(ctx context.Context, t Target, g Guard) error
	ReadDir(ctx context.Context, t Target) ([]Info, error)
	// Walk visits regular files under the directory t in deterministic
	// name-sorted depth-first order without following symlinks, skipping
	// unreadable subdirectories unless spec.FailOnUnreadable is set. A
	// missing t returns fs.ErrNotExist. Reaching spec.MaxMatches,
	// spec.MaxBytes, or a provider walk deadline stops cleanly and returns
	// the collected entries with Truncated=true.
	Walk(ctx context.Context, t Target, spec WalkSpec) (WalkResult, error)
	// Extensions returns the optional FS capabilities supported by this world
	// (nil fields mean unsupported). A lazy FS opens the world on ctx first so
	// negotiated capabilities are reported accurately.
	Extensions(ctx context.Context) (FSExtensions, error)
}

// WalkSpec bounds and filters FS.Walk.
type WalkSpec struct {
	// MatchRegex, when non-empty, keeps only regular files whose
	// slash-separated path relative to t matches at least one Go RE2
	// regular expression. Empty matches every regular file.
	MatchRegex []string
	// HashUpTo computes SHA-256 for matched regular files whose size is at
	// most HashUpTo bytes. Zero disables hashing.
	HashUpTo int64
	// MaxMatches caps the number of matched entries returned (Truncated=true
	// when more matches exist). Zero means no count cap.
	MaxMatches int
	// MaxBytes caps the estimated listing size (entry overhead plus path
	// length) and stops with Truncated=true when exceeded. Zero uses only
	// the provider's transport ceiling.
	MaxBytes int64
	// FailOnUnreadable returns an error when a subdirectory cannot be read
	// instead of silently skipping it.
	FailOnUnreadable bool
}

// WalkEntry is one matched regular file reported by FS.Walk.
type WalkEntry struct {
	Rel     string
	Size    int64
	ModTime time.Time
	SHA256  []byte
}

// WalkResult is the output of FS.Walk.
type WalkResult struct {
	Entries   []WalkEntry
	Truncated bool
}

// Searcher is an optional FS capability (exposed via FS.Extensions) that
// searches file contents on its own host, as rg does, without a shell. An FS
// without it, or whose Grep returns ErrUnsupported, leaves the search to a
// command in the world. A search that cannot run as asked (a bad pattern, glob
// or type, a missing path) is an error, never an empty result.
type Searcher interface {
	Grep(ctx context.Context, q GrepQuery) (GrepResult, error)
}

// Renamer is an optional FS capability (exposed via FS.Extensions) that
// renames or moves a file or directory within the same world without copying
// bytes through the caller. An FS without it, or whose Rename returns
// ErrUnsupported (for example a directory rename on an older remote daemon),
// leaves the move to copy+remove.
//
// srcGuard constrains src (a directory rejects any non-Any srcGuard with
// ErrVersionConflict). dstGuard constrains dst (e.g. CreateIfAbsent refuses
// overwriting an existing destination, or IfVersion requires a matching
// destination version). Missing parent directories of dst are created after
// guards pass. A missing src returns fs.ErrNotExist (or ErrVersionConflict
// when srcGuard requires a version); a guard failure returns ErrVersionConflict.
type Renamer interface {
	Rename(ctx context.Context, src, dst Target, srcGuard, dstGuard Guard) error
}

// GrepMode is what a search prints, in rg's format: matching lines, the
// names of matching files, or a count per file.
type GrepMode string

const (
	GrepContent GrepMode = "content"
	GrepFiles   GrepMode = "files_with_matches"
	GrepCount   GrepMode = "count"
)

// GrepQuery is one search. Path is resolved as FS paths are and printed as
// given, slash-separated: "." prints names relative to the root. Globs are
// rg --glob overrides; Before, After and LineNumbers apply to GrepContent.
type GrepQuery struct {
	Path        string
	Pattern     string
	Globs       []string
	Type        string
	Mode        GrepMode
	IgnoreCase  bool
	Multiline   bool
	LineNumbers bool
	Before      int
	After       int
}

// GrepResult is the output as rg prints it; Truncated: it was cut at a
// line.
type GrepResult struct {
	Output    string
	Truncated bool
}

// Target is a normalized file coordinate in a world. Path is the
// provider's own path; DisplayPath is the slash-separated path, relative to
// the root when inside it, for showing to users and models.
type Target struct {
	Path        string
	DisplayPath string
}

// Info describes one file. Version is set by Stat on a regular file and is
// empty in ReadDir entries.
type Info struct {
	Name    string
	Size    int64
	Mode    fs.FileMode
	ModTime time.Time
	IsDir   bool
	Version Version
}

// Version is an opaque, provider-generated token for one file content.
type Version string

// Guard is the condition of a Write or Remove. The zero Guard is Any.
type Guard struct {
	kind    guardKind
	version Version
}

type guardKind uint8

const (
	guardAny guardKind = iota
	guardAbsent
	guardVersion
)

// Any always holds.
func Any() Guard { return Guard{} }

// CreateIfAbsent holds only when the file does not exist.
func CreateIfAbsent() Guard { return Guard{kind: guardAbsent} }

// IfVersion holds only when the file exists at version v.
func IfVersion(v Version) Guard { return Guard{kind: guardVersion, version: v} }

// Version returns the version an IfVersion guard requires; ok is false for
// any other guard. A remote provider uses it to restate g on the far side.
func (g Guard) Version() (v Version, ok bool) {
	return g.version, g.kind == guardVersion
}

// Check reports whether g holds for a file that exists with version cur (or
// does not exist), returning ErrVersionConflict when it does not. Providers
// call it at check time, just before the replacement.
func (g Guard) Check(exists bool, cur Version) error {
	switch g.kind {
	case guardAbsent:
		if exists {
			return ErrVersionConflict
		}
	case guardVersion:
		if !exists || cur != g.version {
			return ErrVersionConflict
		}
	}
	return nil
}

// Process addresses processes by StartKey. A process's lifetime is
// independent of the caller's ctx: only Kill and Destroy end it.
type Process interface {
	// Start atomically claims key through the shim, then starts c.Argv. When
	// the key already exists (started, or fenced by Kill) it returns nil and
	// starts nothing.
	Start(ctx context.Context, key StartKey, c Cmd) error
	// Read long-polls: it returns on new bytes, on the seal, or when ctx is
	// done, never with neither. Offsets count from the process's first byte.
	// The data starts at off unless Cmd.Keep rotated off away: it then starts
	// at the oldest byte still kept, so Next-len(Data) >= off and the gap is
	// the bytes rotated away. A read may stop short of max at the end of a
	// segment. Chunk.Exit is set when a read reaches the end of sealed
	// output. A key never seen returns ErrNotFound, so Read doubles as a
	// lookup.
	Read(ctx context.Context, key StartKey, off int64, max int) (Chunk, error)
	// Wait blocks until the seal or until ctx is done; ctx does not affect
	// the process.
	Wait(ctx context.Context, key StartKey) (Exit, error)
	// Kill terminates every process of the shim's process group (or job
	// object): TERM, wait grace, KILL. An exited process returns nil. An
	// unstarted key is fenced atomically: a later Start runs nothing and its
	// Exit has Aborted=true. A provider whose world may be unreachable for a
	// while may keep the kill as a Release for later and return ErrDeferred.
	Kill(ctx context.Context, key StartKey, grace time.Duration) error
	// Release idempotently kills what still runs under the key and deletes
	// its output and dedup record; Read then returns ErrNotFound.
	Release(ctx context.Context, key StartKey) error
	// Write sends data to the terminal of a process started with TTY. A
	// process without one returns ErrStdinClosed; input to one that has
	// exited is dropped and returns nil.
	Write(ctx context.Context, key StartKey, data []byte) error
	// Interrupt sends SIGINT to the process group (CTRL_BREAK where there
	// are no signals). An exited process returns nil.
	Interrupt(ctx context.Context, key StartKey) error
}

// StartKey is the only address of a process in a world.
type StartKey string

// Cmd is a process to start: exactly one of Argv and Script.
type Cmd struct {
	Argv []string // not interpreted by a shell
	// Script is a command line for the world's own shell: on a user's
	// machine the user's default shell run non-login (-c) with the login
	// environment captured once at host startup, so it sees the user's PATH
	// without re-running shell profiles on every call. It is written so POSIX
	// shells and fish read it alike.
	Script string
	// Shell runs Script in this shell instead, a path or a name on the
	// world's PATH, worded for its dialect (PowerShell takes -Command).
	Shell string
	Dir   string
	// Env is added to the world's environment, later entries winning. On a
	// user's machine that is the user's own environment, its locale
	// included, with TERM=dumb, NO_COLOR=1 and cat as every pager.
	Env   []string
	Stdin []byte // at most MaxStdin bytes; none with TTY
	// TTY runs the process as a session leader on a fresh terminal, so
	// Process.Write reaches it. Without one stdin is closed (or Stdin) and
	// stdout and stderr are merged.
	TTY bool
	// Keep rotates the output: it is written in segments of SegmentSize
	// bytes (a provider may let one run up to an eighth longer), and the
	// whole segments older than the newest Keep bytes are deleted when the
	// next one starts. At least Keep bytes stay readable, and the output
	// takes less than Keep plus three segments. Zero keeps everything; none
	// with TTY. A machine whose daemon predates Keep keeps everything.
	Keep int64
}

// MaxStdin bounds Cmd.Stdin.
const MaxStdin = 1 << 20

// minSegment lets a small Keep still rotate in whole segments of a sensible
// size.
const minSegment = 4 << 10

// SegmentSize is the size of the output segments of a process started with
// keep.
func SegmentSize(keep int64) int64 { return max(keep/8, minSegment) }

// Chunk is one read of the merged output stream: Data starts at
// Next-len(Data), and the next read starts at Next.
type Chunk struct {
	Data []byte
	Next int64
	Exit *Exit
}

// Exit is the raw terminal fact. Code is -1 when a signal ended the process
// and Signal is then its name without the "SIG" prefix ("KILL"). Lost: the
// process vanished without an exit record. Aborted: Kill fenced the key
// before it started.
type Exit struct {
	Code          int
	Signal        string
	Lost, Aborted bool
}

// SealGrace is how long output is still collected after the main process
// exits; descendants holding the output open do not delay Exit past it.
const SealGrace = 2 * time.Second
