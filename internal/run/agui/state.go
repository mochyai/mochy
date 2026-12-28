package agui

import (
	"encoding/json"
	"fmt"
	"maps"
)

// StateSnapshot replaces the application state; any JSON value, null
// included.
type StateSnapshot struct {
	Base
	Attribution
	Snapshot any `json:"snapshot"`
}

// StateDelta patches the application state.
type StateDelta struct {
	Base
	Attribution
	Delta JSONPatch `json:"delta"`
}

// MessagesSnapshot restates messages, reconciled by id.
type MessagesSnapshot struct {
	Base
	Messages Messages `json:"messages"`
}

// ActivitySnapshot sets an activity message's content. A nil Replace is
// true.
type ActivitySnapshot struct {
	Base
	Attribution
	MessageID    string `json:"messageId"`
	ActivityType string `json:"activityType"`
	Content      Object `json:"content"`
	Replace      *bool  `json:"replace,omitzero"`
}

// ActivityDelta patches an activity message's content.
type ActivityDelta struct {
	Base
	Attribution
	MessageID    string    `json:"messageId"`
	ActivityType string    `json:"activityType"`
	Patch        JSONPatch `json:"patch"`
}

// Raw passes an event from an external system through untouched.
type Raw struct {
	Base
	Attribution
	Event  any    `json:"event"`
	Source string `json:"source,omitzero"`
}

// Custom is an application event. Names without a prefix are reserved for
// the protocol; a consumer ignores names it does not know.
type Custom struct {
	Base
	Attribution
	Name  string `json:"name"`
	Value any    `json:"value"`
}

func (StateSnapshot) EventType() EventType    { return EventStateSnapshot }
func (StateDelta) EventType() EventType       { return EventStateDelta }
func (MessagesSnapshot) EventType() EventType { return EventMessagesSnapshot }
func (ActivitySnapshot) EventType() EventType { return EventActivitySnapshot }
func (ActivityDelta) EventType() EventType    { return EventActivityDelta }
func (Raw) EventType() EventType              { return EventRaw }
func (Custom) EventType() EventType           { return EventCustom }

func (e StateSnapshot) MarshalJSON() ([]byte, error) {
	type plain StateSnapshot
	return tagged("type", string(EventStateSnapshot), plain(e))
}

func (e StateDelta) MarshalJSON() ([]byte, error) {
	type plain StateDelta
	return tagged("type", string(EventStateDelta), plain(e))
}

func (e MessagesSnapshot) MarshalJSON() ([]byte, error) {
	type plain MessagesSnapshot
	return tagged("type", string(EventMessagesSnapshot), plain(e))
}

func (e ActivitySnapshot) MarshalJSON() ([]byte, error) {
	type plain ActivitySnapshot
	return tagged("type", string(EventActivitySnapshot), plain(e))
}

func (e ActivityDelta) MarshalJSON() ([]byte, error) {
	type plain ActivityDelta
	return tagged("type", string(EventActivityDelta), plain(e))
}

func (e Raw) MarshalJSON() ([]byte, error) {
	type plain Raw
	return tagged("type", string(EventRaw), plain(e))
}

func (e Custom) MarshalJSON() ([]byte, error) {
	type plain Custom
	return tagged("type", string(EventCustom), plain(e))
}

// JSONPatch is an RFC 6902 patch; nil encodes as [].
type JSONPatch []PatchOperation

func (p JSONPatch) MarshalJSON() ([]byte, error) {
	if p == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]PatchOperation(p))
}

func (p *JSONPatch) UnmarshalJSON(data []byte) error {
	ops, err := decodeList(data, decodePatchOperation)
	*p = ops
	return err
}

// PatchOp is a patch operation's "op".
type PatchOp string

const (
	PatchAdd     PatchOp = "add"
	PatchRemove  PatchOp = "remove"
	PatchReplace PatchOp = "replace"
	PatchMove    PatchOp = "move"
	PatchCopy    PatchOp = "copy"
	PatchTest    PatchOp = "test"
)

// PatchOperation is one operation. From is for move and copy; Value, which
// may be nil for JSON null, for add, replace and test. Operations are open
// objects: members the op does not define travel in Extra and arrive whole.
type PatchOperation struct {
	Op    PatchOp
	Path  string
	From  string
	Value any
	Extra map[string]any
}

func (o PatchOperation) takesFrom() bool { return o.Op == PatchMove || o.Op == PatchCopy }
func (o PatchOperation) takesValue() bool {
	return o.Op == PatchAdd || o.Op == PatchReplace || o.Op == PatchTest
}

func (o PatchOperation) MarshalJSON() ([]byte, error) {
	m := make(map[string]any, len(o.Extra)+4)
	maps.Copy(m, o.Extra)
	defined := map[string]any{"op": o.Op, "path": o.Path}
	if o.takesFrom() {
		defined["from"] = o.From
	} else if o.From != "" {
		return nil, fmt.Errorf("agui: %s operation has from", o.Op)
	}
	if o.takesValue() {
		defined["value"] = o.Value
	} else if o.Value != nil {
		return nil, fmt.Errorf("agui: %s operation has value", o.Op)
	}
	for k, v := range defined {
		if _, ok := m[k]; ok {
			return nil, fmt.Errorf("agui: patch extra %q is a member the operation defines", k)
		}
		m[k] = v
	}
	return json.Marshal(m)
}

func decodePatchOperation(data []byte) (PatchOperation, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return PatchOperation{}, err
	}
	var o PatchOperation
	if err := json.Unmarshal(m["op"], &o.Op); err != nil {
		return PatchOperation{}, fmt.Errorf("agui: patch op: %w", err)
	}
	switch o.Op {
	case PatchAdd, PatchRemove, PatchReplace, PatchMove, PatchCopy, PatchTest:
	default:
		return PatchOperation{}, fmt.Errorf("%w: patch op %q", ErrUnknown, o.Op)
	}
	if err := json.Unmarshal(m["path"], &o.Path); err != nil {
		return PatchOperation{}, fmt.Errorf("agui: patch path: %w", err)
	}
	delete(m, "op")
	delete(m, "path")
	if o.takesFrom() {
		if err := json.Unmarshal(m["from"], &o.From); err != nil {
			return PatchOperation{}, fmt.Errorf("agui: patch from: %w", err)
		}
		delete(m, "from")
	}
	if o.takesValue() {
		if err := unmarshal(m["value"], &o.Value); err != nil {
			return PatchOperation{}, fmt.Errorf("agui: patch value: %w", err)
		}
		delete(m, "value")
	}
	for k, raw := range m {
		var v any
		if err := unmarshal(raw, &v); err != nil {
			return PatchOperation{}, err
		}
		if o.Extra == nil {
			o.Extra = map[string]any{}
		}
		o.Extra[k] = v
	}
	return o, nil
}
