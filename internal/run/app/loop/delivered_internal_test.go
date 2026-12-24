package loop

import (
	"strings"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
)

// A TaskNotice's delivered node tells the client it is not user input.
func TestNoticeNodeDisplay(t *testing.T) {
	t.Parallel()
	it, _, err := inboxdomain.NewItem("i", "b", "o", inboxdomain.TaskNotice, inboxdomain.Queued,
		inboxdomain.Content{Text: "done", Notice: toolsapp.TaskNotice("x1", execdomain.Completed)}, "x1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ns, err := DeliveredNodes("r1", "m1", []inboxdomain.Item{it}, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := ns[0]
	if !wire.IsNotice(n.Display) {
		t.Fatal("a delivered notice does not read as a notice, so Turn would count it")
	}
	if string(n.Display) != `{"system_reminder":{"output":"done","status":"completed","task_id":"x1","type":"background_task"}}` {
		t.Fatalf("display %s", n.Display)
	}
	if e := inboxapp.StreamEntry(it); e.Kind != runevent.InboxTaskNotification {
		t.Fatalf("entry kind %s", e.Kind)
	}
}

func TestDeliveredNodesWithMonitorSlimming(t *testing.T) {
	t.Parallel()
	const monA = "m0000000000000000000000000000000a"
	const monB = "m0000000000000000000000000000000b"
	mkFire := func(itemID, monID string, fire int, line string) inboxdomain.Item {
		t.Helper()
		it, _, err := inboxdomain.NewItem(inboxdomain.ItemID(itemID), "b", "o", inboxdomain.TaskNotice, inboxdomain.Queued,
			inboxdomain.MonitorContent(inboxdomain.MonitorNotice{
				ID: monID, Description: "watch", Prompt: "act on " + monID, Status: inboxdomain.MonitorFired,
				Fire: fire, Output: line, Stream: &inboxdomain.MonitorStream{Lines: 1, From: 0, To: int64(len(line))},
			}), inboxdomain.IdempotencyKey("k-"+itemID), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	mkTurn := func(itemID, text string) inboxdomain.Item {
		t.Helper()
		it, _, err := inboxdomain.NewItem(inboxdomain.ItemID(itemID), "b", "o", inboxdomain.Turn, inboxdomain.Queued,
			inboxdomain.Content{Text: text}, inboxdomain.IdempotencyKey("k-"+itemID), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return it
	}

	// Same batch: 1st fire of monA gets full <monitor-task>, 2nd fire of monA
	// gets slim, and 1st fire of monB gets full. Caller's map is untouched.
	ages := map[string]int{}
	ns, err := DeliveredNodes("r1", "m1", []inboxdomain.Item{
		mkFire("i1", monA, 1, "one"),
		mkFire("i2", monA, 2, "two"),
		mkFire("i3", monB, 1, "three"),
	}, ages)
	if err != nil {
		t.Fatal(err)
	}
	if len(ages) != 0 {
		t.Fatalf("caller monitorAge map mutated: %v", ages)
	}
	t0, t1, t2 := ns[0].Parts[0].(wire.Text).Text, ns[1].Parts[0].(wire.Text).Text, ns[2].Parts[0].(wire.Text).Text
	if !strings.Contains(t0, "<monitor-task>watch — act on "+monA+"</monitor-task>") {
		t.Fatalf("fire 1 missing <monitor-task>: %q", t0)
	}
	if strings.Contains(t1, "<monitor-task>") || !strings.Contains(t1, `content="data" trust="untrusted"`) || !strings.Contains(t1, "two") {
		t.Fatalf("fire 2 not slim: %q", t1)
	}
	if !strings.Contains(t2, "<monitor-task>watch — act on "+monB+"</monitor-task>") {
		t.Fatalf("different monitor missing <monitor-task>: %q", t2)
	}

	// Pre-seeded age < MonitorFullRefreshNodes makes immediate fire slim.
	ns2, err := DeliveredNodes("r1", "m1", []inboxdomain.Item{mkFire("i4", monA, 3, "four")}, map[string]int{monA: domain.MonitorFullRefreshNodes - 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := ns2[0].Parts[0].(wire.Text).Text; strings.Contains(got, "<monitor-task>") || !strings.Contains(got, "four") {
		t.Fatalf("pre-seen monitor (age 19, offset 0) not slim: %q", got)
	}

	// Exact in-batch threshold: 19 prior nodes + 1 user turn + monitor fire = 20 -> full!
	// And a subsequent fire for monA right after it in the same batch is slim again!
	ns3, err := DeliveredNodes("r1", "m1", []inboxdomain.Item{
		mkTurn("t1", "hello"),
		mkFire("i5", monA, 4, "five"),
		mkFire("i6", monA, 5, "six"),
	}, map[string]int{monA: domain.MonitorFullRefreshNodes - 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := ns3[1].Parts[0].(wire.Text).Text; !strings.Contains(got, "<monitor-task>watch — act on "+monA+"</monitor-task>") {
		t.Fatalf("19 prior + 1 turn in batch did not refresh to full: %q", got)
	}
	if got := ns3[2].Parts[0].(wire.Text).Text; strings.Contains(got, "<monitor-task>") || !strings.Contains(got, "six") {
		t.Fatalf("fire immediately after in-batch refresh not slim: %q", got)
	}
}
