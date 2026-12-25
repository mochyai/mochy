package newsys

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mochyai/difftest/fakeup"
)

const (
	// manyBranches and manyPerBranch make the 200 background commands the
	// run holds at once: each branch starts ten in one model call. The env
	// forms let a smoke run use fewer.
	manyBranches  = 20
	manyPerBranch = 10
)

func manyScale() (branches, perBranch int) {
	branches, perBranch = manyBranches, manyPerBranch
	if n, err := strconv.Atoi(os.Getenv("DIFFTEST_MANY_BRANCHES")); err == nil && n > 0 {
		branches = n
	}
	if n, err := strconv.Atoi(os.Getenv("DIFFTEST_MANY_PER_BRANCH")); err == nil && n > 0 {
		perBranch = n
	}
	return branches, perBranch
}

// TestManyBackgroundCommands starts 200 background commands over 20
// branches, each with its own sleep so they end out of order, and checks
// that every one of them ran (no capacity rejection) and produced exactly
// one task notification, which wakes the run exactly once. Only make
// load-many runs it.
func TestManyBackgroundCommands(t *testing.T) {
	if !*manyFlag {
		t.Skip("200 background commands: run with -many (make load-many)")
	}
	admin := adminDSN(t)
	bin := buildTest(t)
	up := newUpstream(t)
	dsn := createDB(t, admin, "manybg")
	s := startTestServer(t, bin.Server, dsn, up.URL())
	ctx := context.Background()
	comp, err := pairComputer(ctx, s, bin.Mochy, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(comp.stop)
	waitOnline(t, s, 30*time.Second)

	branches, perBranch := manyScale()
	want := branches * perBranch
	for b := range branches {
		lane := fmt.Sprintf("many%d", b)
		up.Push(lane, manyReplies(b, perBranch, comp.id)...)
	}
	started := make(chan error, branches)
	for b := range branches {
		go func() {
			lane := fmt.Sprintf("many%d", b)
			_, ok, err := sendChat(ctx, s, "", soakChat(fmt.Sprintf("many-%d", b), lane, comp.id))
			if err == nil && !ok {
				err = fmt.Errorf("branch %s never started", lane)
			}
			started <- err
		}()
	}
	for range branches {
		if err := <-started; err != nil {
			t.Fatal(err)
		}
	}

	tasks, notices, err := waitNotices(t, dsn, want, 6*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	failing := 0
	for task, n := range notices {
		if n != 1 {
			failing++
			if failing <= 5 {
				t.Errorf("task %s has %d task notifications, want 1", task, n)
			}
		}
	}
	if len(notices) != want || tasks != want || failing > 0 {
		t.Fatalf("%d exec_command tasks ran, %d have one notification, %d have another count, want %d each",
			tasks, len(notices)-failing, failing, want)
	}
	t.Logf("%d background commands over %d branches: each ran and woke its run once", tasks, branches)
}

// manyReplies scripts one branch: focus the computer, start perBranch
// commands that end at different times, answer, then answer the wakes; the
// surplus texts keep a wake from running a lane dry.
func manyReplies(branch, perBranch int, machine string) []fakeup.Reply {
	use, _ := json.Marshal(map[string]any{"environment_id": machine})
	out := []fakeup.Reply{{Calls: []fakeup.Call{{Name: "use_environment", Args: string(use)}}}}
	var calls []fakeup.Call
	for i := range perBranch {
		// Every command outlives the yield, so it goes to the background;
		// the tenths differ, so the finishes interleave out of start order.
		tenths := (branch*3 + i*7) % 10
		cmd, _ := json.Marshal(map[string]any{"cmd": fmt.Sprintf("sleep 1.%d", tenths), "shell": "/bin/sh", "yield_time_ms": 250})
		calls = append(calls, fakeup.Call{Name: "exec_command", Args: string(cmd)})
	}
	out = append(out, fakeup.Reply{Calls: calls}, fakeup.Reply{Text: "all commands started"})
	for range perBranch*2 + 5 {
		out = append(out, fakeup.Reply{Text: "command finished"})
	}
	return out
}

// manyReplies scripts perBranch background commands and keeps room for
// their wakes, whatever the scale.
func TestManyRepliesScalesWithPerBranch(t *testing.T) {
	for _, perBranch := range []int{1, 3, 10} {
		got := len(manyReplies(0, perBranch, "m"))
		want := 3 + perBranch*2 + 5
		if got != want {
			t.Errorf("perBranch %d: %d replies, want %d", perBranch, got, want)
		}
	}
}

// A read error is returned at once rather than polled as a count that has
// simply not arrived yet.
func TestWaitNoticesReportsQueryErrors(t *testing.T) {
	if testing.Short() || os.Getenv("MOCHY_REQUIRE_PG") == "" {
		t.Skip("needs the test PostgreSQL (set MOCHY_REQUIRE_PG=1)")
	}
	admin := adminDSN(t)
	dsn := createDB(t, admin, "waitnotices")
	// No tables: the counts cannot be read, so the wait must fail now.
	if _, _, err := waitNotices(t, dsn, 0, 5*time.Second); err == nil {
		t.Fatal("a query error did not fail the wait")
	}
}

// waitNotices waits until n task notifications are delivered, then returns
// the exec_command task count and, per task id, its notification count.
// The new server keeps executions in execution_executions and notices in inbox_items;
// a notice that woke a run is claimed, and one that ended is delivered. A
// read that fails is returned at once; polling continues only while the
// counts have not arrived yet.
func waitNotices(t *testing.T, dsn string, n int, timeout time.Duration) (int, map[string]int, error) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(timeout)
	var tasks int
	notices := map[string]int{}
	for {
		var err error
		var conn *pgx.Conn
		if conn, err = pgx.Connect(ctx, dsn); err == nil {
			err = conn.QueryRow(ctx,
				`SELECT count(*) FROM execution_executions WHERE tool = 'exec_command' AND delivery = 'background'`).Scan(&tasks)
			if err == nil {
				notices = map[string]int{}
				var rows pgx.Rows
				if rows, err = conn.Query(ctx,
					`SELECT (content::jsonb)->'notice'->>'task_id', count(*) FROM inbox_items
					 WHERE kind = 'task_notice' AND ended_at IS NOT NULL AND claimed_by <> ''
					 GROUP BY 1`); err == nil {
					for rows.Next() {
						var id string
						var count int
						if err = rows.Scan(&id, &count); err != nil {
							break
						}
						notices[id] = count
					}
					if err == nil {
						err = rows.Err()
					}
					rows.Close()
				}
			}
			if cerr := conn.Close(ctx); err == nil {
				err = cerr
			}
		}
		if err != nil {
			return tasks, nil, fmt.Errorf("read task notices: %w", err)
		}
		if tasks == n && len(notices) == n {
			// Every notice delivered and no count off one: the final read.
			return tasks, notices, nil
		}
		if time.Now().After(deadline) {
			return tasks, notices, fmt.Errorf("after %s: %d exec_command tasks, %d delivered notifications for %d wanted", timeout, tasks, len(notices), n)
		}
		time.Sleep(500 * time.Millisecond)
	}
}
