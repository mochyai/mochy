package media

import (
	"context"
	"testing"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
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
