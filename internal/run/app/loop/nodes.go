package loop

import (
	"fmt"
	"maps"
	"strings"

	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// InputNodeID is the id of the user node an inbox item becomes, so the
// node names the item it came from.
func InputNodeID(id inboxdomain.ItemID) kernel.NodeID { return wire.InboxNodeID(string(id)) }

// itemOf is the inbox item a delivered input node came from: a user node
// with a ClientID and an InputNodeID.
func itemOf(n wire.Node) (inboxdomain.ItemID, bool) {
	if n.Role != wire.RoleUser || n.ClientID == "" {
		return "", false
	}
	id, ok := strings.CutPrefix(string(n.ID), "in-")
	return inboxdomain.ItemID(id), ok
}

// OwnNode is a run's own message as its user node: text, then an image
// part per image of c (turnParts). It carries no ClientID: it is the
// client's input, not an inbox delivery.
func OwnNode(id kernel.NodeID, run kernel.RunID, text string, c inboxdomain.Content) (wire.Node, error) {
	parts, err := turnParts(text, c)
	return wire.Node{ID: id, Role: wire.RoleUser, Origin: wire.Origin{Run: run}, Parts: parts}, err
}

// ContextNode is a hidden injection of no run: every run of the branch
// leads its requests with it and no client shows it.
func ContextNode(id kernel.NodeID, text string) wire.Node {
	return wire.Node{ID: id, Role: wire.RoleInjection, Parts: textParts(text)}
}

func monitorTaskID(it inboxdomain.Item) (string, bool) {
	if it.Kind() != inboxdomain.TaskNotice {
		return "", false
	}
	if m := it.Content().Notice.Monitor; m != nil && m.CarriesTask() {
		return m.ID, true
	}
	return "", false
}

// HasMonitorTask reports whether items includes any monitor notice carrying a
// task, so callers skip reading branch history when delivering ordinary items.
func HasMonitorTask(items []inboxdomain.Item) bool {
	for _, it := range items {
		if _, ok := monitorTaskID(it); ok {
			return true
		}
	}
	return false
}

// DeliveredNodes are the claimed items as the user nodes the model reads,
// in order: a node's ClientID is the id the client knows its item by, a
// task notification carries its task_notification display, and model is
// the run's model, as the old delivery recorded. monitorAge maps each monitor
// ID with a fresh <monitor-task> in the current Compaction Segment to the
// number of non-superseded nodes elapsed since that full notice (strictly
// less than domain.MonitorFullRefreshNodes). Each emitted item advances the
// distance by 1 so multi-item batches respect the exact refresh threshold
// without mutating earlier committed nodes.
func DeliveredNodes(run kernel.RunID, model string, items []inboxdomain.Item, monitorAge map[string]int) ([]wire.Node, error) {
	var ages map[string]int
	if len(monitorAge) > 0 {
		ages = maps.Clone(monitorAge)
	}
	out := make([]wire.Node, 0, len(items))
	for i, it := range items {
		slim := false
		if id, ok := monitorTaskID(it); ok {
			if age, fresh := ages[id]; fresh && age+i < domain.MonitorFullRefreshNodes {
				slim = true
			} else {
				if ages == nil {
					ages = map[string]int{}
				}
				// Next item at index i+1 sees (-i-1)+(i+1) == 0 nodes elapsed.
				ages[id] = -i - 1
			}
		}
		var text string
		if slim {
			text = it.ModelTextSlim()
		} else {
			text = it.ModelText()
		}
		id := InputNodeID(it.ID())
		if it.Kind() == inboxdomain.TaskNotice && len(it.Content().Attachments) > 0 {
			text = wire.ResolvePendingAttachmentRefs(text, id)
		}
		n, err := OwnNode(id, run, text, it.Content())
		if err != nil {
			return nil, err
		}
		n.ClientID, n.Display = inboxapp.StreamMessageID(it), inboxapp.NoticeDisplay(it)
		n.Origin.Model = model
		out = append(out, n)
	}
	return out, nil
}

func markContinuesRun(nodes []wire.Node) {
	for i := range nodes {
		markContinuesRunNode(&nodes[i])
	}
}

func markContinuesRunNode(n *wire.Node) {
	if n.Role == wire.RoleUser && wire.IsNotice(n.Display) {
		n.ContinuesRun = true
	}
}

// ResultNode is run's result node of call (callID, name): its text, an
// error result when isError.
func ResultNode(id kernel.NodeID, run kernel.RunID, callID, name, text string, isError bool) wire.Node {
	return wire.Node{ID: id, Role: wire.RoleTool, Origin: wire.Origin{Run: run},
		Parts: wire.Parts{wire.ToolResult{CallID: callID, Name: name, Status: statusOf(isError), Content: text}}}
}

func statusOf(isError bool) wire.ToolStatus {
	if isError {
		return wire.ToolError
	}
	return wire.ToolOK
}

// setResult replaces the result of tool node n with f(its result).
func setResult(n *wire.Node, f func(*wire.ToolResult)) {
	r, _ := n.Result()
	f(&r)
	n.Parts[0] = r
}

// textParts is a text as the content of an input node: none when empty.
func textParts(text string) wire.Parts {
	if text == "" {
		return nil
	}
	return wire.Parts{wire.Text{Text: text}}
}

// turnParts is the content of a turn: text, then the images and file
// attachments of c in Content.PartOrder when valid (mixed turns), or all
// images followed by all file attachments otherwise (single-kind or legacy
// rows). Each stored image ("<mime>;<key>") keeps its optional metadata
// (Content.ImageMetas) and the attachment it quotes when it quotes one
// (Content.Quoted). A run's own message and a queued turn delivered later
// both become their node here, so order and quotes are kept the same either
// way.
func turnParts(text string, c inboxdomain.Content) (wire.Parts, error) {
	parts := textParts(text)
	if c.HasValidPartOrder() {
		var imgIdx, fileIdx int
		for _, kind := range c.PartOrder {
			switch kind {
			case inboxdomain.PartImage:
				img, err := turnImagePart(c, imgIdx)
				if err != nil {
					return nil, err
				}
				parts = append(parts, img)
				imgIdx++
			case inboxdomain.PartFile:
				a := c.Attachments[fileIdx]
				parts = append(parts, wire.File{
					Key:      a.Key,
					FileID:   a.FileID,
					Name:     a.Name,
					Mime:     a.Mime,
					Size:     a.Size,
					Internal: a.Internal,
				})
				fileIdx++
			}
		}
		return parts, nil
	}
	for i := range c.Files {
		img, err := turnImagePart(c, i)
		if err != nil {
			return nil, err
		}
		parts = append(parts, img)
	}
	for _, a := range c.Attachments {
		parts = append(parts, wire.File{Key: a.Key, FileID: a.FileID, Name: a.Name, Mime: a.Mime, Size: a.Size, Internal: a.Internal})
	}
	return parts, nil
}

func turnImagePart(c inboxdomain.Content, i int) (wire.Image, error) {
	f := c.Files[i]
	mime, key, data, ok := inboxdomain.ParseFile(f)
	if !ok {
		return wire.Image{}, fmt.Errorf("loop: inbox file %q is not an image", f)
	}
	meta := c.ImageMetaAt(i)
	return wire.Image{
		Key:       key,
		FileID:    meta.FileID,
		Size:      meta.Size,
		Mime:      mime,
		Data:      data,
		QuotedRef: c.Quoted.At(i),
	}, nil
}
