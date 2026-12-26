package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app/media"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// fittingImages runs real filesapp.FitImage inside ReadForInline over in-memory
// blobs so model/app tests verify real inline fitting, MIME propagation, and
// error classification end-to-end.
type fittingImages struct {
	blobs   map[string][]byte
	fileErr error
	onRead  func()
	reads   int
	files   int
	signs   int
}

func (f *fittingImages) Read(_ context.Context, o kernel.OwnerID, key string) ([]byte, string, error) {
	if o != owner {
		return nil, "", filesdomain.ErrForbiddenKey
	}
	if f.fileErr != nil {
		return nil, "", f.fileErr
	}
	b, ok := f.blobs[key]
	if !ok {
		return nil, "", filesdomain.ErrNotFound
	}
	f.files++
	return b, "application/pdf", nil
}

func (f *fittingImages) ReadForInline(ctx context.Context, o kernel.OwnerID, key string, maxBytes int64, pureImage bool) (filesapp.FittedImage, error) {
	if o != owner {
		return filesapp.FittedImage{}, filesdomain.ErrForbiddenKey
	}
	b, ok := f.blobs[key]
	if !ok {
		return filesapp.FittedImage{}, filesdomain.ErrNotFound
	}
	if int64(len(b)) > filesdomain.MaxFitSourceBytes {
		return filesapp.FittedImage{}, &filesdomain.ImageTooLargeError{Size: int64(len(b)), Limit: filesdomain.MaxFitSourceBytes}
	}
	f.reads++
	if f.onRead != nil {
		f.onRead()
	}
	limits := filesapp.InlineFitLimits(maxBytes)
	if pureImage {
		limits = filesapp.PureImageFitLimits(maxBytes)
	}
	return filesapp.FitImage(ctx, b, limits)
}

func (f *fittingImages) ModelURL(_ context.Context, o kernel.OwnerID, key string) (string, error) {
	if o != owner {
		return "", filesdomain.ErrForbiddenKey
	}
	f.signs++
	return "https://files.example/" + key + "?sig=1", nil
}

func (f *fittingImages) ModelImageURL(ctx context.Context, o kernel.OwnerID, key string) (string, error) {
	return f.ModelURL(ctx, o, key)
}

func (f *fittingImages) ModelReadURL(ctx context.Context, o kernel.OwnerID, key string, _ filesdomain.FileID, _ bool) (string, error) {
	return f.ModelURL(ctx, o, key)
}

func (f *fittingImages) CheckAttachmentLive(context.Context, kernel.OwnerID, filesdomain.FileID, string) error {
	return nil
}

func makeModelTestPNG(t *testing.T, w, h int, noisy bool, alpha uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if noisy {
		rng := rand.New(rand.NewPCG(7, 9))
		for y := range h {
			for x := range w {
				img.SetRGBA(x, y, color.RGBA{R: uint8(rng.Uint32()), G: uint8(rng.Uint32()), B: uint8(rng.Uint32()), A: alpha})
			}
		}
	} else {
		c := color.RGBA{R: 50, G: 100, B: 150, A: alpha}
		draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	var enc png.Encoder
	if noisy {
		// Random pixels do not compress. FitImage still tries real PNG compression before JPEG.
		enc.CompressionLevel = png.NoCompression
	}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A wide (> 8192px) image on an inline-only direct channel fits in-place and
// succeeds on the primary channel with zero failover switches and real MIME.
func TestInlineOnlyWideImageFitsInPlaceWithZeroSwitches(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	widePNG := makeModelTestPNG(t, 8200, 300, false, 255)
	fi := &fittingImages{blobs: map[string][]byte{"wide.png": widePNG}}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, fi, e.usage.log(), false, noBackoff)

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		textPart("inspect"), blobImage("wide.png"),
	}}}
	if _, err := b.Model.Generate(context.Background(), in); err != nil {
		t.Fatalf("Generate = %v, want in-place fit success", err)
	}
	if chs := e.sender.channels(); len(chs) != 1 || chs[0] != "a" {
		t.Fatalf("sender channels = %v, want [a] with zero failover", chs)
	}
	if len(e.chats.inputs) != 1 {
		t.Fatalf("chat inputs = %d, want 1", len(e.chats.inputs))
	}
	sent := e.chats.inputs[0][0].UserInputMultiContent[1].Image
	if sent.Base64Data == nil || sent.URL != nil {
		t.Fatalf("sent part = %+v, want inline base64", sent.MessagePartCommon)
	}
	decoded, err := base64.StdEncoding.DecodeString(*sent.Base64Data)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width > filesdomain.MaxInlineSide || cfg.Height > filesdomain.MaxInlineSide {
		t.Fatalf("fitted dims = %dx%d, want <= %d", cfg.Width, cfg.Height, filesdomain.MaxInlineSide)
	}
}

