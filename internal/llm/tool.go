package llm

import (
	"context"
	"sort"
)

// DataType names a JSON Schema primitive or container type for tool parameters.
type DataType string

const (
	Object  DataType = "object"
	Number  DataType = "number"
	Integer DataType = "integer"
	String  DataType = "string"
	Array   DataType = "array"
	Null    DataType = "null"
	Boolean DataType = "boolean"
)

// ToolChoice controls how the model may invoke supplied tools.
type ToolChoice string

const (
	ToolChoiceForbidden ToolChoice = "forbidden"
	ToolChoiceAllowed   ToolChoice = "allowed"
	ToolChoiceForced    ToolChoice = "forced"
)

// ParameterInfo describes one tool parameter in compact map form.
type ParameterInfo struct {
	Type      DataType
	ElemInfo  *ParameterInfo
	SubParams map[string]*ParameterInfo
	Desc      string
	Enum      []string
	Required  bool
}

// ParamsOneOf holds a tool's parameter schema as either a ParameterInfo map or
// a full JSONSchema. Nil indicates a tool that takes no parameters.
type ParamsOneOf struct {
	params     map[string]*ParameterInfo
	jsonschema *JSONSchema
}

// NewParamsOneOfByParams constructs a ParamsOneOf from a ParameterInfo map.
func NewParamsOneOfByParams(params map[string]*ParameterInfo) *ParamsOneOf {
	return &ParamsOneOf{params: params}
}

// NewParamsOneOfByJSONSchema constructs a ParamsOneOf from a JSONSchema.
func NewParamsOneOfByJSONSchema(s *JSONSchema) *ParamsOneOf {
	return &ParamsOneOf{jsonschema: s}
}

// ToJSONSchema converts p into a JSONSchema. A non-nil empty params map yields
// {"type":"object","properties":{}} with omitted empty required; enum order is
// preserved verbatim and object property keys are sorted.
func (p *ParamsOneOf) ToJSONSchema() (*JSONSchema, error) {
	if p == nil {
		return nil, nil
	}
	if p.params != nil {
		sc := &JSONSchema{
			Properties: NewOrderedSchemas(),
			Type:       string(Object),
			Required:   make([]string, 0, len(p.params)),
		}
		keys := sortedKeys(p.params)
		for _, k := range keys {
			v := p.params[k]
			if v == nil {
				continue
			}
			sc.Properties.Set(k, paramInfoToJSONSchema(v))
			if v.Required {
				sc.Required = append(sc.Required, k)
			}
		}
		return sc, nil
	}
	return p.jsonschema, nil
}

func paramInfoToJSONSchema(info *ParameterInfo) *JSONSchema {
	if info == nil {
		return &JSONSchema{}
	}
	js := &JSONSchema{
		Type:        string(info.Type),
		Description: info.Desc,
	}
	if len(info.Enum) > 0 {
		js.Enum = make([]any, len(info.Enum))
		for i, v := range info.Enum {
			js.Enum[i] = v
		}
	}
	if info.ElemInfo != nil {
		js.Items = paramInfoToJSONSchema(info.ElemInfo)
	}
	if len(info.SubParams) > 0 {
		required := make([]string, 0, len(info.SubParams))
		js.Properties = NewOrderedSchemas()
		for _, k := range sortedKeys(info.SubParams) {
			v := info.SubParams[k]
			if v == nil {
				continue
			}
			js.Properties.Set(k, paramInfoToJSONSchema(v))
			if v.Required {
				required = append(required, k)
			}
		}
		js.Required = required
	}
	return js
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ToolInfo describes a tool exposed to a chat model.
type ToolInfo struct {
	Name  string
	Desc  string
	Extra map[string]any
	*ParamsOneOf
}

// BaseTool exposes tool metadata to a chat model.
type BaseTool interface {
	Info(ctx context.Context) (*ToolInfo, error)
}

// InvokableTool executes a tool call with JSON-encoded arguments.
type InvokableTool interface {
	BaseTool
	InvokableRun(ctx context.Context, argumentsInJSON string, opts ...ToolOption) (string, error)
}

// ToolOption carries implementation-specific options for InvokableTool calls.
type ToolOption struct {
	implSpecificOptFn any
}

// WrapToolImplOptFn wraps a typed implementation-specific setter into a ToolOption.
func WrapToolImplOptFn[T any](optFn func(*T)) ToolOption {
	return ToolOption{implSpecificOptFn: optFn}
}

// GetToolImplOptions applies matching implementation-specific setters in opts onto base.
func GetToolImplOptions[T any](base *T, opts ...ToolOption) *T {
	if base == nil {
		base = new(T)
	}
	for i := range opts {
		if optFn, ok := opts[i].implSpecificOptFn.(func(*T)); ok && optFn != nil {
			optFn(base)
		}
	}
	return base
}
