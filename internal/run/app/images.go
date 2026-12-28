package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// MaxFileAttachments bounds non-image file attachments per user message,
// independent of domain.MaxImages.
const MaxFileAttachments = 20

// ImageKeys is files' key-access, image-header probe, and file_id sharing
// port: Allowed checks whether owner may name key in a message; ProbeImage
// streams the header of a newly submitted stored image; VerifyFileIDTarget,
// ProbeFileIDImage, and ShareFileIDs verify, probe, and atomically authorize
// logical file_id attachments without runtime type assertions.
type ImageKeys interface {
	Allowed(ctx context.Context, owner kernel.OwnerID, key string) (bool, error)
	ProbeImage(ctx context.Context, owner kernel.OwnerID, key string) (filesapp.ImageProbe, error)
	VerifyFileIDTarget(ctx context.Context, owner kernel.OwnerID, target filesapp.FileShareTarget) error
	ProbeFileIDImage(ctx context.Context, owner kernel.OwnerID, target filesapp.FileShareTarget) (filesapp.ImageProbe, error)
	ShareFileIDs(ctx context.Context, tx store.Tx, owner kernel.OwnerID, targets []filesapp.FileShareTarget) error
}

// ImageModels is model's catalog: a model's capabilities as they are now.
// A run decides on the facts its config froze; the catalog is read only for
// a config that froze none (drivenBy), for images sent on a config frozen
// for an earlier request (checkImageInput), and for the model a send-now
// switches to (SendNow.pureImage).
type ImageModels interface {
	Capabilities(ctx context.Context, owner kernel.OwnerID, id modeldomain.ModelID) (modelapp.Capabilities, error)
}

// factsNow are the facts of model id as models has its entry now; a model
// it cannot show declares nothing.
func factsNow(ctx context.Context, models ImageModels, owner kernel.OwnerID, id modeldomain.ModelID) (agentdomain.ModelFacts, error) {
	c, err := models.Capabilities(ctx, owner, id)
	if errors.Is(err, modelapp.ErrNotFound) {
		return agentdomain.ModelFacts{}, nil
	}
	if err != nil {
		return agentdomain.ModelFacts{}, err
	}
	return agentapp.FactsOf(c), nil
}

// drivenBy is cfg with the facts its run drives with: those its resolution
// froze, else, for a config an older server wrote, its model's as models
// has it now.
func drivenBy(ctx context.Context, models ImageModels, owner kernel.OwnerID, cfg agentdomain.RunConfig) (agentdomain.RunConfig, error) {
	if cfg.ModelFacts.Frozen() {
		return cfg, nil
	}
	f, err := factsNow(ctx, models, owner, modeldomain.ModelID(cfg.Model))
	cfg.ModelFacts = f
	return cfg, err
}

// imagesOf maps m's image parts to the domain's inputs. An image part that
// is neither inline bytes nor a blob reference is ErrUnsupportedContent.
func imagesOf(m *msg.Message) ([]domain.ImageInput, error) {
	if m == nil {
		return nil, nil
	}
	var out []domain.ImageInput
	for _, p := range m.UserInputMultiContent {
		if p.Type != "image_url" { // eino ChatMessagePartTypeImageURL
			continue
		}
		if p.Image == nil {
			return nil, fmt.Errorf("%w: image part without image", ErrUnsupportedContent)
		}
		c := p.Image.MessagePartCommon
		key, hasKey := msg.InputBlobKey(p)
		switch {
		case c.URL != nil:
			return nil, fmt.Errorf("%w: image URL is not a stored object", ErrUnsupportedContent)
		case c.Base64Data != nil && hasKey:
			return nil, fmt.Errorf("%w: image part cannot specify both data and key", ErrUnsupportedContent)
		case c.Base64Data != nil:
			out = append(out, domain.ImageInput{Source: domain.ImageBinary, Data: *c.Base64Data, MIME: c.MIMEType, Quoted: quotes(p)})
		case hasKey:
			out = append(out, domain.ImageInput{Source: domain.ImageKey, Key: key, MIME: c.MIMEType, Quoted: quotes(p)})
		default:
			return nil, fmt.Errorf("%w: image part without data or key", ErrUnsupportedContent)
		}
	}
	return out, nil
}

