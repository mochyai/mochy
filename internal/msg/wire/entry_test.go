package wire

import (
	"math"
	"testing"
)

// A delivered node's ClientID is inbox_<seq>: old clients and the old
// protocol know a delivered item by it, and it reads back to its seq.
func TestInboxClientIDRoundTrip(t *testing.T) {
	if got := InboxClientID(7); got != "inbox_7" {
		t.Fatalf("InboxClientID(7) = %q, want inbox_7", got)
	}
	for _, seq := range []int64{1, 42, math.MaxInt64} {
		if got, ok := InboxSeq(InboxClientID(seq)); !ok || got != seq {
			t.Errorf("InboxSeq(InboxClientID(%d)) = %d, %v", seq, got, ok)
		}
	}
}

// Only inbox_ followed by canonical positive decimal digits that fit a seq
// names an item; zero, leading zeros, and every other client id belong to
// the client.
func TestInboxSeqRefusesOtherClientIDs(t *testing.T) {
	for _, id := range []string{
		"", "client-u1", "inbox_", "inbox_0", "inbox_01", "inbox_007",
		"inbox_x", "inbox_3x", "xinbox_3", "inbox-3",
		"inbox_-1", "inbox_+3", "inbox_ 3", "inbox_9223372036854775808",
	} {
		if seq, ok := InboxSeq(id); ok {
			t.Errorf("InboxSeq(%q) = %d, true; want not an inbox id", id, seq)
		}
	}
}

// A client knows a named reply by its node id, a user message or a tool
// result by the client id it was stored with, and nothing else by an id.
func TestNodeUID(t *testing.T) {
	cases := []struct {
		name string
		node Node
		want string
	}{
		{"named reply", Node{ID: "a1", Role: RoleAssistant, ClientID: "c1"}, "a1"},
		{"unnamed reply", Node{ID: UnnamedReplyPrefix + "3", Role: RoleAssistant}, ""},
		{"user message", Node{ID: "u1", Role: RoleUser, ClientID: "client-u1"}, "client-u1"},
		{"user message without a client id", Node{ID: "u2", Role: RoleUser}, ""},
		{"imported tool result", Node{ID: "t1", Role: RoleTool, ClientID: "old-t1"}, "old-t1"},
		{"run's own tool result", Node{ID: "t2", Role: RoleTool}, ""},
		{"injection", Node{ID: "i1", Role: RoleInjection, ClientID: "inbox_2"}, ""},
	}
	for _, c := range cases {
		if got := NodeUID(c.node); got != c.want {
			t.Errorf("%s: NodeUID = %q, want %q", c.name, got, c.want)
		}
	}
}
