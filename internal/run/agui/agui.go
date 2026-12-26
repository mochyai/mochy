// Package agui is the AG-UI protocol, version 1.0, in Go: a type for every
// object of the frozen schema, their JSON encoding and decoding, and the
// HTTP-SSE framing. It imports only the standard library and knows nothing
// of its users.
//
// Encoding is strict by construction. A union is an interface sealed to
// this package's types, so an event, message, content part, source or
// outcome cannot carry a member of another kind; required fields are
// always written, and optional ones only when set. Decoding follows the
// processing model: properties the schema does not describe are dropped,
// a union member of an unknown kind is dropped from its list or optional
// position (or, in a required one, takes its container with it), and an
// event of an unknown type is ErrUnknown for the caller to drop. Decoding
// checks JSON types, not values: enums, consts and bounds are the
// producer's to keep.
//
// The schema and its fixtures are in testdata/spec; UPSTREAM.md there
// names the commit.
package agui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// Version is the protocol version this package speaks, for
// RunStarted.ProtocolVersion and RunAgentInput.ProtocolVersion.
const Version = "1.0"

// ErrUnknown is a union member of a kind this version does not describe:
// an event type, message role, content part, source, outcome or patch
// operation.
var ErrUnknown = errors.New("agui: unknown kind")

// Metadata is an open object of application data. Keys are free; one
// event's metadata merges into the entity it touches key by key.
type Metadata map[string]any

// Object is an open JSON object in a required position: nil encodes as {}.
type Object map[string]any

func (o Object) MarshalJSON() ([]byte, error) {
	if o == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(map[string]any(o))
}

// Base holds the members every event may carry. Timestamp is when the
// event was created, by convention in milliseconds since the Unix epoch;
// zero is absent.
type Base struct {
	Timestamp int64    `json:"timestamp,omitzero"`
	RawEvent  any      `json:"rawEvent,omitzero"`
	Metadata  Metadata `json:"metadata,omitzero"`
}

func (Base) event() {}

// Attribution names the subagent invocation an event or entity belongs
// to; empty is the parent agent.
type Attribution struct {
	SubagentRunID string `json:"subagentRunId,omitzero"`
}

// Event is one protocol event: a struct of this package, sealed by Base.
type Event interface {
	EventType() EventType
	event()
}

// Decode reads one event as the package doc describes.
func Decode(data []byte) (Event, error) {
	return pick(data, "type", eventKinds)
}

// tagged encodes v, a struct, with key and value as its first member: the
// discriminator of a union member.
func tagged(key, value string, v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(b) < 2 || b[0] != '{' {
		return nil, fmt.Errorf("agui: %T does not encode to an object", v)
	}
	out := make([]byte, 0, len(b)+len(key)+len(value)+8)
	out = append(out, `{"`+key+`":`+strconv.Quote(value)...)
	if len(b) > 2 {
		out = append(out, ',')
	}
	return append(out, b[1:]...), nil
}

// unmarshal decodes one JSON value, keeping numbers exact.
func unmarshal(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("agui: data after the value")
	}
	return nil
}

// pick decodes data as the union member its key names.
func pick[U any](data []byte, key string, kinds map[string]func([]byte) (U, error)) (U, error) {
	var zero U
	var head map[string]json.RawMessage
	if err := json.Unmarshal(data, &head); err != nil {
		return zero, err
	}
	var k string
	if err := json.Unmarshal(head[key], &k); err != nil {
		return zero, fmt.Errorf("agui: %s: %w", key, err)
	}
	f, ok := kinds[k]
	if !ok {
		return zero, fmt.Errorf("%w: %s %q", ErrUnknown, key, k)
	}
	return f(data)
}

// pickOptional is pick for an optional position: absent, or a member of
// an unknown kind, is nil.
func pickOptional[U any](data json.RawMessage, key string, kinds map[string]func([]byte) (U, error)) (U, error) {
	var zero U
	if data == nil {
		return zero, nil
	}
	v, err := pick(data, key, kinds)
	if errors.Is(err, ErrUnknown) {
		return zero, nil
	}
	return v, err
}

// decodeList decodes an array of union members, dropping those of an
// unknown kind. The result is never nil.
func decodeList[U any](data []byte, one func([]byte) (U, error)) ([]U, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, err
	}
	out := make([]U, 0, len(raws))
	for _, r := range raws {
		v, err := one(r)
		if errors.Is(err, ErrUnknown) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// as decodes data as V, one member of the union U.
func as[V any, U any](wrap func(V) U) func([]byte) (U, error) {
	return func(data []byte) (U, error) {
		var v V
		err := unmarshal(data, &v)
		return wrap(v), err
	}
}

func ev[V Event](v V) Event { return v }

var eventKinds = map[string]func([]byte) (Event, error){
	string(EventTextMessageStart):        as(ev[TextMessageStart]),
	string(EventTextMessageContent):      as(ev[TextMessageContent]),
	string(EventTextMessageEnd):          as(ev[TextMessageEnd]),
	string(EventTextMessageChunk):        as(ev[TextMessageChunk]),
	string(EventToolCallStart):           as(ev[ToolCallStart]),
	string(EventToolCallArgs):            as(ev[ToolCallArgs]),
	string(EventToolCallEnd):             as(ev[ToolCallEnd]),
	string(EventToolCallChunk):           as(ev[ToolCallChunk]),
	string(EventToolCallResult):          as(ev[ToolCallResult]),
	string(EventStateSnapshot):           as(ev[StateSnapshot]),
	string(EventStateDelta):              as(ev[StateDelta]),
	string(EventMessagesSnapshot):        as(ev[MessagesSnapshot]),
	string(EventActivitySnapshot):        as(ev[ActivitySnapshot]),
	string(EventActivityDelta):           as(ev[ActivityDelta]),
	string(EventRaw):                     as(ev[Raw]),
	string(EventCustom):                  as(ev[Custom]),
	string(EventRunStarted):              as(ev[RunStarted]),
	string(EventRunFinished):             as(ev[RunFinished]),
	string(EventRunError):                as(ev[RunError]),
	string(EventStepStarted):             as(ev[StepStarted]),
	string(EventStepFinished):            as(ev[StepFinished]),
	string(EventReasoningStart):          as(ev[ReasoningStart]),
	string(EventReasoningMessageStart):   as(ev[ReasoningMessageStart]),
	string(EventReasoningMessageContent): as(ev[ReasoningMessageContent]),
	string(EventReasoningMessageEnd):     as(ev[ReasoningMessageEnd]),
	string(EventReasoningMessageChunk):   as(ev[ReasoningMessageChunk]),
	string(EventReasoningEnd):            as(ev[ReasoningEnd]),
	string(EventReasoningEncryptedValue): as(ev[ReasoningEncryptedValue]),
	string(EventSubagentStarted):         as(ev[SubagentStarted]),
	string(EventSubagentFinished):        as(ev[SubagentFinished]),
	string(EventSubagentError):           as(ev[SubagentError]),
}
