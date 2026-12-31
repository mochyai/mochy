//go:build darwin || linux || windows

package ws_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	machineenv "github.com/mochyai/mochy/internal/machine/execenv"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/ws"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
)

type countingMachines struct {
	m    machineenv.Machines
	puts *atomic.Int64
	gets *atomic.Int64
}

func (c countingMachines) GetStatus(ctx context.Context, o kernel.OwnerID, id kernel.MachineID) (domain.StatusView, error) {
	return c.m.GetStatus(ctx, o, id)
}

func (c countingMachines) Defer(ctx context.Context, o kernel.OwnerID, m kernel.MachineID, id domain.CallID, op domain.Op) error {
	return c.m.Defer(ctx, o, m, id, op)
}

func (c countingMachines) Invoke(ctx context.Context, req app.InvokeRequest) iter.Seq2[domain.BodyChunk, error] {
	switch req.Op.Kind {
	case domain.OpFSPut:
		c.puts.Add(1)
	case domain.OpFSGet:
		c.gets.Add(1)
	}
	return c.m.Invoke(ctx, req)
}

type wsTreeEnv struct {
	root  string
	world execenv.World
	puts  *atomic.Int64
	gets  *atomic.Int64
}

func wsTestShell() string {
	if runtime.GOOS == "windows" {
		return os.Getenv("ComSpec")
	}
	return "/bin/sh"
}

