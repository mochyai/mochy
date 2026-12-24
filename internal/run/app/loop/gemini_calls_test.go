package loop_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/toolrt"
)

// geminiUpstream is a Gemini API that answers the n-th request with the
// n-th stream and records each request's body.
type geminiUpstream struct {
	mu      sync.Mutex
	streams []string
	bodies  [][]byte
}

func (g *geminiUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	g.mu.Lock()
	i := len(g.bodies)
	g.bodies = append(g.bodies, body)
	g.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	io.WriteString(w, g.streams[min(i, len(g.streams)-1)])
}

// geminiModels binds the Gemini row on srv, from one origin. With giveUp,
// a stream that fails reaches the loop as a failure the model context
// gave up on, as model/app hands it on.
type geminiModels struct {
	srv    *httptest.Server
	giveUp bool
}

func (g geminiModels) Bind(ctx context.Context, _ modelapp.CallSpec) (modelapp.Bound, error) {
	m, err := protocol.Models{}.New(ctx, modeldomain.FormatGoogle, modelapp.ModelConfig{BaseURL: g.srv.URL,
		Upstream: "gemini-3.8-flash", Origin: "ch-1/gemini-3.8-flash"}, g.srv.Client().Transport)
	if err != nil || !g.giveUp {
		return modelapp.Bound{Model: m}, err
	}
	return modelapp.Bound{Model: givenUp{m}}, nil
}

// givenUp is a model whose stream ends, on any failure, with a model
// failure the loop ends the round on.
type givenUp struct{ einomodel.ToolCallingChatModel }

func (g givenUp) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	m, err := g.ToolCallingChatModel.WithTools(tools)
	return givenUp{m}, err
}

func (g givenUp) Stream(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	sr, err := g.ToolCallingChatModel.Stream(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	r, w := schema.Pipe[*schema.Message](1)
	go func() {
		defer w.Close()
		defer sr.Close()
		for {
			m, err := sr.Recv()
			switch {
			case err == io.EOF:
				return
			case err != nil:
				w.Send(nil, modelFailure{kind: runevent.FailureUnavailable})
				return
			case w.Send(m, nil):
				return
			}
		}
	}()
	return r, nil
}

func geminiEvents(chunks ...string) string {
	var b strings.Builder
	for _, c := range chunks {
		fmt.Fprintf(&b, "data: %s\n\n", c)
	}
	return b.String()
}

// Parallel calls of one tool that arrive over two chunks, the first signed,
// are three calls end to end: three cards, each with its own arguments;
// three stored calls with the ids the cards showed and the first one's
// signature; three results, each its own call's; and the next request
// sends the three calls back, the first with its signature and the others
// with none, and their results in order, as one content.
func TestGeminiParallelCallsAcrossChunks(t *testing.T) {
	t.Parallel()
	sig := base64.StdEncoding.EncodeToString([]byte("sa"))
	call := func(p, sig string) string {
		s := `{"functionCall":{"name":"Read","args":{"p":"` + p + `"}}`
		if sig != "" {
			s += `,"thoughtSignature":"` + sig + `"`
		}
		return s + "}"
	}
	up := &geminiUpstream{streams: []string{
		geminiEvents(`{"candidates":[{"content":{"role":"model","parts":[`+call("a", sig)+`]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[`+call("b", "")+`,`+call("c", "")+`]},"finishReason":"STOP"}]}`),
		geminiEvents(`{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}]}`),
	}}
	srv := httptest.NewServer(up)
	t.Cleanup(srv.Close)
	h := newMemHarness(t)
	if err := protocol.RegisterExtras(h.mem.d.Registry); err != nil {
		t.Fatal(err)
	}
	h.ports = func(p *app.Ports) { p.Models = geminiModels{srv: srv} }
	h.tool("Read", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		var args struct{ P string }
		if err := json.Unmarshal([]byte(inv.Args), &args); err != nil {
			return toolrt.Outcome{}, err
		}
		return toolrt.Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText,
			Text: "file " + args.P}}}}, nil
	})
	h.mustDrive(app.Ended)

	var cards []string
	args := map[string]string{}
	for _, c := range h.mem.Chunks() {
		switch c.Event.Type {
		case runevent.ToolCallStart:
			cards = append(cards, c.Event.ToolCallID)
		case runevent.ToolCallArgs:
			args[c.Event.ToolCallID] += c.Event.Delta
		}
	}
	if len(cards) != 3 {
		t.Fatalf("cards %v", cards)
	}
	for i, p := range []string{"a", "b", "c"} {
		if args[cards[i]] != `{"p":"`+p+`"}` {
			t.Fatalf("card %d (%s) shows %q", i, cards[i], args[cards[i]])
		}
	}
	var reply *msg.Node
	results := map[string]string{}
	for _, n := range h.mem.History().View.Entries {
		wn, ok := n.Entry.(wire.Node)
		if !ok {
			continue
		}
		mn, err := msg.FromWire(h.mem.d.Registry, wn)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case mn.Msg.Role == schema.Assistant && len(mn.Msg.ToolCalls) > 0:
			reply = &mn
		case mn.Msg.Role == schema.Tool:
			results[mn.Msg.ToolCallID] = mn.Msg.Content
		}
	}
	if reply == nil || len(reply.Msg.ToolCalls) != 3 {
		t.Fatalf("stored reply %+v", reply)
	}
	sigs, _ := reply.Msg.Extra["gemini_call_signatures"].(map[string][]byte)
	for i, c := range reply.Msg.ToolCalls {
		p := string(rune('a' + i))
		if c.ID != cards[i] || c.Function.Arguments != `{"p":"`+p+`"}` || !strings.Contains(results[c.ID], "file "+p) {
			t.Fatalf("stored call %d %+v, result %q", i, c, results[c.ID])
		}
	}
	if len(sigs) != 1 || string(sigs[cards[0]]) != "sa" {
		t.Fatalf("stored signatures %v", sigs)
	}

	up.mu.Lock()
	second := up.bodies[1]
	up.mu.Unlock()
	var body struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				FunctionCall *struct {
					Args map[string]string `json:"args"`
				} `json:"functionCall"`
				FunctionResponse *struct {
					Response map[string]any `json:"response"`
				} `json:"functionResponse"`
				ThoughtSignature string `json:"thoughtSignature"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(second, &body); err != nil {
		t.Fatal(err)
	}
	var calls, outputs []string
	var signed []string
	for _, c := range body.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				calls = append(calls, p.FunctionCall.Args["p"])
				signed = append(signed, p.ThoughtSignature)
			}
			if p.FunctionResponse != nil {
				outputs = append(outputs, fmt.Sprint(p.FunctionResponse.Response["output"]))
			}
		}
	}
	if strings.Join(calls, ",") != "a,b,c" || signed[0] != sig || signed[1] != "" || signed[2] != "" {
		t.Fatalf("second request calls %v signatures %v: %s", calls, signed, second)
	}
	if len(outputs) != 3 || !strings.Contains(outputs[0], "file a") || !strings.Contains(outputs[1], "file b") ||
		!strings.Contains(outputs[2], "file c") {
		t.Fatalf("second request results %v: %s", outputs, second)
	}
}

// A call's arguments reach the tool as the model wrote them, numbers in
// their own spelling and precision, and go back so in the next request.
func TestGeminiToolGetsItsArgumentsAsWritten(t *testing.T) {
	t.Parallel()
	const args = `{"n":9007199254740993,"f":1.0}`
	up := &geminiUpstream{streams: []string{
		geminiEvents(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"Count","args":` + args +
			`}}]},"finishReason":"STOP"}]}`),
		geminiEvents(`{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}]}`),
	}}
	srv := httptest.NewServer(up)
	t.Cleanup(srv.Close)
	h := newMemHarness(t)
	if err := protocol.RegisterExtras(h.mem.d.Registry); err != nil {
		t.Fatal(err)
	}
	h.ports = func(p *app.Ports) { p.Models = geminiModels{srv: srv} }
	var got []string
	h.tool("Count", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		got = append(got, inv.Args)
		return toolrt.Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ok"}}}}, nil
	})
	h.mustDrive(app.Ended)
	if len(got) != 1 || got[0] != args {
		t.Fatalf("the tool got %q, want %q", got, args)
	}
	up.mu.Lock()
	second := string(up.bodies[1])
	up.mu.Unlock()
	if !strings.Contains(second, `"args":{"f":1.0,"n":9007199254740993}`) {
		t.Fatalf("second request %s", second)
	}
}