// An opaque noisy PNG exceeding MaxInlineFitBytes (3.5 MiB) on an inline-only
// channel is compressed in-place to JPEG <= MaxInlineFitBytes, delivered with
// the real image/jpeg MIME (replacing the stored image/png), and succeeds on
// the primary channel with zero failover switches.
func TestInlineOnlyOverBudgetNoisyPNGFitsToJPEGWithZeroSwitches(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	noisyPNG := makeModelTestPNG(t, 1250, 1250, true, 255)
	if int64(len(noisyPNG)) <= filesdomain.MaxInlineFitBytes {
		t.Fatalf("fixture noisyPNG = %d bytes, want > %d", len(noisyPNG), filesdomain.MaxInlineFitBytes)
	}
	fi := &fittingImages{blobs: map[string][]byte{"noisy.png": noisyPNG}}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, fi, e.usage.log(), false, noBackoff)

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		textPart("inspect"), blobImage("noisy.png"),
	}}}
	if _, err := b.Model.Generate(context.Background(), in); err != nil {
		t.Fatalf("Generate = %v, want in-place JPEG fit success", err)
	}
	if chs := e.sender.channels(); len(chs) != 1 || chs[0] != "a" {
		t.Fatalf("sender channels = %v, want [a] with zero failover", chs)
	}
	sent := e.chats.inputs[0][0].UserInputMultiContent[1].Image
	if sent.Base64Data == nil || sent.URL != nil {
		t.Fatalf("sent part = %+v, want inline base64", sent.MessagePartCommon)
	}
	if sent.MIMEType != "image/jpeg" {
		t.Fatalf("sent MIME = %q, want image/jpeg after PNG->JPEG fitting", sent.MIMEType)
	}
	decoded, err := base64.StdEncoding.DecodeString(*sent.Base64Data)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(decoded)) > filesdomain.MaxInlineFitBytes {
		t.Fatalf("fitted bytes = %d, want <= %d", len(decoded), filesdomain.MaxInlineFitBytes)
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" {
		t.Fatalf("decoded format = %q, want jpeg", format)
	}
}

// Mixed good and undeliverable images send zero upstream requests, do not
// retry or switch channels, do not blame the channel, and return a typed
// CallError of kind FailureImageUndeliverable without leaking blob keys.
func TestMixedGoodAndBadImagesSendZeroRequestsAndEndLocally(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	goodPNG := makeModelTestPNG(t, 16, 16, false, 255)
	fi := &fittingImages{blobs: map[string][]byte{
		"good.png":    goodPNG,
		"corrupt.png": []byte("\x89PNG\r\n\x1a\n"), // truncated small image
	}}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, fi, e.usage.log(), false, noBackoff)

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		textPart("compare"), blobImage("good.png"), blobImage("corrupt.png"),
	}}}
	_, err = b.Model.Generate(context.Background(), in)
	var ce *CallError
	if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureImageUndeliverable {
		t.Fatalf("err = %v, want *CallError(FailureImageUndeliverable)", err)
	}
	var imgErr *ImageUndeliverable
	if !errors.As(err, &imgErr) || imgErr.Index != 2 || imgErr.Reason != ImageReasonDecodeFailed {
		t.Fatalf("inner = %v, want *ImageUndeliverable(Index=2, Reason=decode_failed)", err)
	}
	if strings.Contains(err.Error(), "corrupt.png") {
		t.Fatalf("error leaked blob key: %q", err.Error())
	}
	if len(e.sender.sent) != 0 {
		t.Fatalf("upstream received %d request(s), want 0 partial requests", len(e.sender.sent))
	}
	if marks := e.states.markLog(); len(marks) != 0 {
		t.Fatalf("channel marks = %v, want no channel blamed", marks)
	}
}

