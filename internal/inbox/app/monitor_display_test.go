package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/runevent"
)

// A monitor's notice is shown as one: its id, label, status, what it
// reports (the output's tail or a stream's lines when it fired, a stream's
// last lines when its command exited, the last error when it ended
// otherwise), and the exit code only when a command ran and exited, so an
// exited stream without one was lost. It is a notice to every
// reader, and streams as a task notification carrying its plain text.
func TestMonitorNoticeDisplay(t *testing.T) {
	t.Parallel()
	zero, one := 0, 1
	const id = "m0123456789abcdef0123456789abcdef"
	tests := []struct {
		name string
		m    domain.MonitorNotice
		want string
	}{
		{"fired with check output",
			domain.MonitorNotice{ID: id, Description: "CI", Prompt: "fix", Status: domain.MonitorFired, Fire: 2, Exit: &one, Output: "failed\n"},
			`{"system_reminder":{"description":"CI","exit":1,"monitor_id":"` + id + `","output":"failed\n","status":"fired","type":"monitor"}}`},
		{"fired with exit 0",
			domain.MonitorNotice{ID: id, Description: "CI", Prompt: "fix", Status: domain.MonitorFired, Fire: 1, Exit: &zero, Output: "ok"},
			`{"system_reminder":{"description":"CI","exit":0,"monitor_id":"` + id + `","output":"ok","status":"fired","type":"monitor"}}`},
		{"fired without check command",
			domain.MonitorNotice{ID: id, Description: "Remind", Prompt: "look", Status: domain.MonitorFired, Fire: 1},
			`{"system_reminder":{"description":"Remind","monitor_id":"` + id + `","output":"","status":"fired","type":"monitor"}}`},
		{"check failing",
			domain.MonitorNotice{ID: id, Description: "CI", Prompt: "fix", Status: domain.MonitorCheckFailing, Output: "stale", Error: "exit 127"},
			`{"system_reminder":{"description":"CI","monitor_id":"` + id + `","output":"exit 127","status":"check_failing","type":"monitor"}}`},
		{"environment gone",
			domain.MonitorNotice{ID: id, Description: "CI", Prompt: "fix", Status: domain.MonitorEnvironmentGone, Error: "sandbox removed"},
			`{"system_reminder":{"description":"CI","monitor_id":"` + id + `","output":"sandbox removed","status":"environment_gone","type":"monitor"}}`},
		{"stream fired",
			domain.MonitorNotice{ID: id, Description: "QQ", Prompt: "reply", Status: domain.MonitorFired, Fire: 1, Output: "hi",
				Stream: &domain.MonitorStream{Lines: 1, From: 0, To: 3}},
			`{"system_reminder":{"description":"QQ","monitor_id":"` + id + `","output":"hi","status":"fired","type":"monitor"}}`},
		{"stream exited with its last lines",
			domain.MonitorNotice{ID: id, Description: "QQ", Prompt: "reply", Status: domain.MonitorExited, Fire: 2, Exit: &one,
				Output: "bye", Stream: &domain.MonitorStream{Lines: 1, From: 3, To: 7}},
			`{"system_reminder":{"description":"QQ","exit":1,"monitor_id":"` + id + `","output":"bye","status":"exited","type":"monitor"}}`},
		{"stream exited lost",
			domain.MonitorNotice{ID: id, Description: "QQ", Prompt: "reply", Status: domain.MonitorExited, Fire: 2},
			`{"system_reminder":{"description":"QQ","monitor_id":"` + id + `","output":"","status":"exited","type":"monitor"}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := domain.MonitorContent(tt.m)
			it, err := domain.RestoreItem(domain.ItemSnapshot{ID: "it_9", Owner: "o1", Branch: "b1",
				Kind: domain.TaskNotice, Mode: domain.Queued, Content: c, Key: "monitor:" + domain.IdempotencyKey(id) + ":1000",
				Seq: 9, State: domain.StatePending, QueuedAt: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			display := NoticeDisplay(it)
			if string(display) != tt.want {
				t.Fatalf("display\n%s\nwant\n%s", display, tt.want)
			}
			if !wire.IsNotice(display) {
				t.Fatal("a monitor notice does not read as a notice")
			}
			e := StreamEntry(it)
			if e.Kind != runevent.InboxTaskNotification {
				t.Fatalf("entry kind %s", e.Kind)
			}
			var m struct {
				Content string         `json:"content"`
				Extra   map[string]any `json:"extra"`
			}
			if err := json.Unmarshal(e.Message, &m); err != nil {
				t.Fatal(err)
			}
			if m.Content != c.Text || m.Extra["_display"] == nil {
				t.Fatalf("entry message %s", e.Message)
			}
		})
	}
}
