package protocol

import "testing"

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
