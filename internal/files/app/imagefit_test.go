package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/domain"
)

func makeSolidRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	pix := img.Pix
	if len(pix) >= 4 {
		pix[0], pix[1], pix[2], pix[3] = c.R, c.G, c.B, c.A
		for n := 4; n < len(pix); n *= 2 {
			copy(pix[n:], pix[:n])
		}
	}
	return img
}

func makeNoisyRGBA(w, h int, alpha uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewPCG(1, 2))
	pix := img.Pix
	for i := 0; i < len(pix); i += 4 {
		v := rng.Uint32()
		pix[i] = byte(v)
		pix[i+1] = byte(v >> 8)
		pix[i+2] = byte(v >> 16)
		pix[i+3] = alpha
	}
	return img
}

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeTestJPEG(t *testing.T, img image.Image, quality int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// injectEXIFOrientation inserts a minimal APP1 EXIF segment carrying the given
// Orientation tag right after the JPEG SOI marker (0xFFD8).
func injectEXIFOrientation(jpg []byte, orient uint16, extraPad int) []byte {
	var tiff bytes.Buffer
	tiff.WriteString("MM")
	_ = binary.Write(&tiff, binary.BigEndian, uint16(42))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(8))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(1))      // 1 IFD entry
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0x0112)) // Orientation
	_ = binary.Write(&tiff, binary.BigEndian, uint16(3))      // SHORT
	_ = binary.Write(&tiff, binary.BigEndian, uint32(1))      // count = 1
	_ = binary.Write(&tiff, binary.BigEndian, orient)
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0)) // pad to 4 bytes
	_ = binary.Write(&tiff, binary.BigEndian, uint32(0)) // next IFD = 0
	if extraPad > 0 {
		tiff.Write(make([]byte, extraPad))
	}
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	var out bytes.Buffer
	out.Write(jpg[:2]) // SOI
	out.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&out, binary.BigEndian, uint16(len(payload)+2))
	out.Write(payload)
	out.Write(jpg[2:])
	return out.Bytes()
}

// injectLargeAPP2 inserts a multi-segment APP2 block (> 64 KB total) before
// SOF to simulate phone photos with large EXIF/ICC profiles.
func injectLargeAPP2(jpg []byte, totalBytes int) []byte {
	var out bytes.Buffer
	out.Write(jpg[:2])
	for remaining := totalBytes; remaining > 0; {
		chunk := min(remaining, 60000)
		out.Write([]byte{0xFF, 0xE2})
		_ = binary.Write(&out, binary.BigEndian, uint16(chunk+2))
		out.Write(make([]byte, chunk))
		remaining -= chunk
	}
	out.Write(jpg[2:])
	return out.Bytes()
}

