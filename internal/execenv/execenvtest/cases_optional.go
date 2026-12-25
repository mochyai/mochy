package execenvtest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

// TestSuspender verifies the Suspender contract against a provider: Stop
// transitions a running world to Alive=false idempotently without destroying
// it, Ensure wakes the same Ref again, and Stop on an unknown Ref returns
// ErrNotFound.
func TestSuspender(t *testing.T, newSubject func(t *testing.T) Subject) {
	t.Helper()
	t.Run("StopWakeIdempotent", func(t *testing.T) {
		s := newSubject(t)
		susp, ok := s.Provisioner.(execenv.Suspender)
		if !ok {
			t.Fatalf("Provisioner %T does not implement execenv.Suspender", s.Provisioner)
		}
		ctx := testCtx(t)
		wd := ensure(t, s)
		writeFile(t, wd.w, "persist.txt", "before-stop")
		must(t, "Stop", susp.Stop(ctx, wd.ref, 2*time.Second))
		must(t, "Stop again", susp.Stop(ctx, wd.ref, 2*time.Second))

		st, err := s.Provisioner.Inspect(ctx, wd.ref)
		must(t, "Inspect after Stop", err)
		if st.Alive {
			t.Fatalf("Inspect after Stop = %+v, want Alive=false", st)
		}

		ref2, err := s.Provisioner.Ensure(ctx, wd.key, wd.spec)
		must(t, "Ensure wake", err)
		if ref2 != wd.ref {
			t.Fatalf("Ensure wake ref = %v, want %v", ref2, wd.ref)
		}
		st, err = s.Provisioner.Inspect(ctx, wd.ref)
		must(t, "Inspect after wake", err)
		if !st.Alive {
			t.Fatalf("Inspect after wake = %+v, want Alive=true", st)
		}
		if got, ok := readFile(t, wd.w, "persist.txt"); !ok || got != "before-stop" {
			t.Fatalf("file after wake = %q (ok=%v), want before-stop", got, ok)
		}
	})

	t.Run("StopUnknownIsNotFound", func(t *testing.T) {
		s := newSubject(t)
		susp := s.Provisioner.(execenv.Suspender)
		ctx := testCtx(t)
		wd := ensure(t, s)
		must(t, "Destroy", s.Provisioner.Destroy(ctx, wd.ref))
		err := susp.Stop(ctx, wd.ref, time.Second)
		wantErr(t, "Stop destroyed world", err, execenv.ErrNotFound)
	})
}

// TestDialer verifies the Dialer contract against a provider whose worlds
// share the test host's loopback (such as fake or local machine).
func TestDialer(t *testing.T, newSubject func(t *testing.T) Subject) {
	t.Helper()
	t.Run("DialIPv4Echo", func(t *testing.T) {
		s := newSubject(t)
		dialer, ok := s.Provisioner.(execenv.Dialer)
		if !ok {
			t.Fatalf("Provisioner %T does not implement execenv.Dialer", s.Provisioner)
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		must(t, "listen tcp4", err)
		t.Cleanup(func() { ln.Close() })
		go serveEcho(ln)

		_, portStr, err := net.SplitHostPort(ln.Addr().String())
		must(t, "split port", err)
		port, err := strconv.ParseUint(portStr, 10, 16)
		must(t, "parse port", err)

		wd := ensure(t, s)
		conn, err := dialer.DialLoopback(testCtx(t), wd.ref, uint16(port))
		must(t, "DialLoopback", err)
		defer conn.Close()

		payload := []byte("hello-loopback")
		if _, err := conn.Write(payload); err != nil {
			t.Fatalf("write: %v", err)
		}
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			must(t, "CloseWrite", cw.CloseWrite())
		}
		got, err := io.ReadAll(conn)
		must(t, "read echo", err)
		if !bytes.Equal(got, payload) {
			t.Fatalf("echo = %q, want %q", got, payload)
		}
	})

	t.Run("DialZeroPortRejected", func(t *testing.T) {
		s := newSubject(t)
		dialer := s.Provisioner.(execenv.Dialer)
		wd := ensure(t, s)
		if _, err := dialer.DialLoopback(testCtx(t), wd.ref, 0); err == nil {
			t.Fatal("DialLoopback(port=0) succeeded, want error")
		}
	})

	t.Run("DialDestroyedWorldIsNotFound", func(t *testing.T) {
		s := newSubject(t)
		dialer := s.Provisioner.(execenv.Dialer)
		wd := ensure(t, s)
		must(t, "Destroy", s.Provisioner.Destroy(testCtx(t), wd.ref))
		_, err := dialer.DialLoopback(testCtx(t), wd.ref, 80)
		if !errors.Is(err, execenv.ErrNotFound) {
			t.Fatalf("DialLoopback destroyed = %v, want ErrNotFound", err)
		}
	})
}

