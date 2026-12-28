package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
)

func boolPtr(v bool) *bool { return &v }

// FalseSchema is the boolean JSON Schema literal false.
var FalseSchema = &JSONSchema{boolean: boolPtr(false)}

var knownSchemaKeywords = func() map[string]struct{} {
	rt := reflect.TypeFor[JSONSchema]()
	known := make(map[string]struct{}, rt.NumField()+1)
	known["type"] = struct{}{}
	for i := range rt.NumField() {
		tag := rt.Field(i).Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name != "" && name != "-" {
			known[name] = struct{}{}
		}
	}
	return known
}()

// OrderedSchemaPair is one entry in an OrderedSchemas linked map.
type OrderedSchemaPair struct {
	Key   string
	Value *JSONSchema
	next  *OrderedSchemaPair
}

// Next returns the next pair in insertion order, or nil at the end.
func (p *OrderedSchemaPair) Next() *OrderedSchemaPair {
	if p == nil {
		return nil
	}
	return p.next
}

// OrderedSchemas preserves property key order during lookup and JSON marshaling.
type OrderedSchemas struct {
	index map[string]*OrderedSchemaPair
	head  *OrderedSchemaPair
	tail  *OrderedSchemaPair
}

// NewOrderedSchemas returns an empty initialized OrderedSchemas.
func NewOrderedSchemas() *OrderedSchemas {
	return &OrderedSchemas{index: make(map[string]*OrderedSchemaPair)}
}

// Oldest returns the first key-value pair in insertion order, or nil if empty.
func (o *OrderedSchemas) Oldest() *OrderedSchemaPair {
	if o == nil {
		return nil
	}
	return o.head
}

// Value returns the schema stored under key, or nil if absent.
func (o *OrderedSchemas) Value(key string) *JSONSchema {
	if o == nil || o.index == nil {
		return nil
	}
	if p, ok := o.index[key]; ok {
		return p.Value
	}
	return nil
}

// Set inserts key or updates its value in place without changing key order.
func (o *OrderedSchemas) Set(key string, val *JSONSchema) {
	if o.index == nil {
		o.index = make(map[string]*OrderedSchemaPair)
	}
	if p, ok := o.index[key]; ok {
		p.Value = val
		return
	}
	p := &OrderedSchemaPair{Key: key, Value: val}
	o.index[key] = p
	if o.tail == nil {
		o.head = p
		o.tail = p
		return
	}
	o.tail.next = p
	o.tail = p
}

// Len returns the number of entries in o.
func (o *OrderedSchemas) Len() int {
	if o == nil {
		return 0
	}
	return len(o.index)
}

// MarshalJSON encodes o as a JSON object preserving insertion order.
func (o *OrderedSchemas) MarshalJSON() ([]byte, error) {
	if o == nil {
		return []byte("null"), nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	for p := o.head; p != nil; p = p.next {
		if !first {
			buf.WriteByte(',')
		}
		first = false
		kb, err := json.Marshal(p.Key)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		vb, err := json.Marshal(p.Value)
		if err != nil {
			return nil, err
		}
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// UnmarshalJSON decodes a JSON object into o while preserving wire key order.
func (o *OrderedSchemas) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*o = OrderedSchemas{}
		return nil
	}
	o.index = make(map[string]*OrderedSchemaPair)
	o.head = nil
	o.tail = nil

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return fmt.Errorf("expected JSON object for schema properties, got %v", tok)
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := kt.(string)
		if !ok {
			return fmt.Errorf("expected string key in schema properties, got %v", kt)
		}
		var val *JSONSchema
		if err := dec.Decode(&val); err != nil {
			return err
		}
		o.Set(key, val)
	}
	end, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := end.(json.Delim); !ok || d != '}' {
		return fmt.Errorf("expected end of JSON object for schema properties, got %v", end)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("unexpected trailing token in schema properties: %v", err)
	}
	return nil
}

