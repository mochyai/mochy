package layers

import "testing"

func TestUnit(t *testing.T) {
	for p, want := range map[string]string{
		"identity":      "identity",
		"identity/data": "identity",
		"identity/app":  "identity",
		"egress":        "egress",
		"egress/domain": "egress",
		"activity/sse":  "activity",
		"cmd/server":    "host",
		"host/wire":     "host",
	} {
		if got := Unit(p); got != want {
			t.Errorf("Unit(%q) = %q, want %q", p, got, want)
		}
	}
}
