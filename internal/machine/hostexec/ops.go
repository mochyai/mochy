// Package hostexec runs machine ops on this host: it keeps world
// directories keyed by WorldKey with an incarnation id, runs processes under
// StartKey records in its own state directory, enforces each call's timeout
// and dedupes calls on their ID. cmd/mochy and the desktop's in-process
// transport share it; it imports only stdlib, machine/proto, execenv (for
// the output segment size) and its own fsearch.
package hostexec

import "encoding/json"

// Op kinds. world.* need no capability; fs.* and process.* need FS and
// Process.
const (
	OpWorldEnsure    = "world.ensure"
	OpWorldDestroy   = "world.destroy"
	OpFSResolve      = "fs.resolve"
	OpFSStat         = "fs.stat"
	OpFSRead         = "fs.read"
	OpFSWrite        = "fs.write"
	OpFSRemove       = "fs.remove"
	OpFSRename       = "fs.rename"
	OpFSReadDir      = "fs.readdir"
	OpFSWalk         = "fs.walk"
	OpFSPut          = "fs.put"
	OpFSGet          = "fs.get"
	OpProcessStart   = "process.start"
	OpProcessRead    = "process.read"
	OpProcessWait    = "process.wait"
	OpProcessKill    = "process.kill"
	OpProcessRelease = "process.release"
	OpProcessInput   = "process.input"
	OpProcessResize  = "process.resize"
	// OpProcessInterrupt sends SIGINT to the process group of a key.
	OpProcessInterrupt = "process.interrupt"
	// OpHTTPRelay sends one model request and streams its response: a
	// head, then the body as it arrives.
	OpHTTPRelay = "httprelay.request"
)

// Error codes of a Reply. A request the executor cannot parse ends the call
// Failed instead.
const (
	CodeWorldGone   = "world_gone"  // the world or its incarnation does not exist
	CodeNoKey       = "no_key"      // the StartKey was never claimed, or was released
	CodeNotExist    = "not_exist"   // the file does not exist
	CodeConflict    = "conflict"    // a write guard did not hold
	CodeUnavailable = "unavailable" // a replacement failed; retry later
	CodeInvalid     = "invalid"     // the request is well-formed but not acceptable
	CodeDenied      = "denied"      // the request is forbidden by managed-root policy
	CodeNoStdin     = "no_stdin"    // input to a process without a terminal
)

// World addresses one incarnation of a world.
type World struct {
	Key string `json:"key"`
	Inc string `json:"inc"`
}

// Reply is the body of every completed call: Result on success, Err on a
// refused op.
type Reply struct {
	Result json.RawMessage `json:"result,omitempty"`
	Err    *Error          `json:"err,omitempty"`
}

