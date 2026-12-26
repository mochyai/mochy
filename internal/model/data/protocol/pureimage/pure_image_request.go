package pureimage

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"mime/multipart"
	"net/textproto"
	"slices"
	"strconv"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

type pendingRef struct {
	b64 string
	url string
}

// extractPureImageInput extracts the verbatim prompt and explicit reference
// images, validating count, per-image size, and total frame budget BEFORE
// decoding base64 payloads into memory.
func extractPureImageInput(cfg app.ModelConfig, mode pureImageMode, input []*schema.Message) (string, []refImage, error) {
	var user *schema.Message
	for i := len(input) - 1; i >= 0; i-- {
		if input[i] != nil && input[i].Role == schema.User {
			user = input[i]
			break
		}
	}
	if user == nil {
		return "", nil, &app.ProtocolError{Class: domain.FailBadRequest, Message: "image generation prompt is empty"}
	}
	var text strings.Builder
	var pending []pendingRef
	if user.Content != "" {
		text.WriteString(user.Content)
	}
	for _, p := range user.UserInputMultiContent {
		switch {
		case p.Type == schema.ChatMessagePartTypeText:
			text.WriteString(p.Text)
		case p.Image != nil:
			pr, err := inspectInputRef(p.Image.MessagePartCommon)
			if err != nil {
				return "", nil, err
			}
			pending = append(pending, pr)
		}
	}
	prompt := text.String()
	if strings.TrimSpace(prompt) == "" {
		return "", nil, &app.ProtocolError{Class: domain.FailBadRequest, Message: "image generation prompt is empty"}
	}
	if len(pending) == 0 {
		return prompt, nil, nil
	}
	if err := preflightPendingRefs(cfg, mode, len(prompt), pending); err != nil {
		return "", nil, err
	}
	refs := make([]refImage, 0, len(pending))
	for _, pr := range pending {
		ref, err := decodePendingRef(pr)
		if err != nil {
			return "", nil, err
		}
		refs = append(refs, ref)
	}
	return prompt, refs, nil
}

func inspectInputRef(p schema.MessagePartCommon) (pendingRef, error) {
	if p.Base64Data != nil && *p.Base64Data != "" {
		return pendingRef{b64: strings.TrimSpace(*p.Base64Data)}, nil
	}
	if p.URL != nil && *p.URL != "" {
		u := *p.URL
		if strings.HasPrefix(u, "data:") {
			_, b64, ok := codec.SplitDataURI(u)
			if !ok || strings.TrimSpace(b64) == "" {
				return pendingRef{}, &app.ProtocolError{Class: domain.FailBadRequest, Message: "invalid data URI reference image"}
			}
			return pendingRef{b64: strings.TrimSpace(b64)}, nil
		}
		return pendingRef{url: u}, nil
	}
	return pendingRef{}, &app.ProtocolError{Class: domain.FailBadRequest, Message: "reference image is empty or could not be loaded"}
}

func preflightPendingRefs(cfg app.ModelConfig, mode pureImageMode, promptLen int, pending []pendingRef) error {
	limit := cfg.Caps.InputImageLimit()
	if limit == 0 {
		return &app.ProtocolError{Class: domain.FailBadRequest, Message: "model does not accept reference images"}
	}
	if len(pending) > limit {
		return &app.ProtocolError{
			Class:   domain.FailBadRequest,
			Message: fmt.Sprintf("too many reference images: got %d, max %d", len(pending), limit),
		}
	}
	maxRefBytes := int64(egress.MaxPublicImageBytes)
	if cfg.Caps.Image != nil && cfg.Caps.Image.MaxInputImageBytes > 0 && int64(cfg.Caps.Image.MaxInputImageBytes) < maxRefBytes {
		maxRefBytes = int64(cfg.Caps.Image.MaxInputImageBytes)
	}
	estimatedTotal := int64(promptLen) + 512
	for _, pr := range pending {
		if pr.b64 == "" {
			if mode == pureModeOpenAI {
				return &app.ProtocolError{Class: domain.FailBadRequest, Message: "multipart image edit requires inline image bytes"}
			}
			estimatedTotal += int64(len(pr.url)) + 16
			continue
		}
		estDecoded := kernel.Base64DecodedLen(pr.b64)
		if estDecoded > maxRefBytes {
			return &app.ProtocolError{
				Class:   domain.FailBadRequest,
				Message: fmt.Sprintf("reference image size exceeds limit %d", maxRefBytes),
			}
		}
		if mode == pureModeOpenRouter {
			estimatedTotal += int64(len(pr.b64)) + 64
		} else {
			estimatedTotal += estDecoded + 256
		}
		if estimatedTotal > codec.MaxImageRequestBytes {
			return &app.ProtocolError{
				Class:   domain.FailBadRequest,
				Message: fmt.Sprintf("protocol: image request exceeds %d MiB frame budget", codec.MaxImageRequestBytes>>20),
			}
		}
	}
	return nil
}

