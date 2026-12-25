//go:build e2e

package e2e

import (
	"net/http"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// The answer to a question is heard by the process that holds the parked
// run: a commit on another process wakes it through the hint bus in less
// than the old two second poll, and it still wakes after the listener
// connection is lost, when the subscription's Resync polls everything once.
func TestAnswerOnPeerWakesParkedRun(t *testing.T) {
	t.Run("heard through the hint bus", func(t *testing.T) {
		dsn, dir := pgEngine.dsn(t), t.TempDir()
		_, _, adm, st, _ := askOn(t, "A", dsn, filepath.Join(dir, "a"), answerFlags...)
		b := startServer(t, "B", dsn, filepath.Join(dir, "b"), answerFlags...)
		q := waitPendingQuestion(t, b, adm.Branch)

		answered := time.Now()
		b.call(http.MethodPost, "/api/questions/"+q.ID+"/answer",
			answerOf("MySQL", "Billing"), http.StatusOK, nil)
		es := st.toEndBy(t, answered.Add(2*time.Second))
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "noted" {
			t.Fatalf("the parked run ended with %s, text %q", end.Raw, text(es))
		}
		if asks := askStatuses(t, es); len(asks) == 0 || asks[len(asks)-1].Status != "answered" {
			t.Fatalf("question events %+v, want answered last", asks)
		}
	})

	t.Run("after the listener connection is killed", func(t *testing.T) {
		// A frozen with its listener gone misses whatever the answer's
		// commit broadcasts; the subscription's Resync, which polls
		// everything once after the reconnect, must leave the parked run
		// runnable.
		dsn, dir := pgEngine.dsn(t), t.TempDir()
		a, _, adm, st, _ := askOn(t, "A", dsn, filepath.Join(dir, "a"), answerFlags...)
		b := startServer(t, "B", dsn, filepath.Join(dir, "b"), answerFlags...)
		q := waitPendingQuestion(t, b, adm.Branch)

		a.signal(syscall.SIGSTOP)
		matrix.KillListeners(t, dsn)
		b.call(http.MethodPost, "/api/questions/"+q.ID+"/answer",
			answerOf("Postgres", "Auth"), http.StatusOK, nil)
		a.signal(syscall.SIGCONT)

		es := st.toEndBy(t, time.Now().Add(testkit.Patience))
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "noted" {
			t.Fatalf("the parked run ended with %s, text %q", end.Raw, text(es))
		}
		if asks := askStatuses(t, es); len(asks) == 0 || asks[len(asks)-1].Status != "answered" {
			t.Fatalf("question events %+v, want answered last", asks)
		}
	})
}
