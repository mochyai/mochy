package execenvtest

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
)

// emitScript defines emit FROM TO, which prints lines FROM to TO-1 of
// offsetLines. It prefers awk (buffered writes, single process) over a
// POSIX sh loop so rotation tests exercise output streaming rather than
// shell loop overhead or 8-byte write syscalls.
const emitScript = `emit() {
  if command -v awk >/dev/null 2>&1; then
    awk -v a="$1" -v b="$2" 'BEGIN { for (i = a + 0; i < b + 0; i++) printf "%07d\n", i * 8 }'
  else
    i=$1; while [ $i -lt $2 ]; do printf '%07d\n' $((i * 8)); i=$((i + 1)); done
  fi
}
`

// offsetLines is bytes from to to of emit's output: 8-byte lines, each
// holding its own offset, so any piece tells where it starts.
func offsetLines(from, to int64) string {
	var b strings.Builder
	for i := from / 8; i*8 < to; i++ {
		fmt.Fprintf(&b, "%07d\n", i*8)
	}
	return b.String()[from%8 : from%8+to-from]
}

// checkOffsetLines reads key once from off and checks the chunk: bytes or
// the exit, never neither; data starting at or after off, as emit wrote it.
// It returns where the data starts.
func checkOffsetLines(ctx context.Context, w execenv.World, key execenv.StartKey, off int64) (int64, execenv.Chunk, error) {
	c, err := w.Process().Read(ctx, key, off, 3000)
	if err != nil {
		return 0, c, fmt.Errorf("read at %d: %w", off, err)
	}
	from := c.Next - int64(len(c.Data))
	if len(c.Data) == 0 && c.Exit == nil || from < off {
		return 0, c, fmt.Errorf("read at %d: %d bytes, Next %d, Exit %v", off, len(c.Data), c.Next, c.Exit)
	}
	if string(c.Data) != offsetLines(from, c.Next) {
		return 0, c, fmt.Errorf("read at %d: %d bytes from %d begin %q, not emit's", off, len(c.Data), from, c.Data[:min(len(c.Data), 24)])
	}
	return from, c, nil
}

func readOffsetLines(t *testing.T, w execenv.World, key execenv.StartKey, off int64) (int64, execenv.Chunk) {
	t.Helper()
	from, c, err := checkOffsetLines(testCtx(t), w, key, off)
	must(t, "Read", err)
	return from, c
}

// chase reads key to its exit, going back to offset 0 between reads, so
// those reads race the deletion of the oldest segments.
func chase(w execenv.World, key execenv.StartKey) error {
	for next := int64(0); ; {
		for _, off := range [2]int64{0, next} {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			_, c, err := checkOffsetLines(ctx, w, key, off)
			cancel()
			if err != nil || c.Exit != nil {
				return err
			}
			next = max(next, c.Next)
		}
	}
}

// Output rotation: with Keep, whole segments older than the newest Keep
// bytes are deleted, so at least Keep bytes and less than Keep plus three
// segments stay. A read from a deleted range starts at the oldest byte
// kept, and reads racing the deletion get bytes or the exit, never
// nothing. Without Keep nothing is deleted; Keep is refused on a terminal
// and below zero.
func testRotation(t *testing.T, s Subject) {
	w := ensure(t, s).w
	const keep, half, total = 16 << 10, 40000, 240000
	seg := execenv.SegmentSize(keep)
	for _, c := range []execenv.Cmd{{Argv: []string{"true"}, TTY: true, Keep: keep}, {Argv: []string{"true"}, Keep: -1}} {
		if err := w.Process().Start(testCtx(t), execenv.StartKey(uniq("k-")), c); err == nil {
			t.Fatalf("Start with TTY %v and Keep %d: nil error", c.TTY, c.Keep)
		}
	}

	c := sh(emitScript + "emit 0 5000; while [ ! -e go ]; do sleep 0.05; done; emit 5000 30000")
	c.Keep = keep
	key := execenv.StartKey(uniq("k-"))
	must(t, "Start", w.Process().Start(testCtx(t), key, c))
	next := int64(0)
	for next < half {
		_, ch := readOffsetLines(t, w, key, next)
		next = ch.Next
	}
	// checkKept returns the oldest kept byte, which a read just before it
	// also starts at.
	checkKept := func(size int64) int64 {
		t.Helper()
		from, _ := readOffsetLines(t, w, key, 0)
		if from == 0 || size-from < keep || size-from >= keep+3*seg {
			t.Fatalf("of %d bytes the oldest kept is %d, want %d to %d bytes kept", size, from, keep, keep+3*seg)
		}
		if again, _ := readOffsetLines(t, w, key, from-1); again != from {
			t.Fatalf("Read at %d starts at %d, Read at 0 at %d", from-1, again, from)
		}
		return from
	}
	checkKept(half)

	chased := make(chan error, 1)
	go func() { chased <- chase(w, key) }()
	writeFile(t, w, "go", "")
	var ch execenv.Chunk
	for ch.Exit == nil {
		_, ch = readOffsetLines(t, w, key, next)
		next = ch.Next
	}
	if next != total || *ch.Exit != (execenv.Exit{}) {
		t.Fatalf("ended at %d with %+v, want %d and exit 0", next, *ch.Exit, total)
	}
	if err := <-chased; err != nil {
		t.Fatalf("reader going back to 0: %v", err)
	}

	lo := checkKept(total)
	var kept []byte
	for next, ch = lo, (execenv.Chunk{}); ch.Exit == nil; next = ch.Next {
		var from int64
		if from, ch = readOffsetLines(t, w, key, next); from != next {
			t.Fatalf("after the seal, Read at %d starts at %d", next, from)
		}
		kept = append(kept, ch.Data...)
	}
	if string(kept) != offsetLines(lo, total) {
		t.Fatalf("the %d bytes kept from %d are not emit's last %d", len(kept), lo, total-lo)
	}

	out, e := run(t, w, emitScript+"emit 0 5000")
	if out != offsetLines(0, half) || e != (execenv.Exit{}) {
		t.Fatalf("without Keep: %d bytes, exit %+v, want all %d", len(out), e, half)
	}
}
