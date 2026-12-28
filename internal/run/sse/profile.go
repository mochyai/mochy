package sse

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/run/agui"
	"github.com/mochyai/mochy/internal/runevent"
)

// profile is the wire a stream is written in. Profile 2 is the frames a
// client gets when it asks for none, kept byte for byte for the tabs and
// builds that predate profile 3. Profile 3 is AG-UI 1.0, written through
// package agui: what the server adds travels as metadata under mochy.
// keys and as mochy.-prefixed CUSTOM events. A tool result and the
// tool_result_metadata stored right after it are one TOOL_CALL_RESULT in
// profile 3: the result's images are image parts of its content, the rest
// of its display is the mochy.display metadata (see result3).
type profile int

const (
	profile2 profile = 2
	profile3 profile = 3
)

// profile2Version is the protocol version profile 2's RUN_STARTED declares.
const profile2Version = "2.0"

func parseProfile(s string) (profile, error) {
	switch s {
	case "", "2":
		return profile2, nil
	case "3":
		return profile3, nil
	}
	return 0, fmt.Errorf("unknown profile %q", s)
}

// The profile 3 names of what the server adds to the protocol.
const (
	customPrefix          = "mochy."
	metaProfile           = "mochy.profile"
	metaSession           = "mochy.sessionId"
	metaExec              = "mochy.execId"
	metaAgent             = "mochy.agentId"
	metaAgentName         = "mochy.agentName"
	metaMode              = "mochy.mode"
	metaRunKind           = "mochy.runKind"
	metaModel             = "mochy.model"
	metaImageParams       = "mochy.imageParams"
	metaStartedAt         = "mochy.startedAt"
	metaResumeCursor      = "mochy.resumeCursor"
	metaLiveCursor        = "mochy.liveCursor"
	metaRoundAfter        = "mochy.roundAfter"
	metaPreviousContentAt = "mochy.previousContentAt"
	// metaDisplay holds a tool result's display data, the object the
	// history shows as the result node's display.
	metaDisplay = "mochy.display"
	// metaImages holds a tool result's images, each as clients see it
	// (runevent.ExitImage) with its MIME type.
	metaImages = "mochy.images"
)

// started3 is RUN_STARTED in profile 3; the metadata keys are set when
// profile 2 writes the field.
func started3(f runStartedFrame) agui.RunStarted {
	m := agui.Metadata{metaProfile: int(profile3), metaSession: f.SessionID, metaExec: f.ExecID}
	set := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	set(metaAgent, f.AgentID)
	set(metaAgentName, f.AgentName)
	set(metaMode, f.Mode)
	set(metaRunKind, f.RunKind)
	set(metaModel, f.Model)
	if f.ImageParams != nil {
		m[metaImageParams] = f.ImageParams
	}
	if !f.StartedAt.IsZero() {
		m[metaStartedAt] = f.StartedAt.Format(time.RFC3339Nano)
	}
	set(metaResumeCursor, f.ResumeCursor)
	set(metaLiveCursor, f.LiveCursor)
	set(metaRoundAfter, f.RoundAfter)
	return agui.RunStarted{Base: agui.Base{Metadata: m}, ThreadID: f.ThreadID, RunID: f.RunID, ProtocolVersion: agui.Version}
}

