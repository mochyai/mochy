//go:build e2e

package e2e

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// pgLink is one server's way to the database: dsn goes through a proxy the
// test can cut, as a network failure between that server and PostgreSQL
// does. The other servers use the original DSN and are not affected.
type pgLink struct {
	dsn    string
	proxy  *netProxy
	target string
}

func linkPG(t *testing.T, dsn string) *pgLink {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("dsn %q: %v", dsn, err)
	}
	l := &pgLink{target: u.Host, proxy: newNetProxy(t, u.Host)}
	u.Host = l.proxy.ln.Addr().String()
	l.dsn = u.String()
	return l
}

// heal lets the link carry connections again.
func (l *pgLink) heal() { l.proxy.online(l.target) }

// leaseFlags make a holder's lease short enough for a test to outwait.
var leaseFlags = []string{"--lease-ttl", "5s"}

// A holder cut off from PostgreSQL cannot renew its lease: it stops itself
// before the lease runs out, the next server takes the run over and
// finishes it, and nothing of the cut-off holder lands in history. When the
// network is back the holder rejoins and serves the branch again, with the
// same history as the server that finished the run. A cut-off holder
// is the network form of a frozen one (S4).
func TestPartitionOneInstanceFromPG(t *testing.T) {
	t.Parallel()
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	link := linkPG(t, dsn)
	gate := fakeoai.NewGate()
	t.Cleanup(gate.Release)
	up := fakeoai.New(t, held(gate, "sta", "le ", "reply"), fakeoai.Text("fresh reply"))
	a := startServer(t, "A", link.dsn, filepath.Join(dir, "a"), leaseFlags...)
	preset := a.configure(up)
	adm := a.newTree(preset, "hi")
	a.follow(adm, "").until(t, func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
	reached(t, gate)

	link.proxy.offline()
	testkit.Eventually(t, "A to stop itself", bootTimeout, func() bool {
		return strings.Contains(a.logs(), "store: process stopped")
	})
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), leaseFlags...)
	after := b.follow(adm, "").toEnd(t)
	if end := after[len(after)-1]; end.Type != "RUN_FINISHED" || text(after) != "fresh reply" {
		t.Fatalf("B's stream ended with %s, text %q", end.Raw, text(after))
	}
	if code, _ := a.do(http.MethodGet, "/livez", nil); code != http.StatusOK {
		t.Fatalf("A cut off from PG: /livez = %d", code)
	}

	link.heal()
	gate.Release()
	testkit.Eventually(t, "A to serve again", bootTimeout, func() bool {
		code, _ := a.do(http.MethodGet, "/readyz", nil)
		return code == http.StatusOK
	})
	up.Enqueue(fakeoai.Text("after the heal"))
	again := a.send(adm.Branch, preset, "again")
	if got := text(a.follow(again, "").toEnd(t)); got != "after the heal" {
		t.Fatalf("A's run after the heal said %q", got)
	}
	const want = "hi|fresh reply|again|after the heal"
	for _, p := range []*proc{a, b} {
		if got := texts(p.history(adm.Branch)); got != want {
			t.Fatalf("%s: history = %q, want %q", p.name, got, want)
		}
	}
	if n := chatCalls(up); n != 3 {
		t.Fatalf("upstream calls = %d, want 3", n)
	}
}

