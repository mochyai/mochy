//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// postRaw posts body to path as it is (so it may hold bytes json.Marshal would
// not write) and returns the HTTP status, decoded admission (on 202), or error
// body (on refusal).
func (c *client) postRaw(path string, body []byte) (int, admission, map[string]string) {
	c.t.Helper()
	req := c.request(http.MethodPost, path, nil)
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("POST %s (%d bytes): %v", path, len(body), err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("POST %s body: %v", path, err)
	}
	if resp.StatusCode == http.StatusAccepted {
		var adm admission
		if err := json.Unmarshal(raw, &adm); err != nil {
			c.t.Fatalf("POST %s decode %s: %v", path, raw, err)
		}
		return resp.StatusCode, adm, nil
	}
	var errBody map[string]string
	_ = json.Unmarshal(raw, &errBody)
	return resp.StatusCode, admission{}, errBody
}

// hostileBody builds a raw native POST /api/trees or
// POST /api/branches/{id}/messages body for preset with one user message whose
// text is the JSON string literal textLit (so it may hold bytes json.Marshal
// would not write), and optional extra top-level members spliced in (each
// starting with a comma).
func hostileBody(preset, textLit, extra string) []byte {
	var b strings.Builder
	b.WriteString(`{"key":` + strconv.Quote(key()))
	b.WriteString(`,"message":{"content":` + textLit + `}`)
	b.WriteString(`,"agent":{"preset_id":` + strconv.Quote(preset) + `}` + extra + `}`)
	return []byte(b.String())
}

// hasNUL reports whether any string in the decoded JSON v holds a NUL.
func hasNUL(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.ContainsRune(x, 0)
	case []any:
		for _, e := range x {
			if hasNUL(e) {
				return true
			}
		}
	case map[string]any:
		for k, e := range x {
			if strings.ContainsRune(k, 0) || hasNUL(e) {
				return true
			}
		}
	}
	return false
}

// nested is depth arrays inside each other.
func nested(depth int) string { return strings.Repeat("[", depth) + strings.Repeat("]", depth) }

