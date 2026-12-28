//go:build darwin || linux

package app_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"testing"
	"unicode/utf8"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/execenv"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type pullAttachmentBlobs struct {
	fakeImageBlobs
	names      map[string]string
	zeroHash   map[string]bool
	hashes     map[string]filesdomain.ContentHash
	streamBody map[string][]byte // optional override for Open body (to test short/over-long streams)
}

func (f *pullAttachmentBlobs) hashOfLocked(key string, b []byte) filesdomain.ContentHash {
	if f.zeroHash[key] {
		return filesdomain.ContentHash{}
	}
	if h, ok := f.hashes[key]; ok {
		return h
	}
	h := filesdomain.HashOf(b)
	if f.hashes == nil {
		f.hashes = map[string]filesdomain.ContentHash{}
	}
	f.hashes[key] = h
	return h
}

func (f *pullAttachmentBlobs) Stat(_ context.Context, _ kernel.OwnerID, key string) (filesapp.ObjectMeta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statCount[key]++
	b, ok := f.stored[key]
	if !ok {
		if sz, has := f.sizes[key]; has {
			return filesapp.ObjectMeta{Key: key, Name: f.names[key], MediaType: f.mimes[key], Size: sz}, nil
		}
		return filesapp.ObjectMeta{}, errors.New("blob not found")
	}
	hash := f.hashOfLocked(key, b)
	return filesapp.ObjectMeta{Key: key, Name: f.names[key], MediaType: f.mimes[key], Size: int64(len(b)), Hash: hash}, nil
}

func (f *pullAttachmentBlobs) Open(_ context.Context, _ kernel.OwnerID, key string) (filesapp.ObjectMeta, io.ReadCloser, error) {
	f.mu.Lock()
	f.openCount[key]++
	b, ok := f.stored[key]
	mime := f.mimes[key]
	name := f.names[key]
	var hash filesdomain.ContentHash
	if ok {
		hash = f.hashOfLocked(key, b)
	}
	override, hasOverride := f.streamBody[key]
	f.mu.Unlock()
	if !ok {
		return filesapp.ObjectMeta{}, nil, errors.New("blob not found")
	}
	body := b
	if hasOverride {
		body = override
	}
	return filesapp.ObjectMeta{Key: key, Name: name, MediaType: mime, Size: int64(len(b)), Hash: hash}, io.NopCloser(bytes.NewReader(body)), nil
}

type pullAttachmentConv struct {
	entries map[string]convapp.StoredAttachment
}

func (c *pullAttachmentConv) ResolveAttachment(context.Context, kernel.OwnerID, kernel.BranchID, kernel.NodeID, int) (wire.Image, error) {
	return wire.Image{}, convapp.ErrImageNotFound
}

