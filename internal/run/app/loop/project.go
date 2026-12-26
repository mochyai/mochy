package loop

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/blob"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

func (a *attempt) isPureImage() bool {
	return a.spec.Config.Caps.IsPureImage()
}

func (a *attempt) outputsImage() bool {
	return a.spec.Config.Caps.OutputsImage()
}

func (a *attempt) acceptsImage() bool {
	return a.spec.Config.Caps.AcceptsImage()
}

// hasAttachmentRead reports whether the model can look at a history image
// itself: it sees images and Read takes attachment:/ references.
func (a *attempt) hasAttachmentRead() bool {
	_, ok := a.activeTraits[toolsdomain.ToolRead]
	return a.acceptsImage() && ok
}

// hasCloudPull reports whether cloud_pull or unified Copy is active in this run's tool set.
func (a *attempt) hasCloudPull() bool {
	if _, ok := a.activeTraits[toolsdomain.ToolCloudPull]; ok {
		return true
	}
	_, ok := a.activeTraits["Copy"]
	return ok
}

// projectionMode returns the Stage 1 image projection strategy for this run.
// Caller holds mu (or owns a alone).
func (a *attempt) projectionMode() domain.ImageProjectionMode {
	switch {
	case a.isPureImage():
		return domain.ProjectPureImage
	case !a.acceptsImage():
		return domain.ProjectTextOnly
	case a.hasAttachmentRead():
		return domain.ProjectAgentLazyRead
	default:
		return domain.ProjectVisionChat
	}
}

// warmImageSizes checks attachment revocation across all modes and caches size,
// availability and link support for the stored attachment keys the plan's
// projection covers in Vision Chat and Agent Lazy Read modes, outside a.mu.
func (a *attempt) warmImageSizes(ctx context.Context, plan *domain.CompiledPlan) {
	if a.d.p.Attachments == nil || plan == nil {
		return
	}
	refs := a.d.p.Attachments.Refs()
	type refCheck struct {
		refURI string
		refID  string
		fileID filesdomain.FileID
		key    string
	}
	a.mu.Lock()
	mode := a.projectionMode()
	wantStat := mode == domain.ProjectVisionChat || mode == domain.ProjectAgentLazyRead
	var checks []refCheck
	var keys []string
	seen := make(map[string]bool)
	for _, s := range plan.ProjectionBody() {
		if s.Kind != domain.ShowNode {
			continue
		}
		entry := a.entries[s.Index]
		n, ok := entry.Entry.(wire.Node)
		if !ok {
			continue
		}
		attach := wire.AttachmentIndices(n.Parts)
		for pIdx, p := range n.Parts {
			var key, fileID string
			var isImage bool
			var fileSize int64
			switch v := p.(type) {
			case wire.Image:
				key, fileID, isImage = v.Key, v.FileID, true
			case wire.File:
				key, fileID, fileSize = v.Key, v.FileID, v.Size
			default:
				continue
			}
			if key == "" {
				continue
			}
			if refs != nil {
				refURI := ""
				if n.ID != "" {
					refURI = resourceuri.FormatAttachment(n.ID, attach[pIdx])
				}
				refID := ""
				if entry.Ref.Branch != "" && n.ID != "" {
					refID = filesdomain.FormatConvRefID(entry.Ref.Branch, n.ID, attach[pIdx])
				}
				checks = append(checks, refCheck{refURI: refURI, refID: refID, fileID: filesdomain.FileID(fileID), key: key})
			}
			if !wantStat || seen[key] {
				continue
			}
			if !isImage && fileSize > 0 {
				continue
			}
			if _, cached := a.imageSizes[key]; cached || a.missingImages[key] {
				continue
			}
			seen[key] = true
			keys = append(keys, key)
		}
	}
	a.mu.Unlock()

	var deleted map[string]bool
	if refs != nil && len(checks) > 0 {
		for _, ch := range checks {
			if err := refs.CheckRefLive(ctx, a.spec.Owner, ch.refID, ch.fileID, ch.key); errors.Is(err, filesdomain.ErrObjectDeleted) {
				if deleted == nil {
					deleted = make(map[string]bool)
				}
				if ch.refURI != "" {
					deleted[ch.refURI] = true
				}
				if ch.fileID != "" {
					deleted[string(ch.fileID)] = true
				}
				if ch.refURI == "" && ch.fileID == "" {
					deleted[ch.key] = true
				}
			}
		}
		a.mu.Lock()
		a.deletedAttachments = deleted
		a.mu.Unlock()
	}

	if !wantStat || len(keys) == 0 {
		return
	}
	sizes := make(map[string]int64, len(keys))
	var missing map[string]bool
	var inlineOnly []string
	for _, key := range keys {
		if deleted[key] {
			continue
		}
		meta, err := a.d.p.Attachments.Stat(ctx, a.spec.Owner, key)
		if err != nil {
			if errors.Is(err, filesdomain.ErrNotFound) || errors.Is(err, filesdomain.ErrForbiddenKey) || errors.Is(err, blob.ErrNotFound) {
				if missing == nil {
					missing = make(map[string]bool)
				}
				missing[key] = true
			}
			a.d.log.WarnContext(ctx, "loop: stat image size failed; skipping size budget for key",
				"run", a.spec.Run, "key", key, "err", err)
			continue
		}
		sizes[key] = meta.Size
		if meta.ModelInlineOnly {
			inlineOnly = append(inlineOnly, key)
		}
	}
	if len(sizes) == 0 && len(missing) == 0 {
		return
	}
	a.mu.Lock()
	if a.imageSizes == nil {
		a.imageSizes = make(map[string]int64, len(sizes))
	}
	for k, sz := range sizes {
		a.imageSizes[k] = sz
	}
	for _, key := range inlineOnly {
		if a.inlineOnlyImages == nil {
			a.inlineOnlyImages = make(map[string]bool, len(inlineOnly))
		}
		a.inlineOnlyImages[key] = true
	}
	if len(missing) > 0 {
		if a.missingImages == nil {
			a.missingImages = make(map[string]bool, len(missing))
		}
		for k := range missing {
			a.missingImages[k] = true
		}
	}
	a.mu.Unlock()
}