func decodePendingRef(pr pendingRef) (refImage, error) {
	if pr.b64 == "" {
		return refImage{url: pr.url}, nil
	}
	b, err := base64.StdEncoding.DecodeString(pr.b64)
	if err != nil {
		return refImage{}, &app.ProtocolError{Class: domain.FailBadRequest, Message: "invalid base64 reference image"}
	}
	mime := kernel.SniffImage(b)
	if mime == "" {
		return refImage{}, &app.ProtocolError{Class: domain.FailBadRequest, Message: "reference image is not a supported raster image"}
	}
	return refImage{data: b, mime: mime}, nil
}

func (m *pureImageModel) baseURL() string {
	base := strings.TrimRight(strings.TrimSpace(m.cfg.BaseURL), "/")
	if base == "" {
		base = m.defaultURL
	}
	return base
}

func (m *pureImageModel) sendN() int {
	n := m.cfg.ImageParams.N
	if n <= 0 {
		return 0
	}
	if m.cfg.Caps.Image != nil && m.cfg.Caps.Image.MaxN <= 1 {
		return 0
	}
	return n
}

func (m *pureImageModel) wantWebP() bool {
	if m.cfg.ImageParams.Background == "transparent" {
		return false
	}
	if m.cfg.Caps.Image != nil && m.cfg.Caps.Image.OmitOutputFormat {
		return false
	}
	return true
}

func (m *pureImageModel) buildRequest(prompt string, refs []refImage) (endpoint, contentType string, body []byte, err error) {
	if m.mode == pureModeOpenRouter {
		return m.buildOpenRouterRequest(prompt, refs)
	}
	if len(refs) > 0 {
		return m.buildOpenAIEditsMultipart(prompt, refs)
	}
	return m.buildOpenAIGenerationsJSON(prompt)
}

func (m *pureImageModel) buildOpenAIGenerationsJSON(prompt string) (string, string, []byte, error) {
	payload := map[string]any{}
	// Apply channel-level dialect defaults first; user-confirmed fields override below.
	for k, v := range m.cfg.Params {
		if k == "response_format" {
			continue
		}
		payload[k] = v
	}
	payload["model"] = m.cfg.Upstream
	payload["prompt"] = prompt
	if sz := domain.ResolveWireSize(m.cfg.ImageParams, m.cfg.Caps.Image); sz != "" {
		// Explicit user aspect_ratio/resolution takes precedence over channel defaults
		// and never sends aspect_ratio/area alongside size.
		delete(payload, "aspect_ratio")
		delete(payload, "area")
		payload["size"] = sz
	} else {
		if _, hasAR := payload["aspect_ratio"]; hasAR {
			delete(payload, "size")
		}
		if _, hasArea := payload["area"]; hasArea {
			delete(payload, "size")
		}
	}
	if q := m.cfg.ImageParams.Quality; q != "" {
		payload["quality"] = q
	}
	if bg := m.cfg.ImageParams.Background; bg != "" {
		payload["background"] = bg
	}
	if n := m.sendN(); n > 0 {
		payload["n"] = n
	}
	if _, hasFormat := payload["output_format"]; !hasFormat && m.wantWebP() {
		payload["output_format"] = "webp"
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, err
	}
	return m.baseURL() + "/images/generations", "application/json", b, nil
}

