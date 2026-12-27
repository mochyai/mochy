package helper

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func TestFramedConnCloseDoesNotDeadlockWithStalledWrite(t *testing.T) {
	outR, outW := io.Pipe()
	done := make(chan struct{})
	writeStarted := make(chan struct{}, 1)
	writeUnblock := make(chan struct{})

	fc := NewFramedConn(Transport{
		ReadOut: outR,
		WriteFrame: func(ctx context.Context, _ []byte) error {
			select {
			case writeStarted <- struct{}{}:
			default:
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-writeUnblock:
				return nil
			}
		},
		Close: func() {
			_ = outW.Close()
			_ = outR.Close()
			close(done)
		},
		Done:       done,
		LocalAddr:  DialAddr("local"),
		RemoteAddr: DialAddr("127.0.0.1:8080"),
	})

	writeDone := make(chan error, 1)
	go func() {
		_, err := fc.Write([]byte("hello"))
		writeDone <- err
	}()
	<-writeStarted

	closed := make(chan error, 1)
	go func() { closed <- fc.Close() }()

	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close = %v", err)
		}
	case <-time.After(3 * time.Second):
		close(writeUnblock)
		t.Fatal("Close deadlocked while Write was stalled")
	}

	select {
	case err := <-writeDone:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("stalled Write err = %v, want net.ErrClosed", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stalled Write did not return after Close")
	}
}

func TestFramedConnReadLoopExitsOnCloseWithFullChannel(t *testing.T) {
	outR, outW := io.Pipe()
	done := make(chan struct{})
	var closeOnce sync.Once
	closeAll := func() {
		closeOnce.Do(func() {
			_ = outW.Close()
			_ = outR.Close()
			close(done)
		})
	}
	fc := NewFramedConn(Transport{
		ReadOut:    outR,
		WriteFrame: func(context.Context, []byte) error { return nil },
		Close:      closeAll,
		Done:       done,
		LocalAddr:  DialAddr("local"),
		RemoteAddr: DialAddr("127.0.0.1:8080"),
	})

	// Flood more than 16 frames without calling Read so readCh fills up completely.
	floodDone := make(chan struct{})
	go func() {
		defer close(floodDone)
		var mu sync.Mutex
		for range 40 {
			if err := WriteFrame(outW, &mu, FrameData, []byte("chunk")); err != nil {
				return
			}
		}
	}()

	// Wait until at least one frame has been queued and readCh is likely full, then Close.
	select {
	case <-time.After(50 * time.Millisecond):
	case <-floodDone:
	}

	closed := make(chan error, 1)
	go func() { closed <- fc.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close hung because readLoop blocked sending to full readCh")
	}
	<-floodDone
}

func TestHandshakeReturnsPromptlyOnEarlyDone(t *testing.T) {
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() {
		_ = outW.Close()
		close(done)
	}()
	_, err := Handshake(t.Context(), outR, func() { _ = outW.Close() }, done, func() string { return "helper exited" }, "test")
	if err == nil {
		t.Fatal("expected handshake error on early stream exit")
	}
}

