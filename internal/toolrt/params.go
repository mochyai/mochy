package toolrt

import (
	"fmt"

	"github.com/mochyai/mochy/internal/llm"
)

// Params is the parameter schema of a tool built from params: the JSON Schema
// for them with every object level closed (additionalProperties false). A
// strict model then rejects an argument the tool does not declare instead of
// the tool silently ignoring it. Every tool builds its parameters here.
func Params(params map[string]*llm.ParameterInfo) *llm.ParamsOneOf {
	return llm.NewParamsOneOfByJSONSchema(Schema(params))
}

// Schema is Params' JSON Schema, for a tool that adds a keyword
// ParameterInfo cannot express before it wraps the schema itself.
func Schema(params map[string]*llm.ParameterInfo) *llm.JSONSchema {
	js, err := llm.NewParamsOneOfByParams(params).ToJSONSchema()
	if err != nil {
		// Params conversion does not fail; a tool's schema is fixed
		// at build time, so this is a programming error.
		panic(fmt.Sprintf("toolrt: tool parameters: %v", err))
	}
	closeObjects(js)
	return js
}

// closeObjects closes s and every object below it. Params' schemas nest
// only through properties and array items.
func closeObjects(s *llm.JSONSchema) {
	if s == nil {
		return
	}
	if s.Type == string(llm.Object) {
		s.AdditionalProperties = llm.FalseSchema
	}
	if s.Properties != nil {
		for p := s.Properties.Oldest(); p != nil; p = p.Next() {
			closeObjects(p.Value)
		}
	}
	closeObjects(s.Items)
}
