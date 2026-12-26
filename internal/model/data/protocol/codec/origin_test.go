package codec

import (
	"context"
	"maps"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// echo records the input it is given and replies with fixed chunks.
type echo struct {
	got    []*schema.Message
	chunks []*schema.Message
	tools  []*schema.ToolInfo
}

func (e *echo) Generate(_ context.Context, in []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	e.got = in
	return &schema.Message{Role: schema.Assistant, Content: "x"}, nil
}

func (e *echo) Stream(_ context.Context, in []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	e.got = in
	return schema.StreamReaderFromArray(e.chunks), nil
}

func (e *echo) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return &echo{chunks: e.chunks, tools: tools}, nil
}

func TestStripForeignExtras(t *testing.T) {
	t.Parallel()
	own := &schema.Message{Role: schema.Assistant, Content: "a", Extra: map[string]any{OriginKey: "ch-1/m", "sig": "s1"}}
	foreign := &schema.Message{Role: schema.Assistant, Content: "b", Extra: map[string]any{OriginKey: "ch-2/m", "sig": "s2"}}
	unmarked := &schema.Message{Role: schema.User, Content: "c", Extra: map[string]any{"sig": "s3"}}
	plain := schema.UserMessage("d")
	input := []*schema.Message{own, foreign, unmarked, plain}
	before := maps.Clone(foreign.Extra)

	e := &echo{}
	m := &originModel{inner: e, origin: "ch-1/m"}
	if _, err := m.Generate(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	if e.got[0] != own || e.got[3] != plain {
		t.Fatal("messages without foreign Extras were copied")
	}
	if e.got[1].Extra != nil || e.got[2].Extra != nil || e.got[1].Content != "b" {
		t.Fatalf("foreign Extras reached the client: %v %v", e.got[1].Extra, e.got[2].Extra)
	}
	if input[1] != foreign || !maps.Equal(foreign.Extra, before) {
		t.Fatal("caller's input was modified")
	}
	clean := []*schema.Message{own, plain}
	if _, err := m.Generate(context.Background(), clean); err != nil || &e.got[0] != &clean[0] {
		t.Fatal("input without foreign Extras was not passed through as is")
	}
}

func TestOriginOnFirstChunk(t *testing.T) {
	t.Parallel()
	e := &echo{chunks: []*schema.Message{{Role: schema.Assistant, Content: "a"},
		{Role: schema.Assistant, Content: "b", Extra: map[string]any{"k": "v"}}}}
	m, err := (&originModel{inner: e, origin: "ch-1/m"}).WithTools([]*schema.ToolInfo{{Name: "t"}})
	if err != nil || len(m.(*originModel).inner.(*echo).tools) != 1 {
		t.Fatalf("WithTools: %v", err)
	}
	sr, err := m.Stream(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var chunks []*schema.Message
	for {
		c, err := sr.Recv()
		if err != nil {
			break
		}
		chunks = append(chunks, c)
	}
	if chunks[0].Extra[OriginKey] != "ch-1/m" || chunks[1].Extra[OriginKey] != nil {
		t.Fatalf("origins %v %v", chunks[0].Extra, chunks[1].Extra)
	}
	full, err := schema.ConcatMessages(chunks)
	if err != nil || full.Extra[OriginKey] != "ch-1/m" || full.Extra["k"] != "v" {
		t.Fatalf("concat = %+v, %v", full, err)
	}
}

// Replies record the endpoint print beside the origin, once per stream;
// an input of this origin that records another print loses its Extras,
// and one written before prints existed is judged by origin alone.
func TestEndpointPrintGuardsReplay(t *testing.T) {
	t.Parallel()
	e := &echo{chunks: []*schema.Message{{Role: schema.Assistant, Content: "a"}, {Role: schema.Assistant, Content: "b"}}}
	m := &originModel{inner: e, origin: "ch-1/m", endpoint: "p1"}
	out, err := m.Generate(context.Background(), nil)
	if err != nil || out.Extra[EndpointKey] != "p1" || out.Extra[OriginKey] != "ch-1/m" {
		t.Fatalf("Generate extras = %v, %v", out.Extra, err)
	}
	sr, err := m.Stream(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var marked int
	for {
		c, err := sr.Recv()
		if err != nil {
			break
		}
		if _, ok := c.Extra[EndpointKey]; ok {
			marked++
		}
	}
	if marked != 1 {
		t.Fatalf("stream marked the print on %d chunks, want 1", marked)
	}

	same := &schema.Message{Role: schema.Assistant, Extra: map[string]any{OriginKey: "ch-1/m", EndpointKey: "p1", "sig": "s1"}}
	moved := &schema.Message{Role: schema.Assistant, Extra: map[string]any{OriginKey: "ch-1/m", EndpointKey: "p0", "sig": "s2"}}
	older := &schema.Message{Role: schema.Assistant, Extra: map[string]any{OriginKey: "ch-1/m", "sig": "s3"}}
	if _, err := m.Generate(context.Background(), []*schema.Message{same, moved, older}); err != nil {
		t.Fatal(err)
	}
	if e.got[0] != same || e.got[2] != older {
		t.Fatal("Extras of this origin and endpoint, or of no recorded endpoint, were removed")
	}
	if e.got[1].Extra != nil {
		t.Fatalf("Extras recorded at another endpoint reached the client: %v", e.got[1].Extra)
	}
}

func TestEndpointPrintFollowsConfiguration(t *testing.T) {
	t.Parallel()
	base := EndpointPrint("openairesponses", "https://a.example/v1", "")
	cases := map[string]string{
		"other base":     EndpointPrint("openairesponses", "https://b.example/v1", ""),
		"other format":   EndpointPrint("openai", "https://a.example/v1", ""),
		"full endpoint":  EndpointPrint("openairesponses", "https://a.example/v1", "https://a.example/v1/{model}:{method}"),
		"default (none)": EndpointPrint("openairesponses", "", ""),
	}
	for name, p := range cases {
		if p == base {
			t.Errorf("%s: print equals the base print", name)
		}
	}
	if EndpointPrint("openairesponses", "https://a.example/v1", "") != base {
		t.Error("the same configuration printed differently")
	}
	if EndpointPrint("google", "https://x", "https://e/{model}:{method}") != EndpointPrint("google", "https://y", "https://e/{model}:{method}") {
		t.Error("a full endpoint does not replace the base")
	}
	if strings.Contains(base, "example") || len(base) != 24 {
		t.Errorf("print %q is not a fixed-size digest", base)
	}
}
