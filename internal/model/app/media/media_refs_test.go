package media

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

type stubImages struct{}

func (*stubImages) Read(context.Context, kernel.OwnerID, string) ([]byte, string, error) {
	return nil, "", nil
}

func (*stubImages) ReadForInline(context.Context, kernel.OwnerID, string, int64, bool) (filesapp.FittedImage, error) {
	return filesapp.FittedImage{}, nil
}

func (*stubImages) ModelURL(context.Context, kernel.OwnerID, string) (string, error) {
	return "", nil
}

func (*stubImages) ModelImageURL(context.Context, kernel.OwnerID, string) (string, error) {
	return "", nil
}

func (*stubImages) ModelReadURL(_ context.Context, _ kernel.OwnerID, _ string, fileID filesdomain.FileID, _ bool) (string, error) {
	if fileID != "" {
		return "", ErrScopedURLUnavailable
	}
	return "", nil
}

func (*stubImages) CheckAttachmentLive(_ context.Context, _ kernel.OwnerID, fileID filesdomain.FileID, _ string) error {
	if fileID != "" {
		return ErrRefCheckUnavailable
	}
	return nil
}

func TestMediaRefsFailClosedWithoutKeysService(t *testing.T) {
	t.Parallel()
	const owner = kernel.OwnerID("u1")
	for name, img := range map[string]Images{
		"nil":  nil,
		"fake": &stubImages{},
	} {
		t.Run(name, func(t *testing.T) {
			cc := CallContext{Images: img, PublicURLs: true, Owner: owner}
			// Scoped attachment (fileID != "") must fail closed when no live ref checker is wired.
			if err := checkAttachmentLive(t.Context(), cc, "f_scoped1234", "u/o1/o/obj1"); err == nil {
				t.Fatal("checkAttachmentLive silently passed for scoped fileID")
			}
			u := &userMedia{cc: cc}
			if _, handled, err := u.linkScoped(t.Context(), "u/o1/o/obj1", "f_scoped1234", true); !handled || err == nil {
				t.Fatalf("linkScoped = handled=%v err=%v; want handled=true and non-nil error", handled, err)
			}
			// Legacy unscoped test double (fileID == "") still works for existing unit tests.
			if err := checkAttachmentLive(t.Context(), cc, "", "u/o1/legacy.png"); err != nil {
				t.Fatalf("checkAttachmentLive(unscoped) = %v, want nil", err)
			}
		})
	}
}

type revokingImages struct {
	checkErr   func() error
	readURLErr error
	readData   []byte
	readMIME   string
}

func (r *revokingImages) Read(context.Context, kernel.OwnerID, string) ([]byte, string, error) {
	return r.readData, r.readMIME, nil
}

func (r *revokingImages) ReadForInline(context.Context, kernel.OwnerID, string, int64, bool) (filesapp.FittedImage, error) {
	return filesapp.FittedImage{Data: r.readData, MIME: r.readMIME, Width: 1, Height: 1, OrigWidth: 1, OrigHeight: 1}, nil
}

func (r *revokingImages) ModelURL(context.Context, kernel.OwnerID, string) (string, error) {
	if r.readURLErr != nil {
		return "", r.readURLErr
	}
	return "https://example.test/signed", nil
}

func (r *revokingImages) ModelImageURL(context.Context, kernel.OwnerID, string) (string, error) {
	if r.readURLErr != nil {
		return "", r.readURLErr
	}
	return "https://example.test/signed-img", nil
}

func (r *revokingImages) ModelReadURL(context.Context, kernel.OwnerID, string, filesdomain.FileID, bool) (string, error) {
	if r.readURLErr != nil {
		return "", r.readURLErr
	}
	return "https://example.test/scoped", nil
}

func (r *revokingImages) CheckAttachmentLive(context.Context, kernel.OwnerID, filesdomain.FileID, string) error {
	if r.checkErr != nil {
		return r.checkErr()
	}
	return nil
}