type imageCheck struct {
	count           int
	fileCount       int
	oversizedPixels error
}

// filesOf extracts stored file attachment keys from m. A file part without a
// stored blob key is ErrUnsupportedContent.
func filesOf(m *msg.Message) ([]string, error) {
	if m == nil {
		return nil, nil
	}
	var out []string
	for _, p := range m.UserInputMultiContent {
		if p.Type != "file_url" && p.File == nil {
			continue
		}
		if p.File == nil {
			return nil, fmt.Errorf("%w: file part without file", ErrUnsupportedContent)
		}
		key, hasKey := msg.InputBlobKey(p)
		if !hasKey || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("%w: file part without stored key", ErrUnsupportedContent)
		}
		if p.File.URL != nil || p.File.Base64Data != nil {
			return nil, fmt.Errorf("%w: file part must reference a stored key", ErrUnsupportedContent)
		}
		out = append(out, strings.TrimSpace(key))
	}
	return out, nil
}

// canPullAttachments reports whether a run configured with cfg can pull
// lossless attachments into an execution environment via cloud_pull.
func (a *Admission) canPullAttachments(cfg agentdomain.RunConfig) bool {
	caps := cfg.ModelFacts.Capabilities()
	return !caps.IsPureImage() && caps.ToolsSupported() && toolsdomain.AgentPullsAttachments(agentapp.SelectionOf(cfg), a.cloudSpaceEnabled)
}

