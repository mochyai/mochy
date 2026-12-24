//go:build e2e

package e2e

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bufio"
	"io"
)

// The terminal and file browser must reach the same paired computer, even
// when the server has no sandbox. The file is created only in the test client.
func TestPairedComputerFilesAndTerminal(t *testing.T) {
	t.Parallel()
	s := startServer(t, "server", sqliteEngine.dsn(t), filepath.Join(t.TempDir(), "state"), append([]string{"--sandbox=none"}, machinesConfig(t, 120)...)...)
	pc := pairComputer(t, s)
	root := "/api/environments/" + pc.id
	s.call(http.MethodGet, root+"/files", nil, http.StatusConflict, nil)
	if err := os.WriteFile(pc.path("report.txt"), []byte("paired-file-content"), 0600); err != nil {
		t.Fatal(err)
	}
	pc.start()
	eventually(t, "computer online", func() bool { return s.online(pc.id) })
	var device struct {
		WorkDir string `json:"work_dir"`
	}
	s.call(http.MethodGet, root, nil, http.StatusOK, &device)
	if device.WorkDir != filepath.ToSlash(pc.workDir) {
		t.Fatalf("work dir = %q, want %q", device.WorkDir, pc.workDir)
	}
	var list struct {
		Entries []struct {
			Path string `json:"path"`
		} `json:"entries"`
	}
	s.call(http.MethodGet, root+"/files?path="+url.QueryEscape(device.WorkDir), nil, http.StatusOK, &list)
	if len(list.Entries) != 1 || list.Entries[0].Path != device.WorkDir+"/report.txt" {
		t.Fatalf("device entries: %+v", list)
	}
	code, data := s.do(http.MethodGet, root+"/files/content?path="+url.QueryEscape(list.Entries[0].Path), nil)
	if code != http.StatusOK || string(data) != "paired-file-content" {
		t.Fatalf("file content %d %q", code, data)
	}
	s.call(http.MethodGet, root+"/files?path=/proc", nil, http.StatusBadRequest, nil)
	checkMachineTerminal(t, s, root, "cat report.txt", "paired-file-content")
}

func TestDesktopMachineFilesAndTerminal(t *testing.T) {
	t.Parallel()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := startDesktopInHome(t, filepath.Join(t.TempDir(), "state"), home)
	var device struct {
		HostID string `json:"host_id"`
	}
	d.call(http.MethodGet, "/api/environment/default", nil, http.StatusOK, &device)
	root := "/api/environments/" + device.HostID
	var detail struct {
		WorkDir string `json:"work_dir"`
	}
	d.call(http.MethodGet, root, nil, http.StatusOK, &detail)
	if detail.WorkDir != filepath.ToSlash(home) {
		t.Fatalf("local computer work_dir = %q, want %q", detail.WorkDir, filepath.ToSlash(home))
	}
	checkMachineTerminal(t, d, root, "pwd", detail.WorkDir)
}

func checkMachineTerminal(t *testing.T, s *proc, root, command, want string) {
	t.Helper()
	req := s.request(http.MethodGet, root+"/terminal?cols=80&rows=24", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Origin", s.base)
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("Sec-WebSocket-Protocol", "terminal.v1")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// A client timeout wraps the upgraded body in a read-only stream.
	resp, err := http.DefaultTransport.RoundTrip(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("terminal: %s", resp.Status)
	}
	conn, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		t.Fatalf("terminal upgrade returned %T", resp.Body)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	payload := []byte(command + "\r")
	if len(payload) > 125 {
		t.Fatal("test command too long")
	}
	frame := []byte{0x82, 0x80 | byte(len(payload)), 1, 2, 3, 4}
	for i, b := range payload {
		frame = append(frame, b^frame[2+i%4])
	}
	if _, err := conn.Write(frame); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	var output strings.Builder
	for !strings.Contains(output.String(), want) {
		var hdr [2]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			t.Fatalf("terminal %v: %s", err, output.String())
		}
		kind := hdr[0] & 15
		size := uint16(hdr[1] & 127)
		switch size {
		case 126:
			if err := binary.Read(r, binary.BigEndian, &size); err != nil {
				t.Fatal(err)
			}
		case 127:
			t.Fatal("unexpected large terminal frame")
		}
		b := make([]byte, size)
		_, err := io.ReadFull(r, b)
		if err != nil {
			t.Fatalf("terminal %v: %s", err, output.String())
		}
		if kind == 8 {
			t.Fatalf("terminal closed: %s", b)
		}
		if kind == 2 {
			output.Write(b)
		}
	}
}