// renderProjected materializes Stage 1 projected Body entries into eino
// messages. Unmodified entries at or after headerCut reuse cached decoded
// messages verbatim so provider Extras remain intact; a rewritten one drops
// part-bound Extras, and an entry strictly before headerCut (the latest epoch
// or header-changing delta) drops header-bound Extras so stale prefix-bound
// signatures are never replayed. Caller holds mu.
func (a *attempt) renderProjected(entries []domain.ProjectedEntry, headerCut int) []*schema.Message {
	out := make([]*schema.Message, 0, len(entries))
	for _, e := range entries {
		dropHeader := headerCut >= 0 && e.Shown.Index < headerCut
		var m *schema.Message
		var node wire.Node
		hasNode := false
		if !e.Modified {
			if e.Shown.Kind == domain.ShowNode {
				node, hasNode = a.entries[e.Shown.Index].Entry.(wire.Node)
			}
			if dropHeader && hasNode && a.d.registry.HasHeaderBound(node.Extras) {
				n := node
				n.Extras = a.d.registry.DropHeaderBound(n.Extras)
				if converted, err := msg.FromWire(a.d.registry, n); err == nil {
					m = converted.Msg
				} else {
					a.d.log.Warn("loop: header-unbound node conversion failed; falling back to original",
						"run", a.spec.Run, "node", n.ID, "err", err)
				}
			}
			if m == nil {
				m = a.renderOne(e.Shown)
			}
		} else {
			node, hasNode = e.Node, true
			e.Node.Extras = a.d.registry.DropPartBound(e.Node.Extras)
			if dropHeader {
				e.Node.Extras = a.d.registry.DropHeaderBound(e.Node.Extras)
			}
			converted, err := msg.FromWire(a.d.registry, e.Node)
			if err != nil {
				a.d.log.Warn("loop: projected node conversion failed; falling back to original",
					"run", a.spec.Run, "node", e.Node.ID, "err", err)
				m = a.renderOne(e.Shown)
			} else {
				m = converted.Msg
			}
		}
		if hasNode && wire.IsNotice(node.Display) {
			m = msg.MarkInputNotice(m)
		}
		out = append(out, m)
	}
	return out
}

