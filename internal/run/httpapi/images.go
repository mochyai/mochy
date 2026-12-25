package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/tool"
)

type decodedInlineImage struct {
	partIdx int
	data    []byte
	mime    string
}

// inputMessage is m as admission takes it. sent is the user message as the
// client sent it, which admission hashes; stored has each inline image
// stored through Files.PutImage and named by its key, or, when the store
// fails, its normalized base64 kept inline. Without an inline image to
// store the two are one message. Every inline image is decoded and validated
// once up front before any blob is written, avoiding leaked blobs on invalid
// payloads and redundant base64 decodes.
func (h *handler) inputMessage(ctx context.Context, owner kernel.OwnerID, m messageJSON, allowFiles bool) (sent, stored *msg.Message, err error) {
	parts := m.Parts
	switch {
	case len(parts) == 0:
		parts = wire.Parts{wire.Text{Text: m.Content}}
	case m.Content != "":
		return nil, nil, fmt.Errorf("%w: message: give content or parts, not both", errBadRequest)
	}
	parts, inputs, inline, err := checkParts(parts, allowFiles)
	if err != nil {
		return nil, nil, err
	}
	var decoded []decodedInlineImage
	if inline {
		decoded, err = decodeAndValidateInlineImages(parts, inputs)
		if err != nil {
			return nil, nil, err
		}
	} else if _, err := domain.CheckImages(inputs); err != nil {
		return nil, nil, err
	}
	if sent, err = msg.UserInput(parts); err != nil || !inline || h.files == nil {
		return sent, sent, err
	}
	storedParts := slices.Clone(parts)
	for _, img := range decoded {
		storedParts[img.partIdx] = h.storeDecodedImage(ctx, owner, img.data, img.mime)
	}
	stored, err = msg.UserInput(storedParts)
	return sent, stored, err
}

// decodeAndValidateInlineImages enforces admission image limits (count, per-image
// bytes, total bytes, MIME) and probes every inline image payload in a single
// base64 decode pass before any blob write occurs.
func decodeAndValidateInlineImages(parts wire.Parts, inputs []domain.ImageInput) ([]decodedInlineImage, error) {
	if len(inputs) > domain.MaxImages {
		return nil, fmt.Errorf("%w: max %d", domain.ErrImageTooMany, domain.MaxImages)
	}
	// Validate non-binary image parts (keys, quotes) via CheckImages semantics.
	var nonBinary []domain.ImageInput
	for _, in := range inputs {
		if in.Source != domain.ImageBinary {
			nonBinary = append(nonBinary, in)
		}
	}
	if _, err := domain.CheckImages(nonBinary); err != nil {
		return nil, err
	}
	var out []decodedInlineImage
	total := 0
	for i, p := range parts {
		img, ok := p.(wire.Image)
		if !ok || img.Data == "" {
			continue
		}
		data, mime, err := domain.DecodeImage(img.Data, img.Mime)
		if err != nil {
			return nil, err
		}
		if len(data) > domain.MaxImageBytes {
			return nil, fmt.Errorf("%w: max %d bytes", domain.ErrImageTooLarge, domain.MaxImageBytes)
		}
		if total += len(data); total > domain.MaxImageTotalBytes {
			return nil, fmt.Errorf("%w: max %d bytes", domain.ErrImageTotalTooLarge, domain.MaxImageTotalBytes)
		}
		if _, err := filesapp.ProbeImageBytes(data); err != nil {
			switch {
			case errors.Is(err, filesdomain.ErrImagePixelsTooLarge):
				return nil, fmt.Errorf("%w: %w", domain.ErrImagePixelsTooLarge, err)
			case errors.Is(err, filesdomain.ErrImageDecode), errors.Is(err, filesdomain.ErrMediaUnsupported):
				return nil, fmt.Errorf("%w: %w", domain.ErrImageCorrupt, err)
			default:
				return nil, err
			}
		}
		out = append(out, decodedInlineImage{partIdx: i, data: data, mime: mime})
	}
	return out, nil
}

// checkParts checks that parts hold only text and images, each image naming
// exactly one of a stored key, inline data and an attachment it quotes
// (QuotedRef). A quote's key and type are the server's to fill in from what
// it quotes, and SourceRef is the server's alone (a copy a tool made). It
// returns parts with each key trimmed, the key admission checks access to
// and so the one history keeps, the images for the admission limits, and
// whether any is inline.
func checkParts(parts wire.Parts, allowFiles bool) (checked wire.Parts, inputs []domain.ImageInput, inline bool, err error) {
	checked = slices.Clone(parts)
	for i, p := range checked {
		switch p := p.(type) {
		case wire.Text:
		case wire.Image:
			p.Key = strings.TrimSpace(p.Key)
			p.FileID = strings.TrimSpace(p.FileID)
			checked[i] = p
			in, err := imageInput(p)
			if err != nil {
				return nil, nil, false, err
			}
			inline = inline || in.Source == domain.ImageBinary
			inputs = append(inputs, in)
		case wire.File:
			if !allowFiles {
				return nil, nil, false, fmt.Errorf("%w: file attachments require agent mode", app.ErrUnsupportedContent)
			}
			p.Key = strings.TrimSpace(p.Key)
			p.Name = strings.TrimSpace(p.Name)
			p.Mime = strings.TrimSpace(p.Mime)
			p.FileID = strings.TrimSpace(p.FileID)
			if p.Key == "" {
				return nil, nil, false, fmt.Errorf("%w: file part without key", app.ErrUnsupportedContent)
			}
			checked[i] = p
		default:
			return nil, nil, false, fmt.Errorf("%w: only text, image, and file parts", app.ErrUnsupportedContent)
		}
	}
	return checked, inputs, inline, nil
}

