//go:build darwin || linux || windows

package execenv_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	machineenv "github.com/mochyai/mochy/internal/machine/execenv"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/transport/inproc"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
)

type treeHarness struct {
	owner kernel.OwnerID
	id    kernel.MachineID
	root  string
	world execenv.World
	puts  *atomic.Int64
	gets  *atomic.Int64
}

type protoOverrideMachines struct {
	machineenv.Machines
	proto domain.ProtocolVersion
}

func (p protoOverrideMachines) GetStatus(ctx context.Context, o kernel.OwnerID, id kernel.MachineID) (domain.StatusView, error) {
	st, err := p.Machines.GetStatus(ctx, o, id)
	if err == nil {
		st.ProtocolVersion = p.proto
	}
	return st, err
}

func startInprocTreeEnv(t *testing.T, maxMsg int64, protoOverride *domain.ProtocolVersion) *treeHarness {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	svc := newService(t, ctx, db)
	x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: "boot-1", Shell: worldShell})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	owner := kernel.OwnerID("o-" + randHex(6))
	link, err := inproc.Start(ctx, svc, x, owner, domain.InstallID("i-"+randHex(6)), domain.Metadata{Hostname: "desk"})
	if err != nil {
		x.Close()
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := link.Close(context.Background()); err != nil {
			t.Error(err)
		}
		x.Close()
		cancel()
	})
	var puts, gets atomic.Int64
	var m machineenv.Machines = &interceptMachines{
		m: svc,
		onInvoke: func(req app.InvokeRequest) (app.InvokeRequest, func()) {
			switch req.Op.Kind {
			case domain.OpFSPut:
				puts.Add(1)
			case domain.OpFSGet:
				gets.Add(1)
			}
			return req, nil
		},
	}
	if protoOverride != nil {
		m = protoOverrideMachines{Machines: m, proto: *protoOverride}
	}
	root := filepath.Join(t.TempDir(), "mount")
	mustMkdir(t, root)
	p := machineenv.New(m, clock{}, 0, maxMsg)
	ref, err := p.Ensure(t.Context(), machineenv.WorldKey(link.Machine(), "m-"+randHex(4)), execenv.Spec{Owner: owner, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	w, err := p.Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return &treeHarness{owner: owner, id: link.Machine(), root: root, world: w, puts: &puts, gets: &gets}
}

func buildTar(t *testing.T, fn func(tw *tar.Writer)) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	fn(tw)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

func addTarFile(t *testing.T, tw *tar.Writer, name string, data []byte) {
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

func streamLargeTar(size int64) (io.Reader, <-chan [32]byte) {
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

func TestExtractInproc(t *testing.T) {
	for _, tc := range []struct {
		name   string
		maxMsg int64
	}{
		{"32m", 32 << 20},
		{"1m", 1 << 20},
	} {
		t.Run("500_small/"+tc.name, func(t *testing.T) {
			env := startInprocTreeEnv(t, tc.maxMsg, nil)
			ext, err := env.world.FS().Extensions(t.Context())
			if err != nil || ext.Extractor == nil {
				t.Fatalf("1.2 world FS.Extensions = (%+v, %v), want Extractor", ext, err)
			}
			trees := ext.Extractor
			dir, err := env.world.FS().Resolve(t.Context(), "pull500")
			if err != nil {
				t.Fatal(err)
			}
			want := make(map[string][]byte, 500)
			archive := buildTar(t, func(tw *tar.Writer) {
				for i := range 500 {
					rel := fmt.Sprintf("d%02d/f%04d.txt", i%20, i)
					body := bytes.Repeat([]byte{byte('a' + i%26)}, 2048)
					want[rel] = body
					addTarFile(t, tw, rel, body)
				}
			})
			env.puts.Store(0)
			if err := trees.Extract(t.Context(), dir, archive); err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if tc.maxMsg == 32<<20 && env.puts.Load() > 2 {
				t.Fatalf("500 small files at 32 MiB took %d fs.put RPCs, want <= 2", env.puts.Load())
			}
			for rel, body := range want {
				got, err := os.ReadFile(filepath.Join(env.root, "pull500", filepath.FromSlash(rel)))
				if err != nil || !bytes.Equal(got, body) {
					t.Fatalf("%s mismatch: err=%v len=%d want=%d", rel, err, len(got), len(body))
				}
			}
		})

		t.Run("25m_single/"+tc.name, func(t *testing.T) {
			env := startInprocTreeEnv(t, tc.maxMsg, nil)
			ext, err := env.world.FS().Extensions(t.Context())
			if err != nil || ext.Extractor == nil {
				t.Fatalf("1.2 world FS.Extensions = (%+v, %v), want Extractor", ext, err)
			}
			trees := ext.Extractor
			dir, err := env.world.FS().Resolve(t.Context(), "large")
			if err != nil {
				t.Fatal(err)
			}
			const size = 25 << 20
			r, sumCh := streamLargeTar(size)
			if err := trees.Extract(t.Context(), dir, r); err != nil {
				t.Fatalf("Extract(25m): %v", err)
			}
			wantSum := <-sumCh
			f, err := os.Open(filepath.Join(env.root, "large", "big.bin"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			h := sha256.New()
			n, err := io.Copy(h, f)
			if err != nil || n != size {
				t.Fatalf("read written file: n=%d err=%v", n, err)
			}
			var gotSum [32]byte
			copy(gotSum[:], h.Sum(nil))
			if gotSum != wantSum {
				t.Fatalf("sha256 mismatch: got %x want %x", gotSum, wantSum)
			}
		})
	}
}

func TestExtractEdgeCasesAndProtocolGating(t *testing.T) {
	env := startInprocTreeEnv(t, 32<<20, nil)
	ext, err := env.world.FS().Extensions(t.Context())
	if err != nil || ext.Extractor == nil {
		t.Fatalf("1.2 world FS.Extensions = (%+v, %v), want Extractor", ext, err)
	}
	if ext.Archiver != nil {
		t.Fatal("machine world FS unexpectedly exposes Archiver")
	}
	trees := ext.Extractor

	// Empty tar creates target directory t.
	emptyDir, err := env.world.FS().Resolve(t.Context(), "empty-tree/sub")
	if err != nil {
		t.Fatal(err)
	}
	if err := trees.Extract(t.Context(), emptyDir, buildTar(t, func(*tar.Writer) {})); err != nil {
		t.Fatalf("empty tar Extract: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(env.root, "empty-tree", "sub")); err != nil || !fi.IsDir() {
		t.Fatalf("empty tar dir missing: %v %v", fi, err)
	}

	// Non-regular entries (dir, symlink, hardlink) are skipped; regular files succeed.
	mixedDir, err := env.world.FS().Resolve(t.Context(), "mixed")
	if err != nil {
		t.Fatal(err)
	}
	mixed := buildTar(t, func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755})
		_ = tw.WriteHeader(&tar.Header{Name: "sub/", Typeflag: tar.TypeDir, Mode: 0o755})
		_ = tw.WriteHeader(&tar.Header{Name: "sym", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
		_ = tw.WriteHeader(&tar.Header{Name: "hard", Typeflag: tar.TypeLink, Linkname: "ok.txt"})
		addTarFile(t, tw, "./ok.txt", []byte("good"))
	})
	if err := trees.Extract(t.Context(), mixedDir, mixed); err != nil {
		t.Fatalf("mixed tar Extract: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(env.root, "mixed", "ok.txt")); err != nil || string(got) != "good" {
		t.Fatalf("ok.txt = %q (%v)", got, err)
	}
	for _, skipped := range []string{"sym", "hard"} {
		if _, err := os.Lstat(filepath.Join(env.root, "mixed", skipped)); !os.IsNotExist(err) {
			t.Fatalf("non-regular entry %s was created: %v", skipped, err)
		}
	}

	// Non-local tar entry names must return an error, not silently skip.
	for _, bad := range []string{"../escape.txt", "/abs/evil.txt", "a/../../escape.txt", "."} {
		badArchive := buildTar(t, func(tw *tar.Writer) {
			addTarFile(t, tw, bad, []byte("evil"))
		})
		if err := trees.Extract(t.Context(), mixedDir, badArchive); err == nil {
			t.Fatalf("unsafe tar entry %q succeeded, want error", bad)
		}
	}

	// Negotiated protocol 1.1 must not expose Extractor.
	v11 := domain.ProtoWalk
	env11 := startInprocTreeEnv(t, 32<<20, &v11)
	if ext11, err := env11.world.FS().Extensions(t.Context()); err != nil || ext11.Extractor != nil || ext11.Archiver != nil {
		t.Fatalf("1.1 world FS.Extensions = (%+v, %v), want nil Extractor/Archiver", ext11, err)
	}

	if runtime.GOOS == "windows" {
		return
	}

	// Unix filename with '\' and ':' parity between 1.1 (fs.write) and 1.2 (Extract).
	dir11, err := env11.world.FS().Resolve(t.Context(), "cloud")
	if err != nil {
		t.Fatal(err)
	}
	dir12, err := env.world.FS().Resolve(t.Context(), "cloud")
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
	archive := buildTar(t, func(tw *tar.Writer) {
		for rel, content := range files {
			addTarFile(t, tw, rel, []byte(content))
		}
	})
	if err := trees.Extract(t.Context(), dir12, archive); err != nil {
		t.Fatalf("1.2 Extract backslash files: %v", err)
	}
	for rel, want := range files {
		got11, err := os.ReadFile(filepath.Join(env11.root, "cloud", rel))
		if err != nil {
			t.Fatalf("1.1 read %q: %v", rel, err)
		}
		got12, err := os.ReadFile(filepath.Join(env.root, "cloud", rel))
		if err != nil {
			t.Fatalf("1.2 read %q: %v", rel, err)
		}
		if string(got11) != want || string(got12) != want {
			t.Fatalf("%q: 1.1=%q 1.2=%q want=%q", rel, got11, got12, want)
		}
	}
}

func TestBulkFSReadFilesAndProtocolGating(t *testing.T) {
	// 1.1 daemon gets neither Extractor nor BatchReader; 1.2 gets Extractor only; 1.3 gets both.
	v11 := domain.ProtoWalk
	env11 := startInprocTreeEnv(t, 32<<20, &v11)
	if ext11, err := env11.world.FS().Extensions(t.Context()); err != nil || ext11.Extractor != nil || ext11.BatchReader != nil {
		t.Fatalf("1.1 world FS.Extensions = (%+v, %v)", ext11, err)
	}
	v12 := domain.ProtoPut
	env12 := startInprocTreeEnv(t, 32<<20, &v12)
	ext12, err := env12.world.FS().Extensions(t.Context())
	if err != nil || ext12.Extractor == nil {
		t.Fatalf("1.2 world FS.Extensions = (%+v, %v), want Extractor", ext12, err)
	}
	if ext12.Archiver != nil || ext12.BatchReader != nil {
		t.Fatalf("1.2 world FS.Extensions = %+v, want nil Archiver/BatchReader", ext12)
	}

	env := startInprocTreeEnv(t, 32<<20, nil)
	ext13, err := env.world.FS().Extensions(t.Context())
	if err != nil || ext13.Extractor == nil || ext13.BatchReader == nil || ext13.Archiver != nil {
		t.Fatalf("1.3 world FS.Extensions = (%+v, %v), want Extractor+BatchReader without Archiver", ext13, err)
	}
	br := ext13.BatchReader

	// Empty slice returns nil without any RPC.
	if got, err := br.ReadFiles(t.Context(), nil); err != nil || got != nil || env.gets.Load() != 0 {
		t.Fatalf("empty ReadFiles = (%v, %v), gets=%d", got, err, env.gets.Load())
	}

	// 500 x 2 KiB files (~1 MiB) complete in <= 2 fs.get RPCs with exact contents.
	const n = 500
	targets := make([]execenv.Target, n)
	want := make([][]byte, n)
	for i := range n {
		rel := fmt.Sprintf("d%d/f%03d.bin", i%10, i)
		full := filepath.Join(env.root, filepath.FromSlash(rel))
		mustMkdir(t, filepath.Dir(full))
		body := bytes.Repeat([]byte{byte(i % 251)}, 2048)
		if err := os.WriteFile(full, body, 0o644); err != nil {
			t.Fatal(err)
		}
		targets[i] = execenv.Target{Path: rel, DisplayPath: rel}
		want[i] = body
	}
	env.gets.Store(0)
	got, err := br.ReadFiles(t.Context(), targets)
	if err != nil {
		t.Fatalf("ReadFiles 500 small files: %v", err)
	}
	if len(got) != n {
		t.Fatalf("ReadFiles len = %d, want %d", len(got), n)
	}
	for i := range n {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("file %d content mismatch", i)
		}
	}
	if calls := env.gets.Load(); calls == 0 || calls > 2 {
		t.Fatalf("fs.get RPC count = %d, want 1..2 for 500 x 2 KiB files", calls)
	}

	// Single file > 1 MiB returns ErrVersionConflict.
	bigPath := filepath.Join(env.root, "over1m.bin")
	if err := os.WriteFile(bigPath, bytes.Repeat([]byte("X"), (1<<20)+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := br.ReadFiles(t.Context(), []execenv.Target{{Path: "over1m.bin"}}); !errors.Is(err, execenv.ErrVersionConflict) {
		t.Fatalf("oversize ReadFiles err = %v, want ErrVersionConflict", err)
	}

	// Missing file returns fs.ErrNotExist.
	if _, err := br.ReadFiles(t.Context(), []execenv.Target{{Path: "d0/f000.bin"}, {Path: "no-such-file.txt"}}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing ReadFiles err = %v, want fs.ErrNotExist", err)
	}

	// Absolute path and Unix '\' / ':' filename pass through without splitting.
	outside := filepath.Join(t.TempDir(), "abs-get.txt")
	if err := os.WriteFile(outside, []byte("abs-ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	special := []execenv.Target{{Path: filepath.ToSlash(outside)}}
	specialWant := []string{"abs-ok"}
	if runtime.GOOS != "windows" {
		weird := `a\b:c.txt`
		if err := os.WriteFile(filepath.Join(env.root, weird), []byte("weird-ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		special = append(special, execenv.Target{Path: "./" + weird})
		specialWant = append(specialWant, "weird-ok")
	}
	gotSpecial, err := br.ReadFiles(t.Context(), special)
	if err != nil || len(gotSpecial) != len(specialWant) {
		t.Fatalf("special ReadFiles = (%q, %v)", gotSpecial, err)
	}
	for i, w := range specialWant {
		if string(gotSpecial[i]) != w {
			t.Fatalf("special[%d] = %q, want %q", i, gotSpecial[i], w)
		}
	}
}

func TestBulkFSReadFilesMalformedReplies(t *testing.T) {
	targets := []execenv.Target{
		{Path: "a.txt", DisplayPath: "a.txt"},
		{Path: "b.txt", DisplayPath: "b.txt"},
	}

	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"missing_newline", `{"lens":[3]}`},
		{"invalid_json_header", "{not-json\nabc"},
		{"empty_lens", "{\"lens\":[]}\n"},
		{"null_lens", "{}\n"},
		{"too_many_lens", "{\"lens\":[1,1,1]}\nabc"},
		{"negative_length", "{\"lens\":[-1,2]}\na"},
		{"length_sum_exceeds_raw", "{\"lens\":[4]}\nabc"},
		{"length_sum_short_of_raw", "{\"lens\":[2]}\nabc"},
		{"length_sum_overflow", fmt.Sprintf("{\"lens\":[%d,1]}\na", int64(math.MaxInt64))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScripted()
			s.proto = domain.ProtoGet
			s.once(domain.OpFSGet, body(tc.raw))
			w := s.world(t)
			ext, err := w.FS().Extensions(t.Context())
			if err != nil || ext.BatchReader == nil {
				t.Fatalf("1.3 scripted world FS.Extensions = (%+v, %v), want BatchReader", ext, err)
			}
			got, err := ext.BatchReader.ReadFiles(t.Context(), targets)
			if err == nil || got != nil {
				t.Fatalf("ReadFiles(%s) = (%v, %v), want error", tc.name, got, err)
			}
			if !strings.Contains(err.Error(), string(domain.OpFSGet)) {
				t.Fatalf("ReadFiles(%s) err = %v, want op name %q", tc.name, err, domain.OpFSGet)
			}
		})
	}

	// Refusal JSON without a trailing newline still decodes head.Err cleanly.
	t.Run("refusal_without_newline", func(t *testing.T) {
		s := newScripted()
		s.proto = domain.ProtoGet
		s.once(domain.OpFSGet, body(`{"err":{"code":"not_exist","msg":"missing"}}`))
		w := s.world(t)
		ext, err := w.FS().Extensions(t.Context())
		if err != nil || ext.BatchReader == nil {
			t.Fatalf("1.3 scripted world FS.Extensions = (%+v, %v), want BatchReader", ext, err)
		}
		if _, err := ext.BatchReader.ReadFiles(t.Context(), targets); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("refusal without newline err = %v, want fs.ErrNotExist", err)
		}
	})
}