func serveEcho(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			_, _ = io.Copy(c, c) // test echo server; error closes connection
		}()
	}
}

// TestRenamer verifies the optional execenv.Renamer contract: file and
// directory renames, parent creation, source and destination guards, missing
// source errors, and same-path handling.
func TestRenamer(t *testing.T, newSubject func(t *testing.T) Subject) {
	t.Helper()
	t.Run("FileAndGuards", func(t *testing.T) {
		s := newSubject(t)
		ctx := testCtx(t)
		wd := ensure(t, s)
		fsys := wd.w.FS()
		ren, ok := fsys.(execenv.Renamer)
		if !ok {
			t.Fatalf("FS %T does not implement execenv.Renamer", fsys)
		}

		v1 := writeFile(t, wd.w, "src.txt", "hello")
		src, err := fsys.Resolve(ctx, "src.txt")
		must(t, "Resolve src", err)
		dst, err := fsys.Resolve(ctx, "nested/dst.txt")
		must(t, "Resolve dst", err)

		// Stale source guard must fail without moving or creating parents.
		err = ren.Rename(ctx, src, dst, execenv.IfVersion("wrong-ver"), execenv.CreateIfAbsent())
		wantErr(t, "Rename stale srcGuard", err, execenv.ErrVersionConflict)
		if got, ok := readFile(t, wd.w, "src.txt"); !ok || got != "hello" {
			t.Fatalf("src after failed guard = %q (ok=%v)", got, ok)
		}

		blocked := execenv.WithCommitCheck(ctx, func(context.Context, func() error) error {
			return fs.ErrPermission
		})
		err = ren.Rename(blocked, src, dst, execenv.IfVersion(v1), execenv.CreateIfAbsent())
		wantErr(t, "Rename denied at commit", err, fs.ErrPermission)
		if got, ok := readFile(t, wd.w, "src.txt"); !ok || got != "hello" {
			t.Fatalf("src after denied rename = %q (ok=%v)", got, ok)
		}
		if _, ok := readFile(t, wd.w, "nested/dst.txt"); ok {
			t.Fatal("denied rename published the destination")
		}

		// Valid source guard + CreateIfAbsent creates missing parent dirs and moves file.
		must(t, "Rename guarded", ren.Rename(ctx, src, dst, execenv.IfVersion(v1), execenv.CreateIfAbsent()))
		if _, ok := readFile(t, wd.w, "src.txt"); ok {
			t.Fatal("src still exists after Rename")
		}
		if got, ok := readFile(t, wd.w, "nested/dst.txt"); !ok || got != "hello" {
			t.Fatalf("dst = %q (ok=%v), want hello", got, ok)
		}

		// CreateIfAbsent refuses overwriting existing dst.
		v2 := writeFile(t, wd.w, "other.txt", "other")
		other, err := fsys.Resolve(ctx, "other.txt")
		must(t, "Resolve other", err)
		err = ren.Rename(ctx, other, dst, execenv.IfVersion(v2), execenv.CreateIfAbsent())
		wantErr(t, "Rename no-clobber existing dst", err, execenv.ErrVersionConflict)

		// dstGuard IfVersion checks destination version before overwriting.
		dstInfo, err := fsys.Stat(ctx, dst)
		must(t, "Stat dst", err)
		err = ren.Rename(ctx, other, dst, execenv.IfVersion(v2), execenv.IfVersion("stale-dst"))
		wantErr(t, "Rename stale dstGuard", err, execenv.ErrVersionConflict)
		must(t, "Rename matching dstGuard", ren.Rename(ctx, other, dst, execenv.IfVersion(v2), execenv.IfVersion(dstInfo.Version)))
		if got, ok := readFile(t, wd.w, "nested/dst.txt"); !ok || got != "other" {
			t.Fatalf("dst after overwrite = %q (ok=%v), want other", got, ok)
		}

		// Missing source returns fs.ErrNotExist under Any, ErrVersionConflict under IfVersion.
		missing, err := fsys.Resolve(ctx, "nope.txt")
		must(t, "Resolve missing", err)
		wantErr(t, "Rename missing Any", ren.Rename(ctx, missing, dst, execenv.Any(), execenv.Any()), fs.ErrNotExist)
		wantErr(t, "Rename missing IfVersion", ren.Rename(ctx, missing, dst, execenv.IfVersion("v"), execenv.Any()), execenv.ErrVersionConflict)

		// Same path: Any is a no-op, CreateIfAbsent is ErrVersionConflict.
		must(t, "Rename same Any", ren.Rename(ctx, dst, dst, execenv.Any(), execenv.Any()))
		wantErr(t, "Rename same CreateIfAbsent", ren.Rename(ctx, dst, dst, execenv.Any(), execenv.CreateIfAbsent()), execenv.ErrVersionConflict)
	})

	t.Run("Directory", func(t *testing.T) {
		s := newSubject(t)
		ctx := testCtx(t)
		wd := ensure(t, s)
		fsys := wd.w.FS()
		ren := fsys.(execenv.Renamer)

		writeFile(t, wd.w, "dirA/sub/f.txt", "inside")
		srcDir, err := fsys.Resolve(ctx, "dirA")
		must(t, "Resolve dirA", err)
		dstDir, err := fsys.Resolve(ctx, "moved/dirB")
		must(t, "Resolve dirB", err)

		// Directory rename rejects non-Any srcGuard.
		wantErr(t, "Rename dir non-Any guard", ren.Rename(ctx, srcDir, dstDir, execenv.IfVersion("v"), execenv.CreateIfAbsent()), execenv.ErrVersionConflict)

		must(t, "Rename dir", ren.Rename(ctx, srcDir, dstDir, execenv.Any(), execenv.CreateIfAbsent()))
		if _, ok := readFile(t, wd.w, "dirA/sub/f.txt"); ok {
			t.Fatal("old dir child still exists")
		}
		if got, ok := readFile(t, wd.w, "moved/dirB/sub/f.txt"); !ok || got != "inside" {
			t.Fatalf("moved dir child = %q (ok=%v), want inside", got, ok)
		}
	})

	t.Run("CommitCheckWriteAndRemove", func(t *testing.T) {
		s := newSubject(t)
		ctx := testCtx(t)
		wd := ensure(t, s)
		fsys := wd.w.FS()

		blocked := execenv.WithCommitCheck(ctx, func(context.Context, func() error) error {
			return fs.ErrPermission
		})

		// Denied Write on a new file must not create the file.
		newTarget, err := fsys.Resolve(ctx, "blocked/new.txt")
		must(t, "Resolve new", err)
		_, err = fsys.Write(blocked, newTarget, []byte("secret"), execenv.CreateIfAbsent())
		wantErr(t, "Write new denied at commit", err, fs.ErrPermission)
		if _, ok := readFile(t, wd.w, "blocked/new.txt"); ok {
			t.Fatal("denied Write published a new file")
		}

		// Denied overwrite must leave existing content intact.
		v1 := writeFile(t, wd.w, "existing.txt", "original")
		existing, err := fsys.Resolve(ctx, "existing.txt")
		must(t, "Resolve existing", err)
		_, err = fsys.Write(blocked, existing, []byte("mutated"), execenv.IfVersion(v1))
		wantErr(t, "Write overwrite denied at commit", err, fs.ErrPermission)
		if got, ok := readFile(t, wd.w, "existing.txt"); !ok || got != "original" {
			t.Fatalf("existing after denied overwrite = %q (ok=%v), want original", got, ok)
		}

		// Denied Remove must leave existing file intact.
		err = fsys.Remove(blocked, existing, execenv.IfVersion(v1))
		wantErr(t, "Remove denied at commit", err, fs.ErrPermission)
		if got, ok := readFile(t, wd.w, "existing.txt"); !ok || got != "original" {
			t.Fatalf("existing after denied remove = %q (ok=%v), want original", got, ok)
		}

		// Allowing commit check runs around both Write and Remove.
		var checks int
		allowed := execenv.WithCommitCheck(ctx, func(_ context.Context, publish func() error) error {
			checks++
			return publish()
		})
		v2, err := fsys.Write(allowed, existing, []byte("updated"), execenv.IfVersion(v1))
		must(t, "Write allowed at commit", err)
		if checks != 1 {
			t.Fatalf("commit checks after Write = %d, want 1", checks)
		}
		if got, ok := readFile(t, wd.w, "existing.txt"); !ok || got != "updated" {
			t.Fatalf("existing after allowed write = %q (ok=%v), want updated", got, ok)
		}
		must(t, "Remove allowed at commit", fsys.Remove(allowed, existing, execenv.IfVersion(v2)))
		if checks != 2 {
			t.Fatalf("commit checks after Remove = %d, want 2", checks)
		}
		if _, ok := readFile(t, wd.w, "existing.txt"); ok {
			t.Fatal("existing still present after allowed Remove")
		}
	})
}
