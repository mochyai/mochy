package anthropic

import (
	"testing"

	"github.com/mochyai/mochy/internal/llm"
)

func TestClaudeDefaultMaxOutput(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		maxOutput int
		want      int
	}{
		{"unknown uses latest default", 0, 128_000},
		{"negative uses latest default", -1, 128_000},
		{"smaller probed cap clamps default", 64_000, 64_000},
		{"equal to ceiling stays at ceiling", 128_000, 128_000},
		{"larger than ceiling caps at 128K", 256_000, 128_000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := claudeDefaultMaxOutput(tc.maxOutput); got != tc.want {
				t.Fatalf("claudeDefaultMaxOutput(%d) = %d, want %d", tc.maxOutput, got, tc.want)
			}
		})
	}
}

func TestClaudeRequestNilGuards(t *testing.T) {
	t.Parallel()
	if _, err := claudeTools([]*llm.ToolInfo{nil}); err == nil {
		t.Fatal("nil tool did not return an error")
	}
	// Leading nil messages before system/user must not panic.
	sys, msgs, _, err := claudeMessages([]*llm.Message{nil, llm.SystemMessage("s"), nil, llm.UserMessage("hi")}, nil, nil)
	if err != nil || len(sys) != 1 || len(msgs) != 1 {
		t.Fatalf("claudeMessages with nils = sys:%d msgs:%d err:%v", len(sys), len(msgs), err)
	}
	if _, _, _, err := claudeMessages([]*llm.Message{nil, nil}, nil, nil); err == nil {
		t.Fatal("all-nil input did not return an error")
	}
}
