package httpapi

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/msg/wire"
)

// The view says, by the server's rules, how each kind of node is shown.
func TestViewOfEachNodeKind(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		node wire.Node
		want nodeViewJSON
	}{
		{"delivered task notice marked true is a notice",
			wire.Node{ID: "n3", Role: wire.RoleUser, ClientID: "inbox_3", Display: json.RawMessage(`{"system_reminder":true,"source":"bash"}`)},
			nodeViewJSON{UID: "inbox_3", Notice: true, InboxSeq: 3}},
		{"delivered task notice carrying the reminder is a notice",
			wire.Node{ID: "n4", Role: wire.RoleUser, ClientID: "inbox_4", Display: json.RawMessage(`{"system_reminder":{"type":"background_task","task_id":"t1"}}`)},
			nodeViewJSON{UID: "inbox_4", Notice: true, InboxSeq: 4}},
		{"delivered peer message is shown",
			wire.Node{ID: "n5", Role: wire.RoleUser, ClientID: "inbox_5", Display: json.RawMessage(`{"session_message":{"from_session_id":"b9","message":"hi"}}`)},
			nodeViewJSON{UID: "inbox_5", InboxSeq: 5}},
		{"delivered user message is shown with its item",
			wire.Node{ID: "n7", Role: wire.RoleUser, ClientID: "inbox_7"},
			nodeViewJSON{UID: "inbox_7", InboxSeq: 7}},
		{"user message keeps the client's id",
			wire.Node{ID: "u1", Role: wire.RoleUser, ClientID: "client-u1"},
			nodeViewJSON{UID: "client-u1"}},
		{"user message with non-canonical inbox client id delivers no item",
			wire.Node{ID: "u1b", Role: wire.RoleUser, ClientID: "inbox_007"},
			nodeViewJSON{UID: "inbox_007"}},
		{"user message without a client id has no uid",
			wire.Node{ID: "u2", Role: wire.RoleUser},
			nodeViewJSON{}},
		{"named reply is known by its node id",
			wire.Node{ID: "a1", Role: wire.RoleAssistant, ClientID: "inbox_8"},
			nodeViewJSON{UID: "a1"}},
		{"assistant node with reminder display is not a notice",
			wire.Node{ID: "a2", Role: wire.RoleAssistant, ClientID: "inbox_8", Display: json.RawMessage(`{"system_reminder":true}`)},
			nodeViewJSON{UID: "a2"}},
		{"unnamed reply has no uid",
			wire.Node{ID: wire.UnnamedReplyPrefix + "3", Role: wire.RoleAssistant},
			nodeViewJSON{}},
		{"tool result keeps its client id and delivers no item",
			wire.Node{ID: "tr1", Role: wire.RoleTool, ClientID: "inbox_9"},
			nodeViewJSON{UID: "inbox_9"}},
		{"tool result with reminder display is not a notice",
			wire.Node{ID: "tr2", Role: wire.RoleTool, ClientID: "inbox_9", Display: json.RawMessage(`{"system_reminder":{"type":"background_task"}}`)},
			nodeViewJSON{UID: "inbox_9"}},
	}
	for _, c := range cases {
		if got := viewOf(c.node); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: view = %+v, want %+v", c.name, got, c.want)
		}
	}
}
