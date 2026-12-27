package toolrt

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func TestSnapshotOfAndToolInfoOfRoundTrip(t *testing.T) {
	info := &llm.ToolInfo{
		Name: "Edit",
		Desc: "Replace <old> & <new> text in a file.",
		ParamsOneOf: Params(map[string]*llm.ParameterInfo{
			"path":        {Type: llm.String, Desc: "File path", Required: true},
			"replace_all": {Type: llm.Boolean, Desc: "Replace all occurrences"},
			"mode":        {Type: llm.String, Desc: "Mode", Enum: []string{"strict", "fuzzy"}},
			"edits": {
				Type: llm.Array,
				Desc: "Nested edits",
				ElemInfo: &llm.ParameterInfo{
					Type: llm.Object,
					SubParams: map[string]*llm.ParameterInfo{
						"old_text": {Type: llm.String, Required: true},
						"new_text": {Type: llm.String, Required: true},
					},
				},
			},
		}),
	}

	snap, err := SnapshotOf(info, 0)
	if err != nil {
		t.Fatalf("SnapshotOf: %v", err)
	}
	if snap.CompatVersion != 1 {
		t.Fatalf("CompatVersion = %d, want 1", snap.CompatVersion)
	}
	if len(snap.Hash) != 64 {
		t.Fatalf("Hash len = %d, want 64 hex chars (%q)", len(snap.Hash), snap.Hash)
	}
	if bytes.Contains(snap.ParamsJSON, []byte(`\u003c`)) {
		t.Fatalf("ParamsJSON unexpectedly HTML-escaped: %s", snap.ParamsJSON)
	}

	rebuilt, err := ToolInfoOf(snap)
	if err != nil {
		t.Fatalf("ToolInfoOf: %v", err)
	}
	if rebuilt.Name != info.Name || rebuilt.Desc != info.Desc {
		t.Fatalf("rebuilt header = (%q, %q), want (%q, %q)", rebuilt.Name, rebuilt.Desc, info.Name, info.Desc)
	}
	if rebuilt.ParamsOneOf == nil {
		t.Fatal("rebuilt ParamsOneOf is nil")
	}

	// Re-snapshotting the rebuilt ToolInfo must produce byte-identical ParamsJSON and Hash.
	snap2, err := SnapshotOf(rebuilt, snap.CompatVersion)
	if err != nil {
		t.Fatalf("second SnapshotOf: %v", err)
	}
	if snap2.Hash != snap.Hash {
		t.Fatalf("roundtrip hash changed: %s != %s", snap2.Hash, snap.Hash)
	}
	if !bytes.Equal(snap2.ParamsJSON, snap.ParamsJSON) {
		t.Fatalf("roundtrip ParamsJSON changed:\ngot  %s\nwant %s", snap2.ParamsJSON, snap.ParamsJSON)
	}
}

func TestSnapshotCanonicalKeyOrderDeterministic(t *testing.T) {
	// Construct two JSONSchemas with opposite property key insertion orders
	// and different whitespace; canonicalization must yield identical ParamsJSON and Hash.
	rawForward := []byte(`{"type":"object","properties":{"alpha":{"type":"string","description":"first"},"zeta":{"type":"object","properties":{"a":{"type":"integer"},"z":{"type":"boolean"}},"additionalProperties":false}},"required":["alpha"],"additionalProperties":false}`)
	rawReverse := []byte(`{
		"additionalProperties": false,
		"required": ["alpha"],
		"properties": {
			"zeta": {
				"additionalProperties": false,
				"properties": {
					"z": {"type": "boolean"},
					"a": {"type": "integer"}
				},
				"type": "object"
			},
			"alpha": {
				"description": "first",
				"type": "string"
			}
		},
		"type": "object"
	}`)

	var jsForward, jsReverse llm.JSONSchema
	if err := json.Unmarshal(rawForward, &jsForward); err != nil {
		t.Fatalf("unmarshal forward: %v", err)
	}
	if err := json.Unmarshal(rawReverse, &jsReverse); err != nil {
		t.Fatalf("unmarshal reverse: %v", err)
	}

	s1, err := SnapshotOf(&llm.ToolInfo{
		Name:        "Check",
		Desc:        "Check deterministic canonical JSON",
		ParamsOneOf: llm.NewParamsOneOfByJSONSchema(&jsForward),
	}, 1)
	if err != nil {
		t.Fatalf("SnapshotOf forward: %v", err)
	}
	s2, err := SnapshotOf(&llm.ToolInfo{
		Name:        "Check",
		Desc:        "Check deterministic canonical JSON",
		ParamsOneOf: llm.NewParamsOneOfByJSONSchema(&jsReverse),
	}, 0) // 0 normalizes to 1
	if err != nil {
		t.Fatalf("SnapshotOf reverse: %v", err)
	}
	if s1.Hash != s2.Hash {
		t.Fatalf("hashes differ despite equivalent schemas:\ns1=%s\ns2=%s", s1.Hash, s2.Hash)
	}
	if !bytes.Equal(s1.ParamsJSON, s2.ParamsJSON) {
		t.Fatalf("ParamsJSON differs:\ns1=%s\ns2=%s", s1.ParamsJSON, s2.ParamsJSON)
	}

	// Rebuilding via ToolInfoOf must preserve the sorted property order when re-marshaled.
	rebuilt, err := ToolInfoOf(s2)
	if err != nil {
		t.Fatalf("ToolInfoOf: %v", err)
	}
	js, err := rebuilt.ParamsOneOf.ToJSONSchema()
	if err != nil {
		t.Fatalf("ToJSONSchema: %v", err)
	}
	var gotKeys []string
	for p := js.Properties.Oldest(); p != nil; p = p.Next() {
		gotKeys = append(gotKeys, p.Key)
	}
	if len(gotKeys) != 2 || gotKeys[0] != "alpha" || gotKeys[1] != "zeta" {
		t.Fatalf("rebuilt property order = %v, want [alpha zeta]", gotKeys)
	}
}

