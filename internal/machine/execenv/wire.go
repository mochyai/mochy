package execenv

import (
	"encoding/json"
	"time"
)

// The op payloads below are the machine/hostexec wire format, restated
// because this package may not import hostexec; the contract suite run
// against inproc+hostexec keeps the two in step.

const (
	opWorldEnsure    = "world.ensure"
	opWorldDestroy   = "world.destroy"
	opFSResolve      = "fs.resolve"
	opFSStat         = "fs.stat"
	opFSRead         = "fs.read"
	opFSWrite        = "fs.write"
	opFSRemove       = "fs.remove"
	opFSRename       = "fs.rename"
	opFSReadDir      = "fs.readdir"
	opFSWalk         = "fs.walk"
	opFSPut          = "fs.put"
	opFSGet          = "fs.get"
	opFSGrep         = "fs.grep"
	opProcessStart   = "process.start"
	opProcessRead    = "process.read"
	opProcessWait    = "process.wait"
	opProcessKill    = "process.kill"
	opProcessRelease = "process.release"
	opProcessInput   = "process.input"
	opProcessResize  = "process.resize"
	// opProcessInterrupt sends SIGINT to a process group.
	opProcessInterrupt = "process.interrupt"
)

const (
	codeWorldGone   = "world_gone"
	codeNoKey       = "no_key"
	codeNotExist    = "not_exist"
	codeConflict    = "conflict"
	codeUnavailable = "unavailable"
	codeNoStdin     = "no_stdin"
	codeSearch      = "search"
)