// JSONSchema represents a JSON Schema 2020-12 document or boolean schema.
type JSONSchema struct {
	Version              string                 `json:"$schema,omitempty"`
	ID                   string                 `json:"$id,omitempty"`
	Anchor               string                 `json:"$anchor,omitempty"`
	Ref                  string                 `json:"$ref,omitempty"`
	DynamicRef           string                 `json:"$dynamicRef,omitempty"`
	Definitions          map[string]*JSONSchema `json:"$defs,omitempty"`
	Comments             string                 `json:"$comment,omitempty"`
	AllOf                []*JSONSchema          `json:"allOf,omitempty"`
	AnyOf                []*JSONSchema          `json:"anyOf,omitempty"`
	OneOf                []*JSONSchema          `json:"oneOf,omitempty"`
	Not                  *JSONSchema            `json:"not,omitempty"`
	If                   *JSONSchema            `json:"if,omitempty"`
	Then                 *JSONSchema            `json:"then,omitempty"`
	Else                 *JSONSchema            `json:"else,omitempty"`
	DependentSchemas     map[string]*JSONSchema `json:"dependentSchemas,omitempty"`
	PrefixItems          []*JSONSchema          `json:"prefixItems,omitempty"`
	Items                *JSONSchema            `json:"items,omitempty"`
	Contains             *JSONSchema            `json:"contains,omitempty"`
	Properties           *OrderedSchemas        `json:"properties,omitempty"`
	PatternProperties    map[string]*JSONSchema `json:"patternProperties,omitempty"`
	AdditionalProperties *JSONSchema            `json:"additionalProperties,omitempty"`
	PropertyNames        *JSONSchema            `json:"propertyNames,omitempty"`

	// Type and TypeEnhanced both serialize to the "type" keyword and are mutually exclusive.
	Type         string   `json:"-"`
	TypeEnhanced []string `json:"-"`

	Enum              []any               `json:"enum,omitempty"`
	Const             any                 `json:"const,omitempty"`
	MultipleOf        json.Number         `json:"multipleOf,omitempty"`
	Maximum           json.Number         `json:"maximum,omitempty"`
	ExclusiveMaximum  json.Number         `json:"exclusiveMaximum,omitempty"`
	Minimum           json.Number         `json:"minimum,omitempty"`
	ExclusiveMinimum  json.Number         `json:"exclusiveMinimum,omitempty"`
	MaxLength         *uint64             `json:"maxLength,omitempty"`
	MinLength         *uint64             `json:"minLength,omitempty"`
	Pattern           string              `json:"pattern,omitempty"`
	MaxItems          *uint64             `json:"maxItems,omitempty"`
	MinItems          *uint64             `json:"minItems,omitempty"`
	UniqueItems       bool                `json:"uniqueItems,omitempty"`
	MaxContains       *uint64             `json:"maxContains,omitempty"`
	MinContains       *uint64             `json:"minContains,omitempty"`
	MaxProperties     *uint64             `json:"maxProperties,omitempty"`
	MinProperties     *uint64             `json:"minProperties,omitempty"`
	Required          []string            `json:"required,omitempty"`
	DependentRequired map[string][]string `json:"dependentRequired,omitempty"`
	Format            string              `json:"format,omitempty"`
	ContentEncoding   string              `json:"contentEncoding,omitempty"`
	ContentMediaType  string              `json:"contentMediaType,omitempty"`
	ContentSchema     *JSONSchema         `json:"contentSchema,omitempty"`
	Title             string              `json:"title,omitempty"`
	Description       string              `json:"description,omitempty"`
	Default           any                 `json:"default,omitempty"`
	Deprecated        bool                `json:"deprecated,omitempty"`
	ReadOnly          bool                `json:"readOnly,omitempty"`
	WriteOnly         bool                `json:"writeOnly,omitempty"`
	Examples          []any               `json:"examples,omitempty"`

	Extras map[string]any `json:"-"`

	boolean *bool
}

type schemaTypeUnion struct {
	Type         string
	TypeEnhanced []string
}

