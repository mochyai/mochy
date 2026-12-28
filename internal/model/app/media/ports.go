// Package media projects, fits, and resolves image and file attachments on
// outgoing model messages without mutating stored conversation history.
package media

import (
	"context"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// Images is files' port. Read reads non-image attachments whole; ReadForInline
// reads and fits image attachments within maxBytes (preserving transparency as
// PNG) and returns the actual MIME of the fitted bytes. A key the owner does
// not own is ErrNotFound / files/domain.ErrForbiddenKey. ModelURL projects
// a stored key for the outgoing request. History keeps the key.
type Images interface {
	Read(ctx context.Context, owner kernel.OwnerID, key string) (data []byte, mime string, err error)
	ReadForInline(ctx context.Context, owner kernel.OwnerID, key string, maxBytes int64, pureImage bool) (filesapp.FittedImage, error)
	ModelURL(ctx context.Context, owner kernel.OwnerID, key string) (string, error)
	ModelImageURL(ctx context.Context, owner kernel.OwnerID, key string) (string, error)
	ModelReadURL(ctx context.Context, owner kernel.OwnerID, key string, fileID filesdomain.FileID, fitImage bool) (string, error)
	CheckAttachmentLive(ctx context.Context, owner kernel.OwnerID, fileID filesdomain.FileID, key string) error
}

// CallContext carries the call-scoped read-only parameters media projection
// needs for one attempt.
type CallContext struct {
	Images             Images
	PublicURLs         bool
	Owner              kernel.OwnerID
	Caps               domain.Capabilities
	AttachmentPullHint string
	SuppressImageNotes bool
}