type (
	worldRef struct {
		Key string `json:"key"`
		Inc string `json:"inc"`
	}
	reply struct {
		Result json.RawMessage `json:"result,omitempty"`
		Err    *replyErr       `json:"err,omitempty"`
	}
	replyErr struct {
		Code string `json:"code"`
		Msg  string `json:"msg,omitempty"`
	}
	ensureReq struct {
		Key   string `json:"key"`
		Root  string `json:"root,omitempty"`
		Check string `json:"check,omitempty"`
	}
	ensureRes struct {
		Inc string `json:"inc"`
	}
	destroyReq struct {
		World worldRef `json:"world"`
	}
	pathReq struct {
		World worldRef `json:"world"`
		Path  string   `json:"path"`
	}
	resolveRes struct {
		Path     string `json:"path"`
		RealPath string `json:"real_path,omitempty"`
	}
	info struct {
		Name    string `json:"name"`
		Size    int64  `json:"size"`
		Mode    uint32 `json:"mode"`
		ModUnix int64  `json:"mod_ns"`
		IsDir   bool   `json:"dir,omitempty"`
		Version string `json:"version,omitempty"`
	}
	fsReadReq struct {
		World    worldRef `json:"world"`
		Path     string   `json:"path"`
		Off      int64    `json:"off"`
		Max      int64    `json:"max"`
		MaxChunk int64    `json:"max_chunk,omitempty"`
	}
	fsReadRes struct {
		Data    []byte `json:"data,omitempty"`
		Version string `json:"version"`
	}
	guard struct {
		Kind    string `json:"kind,omitempty"`
		Version string `json:"version,omitempty"`
	}
	fsWriteReq struct {
		World worldRef `json:"world"`
		Path  string   `json:"path"`
		Data  []byte   `json:"data,omitempty"`
		Guard guard    `json:"guard"`
	}
	fsWriteRes struct {
		Version string `json:"version"`
	}
	fsRemoveReq struct {
		World worldRef `json:"world"`
		Path  string   `json:"path"`
		Guard guard    `json:"guard"`
	}
	fsRenameReq struct {
		World    worldRef `json:"world"`
		Src      string   `json:"src"`
		Dst      string   `json:"dst"`
		SrcGuard guard    `json:"src_guard"`
		DstGuard guard    `json:"dst_guard"`
	}
	readDirRes struct {
		Entries []info `json:"entries"`
	}
	walkReq struct {
		World            worldRef `json:"world"`
		Path             string   `json:"path"`
		MatchRegex       []string `json:"match_regex,omitempty"`
		HashUpTo         int64    `json:"hash_up_to,omitempty"`
		MaxMatches       int      `json:"max_matches,omitempty"`
		MaxBytes         int64    `json:"max_bytes,omitempty"`
		FailOnUnreadable bool     `json:"fail_on_unreadable,omitempty"`
	}
	walkEntry struct {
		Rel     string `json:"rel"`
		Size    int64  `json:"size"`
		ModUnix int64  `json:"mod_ns"`
		SHA256  []byte `json:"sha256,omitempty"`
	}
	walkRes struct {
		Entries   []walkEntry `json:"entries,omitempty"`
		Truncated bool        `json:"truncated,omitempty"`
	}
	fsPutHead struct {
		World worldRef   `json:"world"`
		Root  string     `json:"root"`
		Segs  []fsPutSeg `json:"segs,omitempty"`
	}
	fsPutSeg struct {
		Path string `json:"path"`
		Off  int64  `json:"off,omitempty"`
		Len  int64  `json:"len"`
	}
	fsGetReq struct {
		World worldRef `json:"world"`
		Paths []string `json:"paths"`
	}
	fsGetHead struct {
		Lens []int64   `json:"lens,omitempty"`
		Err  *replyErr `json:"err,omitempty"`
	}
	grepReq struct {
		World       worldRef `json:"world"`
		Path        string   `json:"path"`
		Pattern     string   `json:"pattern"`
		Globs       []string `json:"globs,omitempty"`
		Type        string   `json:"type,omitempty"`
		Mode        string   `json:"mode"`
		IgnoreCase  bool     `json:"ignore_case,omitempty"`
		Multiline   bool     `json:"multiline,omitempty"`
		LineNumbers bool     `json:"line_numbers,omitempty"`
		Before      int      `json:"before,omitempty"`
		After       int      `json:"after,omitempty"`
	}
	grepRes struct {
		Output    []byte `json:"output,omitempty"`
		Truncated bool   `json:"truncated,omitempty"`
	}
	startReq struct {
		World  worldRef `json:"world"`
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
	keyReq struct {
		World worldRef `json:"world"`
		Key   string   `json:"key"`
	}
	procReadReq struct {
		World  worldRef `json:"world"`
		Key    string   `json:"key"`
		Off    int64    `json:"off"`
		Max    int      `json:"max"`
		WaitMS int64    `json:"wait_ms"`
	}
	exit struct {
		Code    int    `json:"code"`
		Signal  string `json:"signal,omitempty"`
		Lost    bool   `json:"lost,omitempty"`
		Aborted bool   `json:"aborted,omitempty"`
	}
	procReadRes struct {
		Data []byte `json:"data,omitempty"`
		Next int64  `json:"next"`
		Exit *exit  `json:"exit,omitempty"`
	}
	procWaitReq struct {
		World  worldRef `json:"world"`
		Key    string   `json:"key"`
		WaitMS int64    `json:"wait_ms"`
	}
	procWaitRes struct {
		Exit *exit `json:"exit,omitempty"`
	}
	killReq struct {
		World   worldRef `json:"world"`
		Key     string   `json:"key"`
		GraceMS int64    `json:"grace_ms"`
	}
	inputReq struct {
		World worldRef `json:"world"`
		Key   string   `json:"key"`
		Data  []byte   `json:"data"`
	}
	resizeReq struct {
		World worldRef `json:"world"`
		Key   string   `json:"key"`
		Rows  uint16   `json:"rows"`
		Cols  uint16   `json:"cols"`
	}
)

// pollWait is how long one process.read or process.wait call long-polls
// on the machine before the provider asks again.
const pollWait = 5 * time.Second

const (
	// defaultReadChunk matches the daemon's default single-frame fs.read cap;
	// requests at or below it omit max_chunk on the wire.
	defaultReadChunk = 128 << 10
	// maxReadChunk is the opt-in fs.read chunk size requested for larger
	// reads (matching hostexec's 1 MiB cap, ~1.78 MiB after double base64
	// over WS). Older daemons ignore max_chunk and cap at defaultReadChunk.
	maxReadChunk = 1 << 20
)