func (t *schemaTypeUnion) MarshalJSON() ([]byte, error) {
	if t.Type != "" && t.TypeEnhanced != nil {
		return nil, fmt.Errorf("'Type' and 'TypeEnhanced' cannot be set at the same time")
	}
	if t.TypeEnhanced != nil {
		return json.Marshal(t.TypeEnhanced)
	}
	return json.Marshal(t.Type)
}

func (t *schemaTypeUnion) UnmarshalJSON(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	var val any
	if err := json.Unmarshal(data, &val); err != nil {
		return err
	}
	switch v := val.(type) {
	case string:
		t.Type = v
	case []any:
		t.TypeEnhanced = make([]string, len(v))
		for i, elem := range v {
			str, ok := elem.(string)
			if !ok {
				return fmt.Errorf("keyword 'type' must be of type 'string' or '[]string'")
			}
			t.TypeEnhanced[i] = str
		}
	default:
		return fmt.Errorf("keyword 'type' must be of type 'string' or '[]string'")
	}
	return nil
}

// MarshalJSON encodes boolean schemas and empty &JSONSchema{} as literal booleans,
// preserving exact keyword names, omitempty behavior, and ordered Properties.
func (t *JSONSchema) MarshalJSON() ([]byte, error) {
	if t == nil {
		return []byte("null"), nil
	}
	if t.boolean != nil {
		if *t.boolean {
			return []byte("true"), nil
		}
		return []byte("false"), nil
	}
	if reflect.DeepEqual(&JSONSchema{}, t) {
		return []byte("true"), nil
	}

	type schemaAlt JSONSchema
	var tu *schemaTypeUnion
	if t.Type != "" || len(t.TypeEnhanced) > 0 {
		tu = &schemaTypeUnion{Type: t.Type, TypeEnhanced: t.TypeEnhanced}
	}
	s := struct {
		*schemaAlt
		TypeUnion *schemaTypeUnion `json:"type,omitempty"`
	}{
		schemaAlt: (*schemaAlt)(t),
		TypeUnion: tu,
	}
	b, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	if len(t.Extras) == 0 {
		return b, nil
	}
	var present map[string]json.RawMessage
	if len(b) > 2 {
		if err := json.Unmarshal(b, &present); err != nil {
			return nil, err
		}
	}
	extras := make(map[string]any, len(t.Extras))
	for k, v := range t.Extras {
		if _, exists := present[k]; !exists {
			extras[k] = v
		}
	}
	if len(extras) == 0 {
		return b, nil
	}
	m, err := json.Marshal(extras)
	if err != nil {
		return nil, err
	}
	if len(b) == 2 {
		return m, nil
	}
	b[len(b)-1] = ','
	return append(b, m[1:]...), nil
}

// UnmarshalJSON decodes either a boolean JSON Schema or a schema object.
func (t *JSONSchema) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*t = JSONSchema{}
		return nil
	}
	if bytes.Equal(trimmed, []byte("true")) {
		*t = JSONSchema{boolean: boolPtr(true)}
		return nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		*t = JSONSchema{boolean: boolPtr(false)}
		return nil
	}

	type schemaAlt JSONSchema
	*t = JSONSchema{}
	s := struct {
		*schemaAlt
		TypeUnion *schemaTypeUnion `json:"type"`
	}{
		schemaAlt: (*schemaAlt)(t),
		TypeUnion: &schemaTypeUnion{},
	}
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return err
	}
	if s.TypeUnion == nil {
		return fmt.Errorf("keyword 'type' must be of type 'string' or '[]string'")
	}
	t.Type = s.TypeUnion.Type
	t.TypeEnhanced = s.TypeUnion.TypeEnhanced

	var raw map[string]any
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return err
	}
	for k, v := range raw {
		if _, known := knownSchemaKeywords[k]; known {
			continue
		}
		if t.Extras == nil {
			t.Extras = make(map[string]any)
		}
		t.Extras[k] = v
	}
	return nil
}