// checkImages applies the admission image and file limits to m, checks each
// stored key's access (using read-only verification for pending file_id shares
// so unaccepted requests never leak shared grants), and probes newly submitted
// (non-quoted) images for format validity and pixel bounds (deduplicated per
// key within the request).
func (a *Admission) checkImages(ctx context.Context, owner kernel.OwnerID, m *msg.Message, shareTargets []filesapp.FileShareTarget) (imageCheck, error) {
	images, err := imagesOf(m)
	if err != nil {
		return imageCheck{}, err
	}
	fileKeys, err := filesOf(m)
	if err != nil {
		return imageCheck{}, err
	}
	if len(images) == 0 && len(fileKeys) == 0 {
		return imageCheck{}, nil
	}
	out := imageCheck{count: len(images), fileCount: len(fileKeys)}
	if len(fileKeys) > MaxFileAttachments {
		return out, fmt.Errorf("%w: too many file attachments: max %d", ErrUnsupportedContent, MaxFileAttachments)
	}
	var keys []string
	if len(images) > 0 {
		keys, err = domain.CheckImages(images)
		if err != nil {
			return out, err
		}
	}
	var pendingByKey map[string]filesapp.FileShareTarget
	if len(shareTargets) > 0 {
		if a.keys == nil {
			return out, fmt.Errorf("%w: file_id verification unavailable", ErrUnsupportedContent)
		}
		pendingByKey = make(map[string]filesapp.FileShareTarget, len(shareTargets))
		for _, t := range shareTargets {
			if t.ObjectID == "" {
				return out, filesdomain.ErrVersionConflict
			}
			pendingByKey[filesdomain.ObjectKey(owner, t.ObjectID)] = t
		}
	}
	// Non-quoted pending file_id images are verified and header-probed in one
	// read snapshot inside ProbeFileIDImage below, avoiding a duplicate DB read.
	probePendingKeys := make(map[string]bool, len(images))
	for _, img := range images {
		if img.Quoted || img.Source != domain.ImageKey {
			continue
		}
		k := strings.TrimSpace(img.Key)
		if _, pending := pendingByKey[k]; pending {
			probePendingKeys[k] = true
		}
	}
	verifiedTargets := make(map[filesapp.FileShareTarget]bool, len(pendingByKey))
	verifyTarget := func(t filesapp.FileShareTarget) error {
		if verifiedTargets[t] {
			return nil
		}
		if err := a.keys.VerifyFileIDTarget(ctx, owner, t); err != nil {
			return MapFileIDErr(err)
		}
		verifiedTargets[t] = true
		return nil
	}
	for _, fk := range fileKeys {
		if !filesdomain.SafeKey(fk) || !filesdomain.OwnsKey(owner, fk) {
			return out, domain.ErrImageKeyForbidden
		}
		if t, pending := pendingByKey[fk]; pending {
			if err := verifyTarget(t); err != nil {
				return out, err
			}
			continue
		}
		ok, err := a.keys.Allowed(ctx, owner, fk)
		if err != nil {
			return out, err
		}
		if !ok {
			return out, domain.ErrImageKeyForbidden
		}
	}
	for _, k := range keys {
		if t, pending := pendingByKey[k]; pending {
			if probePendingKeys[k] {
				continue
			}
			if err := verifyTarget(t); err != nil {
				return out, err
			}
			continue
		}
		ok, err := a.keys.Allowed(ctx, owner, k)
		if err != nil {
			return out, err
		}
		if !ok {
			return out, domain.ErrImageKeyForbidden
		}
	}
	probed := make(map[string]bool, len(keys))
	for _, img := range images {
		if img.Quoted {
			continue
		}
		switch img.Source {
		case domain.ImageKey:
			k := strings.TrimSpace(img.Key)
			if probed[k] {
				continue
			}
			probed[k] = true
			var probeErr error
			if t, pending := pendingByKey[k]; pending {
				_, probeErr = a.keys.ProbeFileIDImage(ctx, owner, t)
			} else {
				_, probeErr = a.keys.ProbeImage(ctx, owner, k)
			}
			if probeErr != nil {
				if a.cloudSpaceEnabled && errors.Is(probeErr, filesdomain.ErrImagePixelsTooLarge) {
					if out.oversizedPixels == nil {
						out.oversizedPixels = mapProbeError(probeErr)
					}
					continue
				}
				return out, mapProbeError(probeErr)
			}
		case domain.ImageBinary:
			raw, _, err := domain.DecodeImage(img.Data, img.MIME)
			if err != nil {
				return out, err
			}
			if _, err := filesapp.ProbeImageBytes(raw); err != nil {
				return out, mapProbeError(err)
			}
		}
	}
	return out, nil
}

func (a *Admission) shareFileIDsInTx(ctx context.Context, tx store.Tx, owner kernel.OwnerID, targets []filesapp.FileShareTarget) error {
	if len(targets) == 0 {
		return nil
	}
	if a.keys == nil {
		return fmt.Errorf("%w: file_id sharing unavailable", ErrUnsupportedContent)
	}
	if err := a.keys.ShareFileIDs(ctx, tx, owner, targets); err != nil {
		return MapFileIDErr(err)
	}
	return nil
}

// MapFileIDErr maps files-domain errors from file_id lookup, verification, and
// sharing onto run admission errors.
func MapFileIDErr(err error) error {
	switch {
	case errors.Is(err, filesdomain.ErrForbiddenKey):
		return domain.ErrImageKeyForbidden
	case errors.Is(err, filesdomain.ErrNotFound), errors.Is(err, filesdomain.ErrObjectDeleted):
		return fmt.Errorf("%w: %v", ErrUnsupportedContent, err)
	default:
		return err
	}
}

func mapProbeError(err error) error {
	switch {
	case errors.Is(err, filesdomain.ErrImagePixelsTooLarge):
		return fmt.Errorf("%w: %w", domain.ErrImagePixelsTooLarge, err)
	case errors.Is(err, filesdomain.ErrImageDecode), errors.Is(err, filesdomain.ErrMediaUnsupported):
		return fmt.Errorf("%w: %w", domain.ErrImageCorrupt, err)
	case errors.Is(err, filesdomain.ErrForbiddenKey):
		return domain.ErrImageKeyForbidden
	case errors.Is(err, filesdomain.ErrNotFound), errors.Is(err, filesdomain.ErrObjectDeleted):
		return fmt.Errorf("%w: %v", ErrUnsupportedContent, err)
	default:
		return err
	}
}

