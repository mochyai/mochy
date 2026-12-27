package tool

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestEncodedLen(t *testing.T) {
	if n, ok := EncodedLen(map[string]int{"a": 1}); !ok || n != len(`{"a":1}`) {
		t.Fatalf("EncodedLen(map) = (%d, %v), want (%d, true)", n, ok, len(`{"a":1}`))
	}
	if n, ok := EncodedLen(make(chan int)); ok || n != 0 {
		t.Fatalf("EncodedLen(chan) = (%d, %v), want (0, false)", n, ok)
	}
	if n, ok := EncodedLen(json.RawMessage(`{invalid`)); ok || n != 0 {
		t.Fatalf("EncodedLen(invalid raw) = (%d, %v), want (0, false)", n, ok)
	}
}

func TestFitDisplayPrefix(t *testing.T) {
	t.Run("empty or non-positive limit", func(t *testing.T) {
		calls := 0
		makeVal := func(n int) any {
			calls++
			return n
		}
		if got := FitDisplayPrefix(0, 100, makeVal); got != 0 {
			t.Fatalf("total=0: got %d, want 0", got)
		}
		if got := FitDisplayPrefix(-3, 100, makeVal); got != 0 {
			t.Fatalf("total=-3: got %d, want 0", got)
		}
		if got := FitDisplayPrefix(5, 0, makeVal); got != 0 {
			t.Fatalf("limit=0: got %d, want 0", got)
		}
		if got := FitDisplayPrefix(5, -1, makeVal); got != 0 {
			t.Fatalf("limit=-1: got %d, want 0", got)
		}
		if calls != 0 {
			t.Fatalf("expected 0 calls, got %d", calls)
		}
	})

	t.Run("fast path invokes makeVal once", func(t *testing.T) {
		items := []string{"a", "b", "c"}
		calls := 0
		got := FitDisplayPrefix(len(items), 100, func(n int) any {
			calls++
			return items[:n]
		})
		if got != 3 || calls != 1 {
			t.Fatalf("got=(%d, calls=%d), want (3, calls=1)", got, calls)
		}
	})

	t.Run("binary search exact boundary", func(t *testing.T) {
		items := []string{"aa", "bb", "cc", "dd", "ee", "ff"}
		// 3 items encode as `["aa","bb","cc"]` (16 bytes); 4 items encode as 21 bytes.
		limit, ok := EncodedLen(items[:3])
		if !ok {
			t.Fatal("EncodedLen failed")
		}
		calls := 0
		got := FitDisplayPrefix(len(items), limit, func(n int) any {
			calls++
			return items[:n]
		})
		if got != 3 {
			t.Fatalf("exact boundary: got %d, want 3", got)
		}
		// Fast path checks 6 (1), then binary search over [0,5] checks at most 3 mids.
		if calls > 4 {
			t.Fatalf("expected binary search (<=4 calls), got %d", calls)
		}

		// One byte tighter must drop to 2 items.
		gotTighter := FitDisplayPrefix(len(items), limit-1, func(n int) any {
			return items[:n]
		})
		if gotTighter != 2 {
			t.Fatalf("limit-1: got %d, want 2", gotTighter)
		}
	})

	t.Run("zero still exceeds limit returns zero", func(t *testing.T) {
		type payload struct {
			Fixed string `json:"fixed"`
			Items []int  `json:"items,omitempty"`
		}
		got := FitDisplayPrefix(5, 10, func(n int) any {
			items := make([]int, n)
			return payload{Fixed: strings.Repeat("x", 32), Items: items}
		})
		if got != 0 {
			t.Fatalf("got %d, want 0", got)
		}
	})

	t.Run("marshal error treated as not fitting", func(t *testing.T) {
		got := FitDisplayPrefix(4, 100, func(n int) any {
			if n >= 2 {
				return make(chan int)
			}
			return n
		})
		if got != 1 {
			t.Fatalf("got %d, want 1", got)
		}
	})
}