func TestFitImageEXIFOrientation(t *testing.T) {
	t.Parallel()
	// 40x20 image with top-left red and rest blue.
	src := makeSolidRGBA(40, 20, color.RGBA{R: 0, G: 0, B: 255, A: 255})
	for y := range 10 {
		for x := range 10 {
			src.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}
	baseJPG := encodeTestJPEG(t, src, 95)
	// Orientation 6 = rotate 90 CW: 40x20 becomes 20x40, top-left red moves to top-right.
	rotJPG := injectEXIFOrientation(baseJPG, 6, 0)

	// Force re-encode by setting MaxSide=30 (orig oriented is 20x40, side 40 > 30).
	limits := InlineFitLimits(domain.MaxInlineFitBytes)
	limits.MaxSide = 30
	fitted, err := FitImage(context.Background(), rotJPG, limits)
	if err != nil {
		t.Fatalf("FitImage EXIF = %v", err)
	}
	if fitted.Passthrough {
		t.Fatal("expected re-encode for EXIF orientation test")
	}
	if fitted.OrigWidth != 20 || fitted.OrigHeight != 40 {
		t.Fatalf("orig dims = %dx%d, want EXIF-oriented 20x40", fitted.OrigWidth, fitted.OrigHeight)
	}
	if fitted.Width != 15 || fitted.Height != 30 {
		t.Fatalf("fitted dims = %dx%d, want 15x30", fitted.Width, fitted.Height)
	}
	if fitted.MIME != "image/jpeg" {
		t.Fatalf("MIME = %s, want image/jpeg (JPEG source skips PNG)", fitted.MIME)
	}
	dec, _, err := image.Decode(bytes.NewReader(fitted.Data))
	if err != nil {
		t.Fatal(err)
	}
	if dec.Bounds().Dx() != 15 || dec.Bounds().Dy() != 30 {
		t.Fatalf("decoded bounds = %v, want 15x30", dec.Bounds())
	}
	// Top-right corner should be red (rotated 90 CW from top-left).
	r, _, b, _ := dec.At(13, 1).RGBA()
	if r < b {
		t.Fatalf("top-right pixel after 90 CW rotation not red: r=%d b=%d", r, b)
	}
}

func TestFitImageTransparentPNGStaysPNG(t *testing.T) {
	t.Parallel()
	// Noisy image with semi-transparent pixels; force budget tight enough that
	// initial full-size PNG does not fit, so it must downscale PNG rather than
	// flattening onto white JPEG.
	img := makeNoisyRGBA(400, 400, 128)
	raw := encodeTestPNG(t, img)
	limits := InlineFitLimits(80_000)
	fitted, err := FitImage(context.Background(), raw, limits)
	if err != nil {
		t.Fatalf("FitImage transparent PNG = %v", err)
	}
	if fitted.MIME != "image/png" {
		t.Fatalf("MIME = %s, want image/png for transparent image", fitted.MIME)
	}
	if int64(len(fitted.Data)) > 80_000 {
		t.Fatalf("fitted size = %d > 80000", len(fitted.Data))
	}
	dec, _, err := image.Decode(bytes.NewReader(fitted.Data))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, a := dec.At(0, 0).RGBA()
	if a == 0xFFFF {
		t.Fatal("transparent PNG lost alpha channel")
	}
}

func TestFitImageOpaquePNGOverBudgetBecomesJPEG(t *testing.T) {
	t.Parallel()
	raw := encodeTestPNG(t, makeNoisyRGBA(600, 400, 255))
	limits := InlineFitLimits(80_000)
	fitted, err := FitImage(context.Background(), raw, limits)
	if err != nil {
		t.Fatalf("FitImage opaque PNG = %v", err)
	}
	if fitted.MIME != "image/jpeg" {
		t.Fatalf("MIME = %s, want image/jpeg", fitted.MIME)
	}
	if int64(len(fitted.Data)) > 80_000 {
		t.Fatalf("fitted size = %d > 80000", len(fitted.Data))
	}
}

func TestFitImageWideOver8192FitsWithinSideAndArea(t *testing.T) {
	t.Parallel()
	// 8200x400 solid PNG (> 2000px MaxInlineSide, <= 64M MaxDecodePixels).
	raw := encodeTestPNG(t, image.NewGray(image.Rect(0, 0, 8200, 400)))
	fitted, err := FitImage(context.Background(), raw, InlineFitLimits(domain.MaxInlineFitBytes))
	if err != nil {
		t.Fatalf("FitImage 8200x400 = %v", err)
	}
	if fitted.Passthrough {
		t.Fatal("8200px wide image should not passthrough")
	}
	if fitted.OrigWidth != 8200 || fitted.OrigHeight != 400 {
		t.Fatalf("orig = %dx%d, want 8200x400", fitted.OrigWidth, fitted.OrigHeight)
	}
	if fitted.Width > domain.MaxInlineSide || fitted.Height > domain.MaxInlineSide {
		t.Fatalf("fitted = %dx%d exceeds MaxInlineSide", fitted.Width, fitted.Height)
	}
	if int64(fitted.Width)*int64(fitted.Height) > domain.InlineTargetArea {
		t.Fatalf("fitted area %d exceeds InlineTargetArea", int64(fitted.Width)*int64(fitted.Height))
	}

	// 2400x1800 PNG (> 2000px MaxInlineSide) also downscales to <= 2000px.
	raw2400 := encodeTestPNG(t, image.NewGray(image.Rect(0, 0, 2400, 1800)))
	fitted2400, err := FitImage(context.Background(), raw2400, InlineFitLimits(domain.MaxInlineFitBytes))
	if err != nil {
		t.Fatalf("FitImage 2400x1800 = %v", err)
	}
	if fitted2400.Passthrough || fitted2400.Width > 2000 || fitted2400.Height > 2000 {
		t.Fatalf("fitted 2400x1800 = %dx%d passthrough=%v, want <= 2000px", fitted2400.Width, fitted2400.Height, fitted2400.Passthrough)
	}
}

func TestFitImageGIFPassthroughAndFirstFrame(t *testing.T) {
	t.Parallel()
	pal := []color.Color{color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}}
	f1 := image.NewPaletted(image.Rect(0, 0, 10, 10), pal)
	f2 := image.NewPaletted(image.Rect(0, 0, 10, 10), pal)
	for y := range 10 {
		for x := range 10 {
			f1.SetColorIndex(x, y, 0)
			f2.SetColorIndex(x, y, 1)
		}
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{Image: []*image.Paletted{f1, f2}, Delay: []int{0, 0}}); err != nil {
		t.Fatal(err)
	}
	// Inline limits allow GIF passthrough when small.
	small, err := FitImage(context.Background(), buf.Bytes(), InlineFitLimits(domain.MaxInlineFitBytes))
	if err != nil || !small.Passthrough || small.MIME != "image/gif" {
		t.Fatalf("small GIF = %+v, %v; want passthrough image/gif", small, err)
	}
	// When passthrough does not allow GIF, it decodes the first frame (red).
	limits := InlineFitLimits(domain.MaxInlineFitBytes)
	limits.PassthroughMIMEs = map[string]bool{"image/png": true}
	reenc, err := FitImage(context.Background(), buf.Bytes(), limits)
	if err != nil || reenc.Passthrough || reenc.MIME != "image/png" {
		t.Fatalf("reencoded GIF = %+v, %v", reenc, err)
	}
	dec, _, err := image.Decode(bytes.NewReader(reenc.Data))
	if err != nil {
		t.Fatal(err)
	}
	r, _, b, _ := dec.At(5, 5).RGBA()
	if r < b {
		t.Fatalf("reencoded GIF did not keep first frame: r=%d b=%d", r, b)
	}
}