type Error struct {
	Code string `json:"code"`
	Msg  string `json:"msg,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Msg }

// EnsureReq creates or returns the world of Key at Root, or at the
// executor's Config.Root when Root is empty. With Check set it only confirms
// that incarnation Check exists.
type EnsureReq struct {
	Key   string `json:"key"`
	Root  string `json:"root,omitempty"`
	Check string `json:"check,omitempty"`
}

type EnsureRes struct {
	Inc string `json:"inc"`
}

type DestroyReq struct {
	World World `json:"world"`
}

// PathReq names a file; Path is slash-separated and relative to the root.
type PathReq struct {
	World World  `json:"world"`
	Path  string `json:"path"`
}

type ResolveRes struct {
	Path     string `json:"path"`
	RealPath string `json:"real_path,omitempty"`
}

type Info struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Mode    uint32 `json:"mode"`
	ModUnix int64  `json:"mod_ns"`
	IsDir   bool   `json:"dir,omitempty"`
	Version string `json:"version,omitempty"`
}

// FSReadReq reads at most Max bytes starting at Off. Without MaxChunk a
// reply is capped at 128 KiB so it fits one protocol chunk; setting MaxChunk
// opts into a larger multi-chunk reply up to the daemon's cap.
type FSReadReq struct {
	World    World  `json:"world"`
	Path     string `json:"path"`
	Off      int64  `json:"off"`
	Max      int64  `json:"max"`
	MaxChunk int64  `json:"max_chunk,omitempty"`
}

type FSReadRes struct {
	Data    []byte `json:"data,omitempty"`
	Version string `json:"version"`
}

// Guard kinds of a write or remove.
const (
	GuardAny     = ""
	GuardAbsent  = "absent"
	GuardVersion = "version"
)

type Guard struct {
	Kind    string `json:"kind,omitempty"`
	Version string `json:"version,omitempty"`
}

type FSWriteReq struct {
	World World  `json:"world"`
	Path  string `json:"path"`
	Data  []byte `json:"data,omitempty"`
	Guard Guard  `json:"guard"`
}

type FSWriteRes struct {
	Version string `json:"version"`
}

type FSRemoveReq struct {
	World World  `json:"world"`
	Path  string `json:"path"`
	Guard Guard  `json:"guard"`
}

type FSRenameReq struct {
	World    World  `json:"world"`
	Src      string `json:"src"`
	Dst      string `json:"dst"`
	SrcGuard Guard  `json:"src_guard"`
	DstGuard Guard  `json:"dst_guard"`
}

type ReadDirRes struct {
	Entries []Info `json:"entries"`
}

// FSPutHead is the JSON header line of an fs.put payload (<head>\n<raw>).
// Root names the target directory to create even when Segs is empty.
type FSPutHead struct {
	World World      `json:"world"`
	Root  string     `json:"root"`
	Segs  []FSPutSeg `json:"segs,omitempty"`
}

// FSPutSeg addresses one contiguous byte slice of the trailing raw bytes in
// an fs.put payload, written at Off in Path (resolved like fs.write).
type FSPutSeg struct {
	Path string `json:"path"`
	Off  int64  `json:"off,omitempty"`
	Len  int64  `json:"len"`
}

// FSGetReq reads a batch of small regular files by their full world paths
// (resolved like fs.read), returning a raw <FSGetHead JSON>\n<concat raw>
// response truncated at file boundaries under the daemon's read cap.
type FSGetReq struct {
	World World    `json:"world"`
	Paths []string `json:"paths"`
}

// FSGetHead is the JSON header line of an fs.get response.
type FSGetHead struct {
	Lens []int64 `json:"lens,omitempty"`
	Err  *Error  `json:"err,omitempty"`
}

// StartReq claims Key and starts Argv (not through a shell) or Script (in
// Shell, or else the executor's non-login shell), with the user's environment
// (captured from the login shell once at host startup).
// With TTY set the process runs as a session leader on a fresh PTY of Rows
// x Cols, and process.input and process.resize reach it. Keep rotates the
// output as execenv.Cmd.Keep does; a daemon that predates it keeps all.
type StartReq struct {
	World  World    `json:"world"`
	Key    string   `json:"key"`
	Argv   []string `json:"argv,omitempty"`
	Script string   `json:"script,omitempty"`
	Shell  string   `json:"shell,omitempty"`
	Dir    string   `json:"dir,omitempty"`
	Env    []string `json:"env,omitempty"`
	Stdin  []byte   `json:"stdin,omitempty"`
	TTY    bool     `json:"tty,omitempty"`
	Rows   uint16   `json:"rows,omitempty"`
	Cols   uint16   `json:"cols,omitempty"`
	Keep   int64    `json:"keep,omitempty"`
}

// KeyReq addresses one process record.
type KeyReq struct {
	World World  `json:"world"`
	Key   string `json:"key"`
}

// ProcReadReq long-polls for at most WaitMS when no bytes are ready.
type ProcReadReq struct {
	World  World  `json:"world"`
	Key    string `json:"key"`
	Off    int64  `json:"off"`
	Max    int    `json:"max"`
	WaitMS int64  `json:"wait_ms"`
}

type Exit struct {
	Code    int    `json:"code"`
	Signal  string `json:"signal,omitempty"`
	Lost    bool   `json:"lost,omitempty"`
	Aborted bool   `json:"aborted,omitempty"`
}

// ProcReadRes has Exit only when Next is the end of sealed output. Data
// starts at Next-len(Data), past Off when Off was rotated away.
type ProcReadRes struct {
	Data []byte `json:"data,omitempty"`
	Next int64  `json:"next"`
	Exit *Exit  `json:"exit,omitempty"`
}

// ProcWaitReq waits for at most WaitMS; Exit is nil when it ran out.
type ProcWaitReq struct {
	World  World  `json:"world"`
	Key    string `json:"key"`
	WaitMS int64  `json:"wait_ms"`
}

type ProcWaitRes struct {
	Exit *Exit `json:"exit,omitempty"`
}

type KillReq struct {
	World   World  `json:"world"`
	Key     string `json:"key"`
	GraceMS int64  `json:"grace_ms"`
}

type InputReq struct {
	World World  `json:"world"`
	Key   string `json:"key"`
	Data  []byte `json:"data"`
}

type ResizeReq struct {
	World World  `json:"world"`
	Key   string `json:"key"`
	Rows  uint16 `json:"rows"`
	Cols  uint16 `json:"cols"`
}