// A stop made on another server while the holder is cut off from
// PostgreSQL cannot reach it as a hint. When the holder's connection is
// back it learns of the stop anyway and ends the run stopped, which both
// servers' followers see.
func TestStopMissedDuringPartitionReachesHolder(t *testing.T) {
	t.Parallel()
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	link := linkPG(t, dsn)
	gate := fakeoai.NewGate()
	t.Cleanup(gate.Release)
	up := fakeoai.New(t, held(gate, "par", "tial", "ly"))
	// The lease outlasts the partition: the holder is not replaced.
	flags := []string{"--lease-ttl", "60s"}
	a := startServer(t, "A", link.dsn, filepath.Join(dir, "a"), flags...)
	preset := a.configure(up)
	body := message(preset, "stop me")
	var adm admission
	a.call(http.MethodPost, "/api/trees", body, http.StatusAccepted, &adm)
	seenA := a.follow(adm, "").until(t, func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
	reached(t, gate)
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), flags...)
	sb := b.follow(adm, "")

	link.proxy.offline()
	testkit.Eventually(t, "A to lose its hint listener", bootTimeout, func() bool {
		return strings.Contains(a.logs(), "hint listener lost its connection")
	})
	b.call(http.MethodPost, "/api/runs/stop", map[string]any{"key": body["key"]}, http.StatusNoContent, nil)
	link.heal()

	deadline := time.Now().Add(bootTimeout)
	for _, es := range [][]event{a.resume(adm, lastCursor(t, seenA)).toEndBy(t, deadline), sb.toEndBy(t, deadline)} {
		if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
			t.Fatalf("a stream ended with %s", end.Raw)
		}
	}
	var run struct {
		Outcome struct {
			Kind string `json:"kind"`
		} `json:"outcome"`
	}
	b.call(http.MethodGet, "/api/runs/"+adm.Run, nil, http.StatusOK, &run)
	if run.Outcome.Kind != "stopped" {
		t.Fatalf("run outcome %q, want stopped", run.Outcome.Kind)
	}
}

// Every connection to PostgreSQL dying in the middle of a streamed reply, as
// a restart of the database does (the proxy closes them and leaves the
// shared database alone): the server stays alive, the reply goes on from
// where the outage found it without the model being asked again, and the
// run ends once. The listener reconnects, so a stop made on the other
// server reaches this one's next run.
func TestPGOutageMidRun(t *testing.T) {
	t.Parallel()
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	link := linkPG(t, dsn)
	gate := fakeoai.NewGate()
	t.Cleanup(gate.Release)
	up := fakeoai.New(t, held(gate, "par", "tial", "ly"))
	flags := []string{"--lease-ttl", "60s"}
	a := startServer(t, "A", link.dsn, filepath.Join(dir, "a"), flags...)
	preset := a.configure(up)
	adm := a.newTree(preset, "hi")
	seen := a.follow(adm, "").until(t, func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
	reached(t, gate)
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), flags...)

	link.proxy.offline()
	testkit.Eventually(t, "A to notice the outage", bootTimeout, func() bool {
		return strings.Contains(a.logs(), "hint listener lost its connection")
	})
	if code, _ := a.do(http.MethodGet, "/livez", nil); code != http.StatusOK {
		t.Fatalf("/livez during the outage = %d", code)
	}
	link.heal()
	gate.Release()

	es := a.resume(adm, lastCursor(t, seen)).toEndBy(t, time.Now().Add(bootTimeout))
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
		t.Fatalf("the run ended with %s", end.Raw)
	}
	// The reply goes on from where the outage found it: the model is not
	// asked again because a write failed on a connection the outage closed.
	if n := chatCalls(up); n != 1 {
		t.Fatalf("upstream calls = %d, want 1", n)
	}
	if got := texts(a.history(adm.Branch)); got != "hi|partially" {
		t.Fatalf("history = %q", got)
	}
	testkit.Eventually(t, "A ready again", bootTimeout, func() bool {
		code, _ := a.do(http.MethodGet, "/readyz", nil)
		return code == http.StatusOK
	})

	// A's next run is stopped from B: the listener is back.
	gate2 := fakeoai.NewGate()
	t.Cleanup(gate2.Release)
	up.Enqueue(held(gate2, "par", "tial", "ly"))
	body := message(preset, "stop me")
	b.signal(syscall.SIGSTOP) // so that A claims the run
	var next admission
	a.call(http.MethodPost, "/api/branches/"+adm.Branch+"/messages", body, http.StatusAccepted, &next)
	reached(t, gate2)
	b.signal(syscall.SIGCONT)
	sn := a.follow(next, "")
	sn.until(t, func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
	b.call(http.MethodPost, "/api/runs/stop", map[string]any{"key": body["key"]}, http.StatusNoContent, nil)
	got := sn.toEndBy(t, time.Now().Add(testkit.Patience))
	if end := got[len(got)-1]; end.Type != "RUN_FINISHED" {
		t.Fatalf("the stop made on B ended A's run with %s", end.Raw)
	}
}