func TestSetDisplay(t *testing.T) {
	t.Run("preserves existing sibling keys and updates target key", func(t *testing.T) {
		base := json.RawMessage(`{"background_task":{"task_id":"t1","status":"running"},"command":{"exited":false}}`)
		got := SetDisplay(base, "command", map[string]any{"exited": true}, MaxDisplayBytes)
		var m map[string]json.RawMessage
		if err := json.Unmarshal(got, &m); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if string(m["background_task"]) != `{"task_id":"t1","status":"running"}` {
			t.Fatalf("background_task lost: %s", got)
		}
		if string(m["command"]) != `{"exited":true}` {
			t.Fatalf("command not updated: %s", got)
		}
	})

	t.Run("replaces non-object, null, empty, and invalid json", func(t *testing.T) {
		for _, in := range []json.RawMessage{
			nil,
			json.RawMessage(``),
			json.RawMessage(`null`),
			json.RawMessage(`[1,2]`),
			json.RawMessage(`"text"`),
			json.RawMessage(`{broken`),
		} {
			got := SetDisplay(in, "glob", map[string]int{"total": 1}, MaxDisplayBytes)
			if string(got) != `{"glob":{"total":1}}` {
				t.Fatalf("input %q: got %s, want {\"glob\":{\"total\":1}}", in, got)
			}
		}
	})

	t.Run("marshal error returns display unchanged", func(t *testing.T) {
		base := json.RawMessage(`{"keep":true}`)
		got := SetDisplay(base, "bad", make(chan int), MaxDisplayBytes)
		if !bytes.Equal(got, base) {
			t.Fatalf("got %s, want %s", got, base)
		}
	})

	t.Run("value exceeding positive limit returns display unchanged", func(t *testing.T) {
		base := json.RawMessage(`{"keep":true}`)
		big := strings.Repeat("a", 20)
		// `"aaaa..."` encodes as 22 bytes.
		if got := SetDisplay(base, "cmd", big, 21); !bytes.Equal(got, base) {
			t.Fatalf("over limit: got %s, want unchanged %s", got, base)
		}
		// Exact limit fits (value length only, excluding outer key wrapper).
		if got := SetDisplay(base, "cmd", big, 22); bytes.Equal(got, base) {
			t.Fatalf("at exact limit: expected key to be set, got %s", got)
		}
	})

	t.Run("non-positive limit is uncapped", func(t *testing.T) {
		big := strings.Repeat("x", MaxDisplayBytes+128)
		for _, limit := range []int{0, -5} {
			got := SetDisplay(nil, "note", big, limit)
			var m map[string]string
			if err := json.Unmarshal(got, &m); err != nil || m["note"] != big {
				t.Fatalf("limit=%d: failed to preserve uncapped value (err=%v, len=%d)", limit, err, len(m["note"]))
			}
		}
	})
}

func TestEncodeDisplay(t *testing.T) {
	got := EncodeDisplay("skill", map[string]string{"target": "pdf"}, MaxDisplayBytes)
	if string(got) != `{"skill":{"target":"pdf"}}` {
		t.Fatalf("got %s, want {\"skill\":{\"target\":\"pdf\"}}", got)
	}
	if bad := EncodeDisplay("skill", make(chan int), MaxDisplayBytes); bad != nil {
		t.Fatalf("marshal error: got %s, want nil", bad)
	}
	if over := EncodeDisplay("skill", strings.Repeat("z", 10), 11); over != nil {
		t.Fatalf("over limit: got %s, want nil", over)
	}
	if exact := EncodeDisplay("skill", strings.Repeat("z", 10), 12); string(exact) != `{"skill":"zzzzzzzzzz"}` {
		t.Fatalf("exact limit: got %s", exact)
	}
	big := strings.Repeat("y", MaxDisplayBytes+64)
	if uncapped := EncodeDisplay("skill", big, 0); uncapped == nil {
		t.Fatal("limit=0: got nil, want uncapped payload")
	}
	if negUncapped := EncodeDisplay("skill", big, -1); negUncapped == nil {
		t.Fatal("limit=-1: got nil, want uncapped payload")
	}
}
