//go:build darwin || linux

package app_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"math"
	"math/rand/v2"
	"sync"
	"testing"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
)

// imageFiles stores images in memory for ImageStore without providing CloudSpace.
type imageFiles struct {
	mu     sync.Mutex
	stored map[string][]byte // key → bytes
	mimes  map[string]string
}

var _ app.ImageStore = (*imageFiles)(nil)

func (f *imageFiles) PutImage(_ context.Context, o kernel.OwnerID, mime string, r io.Reader) (string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := "u/" + string(o) + "/images/" + string(rune('a'+len(f.stored)))
	f.stored[key], f.mimes[key] = b, mime
	return key, nil
}

func (f *imageFiles) ReadBounded(_ context.Context, _ kernel.OwnerID, key string, limit int64) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.stored[key]
	switch {
	case !ok:
		return nil, "", errors.New("image not found")
	case int64(len(b)) > limit:
		return nil, "", filesdomain.ErrTooLarge
	}
	return b, f.mimes[key], nil
}

func (f *imageFiles) Stat(ctx context.Context, o kernel.OwnerID, key string) (filesapp.ObjectMeta, error) {
	b, mime, err := f.ReadBounded(ctx, o, key, math.MaxInt64)
	return filesapp.ObjectMeta{Key: key, MediaType: mime, Size: int64(len(b))}, err
}

func (f *imageFiles) Open(ctx context.Context, o kernel.OwnerID, key string) (filesapp.ObjectMeta, io.ReadCloser, error) {
	b, mime, err := f.ReadBounded(ctx, o, key, math.MaxInt64)
	if err != nil {
		return filesapp.ObjectMeta{}, nil, err
	}
	return filesapp.ObjectMeta{Key: key, MediaType: mime, Size: int64(len(b)), Hash: filesdomain.HashOf(b)}, io.NopCloser(bytes.NewReader(b)), nil
}

func newImageSession(t *testing.T) (*session, *imageFiles) {
	t.Helper()
	files := &imageFiles{stored: map[string][]byte{}, mimes: map[string]string{}}
	e := newEnv(t, generalTools(app.GeneralDeps{Images: files}))
	return &session{e: e, world: e.world}, files
}

func encodePNG(t *testing.T, img image.Image) string {
	t.Helper()
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func solid(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if len(img.Pix) > 0 {
		img.Pix[0] = 0x80
		for n := 1; n < len(img.Pix); n *= 2 {
			copy(img.Pix[n:], img.Pix[:n])
		}
	}
	return img
}

func noise(w, h int) image.Image {
	r := rand.New(rand.NewPCG(1, 2))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	pix := img.Pix
	for i := 0; i < len(pix); i += 4 {
		v := r.Uint32()
		pix[i] = byte(v)
		pix[i+1] = byte(v >> 8)
		pix[i+2] = byte(v >> 16)
		pix[i+3] = 255
	}
	return img
}

// streamed is the image a Read streams: its stored key and mime, and the
// stored bytes decoded.
type streamed struct {
	key, mime string
	data      []byte
	w, h      int
}

func readImage(t *testing.T, s *session, files *imageFiles, name string) (toolrt.Outcome, streamed) {
	t.Helper()
	o := s.call(t, app.ToolReadFile, args("file_path", name))
	if o.IsError {
		t.Fatalf("Read %s: %s", name, text(o))
	}
	if len(o.Result.Parts) != 2 || o.Result.Parts[1].Image == nil || o.Result.Parts[1].Image.URL != nil {
		t.Fatalf("Read %s gave unexpected image part: %+v", name, o.Result.Parts)
	}
	img := o.Result.Parts[1].Image
	key, ok := msg.ToolBlobKey(o.Result.Parts[1])
	if !ok || img.Base64Data != nil {
		t.Fatalf("image part is not a stored reference: %+v", o.Result.Parts[1])
	}
	files.mu.Lock()
	data, mime := files.stored[key], files.mimes[key]
	files.mu.Unlock()
	if data == nil || mime != img.MIMEType {
		t.Fatalf("stored %q as %q, streamed as %q", key, mime, img.MIMEType)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("stored image does not decode: %v", err)
	}
	return o, streamed{key: key, mime: mime, data: data, w: cfg.Width, h: cfg.Height}
}
