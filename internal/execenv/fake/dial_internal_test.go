//go:build darwin || linux

package fake

import (
	"fmt"
	"io"
	"net"
	"strconv"
	"syscall"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
)

func TestIsConnRefusedForOS(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		err  error
		goos string
		want bool
	}{
		{"nil", nil, "windows", false},
		{"econnrefused darwin", syscall.ECONNREFUSED, "darwin", true},
		{"econnrefused linux", fmt.Errorf("dial: %w", syscall.ECONNREFUSED), "linux", true},
		{"econnrefused windows", syscall.ECONNREFUSED, "windows", true},
		{"wsaeconnrefused windows", fmt.Errorf("connectex: %w", wsaeconnrefused), "windows", true},
		{"wsaeconnrefused linux", wsaeconnrefused, "linux", false},
		{"wsaeconnrefused darwin", wsaeconnrefused, "darwin", false},
		{"other errno windows", syscall.ETIMEDOUT, "windows", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isConnRefusedForOS(tc.err, tc.goos); got != tc.want {
				t.Fatalf("isConnRefusedForOS(%v, %q) = %v, want %v", tc.err, tc.goos, got, tc.want)
			}
		})
	}
}

func TestDialLoopbackIPv6Fallback(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Fatalf("listen tcp6: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c) // test echo server
			}()
		}
	}()

	_, pstr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(pstr, 10, 16)
	if err != nil {
		t.Fatal(err)
	}

	b := NewBackend(t.TempDir())
	p := b.New()
	ref, err := p.Ensure(t.Context(), "w-dial-v6", execenv.Spec{Owner: "owner-1"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := p.DialLoopback(t.Context(), ref, uint16(port))
	if err != nil {
		t.Fatalf("DialLoopback ipv6 fallback: %v", err)
	}
	defer conn.Close()

	want := []byte("ping-v6")
	if _, err := conn.Write(want); err != nil {
		t.Fatal(err)
	}
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		if err := cw.CloseWrite(); err != nil {
			t.Fatal(err)
		}
	}
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("echo = %q, want %q", got, want)
	}
}