// checked is a config as admission checked it: its run config, with the
// facts its run drives with (drivenBy) when images were checked against
// them; pure when its frozen model makes images only (pureImage); and stale
// when the request reused it and its facts were frozen for an earlier
// request. Facts a config did not freeze are the catalog's now already.
type checked struct {
	cfg   agentdomain.RunConfig
	pure  bool
	stale bool
}

// validateRun checks c before any branch or run is written: agent mode
// needs a model with tools and image_params must suit its image
// capabilities, both as its facts were frozen; imageCount images need a
// model that takes that many (checkImageInput). A config an older server
// wrote froze no facts and is checked as it was before facts were frozen:
// no tool check, and its images against the catalog as it is now, so a
// text turn on it reads nothing. reused is true when the request did not
// resolve c itself but reuses a stored config: the branch's last run's, a
// queued turn's or the active run's. A config that is no run config
// snapshot is the zero one, unless images must be checked against it.
func (a *Admission) validateRun(ctx context.Context, owner kernel.OwnerID, c domain.ConfigSnapshot, imageCount int, reused bool) (checked, error) {
	if len(c.Body) == 0 {
		return checked{}, nil
	}
	cfg, err := agentapp.DecodeRunConfig(c.Body)
	if errors.Is(err, agentapp.ErrInvalidSnapshot) && imageCount == 0 {
		return checked{}, nil
	}
	if err != nil {
		return checked{}, err
	}
	caps := cfg.ModelFacts.Capabilities()
	run := checked{cfg: cfg, pure: caps.IsPureImage(), stale: reused && cfg.ModelFacts.Frozen()}
	if cfg.Mode == agentdomain.ModeAgent && !caps.ToolsSupported() {
		return checked{}, fmt.Errorf("%w: model %s does not support agent mode", domain.ErrModelAgentUnsupported, cfg.ModelName())
	}
	if p := cfg.ImageParams; p != nil {
		if err := modeldomain.ValidateImageParams(*p, caps.Image); err != nil {
			return checked{}, fmt.Errorf("%w: %w", domain.ErrInvalidImageParams, err)
		}
	}
	if imageCount == 0 {
		return run, nil
	}
	if run.cfg, err = drivenBy(ctx, a.models, owner, cfg); err != nil {
		return checked{}, err
	}
	if err := a.checkImageInput(ctx, owner, run, imageCount); err != nil {
		return checked{}, err
	}
	return run, nil
}

// checkImageInput refuses n images to run's model when the facts it drives
// with take no image, or fewer than n. On a stale config the images must
// also suit the model as the catalog has it now, since its owner may have
// changed it after the facts were frozen; a model the catalog no longer
// shows declares nothing, which leaves them to the run.
func (a *Admission) checkImageInput(ctx context.Context, owner kernel.OwnerID, run checked, n int) error {
	if n == 0 {
		return nil
	}
	if err := imagesFit(run.cfg, n); err != nil || !run.stale {
		return err
	}
	now, err := factsNow(ctx, a.models, owner, modeldomain.ModelID(run.cfg.Model))
	if err != nil {
		return err
	}
	run.cfg.ModelFacts = now
	return imagesFit(run.cfg, n)
}

