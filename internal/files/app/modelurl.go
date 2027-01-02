package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// ModelAttachmentPath keeps the bearer grant out of the request path.
const ModelAttachmentPath = "/api/signed/model-attachment"

const (
	reprRaw = "raw"
	reprFit = "fit"
)

type modelURLs struct {
	base string
	key  kernel.Secret
}

// WithModelURLs opts into stable grants with a dedicated deployment key.
// Operators supply the public HTTPS address. No request Host or DNS lookup
// participates in signing, so all instances produce exactly the same URL.
func (c Config) WithModelURLs(base string, key kernel.Secret) (Config, error) {
	if key.Reveal() == "" {
		c.model = modelURLs{}
		return c, nil
	}
	if len(strings.TrimSpace(key.Reveal())) < sha256.Size {
		return Config{}, errors.New("files: model attachment key must be at least 32 bytes")
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.ContainsAny(base, "?#") || !publicHost(u.Hostname()) {
		return Config{}, errors.New("files: model attachments require a public HTTPS server base URL without credentials, query or fragment")
	}
	c.model = modelURLs{base: strings.TrimRight(base, "/"), key: key}
	return c, nil
}

func publicHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsGlobalUnicast() && !ip.IsPrivate()
	}
	// Reject abbreviated numeric hosts such as 127.1 as well as local names.
	i := strings.LastIndexByte(host, '.')
	return i > 0 && i+1 < len(host) && host[i+1] >= 'a' && host[i+1] <= 'z' &&
		!strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}

// ModelURLReachable applies only to model delivery. Browser history still
// follows the blob store's own reachability.
func (k *Keys) ModelURLReachable() bool { return k.public || k.StableModelURLs() }

// AppModelURLsEnabled reports whether the server-proxied stable model
// attachment endpoint is configured.
func (k *Keys) AppModelURLsEnabled() bool { return k.cfg.model.base != "" }

// EdgeModelURLsEnabled reports whether direct edge signing for immutable
// model attachments is configured.
func (k *Keys) EdgeModelURLsEnabled() bool { return k.cfg.edge.mode != ModelEdgeOff }

// StableModelURLs reports whether either app-proxy or direct edge stable model
// URLs are enabled.
func (k *Keys) StableModelURLs() bool { return k.AppModelURLsEnabled() || k.EdgeModelURLsEnabled() }

// Stat and ModelURL must agree even for legacy keys, non-attachment IDs, and
// reusable named keys when only edge delivery is enabled.
func (k *Keys) canGrant(owner kernel.OwnerID, m ObjectMeta) bool {
	if m.ID == "" || m.Use != domain.UseAttachment {
		return false
	}
	if k.AppModelURLsEnabled() {
		return true
	}
	return k.EdgeModelURLsEnabled() && domain.IsImmutableObjectKey(owner, m.ID, m.Key)
}

func (k *Keys) canEdgeGrant(owner kernel.OwnerID, m ObjectMeta) bool {
	return k.EdgeModelURLsEnabled() && m.ID != "" && m.Use == domain.UseAttachment && domain.IsImmutableObjectKey(owner, m.ID, m.Key)
}

// CheckAttachmentLive verifies that an attachment reference/file is not
// revoked and its backing object is live.
func (k *Keys) CheckAttachmentLive(ctx context.Context, owner kernel.OwnerID, fileID domain.FileID, key string) error {
	refs := k.Refs()
	if refs == nil {
		return errors.New("files: attachment revocation check unavailable")
	}
	return refs.CheckRefLive(ctx, owner, "", fileID, key)
}

// ModelURL signs only committed attachments for permanent reads. Old keys
// without an immutable object ID keep using a public presign or inline data.
func (k *Keys) ModelURL(ctx context.Context, owner kernel.OwnerID, key string) (string, error) {
	return k.ModelReadURL(ctx, owner, key, "", false)
}

// ModelImageURL signs a permanent deterministic URL for conversational model
// image delivery. Committed attachments within MaxFitSourceBytes receive a
// fitted ("\x00fit") grant served through readForInlineMeta (capped at
// MaxInlineSide / MaxInlineFitBytes); oversized (>32 MiB) attachments stream
// raw so large images on link-capable routes never blow RAM.
func (k *Keys) ModelImageURL(ctx context.Context, owner kernel.OwnerID, key string) (string, error) {
	return k.ModelReadURL(ctx, owner, key, "", true)
}