// Aggregate (deployment group) channels preserve *ImageUndeliverable details
// instead of swallowing them behind "deployment channel request failed", and
// perform zero source switches or upstream requests; valid oversized images fit
// in-place on the primary source with zero switches.
func TestAggregateChannelImageFitAndUndeliverable(t *testing.T) {
	t.Parallel()
	setupGroup := func(t *testing.T, blobs map[string][]byte) (*bindEnv, *fittingImages) {
		t.Helper()
		e := newBindEnv(t, "own")
		p := domain.DefaultRetryPolicy()
		p.MaxRetries = 1
		group := SystemChannel{ID: "public", Grant: new(100.0), Retry: &p, Models: []SystemListing{{Model: "m1", Upstream: "gpt-6.1-sol", Price: officialPrice}}}
		for _, id := range []string{"c", "d"} {
			group.Sources = append(group.Sources, SystemChannel{ID: id, Format: domain.FormatOpenAI, BaseURL: "https://" + id + ".test", Key: kernel.NewSecret(id), Models: []SystemListing{{Model: "gpt-6.1-sol", Upstream: "private-" + id}}})
		}
		s, err := NewSystemChannels([]SystemChannel{group}, nil)
		if err != nil {
			t.Fatal(err)
		}
		fi := &fittingImages{blobs: blobs}
		ledger := newFakeLedger()
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, fi, ledger.log(), false, WithSystem(s), WithRetryPolicy(p), noBackoff)
		e.routes.order = []domain.ChannelID{"managed:public", "own"}
		return e, fi
	}

	t.Run("wide image fits in-place on primary aggregate source", func(t *testing.T) {
		e, _ := setupGroup(t, map[string][]byte{"wide.png": makeModelTestPNG(t, 8200, 200, false, 255)})
		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("see"), blobImage("wide.png")}}}
		if _, err := b.Model.Generate(context.Background(), in); err != nil {
			t.Fatalf("aggregate Generate = %v, want in-place fit success", err)
		}
		if len(e.sender.sent) != 1 {
			t.Fatalf("upstream calls = %d, want 1 (zero switches)", len(e.sender.sent))
		}
	})

	t.Run("over 32 MiB fails locally on aggregate channel without swallowing details", func(t *testing.T) {
		oversized := make([]byte, filesdomain.MaxFitSourceBytes+1)
		e, _ := setupGroup(t, map[string][]byte{"huge.png": oversized})
		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("see"), blobImage("huge.png")}}}
		_, err = b.Model.Generate(context.Background(), in)
		var ce *CallError
		if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureImageUndeliverable {
			t.Fatalf("aggregate err = %v, want *CallError(FailureImageUndeliverable)", err)
		}
		var imgErr *ImageUndeliverable
		if !errors.As(ce, &imgErr) || imgErr.Reason != ImageReasonTooLarge || imgErr.Size != int64(len(oversized)) {
			t.Fatalf("aggregate swallowed ImageUndeliverable: %v", ce.Err)
		}
		if strings.Contains(err.Error(), "deployment channel request failed") || strings.Contains(err.Error(), "huge.png") {
			t.Fatalf("unexpected aggregate error text: %q", err.Error())
		}
		if len(e.sender.sent) != 0 {
			t.Fatalf("upstream calls = %d, want 0", len(e.sender.sent))
		}
		if marks := e.states.markLog(); len(marks) != 0 {
			t.Fatalf("channel marks = %v, want none", marks)
		}
	})
}

// When ReadForInline re-encodes PNG to JPEG, both user messages and toolShape
// carry the actual output MIME ("image/jpeg") rather than the stored PNG MIME.
func TestActualFittedMIMEUsedOverStoredMIME(t *testing.T) {
	t.Parallel()
	img := &fakeImages{inlineMIME: map[string]string{"photo.png": "image/jpeg"}}
	cl := &call{r: &Router{images: img, publicURL: false}, spec: CallSpec{Owner: owner}}

	userIn := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		textPart("see"), blobImage("photo.png"),
	}}}
	out, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, userIn)
	if err != nil {
		t.Fatal(err)
	}
	if got := out[0].UserInputMultiContent[1].Image.MIMEType; got != "image/jpeg" {
		t.Fatalf("user image MIME = %q, want image/jpeg", got)
	}

	toolIn := []*schema.Message{{Role: schema.Tool, ToolCallID: "c1", Content: "Read image",
		UserInputMultiContent: []schema.MessageInputPart{blobImage("photo.png")}}}
	toolOut, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, toolIn)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolOut[0].UserInputMultiContent[1].Image.MIMEType; got != "image/jpeg" {
		t.Fatalf("tool image MIME = %q, want image/jpeg", got)
	}
}

// Non-image p.File attachments use Images.Read (never ReadForInline / image
// decoding), preserving their existing contract.
func TestNonImageFileAttachmentUsesReadNotReadForInline(t *testing.T) {
	t.Parallel()
	fi := &fittingImages{blobs: map[string][]byte{"doc.pdf": []byte("%PDF-1.7 hello")}}
	cl := &call{r: &Router{images: fi, publicURL: false}, spec: CallSpec{Owner: owner}}
	p := schema.MessageInputPart{
		Type: schema.ChatMessagePartTypeFileURL,
		File: &schema.MessageInputFile{MessagePartCommon: schema.MessagePartCommon{MIMEType: "application/pdf"}},
	}
	msg.SetInputBlobKey(&p, "doc.pdf")
	in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("read"), p}}}
	out, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAIResponses}, in)
	if err != nil {
		t.Fatalf("prepare PDF file = %v", err)
	}
	if fi.files != 1 || fi.reads != 0 {
		t.Fatalf("files=%d imageReads=%d, want 1 and 0", fi.files, fi.reads)
	}
	if got := out[0].UserInputMultiContent[1].File; got.Base64Data == nil || got.MIMEType != "application/pdf" {
		t.Fatalf("file part = %+v", got.MessagePartCommon)
	}
}