// imagesFit refuses n images to cfg's model when it is a reference-less
// pure-image model (InputImageLimit == 0 && IsPureImage), or when n exceeds
// the model's declared input image cap within the admission cap. Text-only
// conversational models admit up to domain.MaxImages so attachments fold to
// addressable notes (and can still be passed to tools or seen after switching
// models).
func imagesFit(cfg agentdomain.RunConfig, n int) error {
	caps := cfg.ModelFacts.Capabilities()
	limit := caps.InputImageLimit()
	if limit == 0 {
		if caps.IsPureImage() {
			return fmt.Errorf("%w: model %s does not support image input", domain.ErrModelImageUnsupported, cfg.ModelName())
		}
		limit = domain.MaxImages
	}
	limit = min(limit, domain.MaxImages)
	if n > limit {
		return fmt.Errorf("%w: max %d", domain.ErrImageTooMany, limit)
	}
	return nil
}

// pureImage reports whether c's frozen model makes images only. A config
// that is no run config snapshot (DecodeRunConfig's only error) freezes no
// model, and one an older server wrote predates image models in runs:
// neither is.
func pureImage(c domain.ConfigSnapshot) bool {
	cfg, err := agentapp.DecodeRunConfig(c.Body)
	return err == nil && cfg.ModelFacts.Capabilities().IsPureImage()
}

// checkRegenerateAnchor rejects regenerating an image-attached user anchor
// onto a pure-image model that takes no image, or fewer than the anchor
// carries, by the rule images sent on run's config follow. It returns the
// resolved anchor's row No so the admission plan pins the exact validated
// node before forking.
func (a *Admission) checkRegenerateAnchor(ctx context.Context, owner kernel.OwnerID, target domain.AdmitTarget, run checked) (int64, error) {
	if target.Kind != domain.TargetRegenerate || !run.pure || a.stores.Conversation == nil {
		return 0, nil
	}
	anchor, ok, err := a.findRegenerateAnchor(ctx, owner, target)
	if err != nil || !ok {
		return 0, err
	}
	anchorImages := 0
	for _, p := range anchor.Node.Parts {
		if _, isImg := p.(wire.Image); isImg {
			anchorImages++
		}
	}
	if err := a.checkImageInput(ctx, owner, run, anchorImages); err != nil {
		return 0, err
	}
	return anchor.No, nil
}

func isConvMissingOrDenied(err error) bool {
	return errors.Is(err, convdomain.ErrBranchNotFound) ||
		errors.Is(err, convdomain.ErrBranchDeleted) ||
		errors.Is(err, convdomain.ErrTreeNotFound) ||
		errors.Is(err, convdomain.ErrTreeDeleted) ||
		errors.Is(err, convdomain.ErrForbidden)
}

func userAnchorAtOrBefore(rows []convdomain.Row, atNo int64) (convdomain.Row, bool) {
	for i, row := range rows {
		if row.No == atNo {
			for j := i; j >= 0; j-- {
				if rows[j].Node.Role == wire.RoleUser && !wire.IsNotice(rows[j].Node.Display) {
					return rows[j], true
				}
			}
			return row, true
		}
	}
	return convdomain.Row{}, false
}

func (a *Admission) findRegenerateAnchor(ctx context.Context, owner kernel.OwnerID, target domain.AdmitTarget) (convdomain.Row, bool, error) {
	h, err := a.stores.Conversation.BranchRows(ctx, owner, target.Branch)
	if err != nil {
		if isConvMissingOrDenied(err) {
			return convdomain.Row{}, false, nil
		}
		return convdomain.Row{}, false, err
	}
	if target.AtNo != 0 {
		if row, ok := userAnchorAtOrBefore(h.Rows, target.AtNo); ok {
			return row, true, nil
		}
		rows, terr := a.stores.Conversation.BranchTreeRows(ctx, owner, target.Branch)
		if terr != nil {
			if isConvMissingOrDenied(terr) {
				return convdomain.Row{}, false, nil
			}
			return convdomain.Row{}, false, terr
		}
		for _, row := range rows {
			if row.No != target.AtNo {
				continue
			}
			if row.Node.Role == wire.RoleUser && !wire.IsNotice(row.Node.Display) {
				return row, true, nil
			}
			sh, serr := a.stores.Conversation.BranchRows(ctx, owner, row.Branch)
			if serr != nil {
				if isConvMissingOrDenied(serr) {
					return convdomain.Row{}, false, nil
				}
				return convdomain.Row{}, false, serr
			}
			if userRow, ok := userAnchorAtOrBefore(sh.Rows, target.AtNo); ok {
				return userRow, true, nil
			}
			return row, true, nil
		}
		return convdomain.Row{}, false, nil
	}
	for i := len(h.Rows) - 1; i >= 0; i-- {
		row := h.Rows[i]
		if row.Node.Role == wire.RoleUser && !wire.IsNotice(row.Node.Display) {
			return row, true, nil
		}
	}
	return convdomain.Row{}, false, nil
}