func randHexWS(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// startWSTreeEnv connects a real hostexec daemon to ws.Handler over WebSocket,
// enforcing SetReadLimit(welcome.MaxMessageBytes) on both ends so any frame
// over maxMsg fails the connection.
func startWSTreeEnv(t *testing.T, maxMsg int64, daemonVer proto.Version) *wsTreeEnv {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithCancel(context.Background())

	st := machinesql.New(db)
	svc, err := app.New(app.Config{
		Tx:        db,
		Bind:      st.Bind,
		Reader:    st,
		Wakeups:   st,
		Sealer:    testSealBox(t),
		Holds:     db.Process(),
		Clock:     wallclock.Clock{},
		Supported: domain.SupportedThrough(domain.ProtocolVersion(proto.Current)),
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}

	owner := kernel.OwnerID("o-" + randHexWS(6))
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	sp, err := svc.StartPairing(ctx, domain.PublicKey(pub), domain.Metadata{Hostname: "ws-box"}, "ip")
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := svc.ApprovePairing(ctx, kernel.Principal{Owner: owner, Subject: "sub"}, "a", app.PairRef{Code: string(sp.Code)}, "ws-box"); err != nil {
		cancel()
		t.Fatal(err)
	}
	id, err := svc.FinalizePairing(ctx, sp.ID, ed25519.Sign(priv, domain.PairSigningBytes(sp.ID, domain.PairActionFinalize)))
	if err != nil {
		cancel()
		t.Fatal(err)
	}

	h := ws.Handler(ws.Config{Service: svc, Clock: wallclock.Clock{}, MaxMessageBytes: maxMsg, Log: slog.Default()})
	var handlers sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		h.ServeHTTP(w, r)
	}))

	x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: "boot-ws", Shell: wsTestShell()})
	if err != nil {
		srv.Close()
		cancel()
		t.Fatal(err)
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + proto.PathConnect
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}

	_, chBytes, err := conn.ReadMessage()
	if err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	chMsg, err := proto.Unmarshal(chBytes)
	if err != nil || chMsg.Type != proto.TypeChallenge {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatalf("challenge = %+v %v", chMsg, err)
	}
	neg, err := domain.Negotiate(domain.ProtocolVersion(daemonVer),
		domain.Supported{Min: domain.ProtocolVersion(chMsg.Challenge.Min), Max: domain.ProtocolVersion(chMsg.Challenge.Max)})
	if err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	helloBytes, err := proto.Marshal(proto.Message{
		Type: proto.TypeHello,
		Hello: &proto.Hello{
			MachineID:    string(id),
			Version:      proto.Version(neg),
			Capabilities: proto.Capabilities{Exec: true, FS: true, Process: true, OS: runtime.GOOS, Arch: runtime.GOARCH},
			Sig:          ed25519.Sign(priv, domain.HelloSigningBytes(chMsg.Challenge.Nonce, id, neg)),
		},
	})
	if err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, helloBytes); err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	_, wBytes, err := conn.ReadMessage()
	if err != nil {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatal(err)
	}
	wMsg, err := proto.Unmarshal(wBytes)
	if err != nil || wMsg.Type != proto.TypeWelcome {
		conn.Close()
		x.Close()
		srv.Close()
		cancel()
		t.Fatalf("welcome = %+v %v", wMsg, err)
	}
	conn.SetReadLimit(wMsg.Welcome.MaxMessageBytes)

	outbox := make(chan proto.Message, 256)
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-outbox:
				if !ok {
					return
				}
				b, err := proto.Marshal(m)
				if err != nil {
					return
				}
				_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if err := conn.WriteMessage(websocket.TextMessage, b); err != nil {
					return
				}
			}
		}
	}()
	x.Attach(wMsg.Welcome.Epoch, wMsg.Welcome.Version, func(ch proto.Chunk) {
		select {
		case outbox <- proto.Message{Type: proto.TypeChunk, Chunk: &ch}:
		case <-ctx.Done():
		}
	})
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			m, err := proto.Unmarshal(data)
			if err != nil {
				return
			}
			switch m.Type {
			case proto.TypeCall:
				x.Call(*m.Call)
			case proto.TypeCancel:
				x.Cancel(m.Cancel.ID)
			case proto.TypeAck:
				x.Ack(wMsg.Welcome.Epoch, *m.Ack)
			case proto.TypeClose:
				return
			}
		}
	}()

	t.Cleanup(func() {
		cancel()
		_ = conn.Close()
		<-readDone
		<-writeDone
		x.Close()
		srv.Close()
		handlers.Wait()
	})

	root := filepath.Join(t.TempDir(), "mount")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	var puts, gets atomic.Int64
	p := machineenv.New(countingMachines{m: svc, puts: &puts, gets: &gets}, wallclock.Clock{}, 0, maxMsg)
	ref, err := p.Ensure(t.Context(), machineenv.WorldKey(id, "m-"+randHexWS(4)), execenv.Spec{Owner: owner, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	w, err := p.Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return &wsTreeEnv{root: root, world: w, puts: &puts, gets: &gets}
}

func buildWSTar(t *testing.T, fn func(tw *tar.Writer)) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	fn(tw)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

func addWSTarFile(t *testing.T, tw *tar.Writer, name string, data []byte) {
	t.Helper()
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Size:     int64(len(data)),
		Mode:     0o644,
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
}

func streamWSLargeTar(size int64) (io.Reader, <-chan [32]byte) {
	pr, pw := io.Pipe()
	sumCh := make(chan [32]byte, 1)
	go func() {
		tw := tar.NewWriter(pw)
		err := tw.WriteHeader(&tar.Header{
			Name:     "big.bin",
			Size:     size,
			Mode:     0o644,
			Typeflag: tar.TypeReg,
		})
		h := sha256.New()
		if err == nil {
			chunk := make([]byte, 256<<10)
			for i := range chunk {
				chunk[i] = byte(i*31 + 7)
			}
			for rem := size; rem > 0; {
				n := min(int64(len(chunk)), rem)
				chunk[0] = byte(rem >> 16)
				chunk[1] = byte(rem >> 8)
				h.Write(chunk[:n])
				if _, werr := tw.Write(chunk[:n]); werr != nil {
					err = werr
					break
				}
				rem -= n
			}
		}
		if err == nil {
			err = tw.Close()
		}
		_ = pw.CloseWithError(err)
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		sumCh <- sum
	}()
	return pr, sumCh
}

func TestWSExtractSmallFilesAndHeaderBudget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		maxMsg int64
	}{
		{"32m", 32 << 20},
		{"1m", 1 << 20},
	} {
		t.Run("500_small/"+tc.name, func(t *testing.T) {
			t.Parallel()
			env := startWSTreeEnv(t, tc.maxMsg, proto.Current)
			ext, err := env.world.FS().Extensions(t.Context())
			if err != nil || ext.Extractor == nil {
				t.Fatalf("1.2 WS world FS.Extensions = (%+v, %v), want Extractor", ext, err)
			}
			trees := ext.Extractor
			dir, err := env.world.FS().Resolve(t.Context(), "pull500")
			if err != nil {
				t.Fatal(err)
			}
			want := make(map[string][]byte, 500)
			archive := buildWSTar(t, func(tw *tar.Writer) {
				for i := range 500 {
					rel := fmt.Sprintf("d%02d/f%04d.txt", i%20, i)
					body := bytes.Repeat([]byte{byte('a' + i%26)}, 2048)
					want[rel] = body
					addWSTarFile(t, tw, rel, body)
				}
			})
			env.puts.Store(0)
			if err := trees.Extract(t.Context(), dir, archive); err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if tc.maxMsg == 32<<20 && env.puts.Load() > 2 {
				t.Fatalf("500 small files at 32 MiB WS took %d fs.put RPCs, want <= 2", env.puts.Load())
			}
			for rel, body := range want {
				got, err := os.ReadFile(filepath.Join(env.root, "pull500", filepath.FromSlash(rel)))
				if err != nil || !bytes.Equal(got, body) {
					t.Fatalf("%s mismatch: err=%v len=%d want=%d", rel, err, len(got), len(body))
				}
			}
		})
	}

	// 2500 1-byte files with heavily JSON-escaped names (<>& on Unix, &&& on
	// Windows) over 1 MiB WS: total JSON header exceeds 800 KiB (>1 MiB base64
	// on the wire), so omitting putHeadBudget blows past the 1 MiB WS frame
	// limit and under-counting JSON escaping flushes too few batches.
	t.Run("2500_escaped_names/1m", func(t *testing.T) {
		t.Parallel()
		env := startWSTreeEnv(t, 1<<20, proto.Current)
		ext, err := env.world.FS().Extensions(t.Context())
		if err != nil || ext.Extractor == nil {
			t.Fatalf("1.2 WS world FS.Extensions = (%+v, %v), want Extractor", ext, err)
		}
		trees := ext.Extractor
		dir, err := env.world.FS().Resolve(t.Context(), "esc")
		if err != nil {
			t.Fatal(err)
		}
		const (
			n             = 2500
			putHeadBudget = 64 << 10
		)
		stem := strings.Repeat("a<b>c&", 14) // 84 chars -> 294 bytes after JSON escaping
		if runtime.GOOS == "windows" {
			stem = strings.Repeat("a&b&c&", 14)
		}
		rootPrefix := strings.TrimRight(dir.Path, "/") + "/"
		names := make([]string, n)
		var totalSegJSON int64
		archive := buildWSTar(t, func(tw *tar.Writer) {
			for i := range n {
				rel := fmt.Sprintf("d%02d/%s_%04d.txt", i%10, stem, i)
				names[i] = rel
				addWSTarFile(t, tw, rel, []byte{byte('0' + i%10)})
				b, err := json.Marshal(hostexec.FSPutSeg{Path: rootPrefix + rel, Len: 1})
				if err != nil {
					t.Fatal(err)
				}
				totalSegJSON += int64(len(b)) + 1
			}
		})
		if totalSegJSON <= 800<<10 {
			t.Fatalf("test setup: totalSegJSON = %d, want > %d so unbudgeted batch exceeds 1 MiB WS frame", totalSegJSON, 800<<10)
		}
		env.puts.Store(0)
		if err := trees.Extract(t.Context(), dir, archive); err != nil {
			t.Fatalf("Extract 2500 escaped names over 1 MiB WS: %v", err)
		}
		wantMinPuts := (totalSegJSON + putHeadBudget - 1) / putHeadBudget
		if got := env.puts.Load(); got < wantMinPuts {
			t.Fatalf("fs.put RPCs = %d, want >= %d for %d bytes of JSON-escaped segment headers", got, wantMinPuts, totalSegJSON)
		}
		for i, rel := range names {
			got, err := os.ReadFile(filepath.Join(env.root, "esc", filepath.FromSlash(rel)))
			if err != nil || len(got) != 1 || got[0] != byte('0'+i%10) {
				t.Fatalf("%s = %q (%v)", rel, got, err)
			}
		}
	})
}

func TestWSExtractLargeFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		size   int64
		maxMsg int64
	}{
		{"25m/32m", 25 << 20, 32 << 20},
		{"25m/1m", 25 << 20, 1 << 20},
		{"105m/32m", 105 << 20, 32 << 20},
		{"105m/1m", 105 << 20, 1 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := startWSTreeEnv(t, tc.maxMsg, proto.Current)
			ext, err := env.world.FS().Extensions(t.Context())
			if err != nil || ext.Extractor == nil {
				t.Fatalf("1.2 WS world FS.Extensions = (%+v, %v), want Extractor", ext, err)
			}
			trees := ext.Extractor
			dir, err := env.world.FS().Resolve(t.Context(), "large")
			if err != nil {
				t.Fatal(err)
			}
			r, sumCh := streamWSLargeTar(tc.size)
			if err := trees.Extract(t.Context(), dir, r); err != nil {
				t.Fatalf("Extract(%s): %v", tc.name, err)
			}
			wantSum := <-sumCh
			f, err := os.Open(filepath.Join(env.root, "large", "big.bin"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			h := sha256.New()
			n, err := io.Copy(h, f)
			if err != nil || n != tc.size {
				t.Fatalf("written size = %d (err=%v), want %d", n, err, tc.size)
			}
			var gotSum [32]byte
			copy(gotSum[:], h.Sum(nil))
			if gotSum != wantSum {
				t.Fatalf("sha256 mismatch: got %x want %x", gotSum, wantSum)
			}
		})
	}
}

