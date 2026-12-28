//go:build darwin || linux

package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	machineenv "github.com/mochyai/mochy/internal/machine/execenv"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/inproc"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type machinePlainSealer struct{}

func (machinePlainSealer) Seal(_ machinedomain.CallID, h http.Header) (machinedomain.SealedHeaders, error) {
	return json.Marshal(h)
}

func (machinePlainSealer) Open(_ machinedomain.CallID, s machinedomain.SealedHeaders) (http.Header, error) {
	var h http.Header
	return h, json.Unmarshal(s, &h)
}

func openMachineWorldForTools(t *testing.T, maxMsg int64) (execenv.World, string) {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := machinesql.New(db)
	svc, err := machineapp.New(machineapp.Config{
		Tx:        db,
		Bind:      st.Bind,
		Reader:    st,
		Wakeups:   st,
		Sealer:    machinePlainSealer{},
		Holds:     db.Process(),
		Clock:     wallclock.Clock{},
		Supported: machinedomain.SupportedThrough(machinedomain.ProtocolVersion(proto.Current)),
	})
	if err != nil {
		t.Fatal(err)
	}
	x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: "boot-tools", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	link, err := inproc.Start(ctx, svc, x, owner, machinedomain.InstallID("inst-tools"), machinedomain.Metadata{Hostname: "desk"})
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
	root := filepath.Join(t.TempDir(), "mount")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	p := machineenv.New(svc, wallclock.Clock{}, 0, maxMsg)
	ref, err := p.Ensure(t.Context(), machineenv.WorldKey(link.Machine(), "ws"), execenv.Spec{Owner: owner, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	w, err := p.Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return w, root
}

// Pulling a >18 MiB attachment and cloud files (including Unix '\' names) onto
// a real 1.2 machine world streams through TreeExtractor -> fs.put, and
// Copy from the machine world uses batchPush directly since Archiver is nil.
func TestCloudPullLargeAttachmentAndFilesOnMachineWorld(t *testing.T) {
	t.Parallel()
	// 25 MiB exceeds the 18 MiB single-RPC fs.write base64 limit and requires
	// multi-segment fs.put via execenv.TreeExtractor.Extract.
	const attSize = 25 << 20
	bigBytes := bytes.Repeat([]byte("0123456789abcdef"), attSize/16)
	bigHash := filesdomain.HashOf(bigBytes)

	for _, tc := range []struct {
		name   string
		maxMsg int64
	}{
		{"32m", 32 << 20},
		{"1m", 1 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, root := openMachineWorldForTools(t, tc.maxMsg)
			ext, err := w.FS().Extensions(t.Context())
			if err != nil {
				t.Fatalf("machine world Extensions: %v", err)
			}
			if ext.Extractor == nil || ext.Archiver != nil || ext.BatchReader == nil {
				t.Fatalf("machine world FSExtensions = %+v, want Extractor!=nil Archiver==nil BatchReader!=nil", ext)
			}

			blobs := &pullAttachmentBlobs{
				fakeImageBlobs: fakeImageBlobs{
					stored: map[string][]byte{}, mimes: map[string]string{}, sizes: map[string]int64{},
					openCount: map[string]int{}, statCount: map[string]int{},
				},
				names:    map[string]string{"k/big": "recording.bin"},
				zeroHash: map[string]bool{},
				hashes:   map[string]filesdomain.ContentHash{"k/big": bigHash},
			}
			blobs.seed("k/big", "application/octet-stream", bigBytes)

			sp := newMemSpace()
			sp.seed(`docs/a\b.txt`, "backslash-on-unix")
			sp.seed("docs/normal.txt", "hello-machine")

			conv := &pullAttachmentConv{entries: map[string]convapp.StoredAttachment{
				string(owner) + "|b1|n1|0": {Key: "k/big", Name: "recording.bin", Mime: "application/octet-stream"},
			}}
			cat, err := app.RegisterTools(t.Context(), app.Deps{}, app.GeneralTools(app.GeneralDeps{
				CloudSpace: sp, Images: blobs, Conversation: conv, Clock: fixedClock{}, MaxFileSize: 100 << 20,
			}))
			if err != nil {
				t.Fatal(err)
			}

			// 1. Copy 25 MiB attachment into relative dest dir on machine world.
			inv := cloudCall(domain.ToolCopy, `{"source":"attachment:/n1/0","dest":"att/"}`, w, nil, nil)
			inv.Scope.Branch = "b1"
			res, err := cat.Execute(t.Context(), inv)
			if err != nil {
				t.Fatalf("copy attachment execute: %v", err)
			}
			out := decodeOut[app.CopyOutput](t, res)
			if out.New != 1 || out.Errors != 0 {
				t.Fatalf("copy attachment = %+v, want New=1 Errors=0", out)
			}
			written, err := os.ReadFile(filepath.Join(root, "att", "0-recording.bin"))
			if err != nil {
				t.Fatalf("read copied attachment: %v", err)
			}
			if !bytes.Equal(written, bigBytes) {
				t.Fatalf("copied attachment mismatch: got %d bytes, want %d", len(written), len(bigBytes))
			}

			// Re-copy deduplicates without reopening the blob.
			opensBefore := blobs.openCount["k/big"]
			res2, err := cat.Execute(t.Context(), inv)
			if err != nil {
				t.Fatalf("re-copy attachment execute: %v", err)
			}
			out2 := decodeOut[app.CopyOutput](t, res2)
			if out2.Unchanged != 1 || out2.New != 0 || blobs.openCount["k/big"] != opensBefore {
				t.Fatalf("re-copy = %+v opens=%d want=%d", out2, blobs.openCount["k/big"], opensBefore)
			}

			// 2. Copy cloud directory containing Unix '\' filename via streamPull + Extract.
			pullOut := decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"space:/docs","dest":"pulled"}`, w, nil))
			if pullOut.New != 2 || pullOut.Errors != 0 {
				t.Fatalf("copy docs = %+v, want New=2 Errors=0", pullOut)
			}
			for rel, want := range map[string]string{
				`a\b.txt`:    "backslash-on-unix",
				"normal.txt": "hello-machine",
			} {
				got, err := os.ReadFile(filepath.Join(root, "pulled", rel))
				if err != nil || string(got) != want {
					t.Fatalf("pulled/%s = %q (%v), want %q", rel, got, err, want)
				}
			}

			// 3. Copy from 1.2+ machine world uses batchPush directly (Archiver == nil).
			pushOut := decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"pulled","dest":"space:/roundtrip"}`, w, nil))
			if pushOut.New != 2 || string(sp.data["roundtrip/normal.txt"]) != "hello-machine" {
				t.Fatalf("push roundtrip = %+v", pushOut)
			}
		})
	}
}