// A user message may quote an image already in the conversation by its
// attachment ({node, idx}, msg.InputQuotedRef) instead of sending it again.
// Admission resolves each quote against the history the message joins:
// the branch it is sent to, or a fork's path up to its cut. A new tree and
// a fork from the root have no history, so nothing can be quoted there.
// The quote then names the original picture (convapp.Quote). The resolved
// part carries the original's key and type, as the server read them, so
// every later check (key access, image limits, the model's image input)
// and every write (history, inbox) treats it as the stored image it is. An
// image kept only inline names nothing and cannot be quoted. A quote
// nothing on the path names is ErrUnsupportedContent. Quotes are resolved
// after the target's own checks (place), so a quote never answers for what
// the target refuses, and all of a message's in one read.

// resolveQuotes is m with each quoted image resolved; m itself is never
// changed, and is returned as is when it quotes nothing.
func (a *Admission) resolveQuotes(ctx context.Context, owner kernel.OwnerID, t domain.AdmitTarget, m *msg.Message) (*msg.Message, error) {
	if m == nil || !slices.ContainsFunc(m.UserInputMultiContent, quotes) {
		return m, nil
	}
	if t.Kind != domain.TargetExisting && (t.Kind != domain.TargetFork || t.FromRoot) {
		return nil, fmt.Errorf("%w: a %s message has no history to quote an image from", ErrUnsupportedContent, t.Kind)
	}
	var refs []resourceuri.AttachmentRef
	for _, p := range m.UserInputMultiContent {
		if quotes(p) {
			refs = append(refs, msg.InputQuotedRef(p))
		}
	}
	var found []convapp.Quote
	err := a.stores.Conversation.View(ctx, func(ctx context.Context, r convapp.Reads) error {
		b, at := t.Branch, kernel.NodeID("")
		if t.Kind == domain.TargetFork {
			site, err := siteOf(ctx, r, owner, t.Tree, t)
			if err != nil {
				return err
			}
			b, at = site.Parent, site.At
		}
		var err error
		found, err = convapp.ResolveQuotes(ctx, r, owner, b, at, refs)
		return err
	})
	if errors.Is(err, convapp.ErrImageNotFound) {
		return nil, fmt.Errorf("%w: %w", ErrUnsupportedContent, err)
	}
	if err != nil {
		return nil, err
	}
	parts := slices.Clone(m.UserInputMultiContent)
	for i, p := range parts {
		if quotes(p) {
			parts[i] = quotePart(p, found[0].Image, found[0].Root)
			found = found[1:]
		}
	}
	out := *m
	out.UserInputMultiContent = parts
	return &out, nil
}

func quotes(p msg.MessageInputPart) bool { return !msg.InputQuotedRef(p).IsZero() }

// quotePart is quote part p naming stored image img, which it quotes as
// root. p's own image and Extra are copied, never written.
func quotePart(p msg.MessageInputPart, img wire.Image, root resourceuri.AttachmentRef) msg.MessageInputPart {
	var image msg.MessageInputImage
	if p.Image != nil {
		image = *p.Image
	}
	image.MIMEType = img.Mime
	p.Image = &image
	msg.SetInputBlobKey(&p, img.Key)
	msg.SetInputQuotedRef(&p, root)
	return p
}