// Bare base64 images (no blob key) do not bypass validation or fitting: corrupt
// data fails with *ImageUndeliverable, while a valid wide image is fitted.
func TestBareBase64ImagesValidatedAndFitted(t *testing.T) {
	t.Parallel()
	cl := &call{r: &Router{images: &fakeImages{}, publicURL: false}, spec: CallSpec{Owner: owner}}

	bad := base64.StdEncoding.EncodeToString([]byte("not an image"))
	badMsg := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{Base64Data: &bad, MIMEType: "image/png"},
		}},
	}}}
	_, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, badMsg)
	var imgErr *ImageUndeliverable
	if !errors.As(err, &imgErr) || imgErr.Reason != ImageReasonDecodeFailed {
		t.Fatalf("corrupt bare base64 err = %v, want *ImageUndeliverable(decode_failed)", err)
	}

	wide := base64.StdEncoding.EncodeToString(makeModelTestPNG(t, 8200, 100, false, 255))
	wideMsg := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{Base64Data: &wide, MIMEType: "image/png"},
		}},
	}}}
	out, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, wideMsg)
	if err != nil {
		t.Fatalf("wide bare base64 prepare = %v", err)
	}
	gotB64 := out[0].UserInputMultiContent[0].Image.Base64Data
	if gotB64 == nil || *gotB64 == wide {
		t.Fatal("wide bare base64 image was not fitted")
	}
}

// Pure-image models pass Caps.Image.MaxInputImageBytes (or 10 MiB default) to
// ReadForInline instead of 3.5 MiB.
func TestPureImageReferenceUsesModelCapOrDefault10MiB(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		capSize int
		want    int64
	}{
		{"explicit 8 MiB cap", 8 << 20, 8 << 20},
		{"unset defaults to 10 MiB", 0, filesdomain.MaxInlineBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fi := &fakeImages{}
			caps := domain.Capabilities{
				Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText, domain.ModalityImage}, Out: []domain.Modality{domain.ModalityImage}},
			}
			if tc.capSize > 0 {
				caps.Image = &domain.ImageCapabilities{MaxInputImageBytes: tc.capSize}
			}
			cl := &call{r: &Router{images: fi, publicURL: true}, spec: CallSpec{Owner: owner}, caps: caps}
			if _, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, blobMessages()); err != nil {
				t.Fatal(err)
			}
			if fi.lastMaxBytes != tc.want {
				t.Fatalf("ReadForInline maxBytes = %d, want %d", fi.lastMaxBytes, tc.want)
			}
		})
	}
}

func TestWrapImageUndeliverableMaxDimAndIncompressibleLimit(t *testing.T) {
	t.Parallel()
	dimErr := media.WrapImageUndeliverable(context.Background(), 1, filesdomain.MaxInlineFitBytes,
		&filesdomain.ImagePixelsError{Width: 9000, Height: 100, MaxDim: 8000})
	var imgErr *ImageUndeliverable
	if !errors.As(dimErr, &imgErr) || imgErr.MaxDim != 8000 || imgErr.Limit != 0 {
		t.Fatalf("dimErr = %+v, want MaxDim=8000 Limit=0", imgErr)
	}
	if !strings.Contains(dimErr.Error(), "8000px") || strings.Contains(dimErr.Error(), "0 万像素") {
		t.Fatalf("dimErr.Error() = %q, want 8000px wording", dimErr.Error())
	}

	incErr := media.WrapImageUndeliverable(context.Background(), 2, filesdomain.MaxInlineFitBytes, filesdomain.ErrImageIncompressible)
	if !errors.As(incErr, &imgErr) || imgErr.Reason != ImageReasonIncompressible || imgErr.Limit != filesdomain.MaxInlineFitBytes {
		t.Fatalf("incErr = %+v, want Limit=MaxInlineFitBytes", imgErr)
	}
	if !strings.Contains(incErr.Error(), "3.5 MiB") {
		t.Fatalf("incErr.Error() = %q, want 3.5 MiB limit", incErr.Error())
	}
}