var _ kernel.OwnerID = owner

type countingToolMachines struct {
	m        machineenv.Machines
	proto    *machinedomain.ProtocolVersion
	gets     *atomic.Int64
	reads    *atomic.Int64
	onInvoke func(req machineapp.InvokeRequest)
}

func (c countingToolMachines) GetStatus(ctx context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	st, err := c.m.GetStatus(ctx, o, id)
	if err == nil && c.proto != nil {
		st.ProtocolVersion = *c.proto
	}
	return st, err
}

func (c countingToolMachines) Defer(ctx context.Context, o kernel.OwnerID, m kernel.MachineID, id machinedomain.CallID, op machinedomain.Op) error {
	return c.m.Defer(ctx, o, m, id, op)
}

func (c countingToolMachines) Invoke(ctx context.Context, req machineapp.InvokeRequest) iter.Seq2[machinedomain.BodyChunk, error] {
	switch req.Op.Kind {
	case machinedomain.OpFSGet:
		c.gets.Add(1)
	case machinedomain.OpKind(hostexec.OpFSRead):
		c.reads.Add(1)
	}
	if c.onInvoke != nil {
		c.onInvoke(req)
	}
	return c.m.Invoke(ctx, req)
}

func openCountingMachineWorld(t *testing.T, maxMsg int64, protoOverride *machinedomain.ProtocolVersion, onInvoke func(machineapp.InvokeRequest)) (execenv.World, string, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := machinesql.New(db)
	svc, err := machineapp.New(machineapp.Config{
		Tx:        db,
		Bind:      st.Bind,
		Reader:    st,
		Wakeups:   st,
		Sealer:    machinePlainSealer{},
		Holds:     db.Process(),
		Clock:     wallclock.Clock{},
		Supported: machinedomain.SupportedThrough(machinedomain.ProtocolVersion(proto.Current)),
	})
	if err != nil {
		t.Fatal(err)
	}
	x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: "boot-tools-c", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	link, err := inproc.Start(ctx, svc, x, owner, machinedomain.InstallID("inst-tools-c"), machinedomain.Metadata{Hostname: "desk"})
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
	root := filepath.Join(t.TempDir(), "mount")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	var gets, reads atomic.Int64
	cm := countingToolMachines{m: svc, proto: protoOverride, gets: &gets, reads: &reads, onInvoke: onInvoke}
	p := machineenv.New(cm, wallclock.Clock{}, 0, maxMsg)
	ref, err := p.Ensure(t.Context(), machineenv.WorldKey(link.Machine(), "ws"), execenv.Spec{Owner: owner, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	w, err := p.Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return w, root, &gets, &reads
}

// End-to-end cloud_push against a real 1.3 machine world batches brand-new
// small files through fs.get (<= 4 RPCs for 500 x 2 KiB files), keeps >512 KiB
// files on concurrent fs.read, preserves Unix '\' filenames, fails on growth
// past 1 MiB with ErrVersionConflict, and falls back to fs.read on a 1.2 daemon.
func TestCloudPushBatchReaderOnMachineWorld(t *testing.T) {
	t.Parallel()
	t.Run("500_small_files_and_backslash_on_1_3", func(t *testing.T) {
		w, root, gets, reads := openCountingMachineWorld(t, 32<<20, nil, nil)
		srcDir := filepath.Join(root, "proj")
		want := make(map[string][]byte, 501)
		for i := range 500 {
			rel := fmt.Sprintf("d%d/f%03d.txt", i%10, i)
			full := filepath.Join(srcDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			body := bytes.Repeat([]byte{byte('a' + (i % 26))}, 2048)
			if err := os.WriteFile(full, body, 0o644); err != nil {
				t.Fatal(err)
			}
			want["proj/"+rel] = body
		}
		weirdRel := `a\b.txt`
		if err := os.WriteFile(filepath.Join(srcDir, weirdRel), []byte("slash-ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		want["proj/"+weirdRel] = []byte("slash-ok")

		sp := newMemSpace()
		cat := cloudCatalog(t, sp, 4<<20)
		out := decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"proj","dest":"space:/proj"}`, w, nil))
		if out.New != 501 || out.Updated != 0 || out.Unchanged != 0 {
			t.Fatalf("push 501 files = %+v", out)
		}
		if g, r := gets.Load(), reads.Load(); g == 0 || g > 4 || r != 0 {
			t.Fatalf("RPC counts: fs.get=%d fs.read=%d, want fs.get in 1..4 and fs.read=0", g, r)
		}
		for k, body := range want {
			if !bytes.Equal(sp.data[k], body) {
				t.Fatalf("cloud %q content mismatch", k)
			}
		}
	})

	t.Run("mixed_small_and_large_files_on_1_3", func(t *testing.T) {
		w, root, gets, reads := openCountingMachineWorld(t, 32<<20, nil, nil)
		srcDir := filepath.Join(root, "mix")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"s1.txt", "s2.txt", "s3.txt"} {
			if err := os.WriteFile(filepath.Join(srcDir, name), []byte("small-"+name), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		big := bytes.Repeat([]byte("L"), 600<<10)
		for _, name := range []string{"l1.bin", "l2.bin"} {
			if err := os.WriteFile(filepath.Join(srcDir, name), big, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		sp := newMemSpace()
		cat := cloudCatalog(t, sp, 4<<20)
		out := decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"mix","dest":"space:/mix"}`, w, nil))
		if out.New != 5 || gets.Load() != 1 || reads.Load() < 2 {
			t.Fatalf("mixed push = %+v, fs.get=%d fs.read=%d", out, gets.Load(), reads.Load())
		}
		if !bytes.Equal(sp.data["mix/l1.bin"], big) || !bytes.Equal(sp.data["mix/l2.bin"], big) {
			t.Fatal("large file bytes mismatch")
		}
	})

	t.Run("small_file_grown_over_1MiB_after_walk_conflicts", func(t *testing.T) {
		var growTarget string
		var grew atomic.Bool
		w, root, _, _ := openCountingMachineWorld(t, 32<<20, nil, func(req machineapp.InvokeRequest) {
			if req.Op.Kind == machinedomain.OpFSGet && growTarget != "" && grew.CompareAndSwap(false, true) {
				if err := os.WriteFile(growTarget, bytes.Repeat([]byte("G"), (1<<20)+1), 0o644); err != nil {
					t.Errorf("grow file: %v", err)
				}
			}
		})
		srcDir := filepath.Join(root, "grow")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		growTarget = filepath.Join(srcDir, "a.txt")
		if err := os.WriteFile(growTarget, []byte("small-a"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcDir, "b.txt"), []byte("small-b"), 0o644); err != nil {
			t.Fatal(err)
		}
		sp := newMemSpace()
		cat := cloudCatalog(t, sp, 4<<20)
		o := runCloud(t, cat, domain.ToolCopy, `{"source":"grow","dest":"space:/grow"}`, w, nil)
		if !o.IsError || !errors.Is(o.Err, execenv.ErrVersionConflict) {
			t.Fatalf("grown over 1 MiB got %+v, want ErrVersionConflict", o)
		}
	})

	t.Run("1_2_daemon_falls_back_to_fs_read", func(t *testing.T) {
		v12 := machinedomain.ProtoPut
		w, root, gets, reads := openCountingMachineWorld(t, 32<<20, &v12, nil)
		srcDir := filepath.Join(root, "v12")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range 5 {
			if err := os.WriteFile(filepath.Join(srcDir, fmt.Sprintf("f%d.txt", i)), []byte("v12"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		sp := newMemSpace()
		cat := cloudCatalog(t, sp, 1<<20)
		out := decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"v12","dest":"space:/v12"}`, w, nil))
		if out.New != 5 || gets.Load() != 0 || reads.Load() < 5 {
			t.Fatalf("1.2 fallback = %+v, fs.get=%d fs.read=%d", out, gets.Load(), reads.Load())
		}
	})
}
