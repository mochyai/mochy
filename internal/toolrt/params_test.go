package toolrt_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/toolrt"
)

func sample() map[string]*llm.ParameterInfo {
	leaf := &llm.ParameterInfo{Type: llm.Object, SubParams: map[string]*llm.ParameterInfo{
		"label": {Type: llm.String, Desc: "shown", Required: true},
	}}
	return map[string]*llm.ParameterInfo{
		"path":  {Type: llm.String, Desc: "a file", Required: true},
		"mode":  {Type: llm.String, Enum: []string{"a", "b"}},
		"tags":  {Type: llm.Array, ElemInfo: &llm.ParameterInfo{Type: llm.String}},
		"opts":  {Type: llm.Object, SubParams: map[string]*llm.ParameterInfo{"deep": {Type: llm.Object, SubParams: map[string]*llm.ParameterInfo{"n": {Type: llm.Integer}}}}},
		"items": {Type: llm.Array, Required: true, ElemInfo: leaf},
		"grid":  {Type: llm.Array, ElemInfo: &llm.ParameterInfo{Type: llm.Array, ElemInfo: leaf}},
		"empty": {Type: llm.Object},
	}
}

func asMap(t *testing.T, p *llm.ParamsOneOf) map[string]any {
	t.Helper()
	js, err := p.ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(js)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func at(m map[string]any, path ...string) map[string]any {
	for _, k := range path {
		m = m[k].(map[string]any)
	}
	return m
}

// Params is the schema for the same params with additionalProperties false on
// every object, at any depth, and nothing else changed.
func TestParamsClosesEveryObject(t *testing.T) {
	want := asMap(t, llm.NewParamsOneOfByParams(sample()))
	for _, path := range [][]string{
		{},
		{"properties", "opts"},
		{"properties", "opts", "properties", "deep"},
		{"properties", "items", "items"},
		{"properties", "grid", "items", "items"},
		{"properties", "empty"},
	} {
		at(want, path...)["additionalProperties"] = false
	}
	got := asMap(t, toolrt.Params(sample()))
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Fatalf("Params:\n%s\nwant:\n%s", g, w)
	}
}

// A tool without parameters is a closed empty object.
func TestParamsEmpty(t *testing.T) {
	got := asMap(t, toolrt.Params(map[string]*llm.ParameterInfo{}))
	if got["type"] != "object" || got["additionalProperties"] != false {
		t.Fatalf("Params({}) = %v", got)
	}
}