// upstreamTexts are the message texts of the last chat request up got.
func upstreamTexts(t *testing.T, up *fakeoai.Server) []string {
	t.Helper()
	chat := up.ChatRequests()
	if len(chat) == 0 {
		t.Fatal("the upstream got no chat request")
	}
	last := chat[len(chat)-1].Body
	var req struct {
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(last, &req); err != nil {
		t.Fatalf("upstream body %.200q: %v", last, err)
	}
	var out []string
	for _, m := range req.Messages {
		if s, ok := m.Content.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Hostile input to the native chat admission routes, on both engines. A NUL in
// the user's text and in the model's reply is stored as U+FFFD (a NUL cannot
// be stored in PostgreSQL text and jsonb, and a message that fails to write
// fails the same way on every retry; TestHostileAnswerText has the NUL that
// reaches a tool's display); a NUL escape in a tool call's arguments is only
// text and the run goes on; invalid UTF-8 becomes U+FFFD in the decoder; an
// 8 MB message is accepted; deeply nested JSON and nesting past the decoder's
// limit are refused cleanly with 400 invalid_request. After each, the branch
// takes a follow-up, the list reads, and the server is alive.
func TestHostileChatInput(t *testing.T) {
	t.Parallel()
	const fffd = "\ufffd"
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			up := fakeoai.New(t)
			s := startServer(t, "server", eng.dsn(t), filepath.Join(t.TempDir(), "state"))
			preset := s.configure(up, "todo")
			// run posts body to POST /api/trees and expects a run that finishes with replies.
			run := func(t *testing.T, body []byte, replies ...fakeoai.Reply) admission {
				t.Helper()
				up.Enqueue(replies...)
				code, adm, errBody := s.postRaw("/api/trees", body)
				if code != http.StatusAccepted {
					t.Fatalf("the hostile message: status %d, body %v; want 202", code, errBody)
				}
				s.follow(adm, "").requireSuccess(t)
				return adm
			}
			followUp := func(t *testing.T, branch string) {
				t.Helper()
				up.Enqueue(fakeoai.Text("still here"))
				code, adm, errBody := s.postRaw("/api/branches/"+branch+"/messages", hostileBody(preset, `"and again"`, ""))
				if code != http.StatusAccepted {
					t.Fatalf("the follow-up: status %d, body %v; want 202", code, errBody)
				}
				s.follow(adm, "").requireSuccess(t)
			}

			t.Run("NUL in the user's text", func(t *testing.T) {
				r := run(t, hostileBody(preset, `"a\u0000b"`, ""), fakeoai.Text("ok"))
				if got := texts(s.history(r.Branch)); got != "a"+fffd+"b|ok" {
					t.Fatalf("history = %q", got)
				}
				if got := upstreamTexts(t, up); !strings.Contains(strings.Join(got, "|"), "a"+fffd+"b") {
					t.Fatalf("the model was sent %q", got)
				}
				for _, b := range s.activity() {
					if strings.ContainsRune(b.Title+b.LastMessage, 0) {
						t.Fatalf("the list holds a NUL: %q %q", b.Title, b.LastMessage)
					}
				}
				followUp(t, r.Branch)
			})

			t.Run("NUL in the model's reply", func(t *testing.T) {
				r := run(t, hostileBody(preset, `"say something"`, ""), fakeoai.Text("x\x00y"))
				if got := texts(s.history(r.Branch)); got != "say something|x"+fffd+"y" {
					t.Fatalf("history = %q", got)
				}
				followUp(t, r.Branch)
				if got := upstreamTexts(t, up); !strings.Contains(strings.Join(got, "|"), "x"+fffd+"y") {
					t.Fatalf("the follow-up sent the model %q", got)
				}
			})

			t.Run("a NUL escape in a tool call's arguments", func(t *testing.T) {
				todos := `{"todos":[{"content":"a\u0000b","activeForm":"c\u0000d","status":"in_progress"}]}`
				r := run(t, hostileBody(preset, `"plan it"`, ""),
					fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_todo", Name: "update_plan", Arguments: todos}}}, fakeoai.Text("planned"))
				h := s.history(r.Branch)
				if got := roles(h); got != "user assistant tool assistant" {
					t.Fatalf("history roles = %q", got)
				}
				for _, e := range h {
					var v any
					if err := json.Unmarshal(e.Raw, &v); err != nil {
						t.Fatal(err)
					}
					if hasNUL(v) {
						t.Fatalf("history holds a NUL: %s", e.Raw)
					}
				}
				followUp(t, r.Branch)
			})

			t.Run("invalid UTF-8", func(t *testing.T) {
				lit := []byte(`"a@b"`)
				lit = bytes.Replace(lit, []byte("@"), []byte{0xff, 0xc3}, 1)
				r := run(t, hostileBody(preset, string(lit), ""), fakeoai.Text("ok"))
				if got := texts(s.history(r.Branch)); got != "a"+fffd+fffd+"b|ok" {
					t.Fatalf("history = %q", got)
				}
				followUp(t, r.Branch)
			})

			t.Run("8 MB message", func(t *testing.T) {
				big := strings.Repeat("0123456789abcdef", 8<<20/16)
				r := run(t, hostileBody(preset, strconv.Quote(big), ""), fakeoai.Text("read it"))
				h := s.history(r.Branch)
				if len(h) != 2 || len(h[0].text()) != len(big) || h[0].text() != big {
					t.Fatalf("history: %d entries, first of %d bytes, want the 8 MB message whole", len(h), len(h[0].text()))
				}
				followUp(t, r.Branch)
			})

			t.Run("1000 levels of nesting", func(t *testing.T) {
				deep := nested(1000)
				code, _, errBody := s.postRaw("/api/trees", hostileBody(preset, `"deep"`, `,"state":`+deep))
				if code != http.StatusBadRequest || errBody["error"] != "invalid_request" {
					t.Fatalf("status %d, body %v, want 400 invalid_request", code, errBody)
				}
				r := run(t, hostileBody(preset, `"after deep"`, ""), fakeoai.Text("ok"))
				followUp(t, r.Branch)
			})

			t.Run("nesting past the decoder's limit", func(t *testing.T) {
				raw := []byte(`{"key":` + strconv.Quote(key()) + `,"message":` + nested(20000) + `}`)
				code, _, errBody := s.postRaw("/api/trees", raw)
				if code != http.StatusBadRequest || errBody["error"] != "invalid_request" || !strings.Contains(errBody["message"], "exceeded max depth") {
					t.Fatalf("status %d, body %v, want 400 invalid_request exceeded max depth", code, errBody)
				}
			})

			if code, _ := s.do(http.MethodGet, "/livez", nil); code != http.StatusOK {
				t.Fatalf("/livez = %d after the hostile input", code)
			}
			s.activity()
		})
	}
}

// A NUL in the free text of a user's answer takes two ways: into the
// question's card on the tool result, where JSON writes it as a \u0000
// escape, and into the tool message the model reads. Both are stored as
// U+FFFD, so the history route and the model's next request carry no NUL.
func TestHostileAnswerText(t *testing.T) {
	t.Parallel()
	const fffd = "\ufffd"
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			s, up, adm, st, _ := askScenario(t, eng)
			q := waitPendingQuestion(t, s, adm.Branch)
			s.call(http.MethodPost, "/api/questions/"+q.ID+"/answer", map[string]any{"selections": []any{
				map[string]any{"labels": []string{}, "other": "a\x00b"},
				map[string]any{"labels": []string{"Auth"}}}}, http.StatusOK, nil)
			if es := st.toEnd(t); es[len(es)-1].Type != "RUN_FINISHED" {
				t.Fatalf("run ended with %s", es[len(es)-1].Raw)
			}

			for _, e := range s.history(adm.Branch) {
				var v any
				if err := json.Unmarshal(e.Raw, &v); err != nil {
					t.Fatal(err)
				}
				if hasNUL(v) {
					t.Fatalf("history holds a NUL: %s", e.Raw)
				}
			}
			var card struct {
				Body struct {
					Display struct {
						Ask struct {
							Answers []struct {
								Other string `json:"other"`
							} `json:"answers"`
						} `json:"ask_user_question"`
					} `json:"display"`
				} `json:"body"`
			}
			for _, e := range s.history(adm.Branch) {
				if e.Body.Role == "tool" {
					if err := json.Unmarshal(e.Raw, &card); err != nil {
						t.Fatal(err)
					}
				}
			}
			if a := card.Body.Display.Ask.Answers; len(a) != 2 || a[0].Other != "a"+fffd+"b" {
				t.Fatalf("the card's answers = %+v, want the first to hold %q", a, "a"+fffd+"b")
			}
			reqs := up.Requests()
			if len(reqs) != 2 {
				t.Fatalf("upstream calls = %d, want 2", len(reqs))
			}
			if tool := lastToolMessage(t, reqs[1].Body); !strings.Contains(tool, "a"+fffd+"b") || strings.ContainsRune(tool, 0) {
				t.Fatalf("the model read %q, want the answer with U+FFFD and no NUL", tool)
			}
		})
	}
}