func (c *pullAttachmentConv) ResolveStoredAttachment(_ context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (convapp.StoredAttachment, error) {
	k := fmt.Sprintf("%s|%s|%s|%d", owner, branch, node, idx)
	v, ok := c.entries[k]
	if !ok {
		return convapp.StoredAttachment{}, convapp.ErrImageNotFound
	}
	return v, nil
}

func TestCloudPullAttachmentStreamingDedupeAndIsolation(t *testing.T) {
	t.Parallel()
	// 33 MiB payload (> 32 MiB decode limit, <= 100 MiB MaxFileSize) for streaming test.
	bigBytes := bytes.Repeat([]byte("0123456789abcdef"), (33<<20)/16)
	bigHash := filesdomain.HashOf(bigBytes)
	for mode, trees := range paths {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			blobs := &pullAttachmentBlobs{
				fakeImageBlobs: fakeImageBlobs{
					stored: map[string][]byte{}, mimes: map[string]string{}, sizes: map[string]int64{},
					openCount: map[string]int{}, statCount: map[string]int{},
				},
				names:    map[string]string{},
				zeroHash: map[string]bool{},
				hashes:   map[string]filesdomain.ContentHash{"k/big": bigHash},
			}
			blobs.seed("k/big", "image/png", bigBytes)
			blobs.names["k/big"] = "policy.png"

			pdfBytes := []byte("%PDF-1.7 sample document")
			blobs.seed("k/pdf", "application/pdf", pdfBytes)
			blobs.names["k/pdf"] = "CON.pdf" // Windows reserved name must be prefixed

			legacyA := []byte("AAAA1111")
			blobs.seed("k/legacy", "image/png", legacyA)
			blobs.names["k/legacy"] = "scan.png"
			blobs.zeroHash["k/legacy"] = true

			longUTF8 := []byte("utf8-data")
			blobs.seed("k/utf8", "image/png", longUTF8)
			blobs.names["k/utf8"] = strings.Repeat("汉", 100) + ".png"

			travBytes := []byte("trav-data")
			blobs.seed("k/trav", "text/plain", travBytes)
			blobs.names["k/trav"] = "../../etc/passwd"

			sp := newMemSpace()
			sp.seed("report:2026.pdf", "cloud-colon-file")

			conv := &pullAttachmentConv{entries: map[string]convapp.StoredAttachment{
				string(owner) + "|b1|n1|0": {Key: "k/big", Mime: "image/png"},
				string(owner) + "|b1|n1|1": {Key: "k/pdf", Name: "CON.pdf", Mime: "application/pdf"},
				string(owner) + "|b1|n2|0": {Key: "k/legacy", Mime: "image/png"},
				string(owner) + "|b1|n3|0": {Key: "k/utf8", Mime: "image/png"},
				string(owner) + "|b1|n3|1": {Key: "k/trav", Mime: "text/plain"},
			}}
			cat, err := app.RegisterTools(t.Context(), app.Deps{}, app.GeneralTools(app.GeneralDeps{
				CloudSpace: sp, Images: blobs, Conversation: conv, Clock: fixedClock{}, MaxFileSize: 100 << 20,
			}))
			if err != nil {
				t.Fatal(err)
			}

			w := memWorld{fs: &memFS{trees: trees, files: map[string][]byte{}}}
			call := func(args string) toolrt.Outcome {
				inv := cloudCall(domain.ToolCopy, args, w, nil, nil)
				inv.Scope.Branch = "b1"
				o, err := cat.Execute(t.Context(), inv)
				if err != nil {
					t.Fatalf("execute %s: %v", args, err)
				}
				return o
			}

			// 1. Copy >32 MiB image attachment into destination directory.
			o := call(`{"source":"attachment:/n1/0","dest":"/attachments/n1/"}`)
			out := decodeOut[app.CopyOutput](t, o)
			wantPath := "/attachments/n1/0-policy.png"
			if out.New != 1 || out.Updated != 0 || out.Unchanged != 0 || !strings.Contains(out.Details, wantPath) {
				t.Fatalf("copy big attachment = %+v", out)
			}
			if !bytes.Equal(w.fs.files[wantPath], bigBytes) {
				t.Fatalf("written bytes mismatch: got %d, want %d", len(w.fs.files[wantPath]), len(bigBytes))
			}

			// 2. Identical re-copy skips via SHA-256 (Unchanged=1) with ZERO extra Images.Open call.
			opensBefore := blobs.openCount["k/big"]
			out2 := decodeOut[app.CopyOutput](t, call(`{"source":"attachment:/n1/0","dest":"/attachments/n1/"}`))
			if out2.Unchanged != 1 || out2.New != 0 || out2.Updated != 0 {
				t.Fatalf("identical re-copy = %+v, want Unchanged=1", out2)
			}
			if blobs.openCount["k/big"] != opensBefore {
				t.Fatalf("identical re-copy called Open (got %d, want %d)", blobs.openCount["k/big"], opensBefore)
			}

			// 3. Same-size different content on disk must NOT falsely skip: overwrites with Updated=1.
			corrupted := bytes.Clone(bigBytes)
			corrupted[0] ^= 0xff
			w.fs.files[wantPath] = corrupted
			out3 := decodeOut[app.CopyOutput](t, call(`{"source":"attachment:/n1/0","dest":"/attachments/n1/"}`))
			if out3.Updated != 1 || out3.Unchanged != 0 || !bytes.Equal(w.fs.files[wantPath], bigBytes) {
				t.Fatalf("same-size different content re-copy = %+v, want Updated=1 and restored bytes", out3)
			}

			// 4. File attachment with Windows reserved name is sanitized safely.
			outPDF := decodeOut[app.CopyOutput](t, call(`{"source":"attachment:/n1/1","dest":"/attachments/n1/"}`))
			wantPDF := "/attachments/n1/1-_CON.pdf"
			if outPDF.New != 1 || !bytes.Equal(w.fs.files[wantPDF], pdfBytes) {
				t.Fatalf("copy file attachment = %+v, files=%v", outPDF, w.fs.files[wantPDF])
			}

			// 5. Legacy key without hash never skips on re-copy.
			_ = decodeOut[app.CopyOutput](t, call(`{"source":"attachment:/n2/0","dest":"/attachments/n2/"}`))
			outLegacy2 := decodeOut[app.CopyOutput](t, call(`{"source":"attachment:/n2/0","dest":"/attachments/n2/"}`))
			if outLegacy2.Updated != 1 || outLegacy2.Unchanged != 0 {
				t.Fatalf("legacy zero-hash re-copy = %+v, want Updated=1", outLegacy2)
			}

			// 6. Explicit file dest writes directly to the named file.
			outDirect := decodeOut[app.CopyOutput](t, call(`{"source":"attachment:/n1/1","dest":"/work/report.pdf"}`))
			if outDirect.New != 1 || !bytes.Equal(w.fs.files["/work/report.pdf"], pdfBytes) {
				t.Fatalf("direct file dest = %+v", outDirect)
			}

			// 7. Cloud filename containing a colon ("space:/report:2026.pdf") copies cleanly.
			cloudColon := decodeOut[app.CopyOutput](t, call(`{"source":"space:/report:2026.pdf","dest":"/cloud/"}`))
			if cloudColon.New != 1 || string(w.fs.files["/cloud/report:2026.pdf"]) != "cloud-colon-file" {
				t.Fatalf("colon cloud file = %+v", cloudColon)
			}

			// 8. Long multi-byte UTF-8 filename is truncated within 200 UTF-8 bytes on a valid rune boundary,
			//    and traversal names are sanitized strictly within dest directory.
			outUTF8 := decodeOut[app.CopyOutput](t, call(`{"source":"attachment:/n3/0","dest":"/attachments/n3/"}`))
			if outUTF8.New != 1 {
				t.Fatalf("copy long UTF-8 = %+v", outUTF8)
			}
			foundUTF8 := ""
			for p := range w.fs.files {
				if strings.HasPrefix(p, "/attachments/n3/0-") {
					foundUTF8 = p
				}
			}
			baseUTF8 := path.Base(foundUTF8)
			if foundUTF8 == "" || len(baseUTF8) > 200 || !utf8.ValidString(baseUTF8) || !strings.HasSuffix(baseUTF8, ".png") {
				t.Fatalf("long UTF-8 target = %q (len=%d valid=%v)", foundUTF8, len(baseUTF8), utf8.ValidString(baseUTF8))
			}
			outTrav := decodeOut[app.CopyOutput](t, call(`{"source":"attachment:/n3/1","dest":"/attachments/n3/"}`))
			if outTrav.New != 1 || !bytes.Equal(w.fs.files["/attachments/n3/1-passwd.txt"], travBytes) {
				t.Fatalf("traversal filename copy = %+v, files=%v", outTrav, w.fs.files["/attachments/n3/1-passwd.txt"])
			}
		})
	}
}

