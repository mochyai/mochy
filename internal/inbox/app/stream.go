package app

import (
	"encoding/json"
	"slices"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/runevent"
)

// StreamEntry is item it as the stream's inbox_delivered value and
// inbox_withdrawn element; the delivered message carries the id the input
// node's ClientID holds.
func StreamEntry(it domain.Item) runevent.InboxEntry {
	return StreamEntryContinues(it, false)
}

// StreamEntryContinues is StreamEntry with the legacy continuation marker.
func StreamEntryContinues(it domain.Item, continues bool) runevent.InboxEntry {
	kind := runevent.InboxUserMessage
	if it.Kind() == domain.TaskNotice {
		kind = runevent.InboxTaskNotification
	}
	id := StreamMessageID(it)
	c := it.Content()
	extra := map[string]any{}
	if display := NoticeDisplay(it); len(display) != 0 {
		extra["_display"] = display
	}
	if continues {
		extra["_continues_run"] = true
	}
	m, _ := json.Marshal(struct {
		ID      string         `json:"id"`
		Role    string         `json:"role"`
		Content string         `json:"content"`
		Extra   map[string]any `json:"extra,omitempty"`
	}{id, "user", resolvedNoticeText(it), extra}) // strings and valid json.RawMessage only; always marshals
	var attachments []runevent.InboxAttachment
	var partOrder []string
	if it.Kind() == domain.Turn {
		attachments = streamAttachments(c.Attachments)
		if len(c.Files) > 0 && len(attachments) > 0 && len(attachments) == len(c.Attachments) && c.HasValidPartOrder() {
			partOrder = make([]string, len(c.PartOrder))
			for i, k := range c.PartOrder {
				partOrder[i] = string(k)
			}
		}
	}
	return runevent.InboxEntry{
		Item:        string(it.ID()),
		Seq:         int64(it.Seq()),
		Kind:        kind,
		Key:         string(it.Key()),
		MessageID:   id,
		Message:     m,
		Files:       slices.Clone(c.Files),
		Attachments: attachments,
		PartOrder:   partOrder,
		Quoted:      slices.Clone(c.Quoted),
	}
}

func streamAttachments(atts []domain.Attachment) []runevent.InboxAttachment {
	var out []runevent.InboxAttachment
	for _, a := range atts {
		if a.Internal {
			continue
		}
		out = append(out, runevent.InboxAttachment{
			Key:      a.Key,
			FileID:   a.FileID,
			Name:     a.Name,
			MIMEType: a.Mime,
			Size:     a.Size,
		})
	}
	return out
}

// StreamMessageID is the client's id of a delivered item, the ClientID of
// the node delivering it.
func StreamMessageID(it domain.Item) string { return wire.InboxClientID(int64(it.Seq())) }

// NoticeDisplay identifies a peer message, task notification or monitor
// notice in the client.
func NoticeDisplay(it domain.Item) json.RawMessage {
	if p := it.Content().Peer; p != nil {
		b, _ := json.Marshal(map[string]any{"session_message": map[string]any{"from_session_id": p.Session, "from_run_id": p.Run, "item_id": it.ID(), "sent_at": it.QueuedAt(), "message": it.Content().Text}}) // strings and time only; always marshals
		return b
	}
	if it.Kind() != domain.TaskNotice {
		return nil
	}
	n := it.Content().Notice
	if m := n.Monitor; m != nil {
		return monitorDisplay(*m)
	}
	if n.TaskID == "" {
		// Items written before the typed task id was added keep the compact
		// marker; new background notices always carry TaskID.
		b, _ := json.Marshal(struct {
			SystemReminder bool   `json:"system_reminder"`
			Source         string `json:"source"`
			Status         string `json:"status"`
		}{true, n.Source, n.Status}) // fixed primitive struct; always marshals
		return b
	}
	if n.Tail != "" {
		b, _ := json.Marshal(map[string]any{"system_reminder": map[string]any{
			"type": "background_task_input", "task_id": n.TaskID, "tail": n.Tail,
		}}) // string map; always marshals
		return b
	}
	display := map[string]any{
		"type": "background_task", "task_id": n.TaskID, "status": n.Status,
		"output": resolvedNoticeText(it),
	}
	if n.OutputRef != nil {
		display["output_ref"] = n.OutputRef
	}
	b, _ := json.Marshal(map[string]any{"system_reminder": display}) // string and OutputRef struct; always marshals
	return b
}

func resolvedNoticeText(it domain.Item) string {
	text := it.Content().Text
	if it.Kind() == domain.TaskNotice && len(it.Content().Attachments) > 0 {
		return wire.ResolvePendingAttachmentRefs(text, wire.InboxNodeID(string(it.ID())))
	}
	return text
}

// monitorDisplay identifies a monitor's notice: output is the check
// output's tail (a stream's lines) when it fired, a stream's last lines
// when its command exited, and the last error when it ended otherwise; exit
// is absent when the monitor has no check command, and on an exited stream
// whose process was lost.
func monitorDisplay(m domain.MonitorNotice) json.RawMessage {
	output := m.Output
	if m.Status != domain.MonitorFired && m.Status != domain.MonitorExited {
		output = m.Error
	}
	display := map[string]any{"type": "monitor", "monitor_id": m.ID,
		"description": m.Description, "status": m.Status, "output": output}
	if m.Exit != nil {
		display["exit"] = *m.Exit
	}
	b, _ := json.Marshal(map[string]any{"system_reminder": display}) // strings and an int; always marshals
	return b
}

// StreamEvent is the CUSTOM event name carrying value, as stream bytes.
func StreamEvent(name string, value any) ([]byte, error) {
	ev, err := runevent.NewCustom(name, value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(ev)
}