func TestNormalizeArchStrictAllowlist(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"amd64", "amd64", true},
		{"x86_64", "amd64", true},
		{"X86_64", "amd64", true},
		{"arm64", "arm64", true},
		{"aarch64", "arm64", true},
		{"../../etc/passwd", "", false},
		{"amd64/../../secret", "", false},
		{"riscv64", "", false},
		{"i386", "", false},
	} {
		got, ok := NormalizeArch(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("NormalizeArch(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
	if data, ok := FindHelperBinary(t.TempDir(), "../../etc/passwd"); ok || data != nil {
		t.Fatalf("FindHelperBinary accepted traversal arch: ok=%v len=%d", ok, len(data))
	}
}

func TestFramedConnSetWriteDeadlineWakesInFlightWrite(t *testing.T) {
	outR, outW := io.Pipe()
	done := make(chan struct{})
	writeStarted := make(chan struct{}, 1)
	var closeOnce sync.Once
	fc := NewFramedConn(Transport{
		ReadOut: outR,
		WriteFrame: func(ctx context.Context, _ []byte) error {
			select {
			case writeStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return ctx.Err()
		},
		Close: func() {
			closeOnce.Do(func() {
				_ = outW.Close()
				_ = outR.Close()
				close(done)
			})
		},
		Done:       done,
		LocalAddr:  DialAddr("local"),
		RemoteAddr: DialAddr("127.0.0.1:8080"),
	})
	t.Cleanup(func() { _ = fc.Close() })

	writeDone := make(chan error, 1)
	go func() {
		_, err := fc.Write([]byte("blocked"))
		writeDone <- err
	}()
	<-writeStarted

	if err := fc.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	select {
	case err := <-writeDone:
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("Write err = %v, want timeout net.Error", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight Write did not wake on SetWriteDeadline")
	}
}

func TestFramedConnConcurrentReadSafe(t *testing.T) {
	outR, outW := io.Pipe()
	done := make(chan struct{})
	var closeOnce sync.Once
	fc := NewFramedConn(Transport{
		ReadOut:    outR,
		WriteFrame: func(context.Context, []byte) error { return nil },
		Close: func() {
			closeOnce.Do(func() {
				_ = outW.Close()
				_ = outR.Close()
				close(done)
			})
		},
		Done:       done,
		LocalAddr:  DialAddr("local"),
		RemoteAddr: DialAddr("127.0.0.1:8080"),
	})
	t.Cleanup(func() { _ = fc.Close() })

	go func() {
		var mu sync.Mutex
		for range 8 {
			_ = WriteFrame(outW, &mu, FrameData, []byte("abcd"))
		}
		_ = outW.Close()
	}()

	var wg sync.WaitGroup
	var totalMu sync.Mutex
	total := 0
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 2)
			for {
				n, err := fc.Read(buf)
				if n > 0 {
					totalMu.Lock()
					total += n
					totalMu.Unlock()
				}
				if err != nil {
					return
				}
			}
		}()
	}
	wg.Wait()
	if total != 32 {
		t.Fatalf("total bytes read = %d, want 32", total)
	}
}

func TestDecodeLSEntriesRejectsSlashAndNUL(t *testing.T) {
	t.Parallel()
	// Include valid names (spaces, newlines, non-UTF-8 base64) and rejected names (/, NUL, ., ..).
	raw := []byte(`{"entries":[
		{"name":"good file.txt","is_regular":true,"size":10},
		{"name":"bad/slash","is_regular":true},
		{"name":"bad\u0000nul","is_regular":true},
		{"name_b64":"YS9i","is_regular":true},
		{"name_b64":"YQBi","is_regular":true},
		{"name_b64":"bGluZTEKbGluZTI=","is_regular":true},
		{"name_b64":"/w==","is_regular":true},
		{"name":".","is_dir":true},
		{"name":"..","is_dir":true}
	],"truncated":true}`)
	got, truncated, err := DecodeLSEntries(raw)
	if err != nil {
		t.Fatalf("DecodeLSEntries: %v", err)
	}
	if !truncated {
		t.Fatal("truncated = false, want true")
	}
	wantNames := []string{"good file.txt", "line1\nline2", "\xff"}
	if len(got) != len(wantNames) {
		t.Fatalf("got %d entries (%+v), want %d (%v)", len(got), got, len(wantNames), wantNames)
	}
	for i, w := range wantNames {
		if got[i].Name != w {
			t.Errorf("got[%d].Name = %q, want %q", i, got[i].Name, w)
		}
	}
}

func TestIsExecNotFoundMsgTightened(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{
		`exec: "rg": executable file not found in $PATH`,
		`fork/exec /usr/bin/rg: no such file or directory`,
		`sh: 1: rg: command not found`,
		`sh: 1: rg: not found`,
		`mochy-helper: not found`,
		`rg not found in $PATH`,
	} {
		if !IsExecNotFoundMsg(msg) {
			t.Errorf("IsExecNotFoundMsg(%q) = false, want true", msg)
		}
	}
	for _, msg := range []string{
		`container c1 not found`,
		`container: not found`,
		`sandbox sb1 not found`,
		`404 page not found`,
		`resource not found`,
		`resource: not found`,
		`open /missing/workdir: no such file or directory`,
		`chdir /missing/workdir: no such file or directory`,
		`exec: "rg": permission denied`,
		`fork/exec /usr/bin/rg: permission denied`,
		`fork/exec /usr/bin/rg: cannot allocate memory`,
	} {
		if IsExecNotFoundMsg(msg) {
			t.Errorf("IsExecNotFoundMsg(%q) = true, want false (must not poison SearchCache)", msg)
		}
	}
}