func TestWSProtocol11FallbackAndUnixBackslashParity(t *testing.T) {
	t.Parallel()
	// A daemon negotiating 1.1 over real WS must not expose Extractor.
	env11 := startWSTreeEnv(t, 32<<20, proto.Version{Major: 1, Minor: 1})
	if ext11, err := env11.world.FS().Extensions(t.Context()); err != nil || ext11.Extractor != nil {
		t.Fatalf("1.1 WS daemon world FS.Extensions = (%+v, %v), want nil Extractor", ext11, err)
	}

	if runtime.GOOS == "windows" {
		return
	}

	env12 := startWSTreeEnv(t, 1<<20, proto.Current)
	ext12, err := env12.world.FS().Extensions(t.Context())
	if err != nil || ext12.Extractor == nil {
		t.Fatalf("1.2 WS daemon world FS.Extensions = (%+v, %v), want Extractor", ext12, err)
	}
	trees12 := ext12.Extractor
	dir11, err := env11.world.FS().Resolve(t.Context(), "cloud")
	if err != nil {
		t.Fatal(err)
	}
	dir12, err := env12.world.FS().Resolve(t.Context(), "cloud")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		`a\b.txt`:       "backslash-content",
		`sub/x:y\z.txt`: "colon-and-backslash",
	}
	for rel, content := range files {
		childTarget := execenv.Target{
			Path:        strings.TrimRight(dir11.Path, "/") + "/" + rel,
			DisplayPath: strings.TrimRight(dir11.DisplayPath, "/") + "/" + rel,
		}
		if _, err := env11.world.FS().Write(t.Context(), childTarget, []byte(content), execenv.Any()); err != nil {
			t.Fatalf("1.1 write %q: %v", rel, err)
		}
	}
	archive := buildWSTar(t, func(tw *tar.Writer) {
		for rel, content := range files {
			addWSTarFile(t, tw, rel, []byte(content))
		}
	})
	if err := trees12.Extract(t.Context(), dir12, archive); err != nil {
		t.Fatalf("1.2 Extract backslash files: %v", err)
	}
	for rel, want := range files {
		got11, err := os.ReadFile(filepath.Join(env11.root, "cloud", rel))
		if err != nil {
			t.Fatalf("1.1 read %q: %v", rel, err)
		}
		got12, err := os.ReadFile(filepath.Join(env12.root, "cloud", rel))
		if err != nil {
			t.Fatalf("1.2 read %q: %v", rel, err)
		}
		if string(got11) != want || string(got12) != want {
			t.Fatalf("%q: 1.1=%q 1.2=%q want=%q", rel, got11, got12, want)
		}
	}
}

