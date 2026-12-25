package wire

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// The extractors read a native entry and the payload of an older
// injection node alike, and recognize nothing else.
func TestContextExtractors(t *testing.T) {
	ep := ContextEpochEntry{Text: "env", ContextEpoch: ContextEpoch{InstructionsHash: "h", Reason: EpochReasonInitial}}
	d := ContextDeltaEntry{Text: "more", ContextDelta: ContextDelta{WebMonth: "May"}}
	legacyEp := Node{ID: "e", Role: RoleInjection, Parts: Parts{Text{"env"}}, ContextEpoch: &ContextEpoch{InstructionsHash: "h"}}
	legacyD := Node{ID: "d", Role: RoleInjection, Superseded: true, ContextDelta: &ContextDelta{WebMonth: "May"}}

	if got, ok := ContextEpochOf(ep); !ok || !reflect.DeepEqual(got, ep.ContextEpoch) {
		t.Errorf("native epoch = %+v, %v", got, ok)
	}
	if got, ok := ContextEpochOf(legacyEp); !ok || got.InstructionsHash != "h" {
		t.Errorf("legacy epoch = %+v, %v", got, ok)
	}
	if got, ok := ContextDeltaOf(d); !ok || !reflect.DeepEqual(got, d.ContextDelta) {
		t.Errorf("native delta = %+v, %v", got, ok)
	}
	if got := ContextText(ep); got != "env" {
		t.Errorf("ContextText(ep) = %q, want env", got)
	}
	if got := ContextText(d); got != "more" {
		t.Errorf("ContextText(d) = %q, want more", got)
	}
	if got := ContextText(legacyEp); got != "" {
		t.Errorf("ContextText(legacyEp) = %q, want empty", got)
	}
	// Superseded is the folder's business, not the extractor's.
	if got, ok := ContextDeltaOf(legacyD); !ok || got.WebMonth != "May" {
		t.Errorf("superseded legacy delta = %+v, %v", got, ok)
	}
	for _, e := range []Entry{Node{ID: "u", Role: RoleUser}, Node{ID: "i", Role: RoleInjection},
		Node{ID: "x", Role: RoleAssistant, ContextEpoch: &ContextEpoch{}}, Segment{}, Failure{}, Root{}} {
		if _, ok := ContextEpochOf(e); ok {
			t.Errorf("ContextEpochOf(%#v) matched", e)
		}
		if _, ok := ContextDeltaOf(e); ok {
			t.Errorf("ContextDeltaOf(%#v) matched", e)
		}
		if IsContextEntry(e) {
			t.Errorf("IsContextEntry(%#v)", e)
		}
	}
	for _, e := range []Entry{ep, d, legacyEp, legacyD} {
		if !IsContextEntry(e) {
			t.Errorf("IsContextEntry(%#v) = false", e)
		}
	}
}

// A stored context entry holds no NUL in any text, Text included, and the
// caller's value is left alone.
func TestSanitizedEntryContext(t *testing.T) {
	n := nulNode()
	ep := ContextEpochEntry{ContextEpoch: *n.ContextEpoch, Text: "a\x00b"}
	d := ContextDeltaEntry{ContextDelta: *n.ContextDelta, Text: "a\x00b"}
	for _, e := range []Entry{ep, d, n} {
		before, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(SanitizedEntry(e))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `\u0000`) || strings.IndexByte(string(b), 0) >= 0 {
			t.Fatalf("sanitized %T holds NUL: %s", e, b)
		}
		after, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Fatalf("SanitizedEntry changed its %T input", e)
		}
	}
	if got := SanitizedEntry(Segment{Summary: "a\x00b"}); got != (Segment{Summary: "a\uFFFDb"}) {
		t.Fatalf("segment = %#v, want sanitized summary", got)
	}
	forked := Forked{Parent: "b1", At: NodeRef{Branch: "b1", Seq: 1}, Kind: BranchUser}
	if got := SanitizedEntry(forked); got != forked {
		t.Fatalf("forked = %#v, want it untouched", got)
	}
}

func TestFormatRef(t *testing.T) {
	if got := FormatRef(NodeRef{}); got != "" {
		t.Errorf("zero = %q", got)
	}
	if got := FormatRef(NodeRef{Branch: "b1", Seq: 9}); got != "b1:9" {
		t.Errorf("ref = %q", got)
	}
}

// The payload a legacy node embeds has no Text: a "text" key in a stored
// legacy payload is ignored on read, as it was before native entries, so
// re-encoding a legacy node is unchanged.
func TestLegacyPayloadIgnoresText(t *testing.T) {
	raw := RawEntry{EntryType{KindNode, 1}, json.RawMessage(`{"id":"e","role":"injection","context_epoch":{"text":"x","instructions_hash":"h","env":{"cloud_space":{"available":false}}}}`)}
	e, err := Upcast(raw)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Encode(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(back.Body), `"text"`) {
		t.Fatalf("legacy payload kept text: %s", back.Body)
	}
}

func TestEpochHasMemoryAndOptionalFieldsRoundTrip(t *testing.T) {
	if EpochHasMemory(ContextEpoch{}) {
		t.Fatal("empty epoch reported memory")
	}
	if EpochHasMemory(ContextEpoch{MemoryFragments: []string{""}}) {
		t.Fatal("blank-only fragment reported memory")
	}
	if !EpochHasMemory(ContextEpoch{MemoryFragments: []string{"", "m1"}}) {
		t.Fatal("non-empty fragment did not report memory")
	}

	// Zero optional fields stay omitted on the wire.
	zeroEp := ContextEpochEntry{ContextEpoch: ContextEpoch{InstructionsHash: "h"}}
	rawZero, err := Encode(zeroEp)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"model_instructions"`, `"memory_enabled"`, `"memory_sections"`, `"memory_read_only"`} {
		if strings.Contains(string(rawZero.Body), key) {
			t.Fatalf("zero epoch unexpectedly serialized %s: %s", key, rawZero.Body)
		}
	}

	// Non-zero optional fields round-trip cleanly through Encode/Upcast.
	ep := ContextEpochEntry{
		ContextEpoch: ContextEpoch{
			InstructionsHash:  "h",
			ModelInstructions: "use patch",
			Env:               EnvState{MemoryEnabled: true, MemorySections: []string{"work"}, MemoryReadOnly: true},
		},
		Text: "env",
	}
	rawEp, err := Encode(ep)
	if err != nil {
		t.Fatal(err)
	}
	gotEp, err := Upcast(rawEp)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotEp, ep) {
		t.Fatalf("epoch round-trip = %#v, want %#v", gotEp, ep)
	}

	empty := ""
	d := ContextDeltaEntry{
		ContextDelta: ContextDelta{SetModelInstructions: &empty},
		Text:         "retracted",
	}
	rawD, err := Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	gotD, err := Upcast(rawD)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotD, d) {
		t.Fatalf("delta round-trip = %#v, want %#v", gotD, d)
	}
}
