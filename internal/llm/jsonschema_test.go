package llm

import (
	"encoding/json"
	"testing"
)

func uint64Ptr(v uint64) *uint64 { return &v }

func TestJSONSchemaBooleansAndEmpty(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    *JSONSchema
		want string
	}{
		{"true schema", &JSONSchema{boolean: boolPtr(true)}, "true"},
		{"false schema", FalseSchema, "false"},
		{"empty schema", &JSONSchema{}, "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(tc.s)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tc.want {
				t.Fatalf("MarshalJSON = %s, want %s", b, tc.want)
			}
			var decoded JSONSchema
			if err := json.Unmarshal(b, &decoded); err != nil {
				t.Fatal(err)
			}
			rb, err := json.Marshal(&decoded)
			if err != nil {
				t.Fatal(err)
			}
			if string(rb) != tc.want {
				t.Fatalf("re-marshal = %s, want %s", rb, tc.want)
			}
		})
	}
}

func TestOrderedSchemasPreservesOrderAndUpdatesInPlace(t *testing.T) {
	props := NewOrderedSchemas()
	props.Set("zeta", &JSONSchema{Type: "string"})
	props.Set("alpha", &JSONSchema{Type: "integer"})
	props.Set("mid", &JSONSchema{Type: "boolean"})
	// Update existing key: must keep its original position.
	props.Set("alpha", &JSONSchema{Type: "number", Minimum: json.Number("1.50")})

	b, err := json.Marshal(props)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"zeta":{"type":"string"},"alpha":{"minimum":1.50,"type":"number"},"mid":{"type":"boolean"}}`; string(b) != want {
		t.Fatalf("MarshalJSON = %s, want %s", b, want)
	}

	var decoded OrderedSchemas
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for p := decoded.Oldest(); p != nil; p = p.Next() {
		keys = append(keys, p.Key)
	}
	if len(keys) != 3 || keys[0] != "zeta" || keys[1] != "alpha" || keys[2] != "mid" {
		t.Fatalf("decoded order = %v, want [zeta alpha mid]", keys)
	}
	if decoded.Value("alpha").Minimum != json.Number("1.50") || decoded.Value("missing") != nil {
		t.Fatalf("Value lookup failed: alpha=%+v", decoded.Value("alpha"))
	}
}

func TestJSONSchemaKeywordsAndExtras(t *testing.T) {
	s := &JSONSchema{
		Type:                 "array",
		Items:                &JSONSchema{Type: "object", Properties: NewOrderedSchemas(), AdditionalProperties: FalseSchema},
		MinItems:             uint64Ptr(1),
		MaxItems:             uint64Ptr(4),
		Enum:                 []any{"second", "first"},
		Required:             []string{"b", "a"},
		Minimum:              json.Number("0.0"),
		Extras:               map[string]any{"x-extra": "keep"},
		AdditionalProperties: FalseSchema,
	}
	s.Items.Properties.Set("name", &JSONSchema{TypeEnhanced: []string{"string", "null"}})

	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"items":{"properties":{"name":{"type":["string","null"]}},"additionalProperties":false,"type":"object"},"additionalProperties":false,"enum":["second","first"],"minimum":0.0,"maxItems":4,"minItems":1,"required":["b","a"],"type":"array","x-extra":"keep"}`
	if string(raw) != want {
		t.Fatalf("JSON:\ngot  %s\nwant %s", raw, want)
	}

	// Mutually exclusive Type and TypeEnhanced must error.
	if _, err := json.Marshal(&JSONSchema{Type: "string", TypeEnhanced: []string{"string"}}); err == nil {
		t.Fatal("expected error when both Type and TypeEnhanced are set")
	}

	// Unmarshal preserves json.Number literal and TypeEnhanced slice.
	var decoded JSONSchema
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Minimum != json.Number("0.0") || *decoded.MinItems != 1 || *decoded.MaxItems != 4 {
		t.Fatalf("decoded bounds = min:%q minItems:%v maxItems:%v", decoded.Minimum, decoded.MinItems, decoded.MaxItems)
	}
	if got := decoded.Items.Properties.Value("name").TypeEnhanced; len(got) != 2 || got[0] != "string" || got[1] != "null" {
		t.Fatalf("decoded TypeEnhanced = %v", got)
	}
	if decoded.Extras == nil || decoded.Extras["x-extra"] != "keep" || len(decoded.Extras) != 1 {
		t.Fatalf("decoded Extras = %#v, want map[x-extra:keep]", decoded.Extras)
	}
}

func TestJSONSchemaEdgeCases(t *testing.T) {
	// {"type": null} returns an explicit error instead of panicking.
	var bad JSONSchema
	if err := json.Unmarshal([]byte(`{"type": null}`), &bad); err == nil {
		t.Fatal(`expected error for {"type": null}`)
	}

	// Extras colliding with already-marshaled struct keywords must not emit duplicate keys.
	colliding := &JSONSchema{
		Type:   "string",
		Extras: map[string]any{"type": "number", "x-ok": true},
	}
	b, err := json.Marshal(colliding)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"string","x-ok":true}`; string(b) != want {
		t.Fatalf("colliding Extras JSON = %s, want %s", b, want)
	}
	// All Extras colliding emits only the struct object without a trailing comma.
	allColliding := &JSONSchema{
		Type:   "string",
		Extras: map[string]any{"type": "number"},
	}
	b, err = json.Marshal(allColliding)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"string"}`; string(b) != want {
		t.Fatalf("all-colliding Extras JSON = %s, want %s", b, want)
	}

	// Nil *JSONSchema marshals directly as "null" without panicking.
	var nilSchema *JSONSchema
	nb, err := nilSchema.MarshalJSON()
	if err != nil || string(nb) != "null" {
		t.Fatalf("(*JSONSchema)(nil).MarshalJSON() = %q, %v; want null", nb, err)
	}

	// Unmarshaling "null" resets pre-existing fields on both JSONSchema and OrderedSchemas.
	reused := JSONSchema{Type: "string", Description: "old", Extras: map[string]any{"x-old": 1}}
	if err := json.Unmarshal([]byte("null"), &reused); err != nil {
		t.Fatal(err)
	}
	if reused.Type != "" || reused.Description != "" || reused.Extras != nil {
		t.Fatalf("JSONSchema not reset on null: %+v", reused)
	}

	props := NewOrderedSchemas()
	props.Set("a", &JSONSchema{Type: "string"})
	if err := json.Unmarshal([]byte("null"), props); err != nil {
		t.Fatal(err)
	}
	if props.Len() != 0 || props.Oldest() != nil || props.Value("a") != nil {
		t.Fatalf("OrderedSchemas not reset on null: len=%d oldest=%v", props.Len(), props.Oldest())
	}
}