func TestSnapshotHashSensitivity(t *testing.T) {
	base := &llm.ToolInfo{
		Name:        "Read",
		Desc:        "Read a file",
		ParamsOneOf: Params(map[string]*llm.ParameterInfo{"path": {Type: llm.String, Required: true}}),
	}
	baseSnap, err := SnapshotOf(base, 1)
	if err != nil {
		t.Fatal(err)
	}

	variants := []struct {
		name   string
		info   *llm.ToolInfo
		compat int
	}{
		{"name", &llm.ToolInfo{Name: "Read2", Desc: base.Desc, ParamsOneOf: base.ParamsOneOf}, 1},
		{"desc", &llm.ToolInfo{Name: base.Name, Desc: "Read a file carefully", ParamsOneOf: base.ParamsOneOf}, 1},
		{"params", &llm.ToolInfo{Name: base.Name, Desc: base.Desc, ParamsOneOf: Params(map[string]*llm.ParameterInfo{"file": {Type: llm.String, Required: true}})}, 1},
		{"no_params", &llm.ToolInfo{Name: base.Name, Desc: base.Desc}, 1},
		{"compat_version", base, 2},
	}
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			got, err := SnapshotOf(v.info, v.compat)
			if err != nil {
				t.Fatalf("SnapshotOf: %v", err)
			}
			if got.Hash == baseSnap.Hash {
				t.Fatalf("changing %s did not change Hash (%s)", v.name, got.Hash)
			}
		})
	}
}

func TestSnapshotNoParamsAndErrors(t *testing.T) {
	snap, err := SnapshotOf(&llm.ToolInfo{Name: "NoArgs", Desc: "Takes no args"}, 1)
	if err != nil {
		t.Fatalf("SnapshotOf no args: %v", err)
	}
	if len(snap.ParamsJSON) != 0 {
		t.Fatalf("ParamsJSON = %q, want empty", snap.ParamsJSON)
	}
	info, err := ToolInfoOf(snap)
	if err != nil {
		t.Fatalf("ToolInfoOf no args: %v", err)
	}
	if info.ParamsOneOf != nil {
		t.Fatalf("ParamsOneOf = %v, want nil", info.ParamsOneOf)
	}

	// Explicit JSON null also maps cleanly to nil ParamsOneOf.
	nullInfo, err := ToolInfoOf(wire.ToolSnapshot{Name: "NoArgs", ParamsJSON: json.RawMessage("null")})
	if err != nil {
		t.Fatalf("ToolInfoOf null params: %v", err)
	}
	if nullInfo.ParamsOneOf != nil {
		t.Fatalf("ParamsOneOf for null = %v, want nil", nullInfo.ParamsOneOf)
	}

	if _, err := SnapshotOf(nil, 1); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("SnapshotOf(nil) err = %v, want ErrInvalidSnapshot", err)
	}
	if _, err := SnapshotOf(&llm.ToolInfo{Desc: "nameless"}, 1); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("SnapshotOf(empty name) err = %v, want ErrInvalidSnapshot", err)
	}
	if _, err := ToolInfoOf(wire.ToolSnapshot{}); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("ToolInfoOf(empty name) err = %v, want ErrInvalidSnapshot", err)
	}
	if _, err := ToolInfoOf(wire.ToolSnapshot{Name: "Bad", ParamsJSON: json.RawMessage("{not json")}); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("ToolInfoOf(bad json) err = %v, want ErrInvalidSnapshot", err)
	}
}