// imageInput is image part p for the admission limits.
func imageInput(p wire.Image) (domain.ImageInput, error) {
	switch {
	case !p.SourceRef.IsZero():
		return domain.ImageInput{}, fmt.Errorf("%w: image part cannot name a source", app.ErrUnsupportedContent)
	case !p.QuotedRef.IsZero() && (p.Key != "" || p.Data != ""):
		return domain.ImageInput{}, fmt.Errorf("%w: a quoted image part cannot give a key or data", app.ErrUnsupportedContent)
	case !p.QuotedRef.IsZero() && !p.QuotedRef.Valid():
		return domain.ImageInput{}, fmt.Errorf("%w: quoted image %q is not an attachment", app.ErrUnsupportedContent, p.QuotedRef.Format())
	case !p.QuotedRef.IsZero():
		return domain.ImageInput{Source: domain.ImageQuote}, nil
	case p.Key != "" && p.Data != "":
		return domain.ImageInput{}, fmt.Errorf("%w: image part cannot give both key and data", app.ErrUnsupportedContent)
	case p.Data != "":
		return domain.ImageInput{Source: domain.ImageBinary, Data: p.Data, MIME: p.Mime}, nil
	case p.Key != "":
		return domain.ImageInput{Source: domain.ImageKey, Key: p.Key, MIME: p.Mime}, nil
	}
	return domain.ImageInput{}, fmt.Errorf("%w: image part without key or data", app.ErrUnsupportedContent)
}

// storeDecodedImage writes an already-decoded and validated inline image to
// Files.PutImage; when the store fails, its normalized base64 stays inline.
func (h *handler) storeDecodedImage(ctx context.Context, owner kernel.OwnerID, data []byte, mime string) wire.Image {
	key, err := h.files.PutImage(ctx, owner, mime, bytes.NewReader(data))
	if err != nil {
		h.log.WarnContext(ctx, "run/httpapi: image store failed, keeping base64", "err", err)
		return wire.Image{Mime: mime, Data: base64.StdEncoding.EncodeToString(data)}
	}
	return wire.Image{Key: key, Mime: mime}
}

// prepareAgent clones sel and normalizes its model references (key/name -> ID)
// and tool groups (dropping unoffered legacy aliases) while preserving the
// distinction between omitted (nil, inherit) and explicit empty (&[] / &"", clear).
func (h *handler) prepareAgent(ctx context.Context, owner kernel.OwnerID, sel *app.AgentSelection) (*app.AgentSelection, error) {
	if sel == nil {
		return nil, nil
	}
	cp := *sel
	if sel.Tools != nil {
		tools := append([]string{}, *sel.Tools...)
		if h.tools != nil && len(tools) > 0 {
			tools = filterRunGroups(h.tools.Groups(), tools)
		}
		cp.Tools = &tools
	}
	if sel.Skills != nil {
		skills := append([]string{}, *sel.Skills...)
		cp.Skills = &skills
	}
	if sel.ImageModel != nil {
		im := *sel.ImageModel
		cp.ImageModel = &im
	}
	if sel.Inline != nil {
		in := *sel.Inline
		in.Tools = append([]string(nil), sel.Inline.Tools...)
		in.Skills = append([]string(nil), sel.Inline.Skills...)
		if h.tools != nil && len(in.Tools) > 0 {
			in.Tools = filterRunGroups(h.tools.Groups(), in.Tools)
		}
		cp.Inline = &in
	}
	needCatalog := cp.Model != "" || (cp.ImageModel != nil && *cp.ImageModel != "") || (cp.Inline != nil && cp.Inline.ImageModel != "")
	if needCatalog && h.models != nil {
		entries, err := h.models.List(ctx, owner)
		if err != nil {
			return nil, err
		}
		if cp.Model != "" {
			if m := modelapp.FindModel(entries, cp.Model); m != nil {
				cp.Model = string(m.ID)
			}
		}
		if cp.ImageModel != nil && *cp.ImageModel != "" {
			if m := modelapp.FindModel(entries, *cp.ImageModel); m != nil {
				im := string(m.ID)
				cp.ImageModel = &im
			}
		}
		if cp.Inline != nil && cp.Inline.ImageModel != "" {
			if m := modelapp.FindModel(entries, cp.Inline.ImageModel); m != nil {
				cp.Inline.ImageModel = string(m.ID)
			}
		}
	}
	return &cp, nil
}

// filterRunGroups drops unoffered alias group names and deduplicates tools.
func filterRunGroups(offered, tools []string) []string {
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		if _, alias := tool.GroupAliases[t]; alias {
			hasAny := slices.ContainsFunc(tool.ExpandGroups([]string{t}), func(g string) bool {
				return slices.Contains(offered, g)
			})
			if !hasAny {
				continue
			}
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// trimmedMachine trims an optional mount field; nil keeps the branch mount,
// "" unmounts.
func trimmedMachine(s *string) *kernel.MachineID {
	if s == nil {
		return nil
	}
	m := kernel.MachineID(strings.TrimSpace(*s))
	return &m
}