func TestBareBase64CanonicalizesURLSafeAndRejectsOversizedBeforeDecode(t *testing.T) {
	t.Parallel()
	pngBytes := makeModelTestPNG(t, 16, 16, false, 255)
	urlSafe := base64.RawURLEncoding.EncodeToString(pngBytes)
	cl := &call{r: &Router{images: &fakeImages{}}, spec: CallSpec{Owner: owner}}
	in := []*schema.Message{{
		Role: schema.User,
		UserInputMultiContent: []schema.MessageInputPart{{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &urlSafe, MIMEType: "image/png"}},
		}},
	}}
	out, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, in)
	if err != nil {
		t.Fatalf("prepare URL-safe base64 = %v", err)
	}
	got := out[0].UserInputMultiContent[0].Image.Base64Data
	if got == nil {
		t.Fatal("missing Base64Data after prepare")
	}
	decoded, err := base64.StdEncoding.DecodeString(*got)
	if err != nil || !bytes.Equal(decoded, pngBytes) {
		t.Fatalf("canonical base64 decode failed: err=%v len=%d", err, len(decoded))
	}

	// Tool result bare base64 that is corrupt degrades to "[image omitted: could not be decoded]" instead of passing through raw.
	corrupt := base64.StdEncoding.EncodeToString([]byte("not-an-image"))
	toolIn := []*schema.Message{{
		Role: schema.Tool,
		UserInputMultiContent: []schema.MessageInputPart{{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &corrupt, MIMEType: "image/png"}},
		}},
	}}
	toolOut, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, toolIn)
	if err != nil {
		t.Fatalf("prepare tool bare base64 = %v", err)
	}
	if len(toolOut[0].UserInputMultiContent) != 1 || !strings.Contains(toolOut[0].UserInputMultiContent[0].Text, "[image omitted: could not be decoded]") {
		t.Fatalf("corrupt tool bare base64 = %+v, want a decode failure note", toolOut[0].UserInputMultiContent)
	}
}

func TestPureImageReferencePassesThroughWideBannerWithinByteCap(t *testing.T) {
	t.Parallel()
	wide := makeModelTestPNG(t, 9000, 100, false, 255)
	fi := &fittingImages{blobs: map[string][]byte{"ref": wide}}
	caps := domain.Capabilities{
		Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText, domain.ModalityImage}, Out: []domain.Modality{domain.ModalityImage}},
		Image:      &domain.ImageCapabilities{MaxInputImageBytes: 10 << 20},
	}
	cl := &call{r: &Router{images: fi, publicURL: false}, spec: CallSpec{Owner: owner}, caps: caps}
	in := []*schema.Message{{
		Role: schema.User,
		UserInputMultiContent: []schema.MessageInputPart{{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}},
			Extra: map[string]any{"mochy.blob_key": "ref"},
		}},
	}}
	out, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, in)
	if err != nil {
		t.Fatalf("prepare pure-image wide ref = %v", err)
	}
	got, err := base64.StdEncoding.DecodeString(*out[0].UserInputMultiContent[0].Image.Base64Data)
	if err != nil || !bytes.Equal(got, wide) {
		t.Fatalf("pure-image 9000x100 ref was altered: err=%v gotLen=%d wantLen=%d", err, len(got), len(wide))
	}
}

// Local media prepare time (reading/fitting large images or waiting on the fit
// semaphore) must not consume an aggregate channel's outer SlowTTFT /
// FirstFrameTimeout budget and cause channel failover.
func TestAggregatePrepareTimeExcludedFromFirstFrameBudget(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "own")
	e.setPolicy(domain.RoutingPolicy{SlowTTFT: 2 * time.Second, SlowTTFTAuto: true, FirstFrameTimeout: 5 * time.Second})
	p := domain.DefaultRetryPolicy()
	p.MaxRetries = 1
	group := SystemChannel{ID: "public", Grant: new(100.0), Retry: &p, Models: []SystemListing{{Model: "m1", Upstream: "gpt-6.1-sol", Price: officialPrice}}}
	for _, id := range []string{"c", "d"} {
		group.Sources = append(group.Sources, SystemChannel{ID: id, Format: domain.FormatOpenAI, BaseURL: "https://" + id + ".test", Key: kernel.NewSecret(id), Models: []SystemListing{{Model: "gpt-6.1-sol", Upstream: "private-" + id}}})
	}
	sys, err := NewSystemChannels([]SystemChannel{group}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fi := &fittingImages{
		blobs:  map[string][]byte{"img.png": makeModelTestPNG(t, 32, 32, false, 255)},
		onRead: func() { clock.AdvanceTo(t0.Add(10 * time.Second)) }, // exceeds both SlowTTFT (2s) and FirstFrameTimeout (5s)
	}
	ledger := newFakeLedger()
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, fi, ledger.log(), false, WithSystem(sys), WithRetryPolicy(p), WithClock(clock), noBackoff)
	e.routes.order = []domain.ChannelID{"managed:public", "own"}

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		textPart("inspect"), blobImage("img.png"),
	}}}
	sr, err := b.Model.Stream(context.Background(), in)
	if err != nil {
		t.Fatalf("Stream failed after slow local prepare: %v", err)
	}
	for {
		if _, err := sr.Recv(); err != nil {
			break
		}
	}
	if len(e.sender.sent) != 1 {
		t.Fatalf("upstream calls = %d, want 1 (zero failover)", len(e.sender.sent))
	}
}

