package runevent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"strings"

	"github.com/mochyai/mochy/internal/resourceuri"
)

// ShownImage is one stored image a run shows, as the stream stores it: an
// image of tool_result_metadata.images, and the image of an image_content
// (ImageContent). It holds only what the server knows about the image,
// never a form a client reads: the internal blob Key, Attach, the image's
// own place among its node's attachments, Source, the original a scaled
// copy was made from, and OriginBlobKey, that original's blob key when the
// writer found it. A client sees it only through SignImages or
// SignRemnantImages, which write its ExitImage.
type ShownImage struct {
	MIMEType      string                    `json:"mime_type"`
	Key           string                    `json:"key,omitempty"`
	Attach        resourceuri.AttachmentRef `json:"attach,omitzero"`
	Source        resourceuri.AttachmentRef `json:"source,omitzero"`
	OriginBlobKey string                    `json:"origin,omitempty"`
}

// ImageContent is the value of image_content: one stored image of the
// committed assistant reply MessageID.
type ImageContent struct {
	MessageID string `json:"messageId"`
	ShownImage
}

// ExitImage is what a client sees of a ShownImage: a signed URL when the
// key signs, the key itself as s3_key (the name clients attach and reuse it
// by), its own attachment:/ reference, a copy's source_ref, and origin_key
// (resourceuri.OriginKey), the one key that merges every occurrence of a
// picture.
type ExitImage struct {
	URL       string `json:"url,omitempty"`
	S3Key     string `json:"s3_key,omitempty"`
	Ref       string `json:"ref,omitempty"`
	SourceRef string `json:"source_ref,omitempty"`
	OriginKey string `json:"origin_key,omitempty"`
}

// exit is s as a client sees it, without a url when its key does not sign
// (sign nil signs nothing). An image without a key, which no current
// writer stores, has no identity to show.
func (s ShownImage) exit(sign func(key string) (string, error)) ExitImage {
	if s.Key == "" {
		return ExitImage{}
	}
	e := ExitImage{S3Key: s.Key, Ref: s.Attach.Format(), SourceRef: s.Source.Format()}
	e.OriginKey = resourceuri.OriginKey(s.Attach, s.Key, s.Source, s.OriginBlobKey)
	if sign == nil {
		return e
	}
	if u, err := sign(s.Key); err == nil {
		e.URL = u
	}
	return e
}

// storedImageFields are the JSON names of the ShownImage fields no client
// may see: every one but its MIME type, which a client reads as stored, so
// a field ShownImage gains stays inside the server too.
var storedImageFields = func() []string {
	t := reflect.TypeFor[ShownImage]()
	var out []string
	for i := range t.NumField() {
		if f := t.Field(i); f.Name != "MIMEType" {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			out = append(out, name)
		}
	}
	return out
}()

// editImages rewrites each image object in an image_content or
// tool_result_metadata event. edit changes one image object in place and
// reports whether it did; its error is the event's.
//
// Any other event comes back as it is, undecoded. The value is decoded
// keeping a tool's own numbers exact, and ev comes back re-encoded, its
// other fields kept, only when edit changed an image (changed true). A
// value that does not decode as a single JSON value is an error.
func editImages(ev Event, edit func(img map[string]any) (bool, error)) (out Event, changed bool, err error) {
	if ev.Type != Custom || ev.Name != ImageContentName && ev.Name != ToolResultMetadataName {
		return ev, false, nil
	}
	var v map[string]any
	dec := json.NewDecoder(bytes.NewReader(ev.Value))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return ev, false, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			err = errors.New("trailing data after JSON value")
		}
		return ev, false, err
	}
	if v == nil {
		return ev, false, nil
	}
	images := []any{v}
	if ev.Name == ToolResultMetadataName {
		images, _ = v["images"].([]any)
	}
	for _, img := range images {
		m, ok := img.(map[string]any)
		if !ok {
			continue
		}
		c, err := edit(m)
		if err != nil {
			return ev, false, err
		}
		changed = changed || c
	}
	if !changed {
		return ev, false, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ev, false, err
	}
	out = ev
	out.Value = b
	return out, true, nil
}

// SignImages is the one way a stored image_content or tool_result_metadata
// leaves the server: each image's stored fields (ShownImage) give way to
// its ExitImage. An image whose key does not sign keeps its identity
// without a url. A keyless image of an older log keeps a url only when it
// is fetchable (http(s)://, data:, or a root-relative path), so an internal
// reference never reaches a client.
//
// complete is false when an image_content shows no url, which a client of
// the old protocol cannot show; the server's own profiles still send it.
func SignImages(ev Event, sign func(key string) (string, error)) (out Event, complete bool, err error) {
	complete = true
	out, _, err = editImages(ev, func(img map[string]any) (bool, error) {
		changed, hasURL, err := exitInPlace(img, sign)
		complete = complete && hasURL
		return changed, err
	})
	if err != nil {
		return ev, false, err
	}
	return out, complete || ev.Name != ImageContentName, nil
}

// exitInPlace writes img's ExitImage in place of its stored fields.
func exitInPlace(img map[string]any, sign func(key string) (string, error)) (changed, hasURL bool, err error) {
	stored := map[string]any{}
	for _, f := range storedImageFields {
		if v, ok := img[f]; ok {
			stored[f] = v
			delete(img, f)
		}
	}
	var s ShownImage
	b, err := json.Marshal(stored)
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		return false, false, fmt.Errorf("stored image: %w", err)
	}
	if s.Key == "" {
		u, _ := img["url"].(string)
		if u != "" && !isFetchableURL(u) {
			delete(img, "url")
			return true, false, nil
		}
		return len(stored) > 0, u != "", nil
	}
	b, err = json.Marshal(s.exit(sign))
	if err != nil {
		return false, false, err
	}
	var fields map[string]any
	if err := json.Unmarshal(b, &fields); err != nil {
		return false, false, err
	}
	delete(img, "url")
	maps.Copy(img, fields)
	_, hasURL = fields["url"]
	return true, hasURL, nil
}

func isFetchableURL(u string) bool {
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return true
	}
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") && !strings.HasPrefix(u, `/\`) {
		return true
	}
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "data:image/png;") ||
		strings.HasPrefix(lower, "data:image/jpeg;") ||
		strings.HasPrefix(lower, "data:image/jpg;") ||
		strings.HasPrefix(lower, "data:image/gif;") ||
		strings.HasPrefix(lower, "data:image/webp;")
}