// event3 is a stored event in profile 3. Its contentAt, when it was
// produced, is the event's timestamp.
func event3(ev runevent.Event) (agui.Event, error) {
	b := agui.Base{Timestamp: ev.ContentAt}
	if ev.PreviousContentAt != 0 {
		b.Metadata = agui.Metadata{metaPreviousContentAt: ev.PreviousContentAt}
	}
	switch ev.Type {
	case runevent.RunFinished:
		return agui.RunFinished{Base: b, ThreadID: ev.ThreadID, RunID: ev.RunID}, nil
	case runevent.RunError:
		return agui.RunError{Base: b, Message: ev.Message, Code: string(ev.Code)}, nil
	case runevent.StepStarted:
		return agui.StepStarted{Base: b, StepName: ev.StepName}, nil
	case runevent.StepFinished:
		return agui.StepFinished{Base: b, StepName: ev.StepName}, nil
	case runevent.TextMessageStart:
		return agui.TextMessageStart{Base: b, MessageID: ev.MessageID, Role: agui.Role(ev.Role)}, nil
	case runevent.TextMessageContent:
		return agui.TextMessageContent{Base: b, MessageID: ev.MessageID, Delta: ev.Delta}, nil
	case runevent.TextMessageEnd:
		return agui.TextMessageEnd{Base: b, MessageID: ev.MessageID}, nil
	case runevent.ReasoningStart:
		return agui.ReasoningStart{Base: b, MessageID: ev.MessageID}, nil
	case runevent.ReasoningMessageStart:
		return agui.ReasoningMessageStart{Base: b, MessageID: ev.MessageID}, nil
	case runevent.ReasoningMessageContent:
		return agui.ReasoningMessageContent{Base: b, MessageID: ev.MessageID, Delta: ev.Delta}, nil
	case runevent.ReasoningMessageEnd:
		return agui.ReasoningMessageEnd{Base: b, MessageID: ev.MessageID}, nil
	case runevent.ReasoningEnd:
		return agui.ReasoningEnd{Base: b, MessageID: ev.MessageID}, nil
	case runevent.ToolCallStart:
		return agui.ToolCallStart{Base: b, ToolCallID: ev.ToolCallID, ToolCallName: ev.ToolName, ParentMessageID: ev.ParentID}, nil
	case runevent.ToolCallArgs:
		return agui.ToolCallArgs{Base: b, ToolCallID: ev.ToolCallID, Delta: ev.Delta}, nil
	case runevent.ToolCallEnd:
		return agui.ToolCallEnd{Base: b, ToolCallID: ev.ToolCallID}, nil
	case runevent.ToolCallResult:
		return agui.ToolCallResult{Base: b, MessageID: ev.MessageID, ToolCallID: ev.ToolCallID,
			Content: agui.TextContent(ev.Content), Role: agui.Role(ev.Role)}, nil
	case runevent.ActivitySnapshot:
		var content agui.Object
		if err := decodeExact(ev.Value, &content); err != nil {
			return nil, fmt.Errorf("%w: activity content: %w", errUndecodable, err)
		}
		return agui.ActivitySnapshot{Base: b, MessageID: ev.MessageID, ActivityType: ev.ActivityType,
			Content: content, Replace: new(ev.Replace)}, nil
	case runevent.Custom:
		var value any = agui.Object{}
		if len(ev.Value) > 0 {
			value = ev.Value
		}
		if ev.Name == runevent.ImageContentName || ev.Name == runevent.MessageDisplayName {
			v, err := imageValue3(ev.Value)
			if err != nil {
				return nil, fmt.Errorf("%w: %s: %w", errUndecodable, ev.Name, err)
			}
			value = v
		}
		return agui.Custom{Base: b, Name: customPrefix + ev.Name, Value: value}, nil
	}
	return nil, fmt.Errorf("%w: no profile 3 form for %s", errUndecodable, ev.Type)
}

// result3 is TOOL_CALL_RESULT r in profile 3 with meta, the signed value
// of its call's tool_result_metadata. Each image with a URL is an image
// part after the result's text, in the node's order, carrying only its URL
// and MIME type; with no image part the content stays the text. The images
// themselves, each with its identity and in order, an image that signing
// left without a URL included, are metaImages: the one place a client reads
// them from. The value's keys other than tool_call_id and images are the
// display, under metaDisplay. With neither, the frame has no metadata.
func result3(r runevent.Event, meta json.RawMessage) (agui.ToolCallResult, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(meta, &m); err != nil {
		return agui.ToolCallResult{}, err
	}
	var images []json.RawMessage
	if raw, ok := m["images"]; ok {
		if err := json.Unmarshal(raw, &images); err != nil {
			return agui.ToolCallResult{}, err
		}
	}
	delete(m, "images")
	delete(m, "tool_call_id")
	e, err := event3(r)
	if err != nil {
		return agui.ToolCallResult{}, err
	}
	out := e.(agui.ToolCallResult)
	var parts []agui.ContentPart
	for _, raw := range images {
		var img struct {
			URL      string `json:"url"`
			MIMEType string `json:"mime_type"`
		}
		if err := json.Unmarshal(raw, &img); err != nil {
			return agui.ToolCallResult{}, err
		}
		if img.URL != "" {
			parts = append(parts, agui.ImagePart{Source: agui.URLSource{Value: img.URL, MimeType: img.MIMEType}})
		}
	}
	if len(parts) > 0 {
		if r.Content != "" {
			parts = append([]agui.ContentPart{agui.TextPart{Text: r.Content}}, parts...)
		}
		out.Content = agui.PartsContent(parts...)
	}
	if (len(m) > 0 || len(images) > 0) && out.Metadata == nil {
		out.Metadata = agui.Metadata{}
	}
	if len(m) > 0 {
		out.Metadata[metaDisplay] = m
	}
	if len(images) > 0 {
		out.Metadata[metaImages] = images
	}
	return out, nil
}

// imageValue3 is image_content's or message_display's value in profile 3,
// which names its message message_id as the server's other CUSTOM values do.
func imageValue3(raw json.RawMessage) (map[string]any, error) {
	var v map[string]any
	if err := decodeExact(raw, &v); err != nil {
		return nil, err
	}
	if id, ok := v["messageId"]; ok {
		delete(v, "messageId")
		v["message_id"] = id
	}
	return v, nil
}

func decodeExact(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return d.Decode(v)
}
