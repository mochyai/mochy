package control

import (
	"testing"
)

func TestWithLeadingField(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ in, want string }{
		{`{"model":"m","messages":[]}`, `{"user_id":"h","model":"m","messages":[]}`},
		{`{}`, `{"user_id":"h"}`},
		{" \n{ }", `{"user_id":"h" }`},
		{`{"model":"m","tools":[{"parameters":{"properties":{"user_id":{"type":"string"}}}}]}`,
			`{"user_id":"h","model":"m","tools":[{"parameters":{"properties":{"user_id":{"type":"string"}}}}]}`},
		{`{"messages":[{"content":"say \"user_id\":"}]}`, `{"user_id":"h","messages":[{"content":"say \"user_id\":"}]}`},
		{`[1]`, `[1]`},
		{``, ``},
	} {
		if got := string(withLeadingField([]byte(tt.in), "user_id", "h")); got != tt.want {
			t.Errorf("%q -> %q, want %q", tt.in, got, tt.want)
		}
	}
}

// hashEnv is alice's channel "a" with the deployment's "tagged", sending
// the owner's hash in user_id, and "plain", sending none, all serving m1
// in that order.