func makePNGHeaderBomb(t *testing.T, w, h uint32) []byte {
	t.Helper()
	raw := encodeTestPNG(t, image.NewGray(image.Rect(0, 0, 1, 1)))
	binary.BigEndian.PutUint32(raw[16:20], w)
	binary.BigEndian.PutUint32(raw[20:24], h)
	binary.BigEndian.PutUint32(raw[29:33], crc32.ChecksumIEEE(raw[12:29]))
	return raw
}

func TestFitImageRejectsTruncatedSmallImageAndPixelBomb(t *testing.T) {
	t.Parallel()
	// Truncated small image (valid PNG magic, <= 3.5 MiB) must fail DecodeConfig.
	if _, err := FitImage(context.Background(), []byte("\x89PNG\r\n\x1a\n"), InlineFitLimits(domain.MaxInlineFitBytes)); !errors.Is(err, domain.ErrImageDecode) {
		t.Fatalf("truncated PNG err = %v, want ErrImageDecode", err)
	}
	// Pixel bomb: 9000x9000 = 81M pixels > 64M MaxDecodePixels.
	bomb := makePNGHeaderBomb(t, 9000, 9000)
	if _, err := ProbeImageBytes(bomb); !errors.Is(err, domain.ErrImagePixelsTooLarge) {
		t.Fatalf("ProbeImageBytes 9000x9000 = %v, want ErrImagePixelsTooLarge", err)
	}
	if _, err := FitImage(context.Background(), bomb, InlineFitLimits(domain.MaxInlineFitBytes)); !errors.Is(err, domain.ErrImagePixelsTooLarge) {
		t.Fatalf("FitImage 9000x9000 = %v, want ErrImagePixelsTooLarge", err)
	}
	// Single-side MaxDecodeDim error populates MaxDim (not pixel-count Limit).
	wide := makePNGHeaderBomb(t, 9000, 100)
	_, err := FitImage(context.Background(), wide, ImageFitLimits{MaxDecodeDim: 8000, MaxDecodePixels: domain.MaxDecodePixels})
	var pe *domain.ImagePixelsError
	if !errors.As(err, &pe) || pe.MaxDim != 8000 || pe.Limit != 0 || !bytes.Contains([]byte(err.Error()), []byte("8000x8000")) {
		t.Fatalf("MaxDecodeDim err = %v (%+v), want MaxDim=8000 Limit=0", err, pe)
	}
}