type panicTreesFS struct {
	treesFS
}

func (p panicTreesFS) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{Archiver: p, Extractor: p}, nil
}

func (p panicTreesFS) Extract(context.Context, execenv.Target, io.Reader) error {
	panic("boom in extract")
}

func TestCloudPullAttachmentStreamErrorsAndPanicRecovery(t *testing.T) {
	blobs := &pullAttachmentBlobs{
		fakeImageBlobs: fakeImageBlobs{
			stored: map[string][]byte{}, mimes: map[string]string{}, sizes: map[string]int64{},
			openCount: map[string]int{}, statCount: map[string]int{},
		},
		names:      map[string]string{},
		zeroHash:   map[string]bool{},
		streamBody: map[string][]byte{},
	}
	blobs.seed("k/short", "image/png", []byte("1234567890"))
	blobs.streamBody["k/short"] = []byte("1234") // truncated
	blobs.seed("k/long", "image/png", []byte("1234"))
	blobs.streamBody["k/long"] = []byte("1234567890") // exceeds declared size
	blobs.seed("k/ok", "image/png", []byte("good"))
	blobs.seedMetaOnly("k/too_big", "image/png", 2<<20)

	conv := &pullAttachmentConv{entries: map[string]convapp.StoredAttachment{
		string(owner) + "|b1|n1|0": {Key: "k/short", Mime: "image/png"},
		string(owner) + "|b1|n1|1": {Key: "k/long", Mime: "image/png"},
		string(owner) + "|b1|n1|2": {Key: "k/ok", Mime: "image/png"},
		string(owner) + "|b1|n1|3": {Key: "k/too_big", Mime: "image/png"},
	}}
	cat, err := app.RegisterTools(t.Context(), app.Deps{}, app.GeneralTools(app.GeneralDeps{
		CloudSpace: newMemSpace(), Images: blobs, Conversation: conv, Clock: fixedClock{}, MaxFileSize: 1 << 20,
	}))
	if err != nil {
		t.Fatal(err)
	}
	runWith := func(w execenv.World, uri string) toolrt.Outcome {
		inv := cloudCall(domain.ToolCopy, fmt.Sprintf(`{"source":%q,"dest":"/attachments/"}`, uri), w, nil, nil)
		inv.Scope.Branch = "b1"
		o, err := cat.Execute(t.Context(), inv)
		if err != nil {
			t.Fatalf("execute %s: %v", uri, err)
		}
		return o
	}

	// Both Trees and non-Trees fail cleanly on truncated/over-long streams and MaxFileSize.
	for mode, trees := range paths {
		w := memWorld{fs: &memFS{trees: trees, files: map[string][]byte{}}}
		for uri, cause := range map[string]error{"attachment:/n1/0": io.ErrUnexpectedEOF, "attachment:/n1/1": tar.ErrWriteTooLong} {
			o := runWith(w, uri)
			if !o.IsError {
				t.Fatalf("%s %s size mismatch succeeded: %+v", mode, uri, o)
			}
			if trees && !errors.Is(o.Err, cause) {
				t.Fatalf("%s %s error = %v, want %v", mode, uri, o.Err, cause)
			}
			if !trees && !strings.Contains(text(o), "attachment size mismatch") {
				t.Fatalf("%s %s error = %s, want size mismatch", mode, uri, text(o))
			}
		}
		if o := runWith(w, "attachment:/n1/3"); !o.IsError || !strings.Contains(text(o), "file too large") {
			t.Fatalf("%s >MaxFileSize result = %+v, want file too large", mode, o)
		}
	}

	// Panic inside Trees.Extract goroutine is recovered into a tool error (Red Line 9).
	panicW := panicMemWorld{fs: panicTreesFS{treesFS: treesFS{&memFS{trees: true, files: map[string][]byte{}}}}}
	logs := testkit.CaptureLogs(t)
	wantPanicResult(t, runWith(panicW, "attachment:/n1/2"), logs)
}

