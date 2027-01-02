package domain

import (
	"encoding/base64"
	"errors"
	"path"
	"strings"
	"unicode"

	"github.com/mochyai/mochy/internal/kernel"
)

// ErrForbiddenKey: a blob key from outside is unsafe, lies outside the
// caller's prefix, or does not name an attachment. Its text never says
// which, so a probe learns nothing about other owners.
var ErrForbiddenKey = errors.New("files: invalid key")

// Attachment keys are partitioned by owner:
//
//	u/<owner>/images/uploaded/<id>.<ext>   chat images (the old layout)
//	u/<owner>/files/<id>                   every other attachment
const (
	imageDir = "images/uploaded/"
	fileDir  = "files/"
)

// imageExt is the chat image whitelist and each type's key extension.
var imageExt = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/webp": ".webp",
	"image/gif":  ".gif",
}

// ImageMediaType returns the bare, lower-case media type of mediaType and
// whether it is one of the chat image types.
func ImageMediaType(mediaType string) (string, bool) {
	mt, _, _ := strings.Cut(mediaType, ";")
	mt = strings.ToLower(strings.TrimSpace(mt))
	_, ok := imageExt[mt]
	return mt, ok
}

// OwnerPrefix is the key prefix of owner's blobs, trailing slash included,
// so u/user-1/ never matches u/user-10/.
func OwnerPrefix(owner kernel.OwnerID) string { return "u/" + string(owner) + "/" }

// EncodeEntryID encodes an owner's relative Cloud Space path into the URL-safe
// opaque entry identifier used by HTTP routes.
func EncodeEntryID(owner kernel.OwnerID, rel string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(OwnerPrefix(owner) + rel))
}

func attachmentKey(owner kernel.OwnerID, id ObjectID, mediaType string) string {
	if mt, ok := ImageMediaType(mediaType); ok {
		return OwnerPrefix(owner) + imageDir + string(id) + imageExt[mt]
	}
	return OwnerPrefix(owner) + fileDir + string(id)
}

// SafeKey is the old IsSafeS3Key, tightened: not empty, not absolute, no
// "..", no backslash, no control character.
func SafeKey(key string) bool {
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "..") || strings.ContainsRune(key, '\\') {
		return false
	}
	return !strings.ContainsFunc(key, unicode.IsControl)
}

// ParseAttachmentKey returns the object an attachment key of owner names.
// Every refusal is ErrForbiddenKey.
func ParseAttachmentKey(owner kernel.OwnerID, key string) (ObjectID, error) {
	rest, ok := strings.CutPrefix(key, OwnerPrefix(owner))
	if !SafeKey(key) || !ok {
		return "", ErrForbiddenKey
	}
	var name string
	if name, ok = strings.CutPrefix(rest, imageDir); ok {
		ext := path.Ext(name)
		if !validImageExt(ext) {
			return "", ErrForbiddenKey
		}
		name = strings.TrimSuffix(name, ext)
	} else if name, ok = strings.CutPrefix(rest, fileDir); !ok {
		return "", ErrForbiddenKey
	}
	id, err := ParseObjectID(name)
	if err != nil {
		return "", ErrForbiddenKey
	}
	return id, nil
}

// ParseObjectKey returns the object ID of a unified immutable key
// u/<owner>/o/<id>. Every refusal is ErrForbiddenKey.
func ParseObjectKey(owner kernel.OwnerID, key string) (ObjectID, error) {
	rest, ok := strings.CutPrefix(key, OwnerPrefix(owner))
	if !SafeKey(key) || !ok {
		return "", ErrForbiddenKey
	}
	name, ok := strings.CutPrefix(rest, "o/")
	if !ok || strings.Contains(name, "/") {
		return "", ErrForbiddenKey
	}
	id, err := ParseObjectID(name)
	if err != nil {
		return "", ErrForbiddenKey
	}
	return id, nil
}

// IsImmutableObjectKey reports whether key is an immutable, object-scoped key
// belonging to (owner, id) in the unified u/<owner>/o/<id> layout. Legacy
// attachment layouts and reusable named keys return false and stay on
// app-proxy delivery.
func IsImmutableObjectKey(owner kernel.OwnerID, id ObjectID, key string) bool {
	return owner != "" && id != "" && SafeKey(key) && key == ObjectKey(owner, id)
}

func validImageExt(ext string) bool {
	for _, e := range imageExt {
		if e == ext {
			return true
		}
	}
	return false
}

// SanitizeFilename is the old rule for a stored name and a download name:
// the last segment, every byte outside [A-Za-z0-9._-] as '_', leading and
// trailing '_' and '.' trimmed, and "file" when nothing is left.
func SanitizeFilename(name string) string {
	if name = CleanName(name); name == "" {
		return "file"
	}
	return name
}

// CleanName is SanitizeFilename without the "file" fallback: it may be
// empty (old ctxutil.SanitizeFilename).
func CleanName(name string) string {
	return strings.Trim(strings.Map(func(r rune) rune {
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '_'
	}, path.Base(name)), "_.")
}