// ModelReadURL returns a deterministic stateless /api/signed/model-attachment
// URL signed with HMAC (scoped to fileID when non-empty) when StableModelURLs
// is enabled, falling back to public presign when appropriate.
func (k *Keys) ModelReadURL(ctx context.Context, owner kernel.OwnerID, key string, fileID domain.FileID, fitImage bool) (string, error) {
	if strings.ContainsRune(string(fileID), 0) {
		return "", domain.ErrForbiddenKey
	}
	if fileID != "" {
		if err := k.Refs().CheckRefLive(ctx, owner, "", fileID, key); err != nil {
			return "", err
		}
	}
	if fitImage || k.StableModelURLs() || !k.public {
		m, err := k.access(ctx, owner, key)
		if err != nil {
			return "", forbidden(err)
		}
		if k.canEdgeGrant(owner, m) {
			return k.modelEdgeReadURL(ctx, owner, m, fileID, fitImage)
		}
		if k.AppModelURLsEnabled() && m.ID != "" && m.Use == domain.UseAttachment {
			return k.signModelGrant(owner, m.ID, fileID, fitImage && m.Size <= domain.MaxFitSourceBytes), nil
		}
		if fitImage || !k.public {
			return "", errors.New("files: no public model URL for this attachment")
		}
	}
	s, err := k.Sign(ctx, owner, key)
	return s.URL, err
}

func (k *Keys) modelEdgeReadURL(ctx context.Context, owner kernel.OwnerID, m ObjectMeta, fileID domain.FileID, fitImage bool) (string, error) {
	if fitImage && m.Size <= domain.MaxFitSourceBytes {
		fitted, ferr := k.readForInlineMeta(ctx, m, domain.MaxInlineFitBytes, false)
		if ferr != nil {
			return "", ferr
		}
		if !fitted.Passthrough {
			if k.AppModelURLsEnabled() {
				return k.signModelGrant(owner, m.ID, fileID, true), nil
			}
			return "", errors.New("files: fitted image requires inline or app-proxy delivery")
		}
		return k.cfg.edge.sign(m.Key, ModelContentType(fitted.MIME), ModelContentDisposition(m.Name), k.clock.Now())
	}
	return k.cfg.edge.sign(m.Key, ModelContentType(m.MediaType), ModelContentDisposition(m.Name), k.clock.Now())
}

func (k *Keys) signModelGrant(owner kernel.OwnerID, id domain.ObjectID, fileID domain.FileID, fit bool) string {
	var payload string
	if fileID == "" {
		payload = string(owner) + "\x00" + string(id)
		if fit {
			payload += "\x00" + reprFit
		}
	} else {
		repr := reprRaw
		if fit {
			repr = reprFit
		}
		payload = string(owner) + "\x00" + string(id) + "\x00" + repr + "\x00" + string(fileID)
	}
	body := base64.RawURLEncoding.EncodeToString([]byte(payload))
	return k.cfg.model.base + ModelAttachmentPath + "?token=" + body + "." + k.cfg.model.signature(body)
}

