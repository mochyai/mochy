package data

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// Avatars implements app.AvatarFiles directly on blob.Store: each avatar is an
// immutable object stored at "u/<owner>/.profile/avatar-<hex>".
type Avatars struct{ blobs blob.Store }

var _ app.AvatarFiles = Avatars{}

// NewAvatars returns an avatar store backed directly by blobs.
func NewAvatars(blobs blob.Store) Avatars { return Avatars{blobs: blobs} }

func avatarBlobKey(owner kernel.OwnerID, key domain.FileKey) (string, error) {
	bk, err := domain.AvatarBlobKey(owner, key)
	if err != nil {
		return "", err
	}
	if err := blob.ValidKey(bk); err != nil {
		return "", err
	}
	return bk, nil
}

func (a Avatars) Put(ctx context.Context, owner kernel.OwnerID, contentType string, data []byte) (domain.FileKey, error) {
	key := domain.FileKey(domain.AvatarPrefix + "avatar-" + kernel.RandomHex(12))
	bk, err := avatarBlobKey(owner, key)
	if err != nil {
		return "", err
	}
	opts := blob.PutOpts{
		ContentType: contentType,
		Size:        int64(len(data)),
		SHA256:      blob.SHA256(sha256.Sum256(data)),
	}
	if _, err := a.blobs.Put(ctx, bk, bytes.NewReader(data), opts); err != nil {
		return "", fmt.Errorf("identity/data: put avatar: %w", err)
	}
	return key, nil
}

// Open returns app.ErrNotFound when the avatar key is invalid or absent.
func (a Avatars) Open(ctx context.Context, owner kernel.OwnerID, key domain.FileKey) (io.ReadCloser, string, error) {
	bk, err := avatarBlobKey(owner, key)
	if err != nil {
		return nil, "", fmt.Errorf("identity/data: avatar: %w: %w", app.ErrNotFound, err)
	}
	rc, info, err := a.blobs.Get(ctx, bk, blob.Whole)
	if errors.Is(err, blob.ErrNotFound) {
		return nil, "", fmt.Errorf("identity/data: avatar: %w: %w", app.ErrNotFound, err)
	}
	if err != nil {
		return nil, "", fmt.Errorf("identity/data: read avatar: %w", err)
	}
	return rc, info.ContentType, nil
}

// Delete is idempotent: a missing object, or a key that names none, is done.
func (a Avatars) Delete(ctx context.Context, owner kernel.OwnerID, key domain.FileKey) error {
	bk, err := avatarBlobKey(owner, key)
	if err != nil {
		return nil
	}
	if err := a.blobs.Delete(ctx, bk); err != nil {
		return fmt.Errorf("identity/data: delete avatar: %w", err)
	}
	return nil
}