// TestRevocationDuringURLSigningNeverFallsBackToCachedInline verifies that when
// an attachment is revoked (or its revocation check fails) during link signing
// after bytes are already cached in media.State, neither file nor image
// resolution falls back to delivering the cached inline bytes.
func TestRevocationDuringURLSigningNeverFallsBackToCachedInline(t *testing.T) {
	t.Parallel()
	const (
		owner  = kernel.OwnerID("u1")
		blob   = "u/u1/o/obj1"
		fileID = "f_revoked1"
	)

	t.Run("revoked image omits instead of delivering cached bytes", func(t *testing.T) {
		img := &revokingImages{readData: []byte("cached-img-bytes"), readMIME: "image/png"}
		st := &State{}
		// Seed media.State cache via inline path while live.
		ccInline := CallContext{Images: img, PublicURLs: false, Owner: owner}
		cand := domain.Candidate{Channel: "ch1", Format: domain.FormatOpenAI}
		in := []*schema.Message{{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{{
				Type:  schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}},
				Extra: map[string]any{msg.BlobKeyExtra: blob, msg.FileIDExtra: fileID},
			}},
		}}
		if _, _, err := st.Prepare(t.Context(), ccInline, cand, in); err != nil {
			t.Fatalf("seed inline Prepare: %v", err)
		}

		// Now switch to link-capable route where first live check passes and
		// link's live check / URL signing reports revocation.
		checks := 0
		img.checkErr = func() error {
			checks++
			if checks == 1 {
				return nil
			}
			return filesdomain.ErrObjectDeleted
		}
		ccLink := CallContext{Images: img, PublicURLs: true, Owner: owner}
		out, _, err := st.Prepare(t.Context(), ccLink, cand, in)
		if err != nil {
			t.Fatalf("Prepare on revoked image returned err %v, want deleted note", err)
		}
		parts := out[0].UserInputMultiContent
		if len(parts) != 1 || parts[0].Type != schema.ChatMessagePartTypeText || !strings.Contains(parts[0].Text, "deleted by user") {
			t.Fatalf("revoked image delivered wrong parts (must not leak cached bytes): %+v", parts)
		}
	})

	t.Run("revocation check unavailable on image fails closed instead of falling back", func(t *testing.T) {
		img := &revokingImages{readData: []byte("cached-img-bytes"), readMIME: "image/png"}
		st := &State{}
		cand := domain.Candidate{Channel: "ch1", Format: domain.FormatOpenAI}
		in := []*schema.Message{{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{{
				Type:  schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}},
				Extra: map[string]any{msg.BlobKeyExtra: blob, msg.FileIDExtra: fileID},
			}},
		}}
		if _, _, err := st.Prepare(t.Context(), CallContext{Images: img, PublicURLs: false, Owner: owner}, cand, in); err != nil {
			t.Fatalf("seed inline Prepare: %v", err)
		}

		img.readURLErr = ErrRefCheckUnavailable
		_, _, err := st.Prepare(t.Context(), CallContext{Images: img, PublicURLs: true, Owner: owner}, cand, in)
		if !errors.Is(err, ErrRefCheckUnavailable) {
			t.Fatalf("Prepare err = %v, want ErrRefCheckUnavailable", err)
		}
	})

	t.Run("revoked file omits instead of delivering cached bytes", func(t *testing.T) {
		img := &revokingImages{readData: []byte("secret-pdf"), readMIME: "application/pdf"}
		st := &State{}
		cand := domain.Candidate{Channel: "ch1", Format: domain.FormatOpenAIResponses}
		in := []*schema.Message{{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{{
				Type:  schema.ChatMessagePartTypeFileURL,
				File:  &schema.MessageInputFile{Name: "secret.pdf", MessagePartCommon: schema.MessagePartCommon{MIMEType: "application/pdf"}},
				Extra: map[string]any{msg.BlobKeyExtra: blob, msg.FileIDExtra: fileID},
			}},
		}}
		if _, _, err := st.Prepare(t.Context(), CallContext{Images: img, PublicURLs: false, Owner: owner}, cand, in); err != nil {
			t.Fatalf("seed inline file Prepare: %v", err)
		}

		img.readURLErr = filesdomain.ErrObjectDeleted
		out, _, err := st.Prepare(t.Context(), CallContext{Images: img, PublicURLs: true, Owner: owner}, cand, in)
		if err != nil {
			t.Fatalf("Prepare on revoked file returned err %v, want deleted note", err)
		}
		if len(out[0].UserInputMultiContent) != 0 || !strings.Contains(out[0].Content, "deleted by user: secret.pdf") {
			t.Fatalf("revoked file delivered wrong message (must not leak cached bytes): content=%q parts=%+v", out[0].Content, out[0].UserInputMultiContent)
		}
	})

	t.Run("plain check error during URL signing wraps ErrRefCheckUnavailable and never falls back to cached bytes", func(t *testing.T) {
		plainErr := errors.New("revocation db connection lost")
		img := &revokingImages{readData: []byte("cached-secret"), readMIME: "image/png"}
		st := &State{}
		cand := domain.Candidate{Channel: "ch1", Format: domain.FormatOpenAI}
		in := []*schema.Message{{
			Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{{
				Type:  schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}},
				Extra: map[string]any{msg.BlobKeyExtra: blob, msg.FileIDExtra: fileID},
			}},
		}}
		if _, _, err := st.Prepare(t.Context(), CallContext{Images: img, PublicURLs: false, Owner: owner}, cand, in); err != nil {
			t.Fatalf("seed inline Prepare: %v", err)
		}

		// First live check in resolveImage passes; second live check inside link()
		// fails with a plain storage error. Must fail closed, never serve cached bytes.
		checks := 0
		img.checkErr = func() error {
			checks++
			if checks == 1 {
				return nil
			}
			return plainErr
		}
		_, _, err := st.Prepare(t.Context(), CallContext{Images: img, PublicURLs: true, Owner: owner}, cand, in)
		if !errors.Is(err, ErrRefCheckUnavailable) || !errors.Is(err, plainErr) {
			t.Fatalf("Prepare err = %v, want wrapped ErrRefCheckUnavailable + plainErr", err)
		}
	})
}
