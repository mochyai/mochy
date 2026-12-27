package llm

import (
	"encoding/json"
	"testing"
)

func TestModelOptions(t *testing.T) {
	temp := float32(0.5)
	maxTok := 256
	topP := float32(0.9)
	choice := ToolChoiceForced
	opts := []ModelOption{
		nil,
		func(o *Options) { o.Temperature = &temp },
		func(o *Options) { o.MaxTokens = &maxTok },
		func(o *Options) { o.TopP = &topP },
		func(o *Options) { o.Stop = []string{"END"} },
		func(o *Options) { o.Tools = []*ToolInfo{} },
		func(o *Options) { o.ToolChoice = &choice; o.AllowedToolNames = []string{"Read"} },
	}
	common := GetCommonOptions(nil, opts...)
	if common.Temperature == nil || *common.Temperature != 0.5 ||
		common.MaxTokens == nil || *common.MaxTokens != 256 ||
		common.TopP == nil || *common.TopP != 0.9 ||
		len(common.Stop) != 1 || common.Stop[0] != "END" ||
		common.Tools == nil || len(common.Tools) != 0 ||
		common.ToolChoice == nil || *common.ToolChoice != ToolChoiceForced ||
		len(common.AllowedToolNames) != 1 || common.AllowedToolNames[0] != "Read" {
		t.Fatalf("common options = %+v", common)
	}
}

func TestToolOptions(t *testing.T) {
	type alpha struct{ v int }
	type beta struct{ s string }
	optA := WrapToolImplOptFn(func(a *alpha) { a.v = 7 })
	optB := WrapToolImplOptFn(func(b *beta) { b.s = "hi" })
	if got := GetToolImplOptions(&alpha{}, optA, optB); got.v != 7 {
		t.Fatalf("alpha = %+v", got)
	}
	if got := GetToolImplOptions(&beta{}, optA, optB); got.s != "hi" {
		t.Fatalf("beta = %+v", got)
	}
}

func TestParamsOneOfToJSONSchemaAndOrder(t *testing.T) {
	// Non-nil empty params map yields {"properties":{},"type":"object"} with required omitted.
	emptyJS, err := NewParamsOneOfByParams(map[string]*ParameterInfo{}).ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(emptyJS)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"properties":{},"type":"object"}`; string(b) != want {
		t.Fatalf("empty params JSON = %s, want %s", b, want)
	}

	// Preserve enum order and required order (sorted param keys, unsorted enum values).
	p := NewParamsOneOfByParams(map[string]*ParameterInfo{
		"zeta":  {Type: String, Enum: []string{"z", "a", "m"}, Required: true, Desc: "mode"},
		"alpha": {Type: Integer, Required: true},
		"mid":   {Type: Object, SubParams: map[string]*ParameterInfo{"k": {Type: Boolean}}},
	})
	js, err := p.ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(js)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"properties":{"alpha":{"type":"integer"},"mid":{"properties":{"k":{"type":"boolean"}},"type":"object"},"zeta":{"enum":["z","a","m"],"description":"mode","type":"string"}},"required":["alpha","zeta"],"type":"object"}`; string(raw) != want {
		t.Fatalf("params JSON:\ngot  %s\nwant %s", raw, want)
	}

	// Nil parameter entries in params and SubParams are skipped cleanly without panicking.
	withNil := NewParamsOneOfByParams(map[string]*ParameterInfo{
		"nilParam": nil,
		"obj": {
			Type:      Object,
			SubParams: map[string]*ParameterInfo{"nilSub": nil, "ok": {Type: String, Required: true}},
		},
	})
	njs, err := withNil.ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	nb, err := json.Marshal(njs)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"properties":{"obj":{"properties":{"ok":{"type":"string"}},"required":["ok"],"type":"object"}},"type":"object"}`; string(nb) != want {
		t.Fatalf("nil-guarded params JSON = %s, want %s", nb, want)
	}
}