func (m *pureImageModel) buildOpenAIEditsMultipart(prompt string, refs []refImage) (string, string, []byte, error) {
	fields := map[string]string{}
	// Apply channel-level dialect defaults first; user-confirmed fields override below
	// so no multipart key is ever duplicated or hijacked.
	for k, v := range m.cfg.Params {
		if k == "response_format" || k == "image" || k == "image[]" {
			continue
		}
		fields[k] = fmt.Sprint(v)
	}
	fields["model"] = m.cfg.Upstream
	fields["prompt"] = prompt
	if sz := domain.ResolveWireSize(m.cfg.ImageParams, m.cfg.Caps.Image); sz != "" {
		delete(fields, "aspect_ratio")
		delete(fields, "area")
		fields["size"] = sz
	} else {
		if fields["aspect_ratio"] != "" || fields["area"] != "" {
			delete(fields, "size")
		}
	}
	if q := m.cfg.ImageParams.Quality; q != "" {
		fields["quality"] = q
	}
	if bg := m.cfg.ImageParams.Background; bg != "" {
		fields["background"] = bg
	}
	if n := m.sendN(); n > 0 {
		fields["n"] = strconv.Itoa(n)
	}
	if fields["output_format"] == "" && m.wantWebP() {
		fields["output_format"] = "webp"
	}

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		if fields[k] == "" {
			continue
		}
		if err := w.WriteField(k, fields[k]); err != nil {
			return "", "", nil, err
		}
	}
	fieldName := "image"
	if len(refs) > 1 {
		fieldName = "image[]"
	}
	for i, ref := range refs {
		if len(ref.data) == 0 {
			return "", "", nil, &app.ProtocolError{Class: domain.FailBadRequest, Message: "multipart image edit requires inline image bytes"}
		}
		hdr := textproto.MIMEHeader{}
		hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="image-%d%s"`, fieldName, i, extForMIME(ref.mime)))
		hdr.Set("Content-Type", ref.mime)
		part, err := w.CreatePart(hdr)
		if err != nil {
			return "", "", nil, err
		}
		if _, err := part.Write(ref.data); err != nil {
			return "", "", nil, err
		}
	}
	if err := w.Close(); err != nil {
		return "", "", nil, err
	}
	return m.baseURL() + "/images/edits", w.FormDataContentType(), buf.Bytes(), nil
}

func (m *pureImageModel) buildOpenRouterRequest(prompt string, refs []refImage) (string, string, []byte, error) {
	payload := map[string]any{}
	for k, v := range m.cfg.Params {
		if k == "response_format" {
			continue
		}
		payload[k] = v
	}
	payload["model"] = m.cfg.Upstream
	payload["prompt"] = prompt
	if ar := m.cfg.ImageParams.AspectRatio; ar != "" {
		payload["aspect_ratio"] = ar
	}
	if res := m.cfg.ImageParams.Resolution; res != "" {
		payload["resolution"] = res
	}
	if q := m.cfg.ImageParams.Quality; q != "" {
		payload["quality"] = q
	}
	if bg := m.cfg.ImageParams.Background; bg != "" {
		payload["background"] = bg
	}
	if n := m.sendN(); n > 0 {
		payload["n"] = n
	}
	if len(refs) > 0 {
		inRefs := make([]string, 0, len(refs))
		for _, r := range refs {
			if len(r.data) > 0 {
				inRefs = append(inRefs, "data:"+r.mime+";base64,"+base64.StdEncoding.EncodeToString(r.data))
			} else if r.url != "" {
				inRefs = append(inRefs, r.url)
			}
		}
		if len(inRefs) > 0 {
			payload["input_references"] = inRefs
		}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, err
	}
	return m.baseURL() + "/images", "application/json", b, nil
}