func (a *attempt) renderOne(s domain.Shown) *schema.Message {
	m := a.entryMessages[s.Index]
	switch s.Kind {
	case domain.ShowText:
		return &schema.Message{Role: schema.Assistant, Content: m.Content, Name: m.Name}
	case domain.ShowAborted:
		c := m.ToolCalls[s.Call]
		return schema.ToolMessage(domain.TextAborted, c.ID, schema.WithToolName(c.Function.Name))
	default:
		return m
	}
}

// replyImageGen is the image_gen display of an assistant reply: the image
// model's, and the history images its request left out for size.
type replyImageGen struct {
	runevent.ImageGen
	RequestedCount int  `json:"requested_count,omitempty"`
	OversizedCount int  `json:"oversized_count,omitempty"`
	PureImage      bool `json:"pure_image,omitempty"`
}

// assistantDisplay builds Node.Display metadata for direct image generation
// replies and for a reply whose request left history images out as too
// large to inline (their count; the client words it). Caller holds mu.
func (a *attempt) assistantDisplay(m *schema.Message) json.RawMessage {
	meta := modelapp.ImageReplyOf(m)
	if !a.outputsImage() && meta.GeneratedImages == 0 && a.oversized == 0 {
		return nil
	}
	disp := replyImageGen{OversizedCount: a.oversized}
	if a.outputsImage() || meta.GeneratedImages > 0 {
		disp.ImageGen = runevent.ImageGen{Model: a.spec.Config.ModelKey, ModelName: a.spec.Config.ModelName,
			Prompt: a.lastUserPromptLocked(), Params: a.spec.Config.ImageParams, RevisedPrompt: meta.RevisedPrompt}
		disp.PureImage = a.isPureImage()
		delivered := countOutputImages(m)
		if delivered == 0 {
			delivered = meta.GeneratedImages
		}
		if a.spec.Config.ImageParams.N > 1 && delivered > 0 && delivered < a.spec.Config.ImageParams.N {
			disp.RequestedCount = a.spec.Config.ImageParams.N
		}
	}
	raw, err := json.Marshal(map[string]replyImageGen{"image_gen": disp})
	if err != nil {
		a.d.log.Warn("loop: encode assistant image_gen display", "run", a.spec.Run, "err", err)
		return nil
	}
	return raw
}

func countOutputImages(m *schema.Message) int {
	if m == nil {
		return 0
	}
	n := 0
	for _, p := range m.AssistantGenMultiContent {
		if p.Image != nil {
			n++
		}
	}
	return n
}

func (a *attempt) lastUserPromptLocked() string {
	for i := len(a.entries) - 1; i >= 0; i-- {
		n, ok := a.entries[i].Entry.(wire.Node)
		if !ok || n.Role != wire.RoleUser || wire.IsNotice(n.Display) {
			continue
		}
		var b strings.Builder
		for _, p := range n.Parts {
			if t, ok := p.(wire.Text); ok && t.Text != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(t.Text)
			}
		}
		return strings.TrimSpace(b.String())
	}
	return ""
}

// Keep replayed calls and results paired with the declared tool without
// changing stored history or the cached messages used by subsequent rounds.
func projectPlanNames(messages []*schema.Message) {
	for i, m := range messages {
		if m.ToolName == toolsdomain.LegacyPlanTool {
			renamed := *m
			renamed.ToolName = toolsdomain.ToolUpdatePlan
			messages[i] = &renamed
			continue
		}
		for j, c := range m.ToolCalls {
			if c.Function.Name != toolsdomain.LegacyPlanTool {
				continue
			}
			if messages[i] == m {
				renamed := *m
				renamed.ToolCalls = slices.Clone(m.ToolCalls)
				messages[i] = &renamed
			}
			messages[i].ToolCalls[j].Function.Name = toolsdomain.ToolUpdatePlan
		}
	}
}