// A Gemini stream cut after a signed call, a failure the model context
// gave up on, leaves the call in the round's incomplete node with its
// signature under the call's id. Continuing does not show the model the
// cut round: it answers again, and the next request holds only what came
// before, never the cut call.
func TestGeminiCutCallIsKeptNotReplayed(t *testing.T) {
	t.Parallel()
	sig := base64.StdEncoding.EncodeToString([]byte("sa"))
	up := &geminiUpstream{streams: []string{
		geminiEvents(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"Read","args":{"p":"a"}},` +
			`"thoughtSignature":"` + sig + `"}]}}]}`),
		geminiEvents(`{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}]}`),
	}}
	srv := httptest.NewServer(up)
	t.Cleanup(srv.Close)
	h := newMemHarness(t)
	if err := protocol.RegisterExtras(h.mem.d.Registry); err != nil {
		t.Fatal(err)
	}
	h.ports = func(p *app.Ports) { p.Models = geminiModels{srv: srv, giveUp: true} }
	h.tool("Read", idem, reply("file"))
	if res := h.mustDrive(app.Ended); res.Outcome.Failure != runevent.FailureUnavailable {
		t.Fatalf("outcome %+v", res.Outcome)
	}
	var cut *msg.Node
	for _, n := range h.mem.History().View.Entries {
		wn, ok := n.Entry.(wire.Node)
		if !ok {
			continue
		}
		mn, err := msg.FromWire(h.mem.d.Registry, wn)
		if err != nil {
			t.Fatal(err)
		}
		if mn.Msg.Role == schema.Assistant {
			cut = &mn
		}
	}
	if cut == nil || !cut.Meta.Incomplete || len(cut.Msg.ToolCalls) != 1 || h.execCount("Read") != 0 {
		t.Fatalf("cut round %+v, Read ran %d", cut, h.execCount("Read"))
	}
	sigs, _ := cut.Msg.Extra["gemini_call_signatures"].(map[string][]byte)
	if len(sigs) != 1 || string(sigs[cut.Msg.ToolCalls[0].ID]) != "sa" {
		t.Fatalf("cut round's signatures %v for call %s", sigs, cut.Msg.ToolCalls[0].ID)
	}

	if _, err := h.driveRun(context.Background(), "r2", false); err != nil {
		t.Fatal(err)
	}
	up.mu.Lock()
	second := up.bodies[1]
	up.mu.Unlock()
	var body struct {
		Contents []json.RawMessage `json:"contents"`
	}
	if err := json.Unmarshal(second, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Contents) != 2 || string(body.Contents[1]) != `{"parts":[{"text":"hello"}],"role":"user"}` {
		t.Fatalf("continued request %s", second)
	}
}
