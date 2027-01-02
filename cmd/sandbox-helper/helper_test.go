package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/execenv/fsearch"
)

func TestRunGrep(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc Hello() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reqBytes, err := json.Marshal(sandboxhelper.GrepRequest{
		Query: fsearch.Query{
			Pattern:     "Hello",
			Root:        dir,
			Dir:         dir,
			Display:     ".",
			Mode:        fsearch.ModeContent,
			LineNumbers: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runGrep(t.Context(), bytes.NewReader(reqBytes), &out); err != nil {
		t.Fatalf("runGrep: %v", err)
	}
	var resp sandboxhelper.GrepResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Output != "main.go:2:func Hello() {}\n" || resp.Truncated || resp.Error != "" {
		t.Fatalf("resp = %+v", resp)
	}

	// Bad regex returns an error and emits JSON error field.
	badReq, _ := json.Marshal(sandboxhelper.GrepRequest{Query: fsearch.Query{Pattern: "(", Root: dir, Dir: dir}})
	out.Reset()
	if err := runGrep(t.Context(), bytes.NewReader(badReq), &out); err == nil {
		t.Fatal("want error for invalid regex")
	}
	var errResp sandboxhelper.GrepResponse
	if err := json.Unmarshal(out.Bytes(), &errResp); err != nil || errResp.Error == "" {
		t.Fatalf("errResp = %+v, err = %v", errResp, err)
	}
}

func TestRunLS_BoundedAndSpecialNames(t *testing.T) {
	dir := t.TempDir()
	names := []string{"-leading-dash", "with space.txt", "line1\nline2.txt", "z.txt"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("z.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runLS([]string{dir, "10"}, &out); err != nil {
		t.Fatalf("runLS: %v", err)
	}
	var resp sandboxhelper.LSResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode ls: %v", err)
	}
	if resp.Truncated || len(resp.Entries) != 5 {
		t.Fatalf("resp = %+v, want 5 non-truncated entries", resp)
	}
	got := map[string]sandboxhelper.LSEntry{}
	for _, e := range resp.Entries {
		name := e.Name
		if e.NameB64 != "" {
			raw, err := base64.StdEncoding.DecodeString(e.NameB64)
			if err != nil {
				t.Fatalf("decode name_b64: %v", err)
			}
			name = string(raw)
		}
		got[name] = e
	}
	for _, name := range names {
		if e, ok := got[name]; !ok || !e.IsRegular {
			t.Fatalf("entry %q = %+v (ok=%v), want regular", name, e, ok)
		}
	}
	if !got["link.txt"].IsSymlink {
		t.Fatalf("link.txt = %+v, want symlink", got["link.txt"])
	}

	// Bounded read with limit=2 truncates cleanly.
	out.Reset()
	if err := runLS([]string{dir, "2"}, &out); err != nil {
		t.Fatalf("runLS truncated: %v", err)
	}
	resp = sandboxhelper.LSResponse{}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Truncated || len(resp.Entries) != 2 {
		t.Fatalf("bounded resp = %+v, want 2 truncated entries", resp)
	}
}

func TestRunSlice(t *testing.T) {
	dir := t.TempDir()
	fpath := filepath.Join(dir, "sample.bin")
	payload := append([]byte("0123456789"), []byte{0x00, 0x0a, 0xff, 'A', 'B'}...)
	if err := os.WriteFile(fpath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(fpath)
	if err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "link.bin")
	if err := os.Symlink(fpath, linkPath); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runSlice([]string{fpath, "4", "8"}, &out); err != nil {
		t.Fatalf("runSlice: %v", err)
	}
	hdr, body, err := sandboxhelper.DecodeSlice(out.Bytes())
	if err != nil {
		t.Fatalf("DecodeSlice: %v", err)
	}
	if hdr.Size != int64(len(payload)) || hdr.ModNanos != info.ModTime().UnixNano() || hdr.Length != 8 {
		t.Fatalf("hdr = %+v", hdr)
	}
	if !bytes.Equal(body, payload[4:12]) {
		t.Fatalf("body = %x, want %x", body, payload[4:12])
	}

	// Offset past EOF returns empty payload with full size metadata.
	out.Reset()
	if err := runSlice([]string{fpath, "100", "16"}, &out); err != nil {
		t.Fatalf("runSlice past EOF: %v", err)
	}
	hdr, body, err = sandboxhelper.DecodeSlice(out.Bytes())
	if err != nil || hdr.Size != int64(len(payload)) || hdr.Length != 0 || len(body) != 0 {
		t.Fatalf("past EOF = (%+v, %x, %v)", hdr, body, err)
	}

	// Zero length returns metadata only.
	out.Reset()
	if err := runSlice([]string{fpath, "0", "0"}, &out); err != nil {
		t.Fatalf("runSlice zero len: %v", err)
	}
	hdr, body, err = sandboxhelper.DecodeSlice(out.Bytes())
	if err != nil || hdr.Size != int64(len(payload)) || hdr.Length != 0 || len(body) != 0 {
		t.Fatalf("zero len = (%+v, %x, %v)", hdr, body, err)
	}

	// Rejects symlinks, directories, negative offset, and over-limit length.
	for _, args := range [][]string{
		{linkPath, "0", "4"},
		{dir, "0", "4"},
		{fpath, "-1", "4"},
		{fpath, "0", strconv.Itoa(sandboxhelper.MaxSliceBytes + 1)},
	} {
		out.Reset()
		if err := runSlice(args, &out); err == nil {
			t.Errorf("runSlice(%v) succeeded, want error", args)
		}
	}
}

func TestRunDial_IPv4AndIPv6AndBidirectionalHalfClose(t *testing.T) {
	t.Run("client half-close while server keeps streaming", func(t *testing.T) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		serverDone := make(chan error, 1)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				serverDone <- err
				return
			}
			defer c.Close()
			got, err := io.ReadAll(c) // waits until client sends CloseWrite!
			if err != nil {
				serverDone <- err
				return
			}
			_, err = c.Write(append([]byte("reply:"), got...))
			serverDone <- err
		}()
		port := splitPort(t, ln.Addr().String())
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		var inMu sync.Mutex
		dialDone := make(chan error, 1)
		go func() {
			err := runDial(t.Context(), []string{port}, inR, outW)
			outW.Close()
			dialDone <- err
		}()

		typ, _, err := sandboxhelper.ReadFrame(outR)
		if err != nil || typ != sandboxhelper.FrameOK {
			t.Fatalf("handshake = 0x%02x, %v, want FrameOK", typ, err)
		}
		if err := sandboxhelper.WriteFrame(inW, &inMu, sandboxhelper.FrameData, []byte("client-payload")); err != nil {
			t.Fatal(err)
		}
		if err := sandboxhelper.WriteFrame(inW, &inMu, sandboxhelper.FrameEOF, nil); err != nil {
			t.Fatal(err)
		}
		var collected bytes.Buffer
		for {
			ft, payload, err := sandboxhelper.ReadFrame(outR)
			if err != nil {
				t.Fatalf("ReadFrame: %v", err)
			}
			if ft == sandboxhelper.FrameEOF {
				break
			}
			if ft != sandboxhelper.FrameData {
				t.Fatalf("unexpected frame 0x%02x", ft)
			}
			collected.Write(payload)
		}
		inW.Close()
		if collected.String() != "reply:client-payload" {
			t.Fatalf("reply = %q", collected.String())
		}
		if err := <-serverDone; err != nil {
			t.Fatalf("server: %v", err)
		}
		if err := <-dialDone; err != nil {
			t.Fatalf("runDial: %v", err)
		}
	})

	t.Run("server half-close while client keeps writing", func(t *testing.T) {
		ln, err := net.Listen("tcp6", "[::1]:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		received := make(chan string, 1)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			_, _ = c.Write([]byte("hello-then-eof")) // test fixture
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.CloseWrite() // close server write side immediately
			}
			b, _ := io.ReadAll(c) // must still receive client writes!
			received <- string(b)
		}()

		port := splitPort(t, ln.Addr().String())
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		var inMu sync.Mutex
		dialDone := make(chan error, 1)
		go func() {
			err := runDial(t.Context(), []string{port}, inR, outW)
			outW.Close()
			dialDone <- err
		}()

		typ, _, err := sandboxhelper.ReadFrame(outR)
		if err != nil || typ != sandboxhelper.FrameOK {
			t.Fatalf("handshake ipv6 = 0x%02x, %v, want FrameOK", typ, err)
		}
		var fromServer bytes.Buffer
		for {
			ft, payload, err := sandboxhelper.ReadFrame(outR)
			if err != nil {
				t.Fatalf("ReadFrame: %v", err)
			}
			if ft == sandboxhelper.FrameEOF {
				break
			}
			fromServer.Write(payload)
		}
		if fromServer.String() != "hello-then-eof" {
			t.Fatalf("fromServer = %q", fromServer.String())
		}
		// Server already closed its write side; write side to server must STILL work!
		if err := sandboxhelper.WriteFrame(inW, &inMu, sandboxhelper.FrameData, []byte("after-server-eof")); err != nil {
			t.Fatal(err)
		}
		if err := sandboxhelper.WriteFrame(inW, &inMu, sandboxhelper.FrameEOF, nil); err != nil {
			t.Fatal(err)
		}
		inW.Close()
		if got := <-received; got != "after-server-eof" {
			t.Fatalf("server received %q, want after-server-eof", got)
		}
		if err := <-dialDone; err != nil {
			t.Fatalf("runDial: %v", err)
		}
	})

	t.Run("connect failure sends FrameErr", func(t *testing.T) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := splitPort(t, ln.Addr().String())
		ln.Close() // guaranteed refused port

		var out bytes.Buffer
		if err := runDial(t.Context(), []string{port}, bytes.NewReader(nil), &out); err == nil {
			t.Fatal("want connect error on closed port")
		}
		typ, payload, err := sandboxhelper.ReadFrame(&out)
		if err != nil || typ != sandboxhelper.FrameErr || len(payload) == 0 {
			t.Fatalf("frame = 0x%02x %q %v, want FrameErr", typ, payload, err)
		}
	})
}

func TestRunProbeNet_DistinguishesOKAndRefused(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	var out bytes.Buffer
	if err := runProbeNet(t.Context(), []string{"--tcp", ln.Addr().String(), "--timeout", "1s"}, &out); err != nil {
		t.Fatal(err)
	}
	var res []probeResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || len(res) != 1 || res[0].Outcome != "ok" {
		t.Fatalf("ok probe = %+v, err=%v", res, err)
	}

	closedLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closedLn.Addr().String()
	closedLn.Close()

	out.Reset()
	if err := runProbeNet(t.Context(), []string{"--tcp", closedAddr, "--timeout", "1s"}, &out); err != nil {
		t.Fatal(err)
	}
	res = nil
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || len(res) != 1 || res[0].Outcome != "refused" {
		t.Fatalf("refused probe = %+v, err=%v, want refused", res, err)
	}
}

func splitPort(t *testing.T, addr string) string {
	t.Helper()
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strconv.ParseUint(p, 10, 16); err != nil {
		t.Fatal(err)
	}
	return p
}