func (m modelURLs) signature(body string) string {
	h := hmac.New(sha256.New, []byte(m.key.Reveal()))
	h.Write([]byte("model-attachment\x00" + body))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// parseModelGrant verifies the grant signature, object liveness, and reference
// revocation state BEFORE accessing storage or any image-fit cache.
// File-scoped tokens (4 parts) check revocation for that logical file_id only;
// unscoped legacy tokens (2 or 3 parts, including tokens minted during a
// downgrade) are rejected if !object.Live() OR any revoked files_references row
// exists for (owner, object_id).
func (k *Keys) parseModelGrant(ctx context.Context, grant string) (ObjectMeta, bool, error) {
	body, sig, ok := strings.Cut(grant, ".")
	if !k.AppModelURLsEnabled() || !ok || !hmac.Equal([]byte(sig), []byte(k.cfg.model.signature(body))) {
		return ObjectMeta{}, false, domain.ErrNotFound
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return ObjectMeta{}, false, domain.ErrNotFound
	}
	parts := strings.Split(string(raw), "\x00")
	var (
		owner  kernel.OwnerID
		id     domain.ObjectID
		fileID domain.FileID
		fit    bool
	)
	switch len(parts) {
	case 2:
		owner, id = kernel.OwnerID(parts[0]), domain.ObjectID(parts[1])
	case 3:
		if parts[2] != reprFit {
			return ObjectMeta{}, false, domain.ErrNotFound
		}
		owner, id, fit = kernel.OwnerID(parts[0]), domain.ObjectID(parts[1]), true
	case 4:
		if (parts[2] != reprRaw && parts[2] != reprFit) || parts[3] == "" {
			return ObjectMeta{}, false, domain.ErrNotFound
		}
		owner, id, fit, fileID = kernel.OwnerID(parts[0]), domain.ObjectID(parts[1]), parts[2] == reprFit, domain.FileID(parts[3])
	default:
		return ObjectMeta{}, false, domain.ErrNotFound
	}
	if owner == "" || id == "" {
		return ObjectMeta{}, false, domain.ErrNotFound
	}
	var obj domain.Object
	var deleted bool
	var notFound bool
	tr := txRepos{k.tx, k.bind}
	err = tr.read(ctx, func(s Store) error {
		obj, deleted, notFound = domain.Object{}, false, false
		got, _, err := s.Object(owner, id)
		if errors.Is(err, domain.ErrNotFound) {
			notFound = true
			return nil
		}
		if err != nil {
			return err
		}
		if got.Owner() != owner || got.Use() != domain.UseAttachment {
			notFound = true
			return nil
		}
		if got.State() == domain.Pending {
			notFound = true
			return nil
		}
		if !got.Live() {
			deleted = true
			return nil
		}
		if fileID != "" {
			found, revoked, err := s.CheckRefState(owner, "", fileID)
			if err != nil {
				return err
			}
			if revoked {
				deleted = true
				return nil
			}
			if !found {
				ent, err := s.EntryByFileID(owner, fileID)
				if errors.Is(err, domain.ErrNotFound) {
					deleted = true
					return nil
				}
				if err != nil {
					return err
				}
				if ent.Object() != id {
					notFound = true
					return nil
				}
			}
		} else {
			revoked, err := s.HasRevokedRefForObject(owner, id)
			if err != nil {
				return err
			}
			if revoked {
				deleted = true
				return nil
			}
		}
		obj = got
		return nil
	})
	if err != nil {
		return ObjectMeta{}, false, err
	}
	if notFound {
		return ObjectMeta{}, false, domain.ErrNotFound
	}
	if deleted {
		return ObjectMeta{}, false, domain.ErrObjectDeleted
	}
	return metaOf(obj), fit, nil
}

func etagMatches(ifNoneMatch string, hash domain.ContentHash) bool {
	if hash.IsZero() {
		return false
	}
	match := strings.TrimSpace(ifNoneMatch)
	return match != "" && match == `"`+hash.String()+`"`
}

func fittedHash(raw domain.ContentHash) domain.ContentHash {
	return domain.ContentHash(sha256.Sum256([]byte(
		"fit:v1:" + raw.String() + ":" + strconv.Itoa(domain.MaxInlineFitBytes) + ":" + strconv.Itoa(domain.MaxInlineSide),
	)))
}

// OpenModelAttachment validates grant once (including revocation before cache
// access) and opens the attachment (or its fitted 2000px representation).
// When ifNoneMatch matches the representation ETag, it returns
// ByteRange{Status: http.StatusNotModified} with a nil body before reading or
// fitting blob storage (for objects with a recorded content hash).
func (k *Keys) OpenModelAttachment(ctx context.Context, grant, span string, head bool, ifNoneMatch string) (ObjectMeta, domain.ByteRange, io.ReadCloser, error) {
	m, fit, err := k.parseModelGrant(ctx, grant)
	if err != nil {
		return ObjectMeta{}, domain.ByteRange{}, nil, err
	}
	if fit {
		if !m.Hash.IsZero() {
			m.Hash = fittedHash(m.Hash)
			if etagMatches(ifNoneMatch, m.Hash) {
				return m, domain.ByteRange{Status: http.StatusNotModified}, nil, nil
			}
		}
		fitted, ferr := k.readForInlineMeta(ctx, m, domain.MaxInlineFitBytes, false)
		switch {
		case ferr == nil:
			m.MediaType = fitted.MIME
			m.Size = int64(len(fitted.Data))
			if m.Hash.IsZero() {
				m.Hash = domain.ContentHash(sha256.Sum256(fitted.Data))
				if etagMatches(ifNoneMatch, m.Hash) {
					return m, domain.ByteRange{Status: http.StatusNotModified}, nil, nil
				}
			}
			rg, rerr := domain.ParseRange(span, m.Size)
			if rerr != nil || head || rg.Length == 0 {
				return m, rg, nil, rerr
			}
			return m, rg, io.NopCloser(bytes.NewReader(fitted.Data[rg.Offset : rg.Offset+rg.Length])), nil
		case errors.Is(ferr, blob.ErrNotFound), errors.Is(ferr, domain.ErrForbiddenKey):
			return ObjectMeta{}, domain.ByteRange{}, nil, domain.ErrNotFound
		default:
			return ObjectMeta{}, domain.ByteRange{}, nil, ferr
		}
	}
	if etagMatches(ifNoneMatch, m.Hash) {
		return m, domain.ByteRange{Status: http.StatusNotModified}, nil, nil
	}
	rg, err := domain.ParseRange(span, m.Size)
	if err != nil {
		return m, rg, nil, err
	}
	if head || rg.Length == 0 {
		_, err := k.blobs.Stat(ctx, m.Key)
		if errors.Is(err, blob.ErrNotFound) {
			err = domain.ErrNotFound
		}
		return m, rg, nil, err
	}
	length := rg.Length
	if span == "" {
		length = blob.Whole.Length
	}
	rc, err := open(ctx, k.blobs, m.Key, rg.Offset, length, k.cfg.policy.ReadDeadline)
	return m, rg, rc, err
}
