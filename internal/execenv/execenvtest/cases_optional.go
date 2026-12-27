package execenvtest

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

func assertNotTypedNil(t *testing.T, label string, v any) {
	t.Helper()
	if v == nil {
		return
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice, reflect.UnsafePointer:
		if rv.IsNil() {
			t.Fatalf("%s holds a typed-nil %T", label, v)
		}
	}
}

func testExtensionsNoTypedNil(t *testing.T, s Subject) {
	if s.Driver.Provisioner == nil {
		t.Fatal("Driver.Provisioner is nil")
	}
	assertNotTypedNil(t, "Driver.Provisioner", s.Driver.Provisioner)
	assertNotTypedNil(t, "Driver.Inventory", s.Driver.Inventory)
	assertNotTypedNil(t, "Driver.Suspender", s.Driver.Suspender)
	assertNotTypedNil(t, "Driver.VolumeCleaner", s.Driver.VolumeCleaner)
	assertNotTypedNil(t, "Driver.Dialer", s.Driver.Dialer)
	assertNotTypedNil(t, "Driver.DaemonInfo", s.Driver.DaemonInfo)
	assertNotTypedNil(t, "Driver.Deferrer", s.Driver.Deferrer)

	ctx := testCtx(t)
	wd := ensure(t, s)
	br, err := wd.w.Browser(ctx)
	must(t, "World.Browser", err)
	assertNotTypedNil(t, "World.Browser", br)

	ext, err := wd.w.FS().Extensions(ctx)
	must(t, "FS.Extensions", err)
	assertNotTypedNil(t, "FSExtensions.Searcher", ext.Searcher)
	assertNotTypedNil(t, "FSExtensions.Renamer", ext.Renamer)
	assertNotTypedNil(t, "FSExtensions.Archiver", ext.Archiver)
	assertNotTypedNil(t, "FSExtensions.Extractor", ext.Extractor)
	assertNotTypedNil(t, "FSExtensions.BatchReader", ext.BatchReader)
}

// TestSuspender verifies the Suspender contract against a provider: Stop
// transitions a running world to Alive=false idempotently without destroying
// it, Ensure wakes the same Ref again, and Stop on an unknown Ref returns
// ErrNotFound.
func TestSuspender(t *testing.T, newSubject func(t *testing.T) Subject) {
	t.Helper()
	t.Run("StopWakeIdempotent", func(t *testing.T) {
		s := newSubject(t)
		susp := s.Driver.Suspender
		if susp == nil {
			t.Fatalf("Driver %+v does not expose execenv.Suspender", s.Driver)
		}
		ctx := testCtx(t)
		wd := ensure(t, s)
		writeFile(t, wd.w, "persist.txt", "before-stop")
		must(t, "Stop", susp.Stop(ctx, wd.ref, 2*time.Second))
		must(t, "Stop again", susp.Stop(ctx, wd.ref, 2*time.Second))

		st, err := s.Driver.Provisioner.Inspect(ctx, wd.ref)
		must(t, "Inspect after Stop", err)
		if st.Alive {
			t.Fatalf("Inspect after Stop = %+v, want Alive=false", st)
		}

		ref2, err := s.Driver.Provisioner.Ensure(ctx, wd.key, wd.spec)
		must(t, "Ensure wake", err)
		if ref2 != wd.ref {
			t.Fatalf("Ensure wake ref = %v, want %v", ref2, wd.ref)
		}
		st, err = s.Driver.Provisioner.Inspect(ctx, wd.ref)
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
		susp := s.Driver.Suspender
		if susp == nil {
			t.Fatalf("Driver %+v does not expose execenv.Suspender", s.Driver)
		}
		ctx := testCtx(t)
		wd := ensure(t, s)
		must(t, "Destroy", s.Driver.Provisioner.Destroy(ctx, wd.ref))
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
		dialer := s.Driver.Dialer
		if dialer == nil {
			t.Fatalf("Driver %+v does not expose execenv.Dialer", s.Driver)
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
		dialer := s.Driver.Dialer
		if dialer == nil {
			t.Fatalf("Driver %+v does not expose execenv.Dialer", s.Driver)
		}
		wd := ensure(t, s)
		if _, err := dialer.DialLoopback(testCtx(t), wd.ref, 0); err == nil {
			t.Fatal("DialLoopback(port=0) succeeded, want error")
		}
	})

	t.Run("DialDestroyedWorldIsNotFound", func(t *testing.T) {
		s := newSubject(t)
		dialer := s.Driver.Dialer
		if dialer == nil {
			t.Fatalf("Driver %+v does not expose execenv.Dialer", s.Driver)
		}
		wd := ensure(t, s)
		must(t, "Destroy", s.Driver.Provisioner.Destroy(testCtx(t), wd.ref))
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
		ext, err := fsys.Extensions(ctx)
		must(t, "FS.Extensions", err)
		ren := ext.Renamer
		if ren == nil {
			t.Fatalf("FS %T does not expose execenv.Renamer", fsys)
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
		ext, err := fsys.Extensions(ctx)
		must(t, "FS.Extensions", err)
		ren := ext.Renamer
		if ren == nil {
			t.Fatalf("FS %T does not expose execenv.Renamer", fsys)
		}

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
}
