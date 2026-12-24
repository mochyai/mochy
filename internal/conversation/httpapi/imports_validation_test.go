package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/store"
)

func TestImportRejectsInvalidEnvelope(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		cases := map[string]string{
			"unknown field":       `{"source":"x","unexpected":true,"conversations":[{"idempotency_key":"k","messages":[{"role":"user","content":"x"}]}]}`,
			"unknown field deep":  `{"source":"x","conversations":[{"idempotency_key":"k","messages":[{"role":"user","content":"x","nope":1}]}]}`,
			"empty conversations": `{"source":"x","conversations":[]}`,
			"empty messages":      `{"source":"x","conversations":[{"idempotency_key":"k","messages":[]}]}`,
			"trailing json":       `{"source":"x","conversations":[{"idempotency_key":"k","messages":[{"role":"user","content":"x"}]}]} {}`,
			"blank source":        `{"source":" ","conversations":[{"idempotency_key":"k","messages":[{"role":"user","content":"x"}]}]}`,
			"long source":         `{"source":"` + strings.Repeat("s", 65) + `","conversations":[{"idempotency_key":"k","messages":[{"role":"user","content":"x"}]}]}`,
			"empty key":           `{"source":"x","conversations":[{"idempotency_key":"","messages":[{"role":"user","content":"x"}]}]}`,
			"long key":            `{"source":"x","conversations":[{"idempotency_key":"` + strings.Repeat("k", 129) + `","messages":[{"role":"user","content":"x"}]}]}`,
		}
		for name, body := range cases {
			t.Run(name, func(t *testing.T) {
				rec := f.do("o1", http.MethodPost, "/conversation-imports", body)
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"invalid_import_request"`) {
					t.Fatalf("status %d: %s", rec.Code, rec.Body)
				}
			})
		}
	})
}

func TestImportBatchBoundsAndBodyCap(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		conv := func(key string, n int) string {
			msgs := strings.TrimSuffix(strings.Repeat(`{"role":"user","content":"x"},`, n), ",")
			return `{"idempotency_key":"` + key + `","messages":[` + msgs + `]}`
		}
		batch := func(convs ...string) string {
			return `{"source":"x","conversations":[` + strings.Join(convs, ",") + `]}`
		}
		many := make([]string, 101)
		for i := range many {
			many[i] = conv("k", 1)
		}
		six := make([]string, 6)
		for i := range six {
			six[i] = conv("k", 2000)
		}
		for name, c := range map[string]struct {
			body string
			want int
		}{
			"101 conversations": {batch(many...), http.StatusBadRequest},
			"2001 messages":     {batch(conv("k", 2001)), http.StatusBadRequest},
			"10001 total":       {batch(append(six[:5], conv("k", 1))...), http.StatusBadRequest},
		} {
			t.Run(name, func(t *testing.T) {
				if rec := f.do("o1", http.MethodPost, "/conversation-imports", c.body); rec.Code != c.want {
					t.Fatalf("status %d, want %d: %.200s", rec.Code, c.want, rec.Body)
				}
			})
		}

		// 20 MiB exact limit passes; 20 MiB + 1 byte returns 413.
		const capBytes = 20 << 20
		const payload = `{"source":"x","conversations":[{"idempotency_key":"cap","messages":[{"role":"user","content":"x"}]}]}`
		exact := strings.Repeat(" ", capBytes-len(payload)) + payload
		if rec := f.do("o1", http.MethodPost, "/conversation-imports", exact); rec.Code != http.StatusOK {
			t.Fatalf("exact 20 MiB = %d: %s", rec.Code, rec.Body)
		}
		over := strings.Repeat(" ", capBytes+1-len(payload)) + payload
		if rec := f.do("o1", http.MethodPost, "/conversation-imports", over); rec.Code != http.StatusRequestEntityTooLarge ||
			!strings.Contains(rec.Body.String(), `"invalid_import_request"`) {
			t.Fatalf("over 20 MiB = %d: %s", rec.Code, rec.Body)
		}
	})
}

func TestImportReservedExtrasAndToolPairing(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		for _, key := range []string{"hidden", "_display", "todo_reminder", "_reasoning_ms", "server_state", "_server_state", " Hidden ", "SERVER_x"} {
			rec := f.do("o1", http.MethodPost, "/conversation-imports",
				`{"source":"x","conversations":[{"idempotency_key":"k","messages":[{"role":"user","content":"x","extra":{"`+key+`":true}}]}]}`)
			resp := decodeBody[testImportResponse](t, rec)
			if e := resp.Results[0].Error; e == nil || e.Code != "invalid_conversation" || !strings.Contains(e.Message, "reserved by the server") {
				t.Errorf("reserved key %q = %+v", key, resp.Results[0])
			}
		}

		call := `{"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}`
		cases := map[string]struct {
			conv string
			want string
		}{
			"missing result":   {`{"idempotency_key":"k","messages":[{"role":"assistant","tool_calls":[` + call + `]}]}`, "has no tool result"},
			"duplicate result": {`{"idempotency_key":"k","messages":[{"role":"assistant","tool_calls":[` + call + `]},{"role":"tool","tool_call_id":"c1","content":"1"},{"role":"tool","tool_call_id":"c1","content":"2"}]}`, "already has a tool result"},
			"bad role":         {`{"idempotency_key":"k","messages":[{"role":"injection","content":"x"}]}`, "role is invalid"},
			"title on append":  {`{"idempotency_key":"k","target_session_id":"s","title":"t","messages":[{"role":"user","content":"x"}]}`, "title is only allowed"},
			"result fields":    {`{"idempotency_key":"k","messages":[{"role":"user","tool_name":"read","content":"x"}]}`, "tool result fields on a non-tool"},
			"user tool call":   {`{"idempotency_key":"k","messages":[{"role":"user","tool_calls":[` + call + `]}]}`, "only allowed for assistant"},
			"repeated call":    {`{"idempotency_key":"k","messages":[{"role":"assistant","tool_calls":[` + call + `,` + call + `]}]}`, "is duplicated"},
		}
		for name, c := range cases {
			t.Run(name, func(t *testing.T) {
				rec := f.do("o1", http.MethodPost, "/conversation-imports", `{"source":"x","conversations":[`+c.conv+`]}`)
				resp := decodeBody[testImportResponse](t, rec)
				if e := resp.Results[0].Error; e == nil || e.Code != "invalid_conversation" || !strings.Contains(e.Message, c.want) {
					t.Fatalf("%s = %+v, want %q", name, resp.Results[0], c.want)
				}
			})
		}
	})
}