type panicMemWorld struct {
	fs panicTreesFS
}

func (w panicMemWorld) Capabilities() execenv.Capabilities               { return execenv.Capabilities{FS: true} }
func (w panicMemWorld) FS() execenv.FS                                   { return w.fs }
func (w panicMemWorld) Process() execenv.Process                         { return nil }
func (w panicMemWorld) Browser(context.Context) (execenv.Browser, error) { return nil, nil }
func (w panicMemWorld) Ref() execenv.Ref                                 { return execenv.Ref{} }

func TestReadAttachmentSuggestsCloudPullOnlyWhenAvailable(t *testing.T) {
	t.Parallel()
	blobs := &fakeImageBlobs{
		stored: map[string][]byte{}, mimes: map[string]string{}, sizes: map[string]int64{},
		openCount: map[string]int{}, statCount: map[string]int{},
	}
	blobs.seedMetaOnly("k/huge", "image/png", 40<<20)
	conv := &fakeConvImages{entries: map[string]fakeConvEntry{
		"o1|b1|n1|0": {key: "k/huge", mime: "image/png"},
	}}
	// With cloud space enabled and GroupFS selected -> Read mentions Copy.
	sp := newMemSpace()
	catWithCloud, err := app.RegisterTools(t.Context(), app.Deps{}, app.GeneralTools(app.GeneralDeps{
		Images: blobs, CloudSpace: sp, Conversation: conv,
	}))
	if err != nil {
		t.Fatal(err)
	}
	fsSel := tool.Selection{Mode: "agent", Groups: []string{domain.GroupFS}, MainAcceptsImages: true}
	oWith, err := catWithCloud.Execute(t.Context(), readCall("o1", "b1", fsSel, resourceuri.FormatAttachment("n1", 0)))
	if err != nil || !oWith.IsError || !strings.Contains(text(oWith), domain.ToolCopy) {
		t.Fatalf("Read with Copy active = (%+v, %v), want Copy hint", oWith, err)
	}

	// Without GroupFS (Read brought by AgentReadsAttachments only) -> must NOT leak Copy.
	noFSSel := tool.Selection{Mode: "agent", MainAcceptsImages: true}
	oNoFS, err := catWithCloud.Execute(t.Context(), readCall("o1", "b1", noFSSel, resourceuri.FormatAttachment("n1", 0)))
	if err != nil || !oNoFS.IsError || strings.Contains(text(oNoFS), domain.ToolCopy) {
		t.Fatalf("Read without GroupFS = (%+v, %v), must not mention Copy", oNoFS, err)
	}

	// With cloud space disabled (Desktop) AND GroupFS -> Copy STILL works for attachments into native FS!
	catNoCloud, err := app.RegisterTools(t.Context(), app.Deps{}, app.GeneralTools(app.GeneralDeps{
		Images: blobs, CloudSpace: nil, Conversation: conv,
	}))
	if err != nil {
		t.Fatal(err)
	}
	oDesk, err := catNoCloud.Execute(t.Context(), readCall("o1", "b1", fsSel, resourceuri.FormatAttachment("n1", 0)))
	if err != nil || !oDesk.IsError || !strings.Contains(text(oDesk), domain.ToolCopy) {
		t.Fatalf("Read on Desktop with GroupFS = (%+v, %v), want Copy hint", oDesk, err)
	}

	// Verify CopyOutput JSON remains valid compact JSON.
	if b, err := json.Marshal(app.CopyOutput{Source: "attachment:/n1/0", Dest: "/attachments/", New: 1}); err != nil || len(b) == 0 {
		t.Fatalf("marshal CopyOutput: %v", err)
	}
}
