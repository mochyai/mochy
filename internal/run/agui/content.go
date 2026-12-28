package agui

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Content is the body of a user message, tool message or tool result:
// Text, or Parts when Parts is non-nil. An empty non-nil Parts is the
// empty list.
type Content struct {
	Text  string
	Parts []ContentPart
}

// TextContent and PartsContent are the two forms.
func TextContent(s string) Content { return Content{Text: s} }

func PartsContent(parts ...ContentPart) Content {
	if parts == nil {
		parts = []ContentPart{}
	}
	return Content{Parts: parts}
}

func (c Content) MarshalJSON() ([]byte, error) {
	if c.Parts == nil {
		return json.Marshal(c.Text)
	}
	if c.Text != "" {
		return nil, errors.New("agui: content has both text and parts")
	}
	return json.Marshal(c.Parts)
}

// UnmarshalJSON drops parts of an unknown kind and keeps the rest.
func (c *Content) UnmarshalJSON(data []byte) error {
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		*c = Content{}
		return json.Unmarshal(data, &c.Text)
	}
	parts, err := decodeList(data, decodePart)
	*c = Content{Parts: parts}
	return err
}

// PartType is a content part's "type".
type PartType string

const (
	PartText     PartType = "text"
	PartImage    PartType = "image"
	PartAudio    PartType = "audio"
	PartVideo    PartType = "video"
	PartDocument PartType = "document"
)

// ContentPart is one part of multimodal content: TextPart, ImagePart,
// AudioPart, VideoPart or DocumentPart. A part's Metadata is any value but
// null.
type ContentPart interface {
	PartType() PartType
	part()
}

type TextPart struct {
	ID       string `json:"id,omitzero"`
	Text     string `json:"text"`
	Metadata any    `json:"metadata,omitzero"`
}

// MediaPart is the shape of the image, audio, video and document parts.
type MediaPart struct {
	ID       string `json:"id,omitzero"`
	Source   Source `json:"source"`
	Metadata any    `json:"metadata,omitzero"`
}

// UnmarshalJSON: a source of an unknown kind is ErrUnknown, which drops
// the part.
func (p *MediaPart) UnmarshalJSON(data []byte) error {
	type plain MediaPart
	var w struct {
		plain
		Source json.RawMessage `json:"source"`
	}
	if err := unmarshal(data, &w); err != nil {
		return err
	}
	s, err := pick(w.Source, "type", sourceKinds)
	*p = MediaPart(w.plain)
	p.Source = s
	return err
}

type (
	ImagePart    MediaPart
	AudioPart    MediaPart
	VideoPart    MediaPart
	DocumentPart MediaPart
)

func (TextPart) PartType() PartType     { return PartText }
func (ImagePart) PartType() PartType    { return PartImage }
func (AudioPart) PartType() PartType    { return PartAudio }
func (VideoPart) PartType() PartType    { return PartVideo }
func (DocumentPart) PartType() PartType { return PartDocument }
func (TextPart) part()                  {}
func (ImagePart) part()                 {}
func (AudioPart) part()                 {}
func (VideoPart) part()                 {}
func (DocumentPart) part()              {}

func (p TextPart) MarshalJSON() ([]byte, error) {
	type plain TextPart
	return tagged("type", string(PartText), plain(p))
}

func (p ImagePart) MarshalJSON() ([]byte, error) {
	return tagged("type", string(PartImage), MediaPart(p))
}

func (p AudioPart) MarshalJSON() ([]byte, error) {
	return tagged("type", string(PartAudio), MediaPart(p))
}

func (p VideoPart) MarshalJSON() ([]byte, error) {
	return tagged("type", string(PartVideo), MediaPart(p))
}

func (p DocumentPart) MarshalJSON() ([]byte, error) {
	return tagged("type", string(PartDocument), MediaPart(p))
}

func (p *ImagePart) UnmarshalJSON(data []byte) error    { return (*MediaPart)(p).UnmarshalJSON(data) }
func (p *AudioPart) UnmarshalJSON(data []byte) error    { return (*MediaPart)(p).UnmarshalJSON(data) }
func (p *VideoPart) UnmarshalJSON(data []byte) error    { return (*MediaPart)(p).UnmarshalJSON(data) }
func (p *DocumentPart) UnmarshalJSON(data []byte) error { return (*MediaPart)(p).UnmarshalJSON(data) }

func decodePart(data []byte) (ContentPart, error) { return pick(data, "type", partKinds) }

func part[V ContentPart](v V) ContentPart { return v }

var partKinds = map[string]func([]byte) (ContentPart, error){
	string(PartText):     as(part[TextPart]),
	string(PartImage):    as(part[ImagePart]),
	string(PartAudio):    as(part[AudioPart]),
	string(PartVideo):    as(part[VideoPart]),
	string(PartDocument): as(part[DocumentPart]),
}

// SourceType is a part source's "type".
type SourceType string

const (
	SourceData SourceType = "data"
	SourceURL  SourceType = "url"
	SourceFile SourceType = "file"
)

// Source is where a media part's bytes are: DataSource, URLSource or
// FileSource.
type Source interface {
	SourceType() SourceType
	source()
}

// DataSource holds the bytes inline, base64 encoded.
type DataSource struct {
	Value    string `json:"value"`
	MimeType string `json:"mimeType"`
}

type URLSource struct {
	Value    string `json:"value"`
	MimeType string `json:"mimeType,omitzero"`
}

// FileSource names a file a provider stores.
type FileSource struct {
	Value    string `json:"value"`
	Provider string `json:"provider,omitzero"`
	MimeType string `json:"mimeType,omitzero"`
}

func (DataSource) SourceType() SourceType { return SourceData }
func (URLSource) SourceType() SourceType  { return SourceURL }
func (FileSource) SourceType() SourceType { return SourceFile }
func (DataSource) source()                {}
func (URLSource) source()                 {}
func (FileSource) source()                {}

func (s DataSource) MarshalJSON() ([]byte, error) {
	type plain DataSource
	return tagged("type", string(SourceData), plain(s))
}

func (s URLSource) MarshalJSON() ([]byte, error) {
	type plain URLSource
	return tagged("type", string(SourceURL), plain(s))
}

func (s FileSource) MarshalJSON() ([]byte, error) {
	type plain FileSource
	return tagged("type", string(SourceFile), plain(s))
}

var sourceKinds = map[string]func([]byte) (Source, error){
	string(SourceData): as(func(s DataSource) Source { return s }),
	string(SourceURL):  as(func(s URLSource) Source { return s }),
	string(SourceFile): as(func(s FileSource) Source { return s }),
}