func TestHistoricalImageByteLimitAfterLinkRefusal(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.images.readErr = &filesdomain.ImageTooLargeError{Size: filesdomain.MaxFitSourceBytes + 1, Limit: filesdomain.MaxFitSourceBytes}
	e.sender.script["a"] = []reply{{status: 400, body: []string{refused}}}
	bound, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer bound.Release()
	history := append(imageHistory(), schema.AssistantMessage("ok", nil), schema.UserMessage("continue"))
	var retries int
	if _, err := agentRunWith(t, bound, false, &retries, history); err != nil {
		t.Fatal(err)
	}
	if len(e.chats.inputs) != 2 || sentImage(t, e.chats.inputs[0]).URL == nil {
		t.Fatal("expected the original link followed by one retry")
	}
	retry := e.chats.inputs[1]
	parts := retry[0].UserInputMultiContent
	if len(parts) != 2 || parts[1].Type != schema.ChatMessagePartTypeText || !strings.Contains(parts[1].Text, "[image omitted: exceeds 32.0 MiB") || retry[len(retry)-1].Content != "continue" {
		t.Fatalf("missing historical omission or current turn: %+v", retry)
	}
	if key, ok := msg.InputBlobKey(history[0].UserInputMultiContent[1]); !ok || key != "a.png" {
		t.Fatal("omission changed stored history")
	}
	var imageErr *ImageUndeliverable
	if _, err := bound.Model.Generate(t.Context(), imageHistory()); !errors.As(err, &imageErr) || imageErr.Reason != ImageReasonTooLarge || len(e.chats.inputs) != 2 {
		t.Fatalf("current image must still fail locally: %v", err)
	}
	pure := &call{r: e.router, spec: e.spec, caps: domain.Capabilities{Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityImage}}}}
	if _, _, err := pure.prepare(t.Context(), domain.Candidate{Format: domain.FormatOpenAI}, history); !errors.As(err, &imageErr) || imageErr.Reason != ImageReasonTooLarge {
		t.Fatalf("pure image input was substituted: %v", err)
	}
}