func TestWSBulkFSReadFilesAndProtocolGating(t *testing.T) {
	t.Parallel()
	// A 1.2 WS daemon exposes Extractor but NOT BatchReader or Archiver.
	env12 := startWSTreeEnv(t, 32<<20, proto.Version{Major: 1, Minor: 2})
	ext12, err := env12.world.FS().Extensions(t.Context())
	if err != nil || ext12.Extractor == nil {
		t.Fatalf("1.2 WS daemon world FS.Extensions = (%+v, %v), want Extractor", ext12, err)
	}
	if ext12.BatchReader != nil || ext12.Archiver != nil {
		t.Fatalf("1.2 WS daemon world FS.Extensions = %+v, want nil BatchReader/Archiver", ext12)
	}

	// Both 1 MiB and 32 MiB MaxMessageBytes pass 500 x 2 KiB small files in <= 2 fs.get RPCs.
	for _, maxMsg := range []int64{1 << 20, 32 << 20} {
		t.Run(fmt.Sprintf("maxMsg=%dMiB", maxMsg>>20), func(t *testing.T) {
			t.Parallel()
			env := startWSTreeEnv(t, maxMsg, proto.Current)
			ext, err := env.world.FS().Extensions(t.Context())
			if err != nil || ext.BatchReader == nil {
				t.Fatalf("1.3 WS daemon world FS.Extensions = (%+v, %v), want BatchReader", ext, err)
			}
			br := ext.BatchReader

			const n = 500
			targets := make([]execenv.Target, n)
			want := make([][]byte, n)
			for i := range n {
				rel := fmt.Sprintf("pkg%d/file-%03d.txt", i%12, i)
				full := filepath.Join(env.root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				body := bytes.Repeat([]byte{byte('a' + (i % 26))}, 2048)
				if err := os.WriteFile(full, body, 0o644); err != nil {
					t.Fatal(err)
				}
				targets[i] = execenv.Target{Path: rel, DisplayPath: rel}
				want[i] = body
			}
			env.gets.Store(0)
			got, err := br.ReadFiles(t.Context(), targets)
			if err != nil {
				t.Fatalf("WS ReadFiles 500 files: %v", err)
			}
			if len(got) != n {
				t.Fatalf("WS ReadFiles len = %d, want %d", len(got), n)
			}
			for i := range n {
				if !bytes.Equal(got[i], want[i]) {
					t.Fatalf("file %d mismatch", i)
				}
			}
			if calls := env.gets.Load(); calls == 0 || calls > 2 {
				t.Fatalf("WS fs.get RPC count = %d, want 1..2", calls)
			}
		})
	}

	// 2000 paths with '<', '>', '&' (each expands to 6-byte JSON escape) at 1 MiB WS
	// must split cleanly under maxGetReqBytes without exceeding SetReadLimit.
	if runtime.GOOS != "windows" {
		t.Run("escaped_paths_chunk_under_1MiB_WS", func(t *testing.T) {
			env := startWSTreeEnv(t, 1<<20, proto.Current)
			ext, err := env.world.FS().Extensions(t.Context())
			if err != nil || ext.BatchReader == nil {
				t.Fatalf("1.3 WS daemon world FS.Extensions = (%+v, %v), want BatchReader", ext, err)
			}
			br := ext.BatchReader
			const n = 2000
			targets := make([]execenv.Target, n)
			sub := filepath.Join(env.root, "esc")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			for i := range n {
				// ~30 chars with 20 JSON-escaped chars => ~130 JSON bytes each => ~260 KiB total (> 256 KiB).
				name := fmt.Sprintf("f%04d_%s.txt", i, strings.Repeat("<>&", 8))
				rel := "esc/" + name
				if err := os.WriteFile(filepath.Join(sub, name), []byte{byte(i % 251)}, 0o644); err != nil {
					t.Fatal(err)
				}
				targets[i] = execenv.Target{Path: rel, DisplayPath: rel}
			}
			env.gets.Store(0)
			got, err := br.ReadFiles(t.Context(), targets)
			if err != nil {
				t.Fatalf("WS escaped ReadFiles: %v", err)
			}
			if len(got) != n {
				t.Fatalf("got %d files, want %d", len(got), n)
			}
			for i := range n {
				if len(got[i]) != 1 || got[i][0] != byte(i%251) {
					t.Fatalf("file %d = %x, want %x", i, got[i], byte(i%251))
				}
			}
			if calls := env.gets.Load(); calls < 2 {
				t.Fatalf("expected request chunking (>= 2 fs.get RPCs), got %d", calls)
			}
			// Missing file surfaces fs.ErrNotExist over WS.
			if _, err := br.ReadFiles(t.Context(), []execenv.Target{{Path: "esc/does-not-exist"}}); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("missing err = %v, want fs.ErrNotExist", err)
			}
		})
	}
}
