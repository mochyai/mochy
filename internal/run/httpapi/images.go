package httpapi

import (
	"bytes"
	"cmp"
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
// client sent it, which admission hashes; stored has each inline image stored
// through Files.PutImage and each file_id-only part looked up read-only through
// Files.LookupFileID into its underlying blob key and metadata, returning the
// observed (FileID, ObjectID) share targets so Phase 3 sharing executes
// atomically inside Admission / SendNow only after all business checks pass.
// Without any inline image or file_id lookup the two are one message. Every
// inline image is decoded and validated once up front before any blob is
// written, avoiding leaked blobs on invalid payloads and redundant base64 decodes.
func (h *handler) inputMessage(ctx context.Context, owner kernel.OwnerID, m messageJSON, allowFiles bool) (sent, stored *msg.Message, shareTargets []filesapp.FileShareTarget, err error) {
	parts := m.Parts
	switch {
	case len(parts) == 0:
		parts = wire.Parts{wire.Text{Text: m.Content}}
	case m.Content != "":
		return nil, nil, nil, fmt.Errorf("%w: message: give content or parts, not both", errBadRequest)
	}
	parts, inputs, inline, resolveFileIDs, err := checkParts(parts, allowFiles)
	if err != nil {
		return nil, nil, nil, err
	}
	if sent, err = msg.UserInput(parts); err != nil {
		return nil, nil, nil, err
	}
	if resolveFileIDs && (h.files == nil || h.disableCloudSpace) {
		return nil, nil, nil, fmt.Errorf("%w: file_id resolution is unavailable", app.ErrUnsupportedContent)
	}

	// Phase 1: pure read-only file_id lookup so every image enters one admission check
	// with zero DB writes if validation or business admission rejects the request.
	storedParts := parts
	allImageInputs := inputs
	if resolveFileIDs {
		storedParts = slices.Clone(parts)
		allImageInputs = append([]domain.ImageInput(nil), inputs...)
		for i, p := range storedParts {
			switch pt := p.(type) {
			case wire.Image:
				if pt.FileID != "" && pt.Key == "" {
					img, imgIn, target, rerr := h.resolveImageFileID(ctx, owner, pt)
					if rerr != nil {
						return nil, nil, nil, rerr
					}
					storedParts[i] = img
					allImageInputs = append(allImageInputs, imgIn)
					shareTargets = append(shareTargets, target)
				}
			case wire.File:
				if pt.FileID != "" && pt.Key == "" {
					f, target, rerr := h.resolveFileFileID(ctx, owner, pt)
					if rerr != nil {
						return nil, nil, nil, rerr
					}
					storedParts[i] = f
					shareTargets = append(shareTargets, target)
				}
			}
		}
	}

	// Phase 2: single admission check (and single-pass inline decode/probe) before any blob write.
	var decoded []decodedInlineImage
	if inline {
		decoded, err = decodeAndValidateInlineImages(storedParts, allImageInputs)
		if err != nil {
			return nil, nil, nil, err
		}
	} else if _, err := domain.CheckImages(allImageInputs); err != nil {
		return nil, nil, nil, err
	}
	if !inline && !resolveFileIDs {
		return sent, sent, nil, nil
	}

	// Inline base64 images are stored into draft attachments before admission;
	// file_id UseEntry share grants wait for Phase 3 inside Admission / SendNow.
	if inline && h.files != nil {
		if !resolveFileIDs {
			storedParts = slices.Clone(parts)
		}
		for _, img := range decoded {
			storedParts[img.partIdx] = h.storeDecodedImage(ctx, owner, img.data, img.mime)
		}
	}
	stored, err = msg.UserInput(storedParts)
	return sent, stored, shareTargets, err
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

// checkParts checks that parts hold only text, images, and (in agent mode)
// files, enforces the non-image file attachment cap independently of
// domain.MaxImages, and checks that each image names exactly one source
// (stored key, inline data, file_id, or QuotedRef).
func checkParts(parts wire.Parts, allowFiles bool) (checked wire.Parts, inputs []domain.ImageInput, inline, resolveFileIDs bool, err error) {
	checked = slices.Clone(parts)
	fileCount := 0
	for i, p := range checked {
		switch p := p.(type) {
		case wire.Text:
		case wire.Image:
			p.Key = strings.TrimSpace(p.Key)
			p.FileID = strings.TrimSpace(p.FileID)
			checked[i] = p
			if p.FileID != "" && p.Key == "" && p.Data == "" && p.SourceRef.IsZero() && p.QuotedRef.IsZero() {
				resolveFileIDs = true
				continue
			}
			in, err := imageInput(p)
			if err != nil {
				return nil, nil, false, false, err
			}
			inline = inline || in.Source == domain.ImageBinary
			inputs = append(inputs, in)
		case wire.File:
			if !allowFiles {
				return nil, nil, false, false, fmt.Errorf("%w: file attachments require agent mode", app.ErrUnsupportedContent)
			}
			fileCount++
			if fileCount > app.MaxFileAttachments {
				return nil, nil, false, false, fmt.Errorf("%w: too many file attachments: max %d", app.ErrUnsupportedContent, app.MaxFileAttachments)
			}
			p.Key = strings.TrimSpace(p.Key)
			p.Name = strings.TrimSpace(p.Name)
			p.Mime = strings.TrimSpace(p.Mime)
			p.FileID = strings.TrimSpace(p.FileID)
			if p.Key == "" && p.FileID == "" {
				return nil, nil, false, false, fmt.Errorf("%w: file part without key or file_id", app.ErrUnsupportedContent)
			}
			if p.FileID != "" && p.Key == "" {
				resolveFileIDs = true
			}
			checked[i] = p
		default:
			return nil, nil, false, false, fmt.Errorf("%w: only text, image, and file parts", app.ErrUnsupportedContent)
		}
	}
	return checked, inputs, inline, resolveFileIDs, nil
}

// imageInput is image part p for the admission limits.
func imageInput(p wire.Image) (domain.ImageInput, error) {
	switch {
	case !p.SourceRef.IsZero():
		return domain.ImageInput{}, fmt.Errorf("%w: image part cannot name a source", app.ErrUnsupportedContent)
	case !p.QuotedRef.IsZero() && (p.Key != "" || p.Data != "" || p.FileID != ""):
		return domain.ImageInput{}, fmt.Errorf("%w: a quoted image part cannot give a key, file_id, or data", app.ErrUnsupportedContent)
	case !p.QuotedRef.IsZero() && !p.QuotedRef.Valid():
		return domain.ImageInput{}, fmt.Errorf("%w: quoted image %q is not an attachment", app.ErrUnsupportedContent, p.QuotedRef.Format())
	case !p.QuotedRef.IsZero():
		return domain.ImageInput{Source: domain.ImageQuote}, nil
	case p.Key != "" && p.Data != "":
		return domain.ImageInput{}, fmt.Errorf("%w: image part cannot give both key and data", app.ErrUnsupportedContent)
	case p.FileID != "" && p.Data != "":
		return domain.ImageInput{}, fmt.Errorf("%w: image part cannot give both file_id and data", app.ErrUnsupportedContent)
	case p.Data != "":
		return domain.ImageInput{Source: domain.ImageBinary, Data: p.Data, MIME: p.Mime}, nil
	case p.Key != "":
		return domain.ImageInput{Source: domain.ImageKey, Key: p.Key, MIME: p.Mime}, nil
	}
	return domain.ImageInput{}, fmt.Errorf("%w: image part without key, file_id, or data", app.ErrUnsupportedContent)
}

func (h *handler) resolveImageFileID(ctx context.Context, owner kernel.OwnerID, img wire.Image) (wire.Image, domain.ImageInput, filesapp.FileShareTarget, error) {
	ev, blobKey, err := h.files.LookupFileID(ctx, owner, filesdomain.FileID(img.FileID))
	if err != nil {
		return wire.Image{}, domain.ImageInput{}, filesapp.FileShareTarget{}, app.MapFileIDErr(err)
	}
	rawMT := ev.MediaType
	if rawMT == "" {
		rawMT = filesdomain.PreviewFromName(ev.Path.Base()).ContentType
	}
	mt, ok := filesdomain.ImageMediaType(rawMT)
	if !ok {
		return wire.Image{}, domain.ImageInput{}, filesapp.FileShareTarget{}, fmt.Errorf("%w: %q", domain.ErrImageMIME, rawMT)
	}
	out := wire.Image{
		Key:    blobKey,
		FileID: string(ev.FileID),
		Mime:   mt,
		Size:   ev.Size,
	}
	target := filesapp.FileShareTarget{FileID: ev.FileID, ObjectID: ev.ObjectID}
	return out, domain.ImageInput{Source: domain.ImageKey, Key: blobKey, MIME: mt}, target, nil
}

func (h *handler) resolveFileFileID(ctx context.Context, owner kernel.OwnerID, f wire.File) (wire.File, filesapp.FileShareTarget, error) {
	ev, blobKey, err := h.files.LookupFileID(ctx, owner, filesdomain.FileID(f.FileID))
	if err != nil {
		return wire.File{}, filesapp.FileShareTarget{}, app.MapFileIDErr(err)
	}
	out := wire.File{
		Key:    blobKey,
		FileID: string(ev.FileID),
		Name:   cmp.Or(f.Name, ev.Path.Base()),
		Mime:   cmp.Or(ev.MediaType, f.Mime, filesdomain.PreviewFromName(ev.Path.Base()).ContentType),
		Size:   ev.Size,
	}
	target := filesapp.FileShareTarget{FileID: ev.FileID, ObjectID: ev.ObjectID}
	return out, target, nil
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