func TestProbeImageStreamHandlesLargeEXIFOver64KB(t *testing.T) {
	t.Parallel()
	jpg := encodeTestJPEG(t, makeSolidRGBA(32, 24, color.RGBA{R: 10, G: 20, B: 30, A: 255}), 80)
	bigHeader := injectLargeAPP2(jpg, 150<<10) // 150 KB before SOF (> 64 KB)
	probe, err := ProbeImageStream(bytes.NewReader(bigHeader))
	if err != nil {
		t.Fatalf("ProbeImageStream with 150KB APP2 = %v", err)
	}
	if probe.MIME != "image/jpeg" || probe.Width != 32 || probe.Height != 24 {
		t.Fatalf("probe = %+v, want 32x24 image/jpeg", probe)
	}
}

func TestFitImageSemaphoreCtxCancelAndPassthroughBypass(t *testing.T) {
	// Hold the process semaphore to simulate another large decode in progress.
	imageFitSem <- struct{}{}
	defer func() { <-imageFitSem }()

	// Small passthrough image must succeed without touching the semaphore.
	small := encodeTestPNG(t, makeSolidRGBA(16, 16, color.RGBA{R: 1, G: 2, B: 3, A: 255}))
	fitted, err := FitImage(context.Background(), small, InlineFitLimits(domain.MaxInlineFitBytes))
	if err != nil || !fitted.Passthrough {
		t.Fatalf("passthrough while semaphore held = (%+v, %v), want passthrough", fitted, err)
	}

	// An image requiring re-encoding enters acquireImageFit with an active ctx,
	// blocks on the held semaphore, and exits via ctx.Done() with DeadlineExceeded.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	limits := InlineFitLimits(domain.MaxInlineFitBytes)
	limits.PassthroughMIMEs = nil // force decode/encode path
	if _, err := FitImage(ctx, small, limits); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed-out FitImage while semaphore held = %v, want context.DeadlineExceeded", err)
	}
}

func TestFitImageRejectsTruncatedPassthroughAndClonesOutputBuffer(t *testing.T) {
	t.Parallel()
	// Valid PNG header (IHDR complete) but truncated before IEND must fail on passthrough.
	fullPNG := encodeTestPNG(t, makeNoisyRGBA(32, 32, 255))
	truncatedPNG := fullPNG[:45] // keeps 8-byte sig + 25-byte IHDR + partial IDAT
	if _, err := FitImage(context.Background(), truncatedPNG, InlineFitLimits(domain.MaxInlineFitBytes)); !errors.Is(err, domain.ErrImageDecode) {
		t.Fatalf("FitImage(truncated PNG) = %v, want ErrImageDecode", err)
	}

	// Valid JPEG header (SOF complete) but truncated before EOI must fail on passthrough.
	fullJPG := encodeTestJPEG(t, makeNoisyRGBA(32, 32, 255), 85)
	truncatedJPG := fullJPG[:len(fullJPG)-4]
	if _, err := FitImage(context.Background(), truncatedJPG, InlineFitLimits(domain.MaxInlineFitBytes)); !errors.Is(err, domain.ErrImageDecode) {
		t.Fatalf("FitImage(truncated JPEG) = %v, want ErrImageDecode", err)
	}

	// Fitted JPEG fallback from an oversized PNG must not pin the larger PNG buffer capacity.
	noisyPNG := encodeTestPNG(t, makeNoisyRGBA(400, 400, 255))
	fitted, err := FitImage(context.Background(), noisyPNG, InlineFitLimits(80<<10))
	if err != nil || fitted.MIME != "image/jpeg" {
		t.Fatalf("FitImage(noisy PNG -> JPEG) = (%q, %v)", fitted.MIME, err)
	}
	if cap(fitted.Data) > len(fitted.Data)*2 {
		t.Fatalf("fitted JPEG buffer over-allocated: len=%d cap=%d", len(fitted.Data), cap(fitted.Data))
	}

	// Pure-image reference >8000px wide but within byte cap passes through untouched.
	wideBanner := encodeTestPNG(t, makeSolidRGBA(9000, 100, color.RGBA{R: 10, G: 20, B: 30, A: 255}))
	pureFitted, err := FitImage(context.Background(), wideBanner, PureImageFitLimits(domain.MaxInlineBytes))
	if err != nil || !pureFitted.Passthrough || !bytes.Equal(pureFitted.Data, wideBanner) {
		t.Fatalf("PureImageFitLimits(9000x100) = (passthrough=%v, len=%d, err=%v), want byte-exact passthrough",
			pureFitted.Passthrough, len(pureFitted.Data), err)
	}
}
