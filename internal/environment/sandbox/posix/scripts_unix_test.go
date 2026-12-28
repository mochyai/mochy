//go:build darwin || linux

package posix

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func offsetBytes(from, to int64) []byte {
	var b strings.Builder
	for i := from / 8; i*8 < to; i++ {
		fmt.Fprintf(&b, "%07d\n", i*8)
	}
	return []byte(b.String()[from%8 : from%8+to-from])
}

func runPoll(ctx context.Context, t *testing.T, rec string, off int64, maxBytes int, env []string) (Polled, error) {
	t.Helper()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", PollScript, "mochy-poll",
		rec, strconv.FormatInt(off, 10), strconv.Itoa(maxBytes), "2000", "15")
	if env != nil {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return Polled{}, fmt.Errorf("poll exit: %w (stderr=%q)", err, stderr.String())
	}
	return ParsePollReply("posix-test", "k-test", off, maxBytes, stdout.Bytes(), stderr.Bytes())
}

// TestPollScriptReadsOpenFDWithoutPathReopen verifies that PollScript reads
// directly from the already-opened segment file descriptor rather than relying
// on a utility (such as a tail implementation that resolves /proc/self/fd/0 and
// re-opens by pathname) that fails with ENOENT if concurrent rotation unlinks
// the segment right after the shell opens it, and that a seek failure aborts
// before emitting a header or wrong-offset bytes.
func TestPollScriptReadsOpenFDWithoutPathReopen(t *testing.T) {
	t.Parallel()

	// Prepend a failing tail stub to PATH to deterministically reproduce the
	// ENOENT failure seen when tail re-opens /proc/self/fd/0 after unlink.
	fakeBin := t.TempDir()
	fakeTail := filepath.Join(fakeBin, "tail")
	if err := os.WriteFile(fakeTail, []byte("#!/bin/sh\necho \"tail: cannot open 'standard input' for reading: No such file or directory\" >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write fake tail: %v", err)
	}
	env := append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))

	t.Run("RotatedSegmentsSkipZeroAndMidSegment", func(t *testing.T) {
		t.Parallel()
		rec := filepath.Join(t.TempDir(), "rec")
		if err := os.MkdirAll(rec, 0o700); err != nil {
			t.Fatal(err)
		}
		// Four kept 4 KiB segments starting at 118784 up to 135168 (rem=16384).
		for _, base := range []int64{118784, 122880, 126976, 131072} {
			segPath := filepath.Join(rec, fmt.Sprintf("out.%d", base))
			if err := os.WriteFile(segPath, offsetBytes(base, base+4096), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(rec, "exit"), []byte("x 0 135168\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		ctx := t.Context()
		// skip == 0 (reading from rotated-away offset 0 -> jumps to oldest kept 118784).
		p0, err := runPoll(ctx, t, rec, 0, 3000, env)
		if err != nil {
			t.Fatalf("poll off=0: %v", err)
		}
		if p0.From != 118784 || !bytes.Equal(p0.Data, offsetBytes(118784, 118784+3000)) {
			t.Fatalf("poll off=0 got From=%d len=%d, want From=118784 len=3000", p0.From, len(p0.Data))
		}

		// Mid-segment skip (118784 + 904 = 119688).
		pMid, err := runPoll(ctx, t, rec, 119688, 3000, env)
		if err != nil {
			t.Fatalf("poll off=119688: %v", err)
		}
		if pMid.From != 119688 || !bytes.Equal(pMid.Data, offsetBytes(119688, 119688+3000)) {
			t.Fatalf("poll off=119688 got From=%d len=%d, want From=119688 len=3000", pMid.From, len(pMid.Data))
		}
	})

	t.Run("UnrotatedLargeSkip", func(t *testing.T) {
		t.Parallel()
		rec := filepath.Join(t.TempDir(), "rec")
		if err := os.MkdirAll(rec, 0o700); err != nil {
			t.Fatal(err)
		}
		const total = 140000
		if err := os.WriteFile(filepath.Join(rec, "out"), offsetBytes(0, total), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rec, "exit"), []byte(fmt.Sprintf("x 0 %d\n", total)), 0o600); err != nil {
			t.Fatal(err)
		}

		const off = 134072
		p, err := runPoll(t.Context(), t, rec, off, 3000, env)
		if err != nil {
			t.Fatalf("poll off=%d: %v", off, err)
		}
		if p.From != off || !bytes.Equal(p.Data, offsetBytes(off, off+3000)) {
			t.Fatalf("poll off=%d got From=%d len=%d, want From=%d len=3000", off, p.From, len(p.Data), off)
		}
	})

	t.Run("FailingSeekAbortsBeforeHeader", func(t *testing.T) {
		t.Parallel()
		rec := filepath.Join(t.TempDir(), "rec")
		if err := os.MkdirAll(rec, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rec, "out"), offsetBytes(0, 4096), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rec, "exit"), []byte("x 0 4096\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		badDDBin := t.TempDir()
		if err := os.WriteFile(filepath.Join(badDDBin, "dd"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatalf("write fake dd: %v", err)
		}
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", PollScript, "mochy-poll", rec, "16", "64", "2000", "15")
		cmd.Env = append(os.Environ(), "PATH="+badDDBin+":"+os.Getenv("PATH"))
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err == nil {
			t.Fatalf("PollScript succeeded despite failing dd; stdout=%q", stdout.String())
		}
		if stdout.Len() != 0 {
			t.Fatalf("PollScript emitted %d bytes before failing seek; stdout=%q", stdout.Len(), stdout.String())
		}
	})
}

// TestPollScriptConcurrentRotation exercises RunnerScript rotation against
// concurrent PollScript readers verifying every chunk's header and byte stream.
func TestPollScriptConcurrentRotation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	rec := filepath.Join(t.TempDir(), "rec")

	claim := exec.CommandContext(ctx, "/bin/sh", "-c", ClaimScript, "mochy-claim", rec, "0", "0", "16384", "4096")
	if out, err := claim.CombinedOutput(); err != nil {
		t.Fatalf("claim: %v (%s)", err, out)
	}

	const lines = 20000
	const total = lines * 8
	emit := fmt.Sprintf(`awk 'BEGIN { for (i = 0; i < %d; i++) printf "%%07d\n", i * 8 }'`, lines)
	runner := exec.CommandContext(ctx, "/bin/sh", "-c", RunnerScript, "mochy-runner", rec, RootScript, "/bin/sh", "-c", emit)
	if err := runner.Start(); err != nil {
		t.Fatalf("start runner: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var next int64
			for {
				if err := ctx.Err(); err != nil {
					errs <- err
					return
				}
				for _, target := range [2]int64{0, next} {
					p, err := runPoll(ctx, t, rec, target, 3000, nil)
					if err != nil {
						errs <- fmt.Errorf("off=%d: %w", target, err)
						return
					}
					end := p.From + int64(len(p.Data))
					if !bytes.Equal(p.Data, offsetBytes(p.From, end)) {
						errs <- fmt.Errorf("off=%d from=%d len=%d content mismatch", target, p.From, len(p.Data))
						return
					}
					next = max(next, end)
					if p.Sealed() && end == p.Size {
						if p.Size != total {
							errs <- fmt.Errorf("sealed size=%d, want %d", p.Size, total)
						}
						return
					}
				}
			}
		}()
	}

	if err := runner.Wait(); err != nil {
		t.Fatalf("runner: %v", err)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

// TestOutSizeHelper verifies the out_size retry branch when initial "out" is
// rotated away after the first out.* glob finds nothing (last=0), as well as
// prompt 0 return on an empty record directory.
func TestOutSizeHelper(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Deterministic race: pass 1 sees no out.* (last=0) and calls size_of "$rec/out".
	// The stub simulates concurrent rotation unlinking "$rec/out" and creating
	// "$rec/out.4096" (512 bytes) before returning failure; out_size must retry
	// and report 4096 + 512 = 4608 rather than returning 0.
	rec := filepath.Join(t.TempDir(), "rec")
	if err := os.MkdirAll(rec, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rec, "out"), make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	raceScript := Prelude + `
rec=$1
size_of() {
  if [ "$1" = "$rec/out" ]; then
    rm -f "$rec/out"
    dd if=/dev/zero bs=512 count=1 of="$rec/out.4096" 2>/dev/null
    return 1
  fi
  n=$( { wc -c < "$1"; } 2>/dev/null) && echo $((n))
}
out_size "$rec"
`
	out, err := exec.CommandContext(ctx, "/bin/sh", "-c", raceScript, "sh", rec).Output()
	if err != nil {
		t.Fatalf("out_size race: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "4608" {
		t.Fatalf("out_size race = %q, want 4608", got)
	}

	// Empty record directory with neither out nor out.* returns 0 without spinning.
	emptyRec := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(emptyRec, 0o700); err != nil {
		t.Fatal(err)
	}
	out, err = exec.CommandContext(ctx, "/bin/sh", "-c", Prelude+`out_size "$1"`, "sh", emptyRec).Output()
	if err != nil {
		t.Fatalf("out_size empty: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "0" {
		t.Fatalf("out_size empty = %q, want 0", got)
	}
}