func TestResizedImageHintsAndPullableDegradation(t *testing.T) {
	t.Parallel()
	wide := makeModelTestPNG(t, 8200, 200, false, 255) // >8000px -> forced downscale
	small := makeModelTestPNG(t, 32, 32, false, 255)   // passthrough -> never resized
	oversized := make([]byte, filesdomain.MaxFitSourceBytes+1)
	const hint = "use cloud_pull with the attachment:/ URI above"

	// 1. Non-pure-image stored downscaled image injects dimension note (with and without pullHint).
	for _, tc := range []struct {
		name     string
		pullHint string
		wantPull bool
	}{
		{"without pull hint (Chat/Desktop)", "", false},
		{"with pull hint (Agent+fs)", hint, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fi := &fittingImages{blobs: map[string][]byte{"wide": wide, "small": small}}
			cl := &call{r: &Router{images: fi, publicURL: false}, spec: CallSpec{Owner: owner, AttachmentPullHint: tc.pullHint}}
			in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
				textPart("read"), blobImage("wide"), blobImage("small"),
			}}}
			out, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, in)
			if err != nil {
				t.Fatalf("prepare = %v", err)
			}
			// Parts: [text("read"), image(wide), text(resized note), image(small)]
			parts := out[0].UserInputMultiContent
			if len(parts) != 4 || parts[2].Type != schema.ChatMessagePartTypeText {
				t.Fatalf("parts = %+v, want 4 parts with resize note after wide image only", parts)
			}
			if !strings.Contains(parts[2].Text, "original 8200x200 ->") {
				t.Fatalf("resize note = %q, want original 8200x200", parts[2].Text)
			}
			if strings.Contains(parts[2].Text, hint) != tc.wantPull {
				t.Fatalf("resize note = %q, wantPull=%v", parts[2].Text, tc.wantPull)
			}
		})
	}

	// 2. Bare base64 downscaled image injects dimensions ONLY (never appends pullHint).
	t.Run("bare base64 omits pull hint", func(t *testing.T) {
		rawB64 := base64.StdEncoding.EncodeToString(wide)
		cl := &call{r: &Router{images: &fakeImages{}}, spec: CallSpec{Owner: owner, AttachmentPullHint: hint}}
		in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &rawB64, MIMEType: "image/png"}}},
		}}}
		out, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, in)
		if err != nil {
			t.Fatalf("prepare bare base64 = %v", err)
		}
		parts := out[0].UserInputMultiContent
		if len(parts) != 2 || !strings.Contains(parts[1].Text, "original 8200x200 ->") || strings.Contains(parts[1].Text, hint) {
			t.Fatalf("bare base64 parts = %+v, want dimension note without pullHint", parts)
		}
	})

	// 3. Pure-image call injects ZERO text parts (never pollutes image prompt),
	//    and SignedURL / AssistantGenMultiContent inject ZERO text parts.
	t.Run("pure-image, SignedURL, and AssistantGen untouched", func(t *testing.T) {
		fi := &fittingImages{blobs: map[string][]byte{"wide": wide}}
		pureCaps := domain.Capabilities{
			Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText, domain.ModalityImage}, Out: []domain.Modality{domain.ModalityImage}},
			Image:      &domain.ImageCapabilities{MaxInputImageBytes: 1 << 10}, // force fit
		}
		clPure := &call{r: &Router{images: fi, publicURL: false}, spec: CallSpec{Owner: owner, AttachmentPullHint: hint}, caps: pureCaps}
		in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("draw"), blobImage("wide")}}}
		outPure, _, err := clPure.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, in)
		if err != nil || len(outPure[0].UserInputMultiContent) != 2 {
			t.Fatalf("pure-image prepare = (len=%d, err=%v), want 2 parts untouched", len(outPure[0].UserInputMultiContent), err)
		}

		// SignedURL delivers lossless original: zero resize note.
		clLink := &call{r: &Router{images: fi, publicURL: true}, spec: CallSpec{Owner: owner, AttachmentPullHint: hint}}
		outLink, linked, err := clLink.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, in)
		if err != nil || !linked || len(outLink[0].UserInputMultiContent) != 2 {
			t.Fatalf("SignedURL prepare = (linked=%v, len=%d, err=%v), want 2 parts untouched", linked, len(outLink[0].UserInputMultiContent), err)
		}

		// AssistantGenMultiContent is never rewritten with text parts.
		clAssist := &call{r: &Router{images: fi, publicURL: false}, spec: CallSpec{Owner: owner, AttachmentPullHint: hint}}
		asstIn := []*schema.Message{{Role: schema.Assistant, AssistantGenMultiContent: []schema.MessageOutputPart{{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}},
			Extra: map[string]any{"mochy.blob_key": "wide"},
		}}}}
		outAssist, _, err := clAssist.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, asstIn)
		if err != nil || len(outAssist[0].AssistantGenMultiContent) != 1 {
			t.Fatalf("AssistantGen prepare = (len=%d, err=%v), want 1 part untouched", len(outAssist[0].AssistantGenMultiContent), err)
		}
	})

	// 4. With AttachmentPullHint, >32 MiB and >64M-pixel user images degrade
	//    in-place to omission notes instead of failing the turn (including
	//    after refusedBy forces inline on a link-capable route).
	t.Run("pullable degradation for oversized and pixel-bomb images", func(t *testing.T) {
		fi := &fittingImages{blobs: map[string][]byte{"huge": oversized}}
		cl := &call{r: &Router{images: fi, publicURL: true}, spec: CallSpec{Owner: owner, AttachmentPullHint: hint}}
		cl.media.Refuse("ch-1")
		in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("check"), blobImage("huge")}}}
		out, _, err := cl.prepare(context.Background(), domain.Candidate{Channel: "ch-1", Format: domain.FormatOpenAI}, in)
		if err != nil {
			t.Fatalf("prepare >32 MiB with pullHint = %v, want graceful degradation", err)
		}
		parts := out[0].UserInputMultiContent
		if len(parts) != 2 || parts[1].Type != schema.ChatMessagePartTypeText || !strings.Contains(parts[1].Text, hint) {
			t.Fatalf("degraded parts = %+v, want omission text carrying pullHint", parts)
		}
	})

	// 5. Historical >64M-pixel image when AttachmentPullHint is cleared on a
	//    later turn (e.g. switched to Chat or disabled fs) degrades gracefully
	//    instead of locking the branch, while current-turn still fails fast.
	t.Run("historical pixel-bomb degrades without pullHint, current turn fails fast", func(t *testing.T) {
		pixErr := &filesdomain.ImagePixelsError{Width: 9000, Height: 9000, Limit: filesdomain.MaxDecodePixels}
		fi := &fakeImages{readErr: pixErr}
		cl := &call{r: &Router{images: fi, publicURL: false}, spec: CallSpec{Owner: owner}}
		histAndCur := []*schema.Message{
			{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("turn1"), blobImage("bomb")}},
			{Role: schema.Assistant, Content: "ok"},
			{Role: schema.User, Content: "turn2 text only"},
		}
		out, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, histAndCur)
		if err != nil {
			t.Fatalf("historical pixel-bomb without pullHint = %v, want omission", err)
		}
		if parts := out[0].UserInputMultiContent; len(parts) != 2 || parts[1].Type != schema.ChatMessagePartTypeText || strings.Contains(parts[1].Text, "cloud_pull") {
			t.Fatalf("historical degraded parts = %+v", parts)
		}

		// Same error on the current (last) user turn without pullHint fails fast.
		curOnly := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("turn1"), blobImage("bomb")}}}
		var imgErr *ImageUndeliverable
		if _, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, curOnly); !errors.As(err, &imgErr) || imgErr.Reason != ImageReasonPixelsTooLarge {
			t.Fatalf("current-turn pixel-bomb without pullHint = %v, want ImageReasonPixelsTooLarge", err)
		}

		// Trailing system/task notice message must NOT make the real current user
		// turn count as historical, and its internal notice marker must be stripped.
		withNotice := []*schema.Message{
			{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("turn1"), blobImage("bomb")}},
			msg.MarkInputNotice(&schema.Message{Role: schema.User, Content: "[task notice]"}),
		}
		if _, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, withNotice); !errors.As(err, &imgErr) || imgErr.Reason != ImageReasonPixelsTooLarge {
			t.Fatalf("current turn followed by notice = %v, want ImageReasonPixelsTooLarge", err)
		}
		noticeOnly := []*schema.Message{msg.MarkInputNotice(&schema.Message{Role: schema.User, Content: "[task notice]"})}
		outNotice, _, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, noticeOnly)
		if err != nil || msg.IsInputNotice(outNotice[0]) {
			t.Fatalf("notice marker leaked to upstream: err=%v extra=%+v", err, outNotice[0].Extra)
		}
	})

	// 6. Compaction (SuppressImageNotes) injects ZERO resize notes on both stored
	//    and bare base64 downscaled images; models with ToolsSupported=false omit pullHint.
	t.Run("compaction suppresses resize notes and tool-less model suppresses pullHint", func(t *testing.T) {
		fi := &fittingImages{blobs: map[string][]byte{"wide": wide}}
		clCompact := &call{r: &Router{images: fi, publicURL: false}, spec: CallSpec{Owner: owner, AttachmentPullHint: hint, SuppressImageNotes: true}}
		rawB64 := base64.StdEncoding.EncodeToString(wide)
		in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
			blobImage("wide"),
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &rawB64, MIMEType: "image/png"}}},
		}}}
		out, _, err := clCompact.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, in)
		if err != nil || len(out[0].UserInputMultiContent) != 2 {
			t.Fatalf("compaction prepare = (len=%d, err=%v), want 2 parts with no resize notes", len(out[0].UserInputMultiContent), err)
		}

		noToolCaps := domain.Capabilities{SupportsTools: new(false)}
		clNoTools := &call{r: &Router{images: fi, publicURL: false}, spec: CallSpec{Owner: owner, AttachmentPullHint: hint}, caps: noToolCaps}
		outNoTools, _, err := clNoTools.prepare(context.Background(), domain.Candidate{Format: domain.FormatGoogle}, []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{blobImage("wide")}}})
		if err != nil || len(outNoTools[0].UserInputMultiContent) != 2 || strings.Contains(outNoTools[0].UserInputMultiContent[1].Text, hint) {
			t.Fatalf("tool-less model prepare = (%+v, %v), must omit pullHint", outNoTools[0].UserInputMultiContent, err)
		}
	})

	// 7. LinksImages + cand.InlineImages with pullHint degrades >64M-pixel inline
	//    error instead of falling back to SignedURL; historical >64M-pixel image in
	//    Turn 2 Chat after refusedBy degrades instead of locking the branch.
	t.Run("inline-preferred pixel bomb degrades with pullHint and historical pixel bomb degrades in Chat after refusedBy", func(t *testing.T) {
		pixErr := &filesdomain.ImagePixelsError{Width: 9000, Height: 9000, Limit: filesdomain.MaxDecodePixels}
		fiPix := &fakeImages{readErr: pixErr}
		clLinkInline := &call{r: &Router{images: fiPix, publicURL: true}, spec: CallSpec{Owner: owner, AttachmentPullHint: hint}}
		in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("check"), blobImage("bomb")}}}
		out, linked, err := clLinkInline.prepare(context.Background(), domain.Candidate{Channel: "ch-1", Format: domain.FormatOpenAI, InlineImages: true}, in)
		if err != nil || linked || len(out[0].UserInputMultiContent) != 2 || !strings.Contains(out[0].UserInputMultiContent[1].Text, hint) {
			t.Fatalf("LinksImages+InlineImages pixel bomb = (linked=%v, parts=%+v, err=%v), want pullHint omission", linked, out[0].UserInputMultiContent, err)
		}

		clChat := &call{r: &Router{images: fiPix, publicURL: true}, spec: CallSpec{Owner: owner}}
		clChat.media.Refuse("ch-1")
		histPix := []*schema.Message{
			{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("turn1"), blobImage("bomb")}},
			{Role: schema.Assistant, Content: "ok"},
			{Role: schema.User, Content: "turn2 chat"},
		}
		outChat, _, err := clChat.prepare(context.Background(), domain.Candidate{Channel: "ch-1", Format: domain.FormatOpenAI}, histPix)
		if err != nil || len(outChat[0].UserInputMultiContent) != 2 || outChat[0].UserInputMultiContent[1].Type != schema.ChatMessagePartTypeText {
			t.Fatalf("historical >64M pixel bomb in Chat after refusedBy = (%+v, %v), want omission", outChat, err)
		}
	})
}
