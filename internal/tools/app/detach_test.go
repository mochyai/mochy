//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/app/apptest"
	"github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

// slowWeb answers a fetch of https://e.x/<duration> and every search after
// the duration its query or URL names, or with the ctx's error when the
// call ends first; release, when set, answers at once.
type slowWeb struct {
	calls   atomic.Int32
	release chan struct{}
	panics  bool
}

func (w *slowWeb) wait(ctx context.Context, d string) error {
	w.calls.Add(1)
	if w.panics {
		panic("broken tool")
	}
	dur, err := time.ParseDuration(d)
	if err != nil {
		return err
	}
	select {
	case <-time.After(dur):
		return nil
	case <-w.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *slowWeb) Fetch(ctx context.Context, r web.FetchRequest) (web.FetchResponse, error) {
	if err := w.wait(ctx, strings.TrimPrefix(r.URL, "https://e.x/")); err != nil {
		return web.FetchResponse{}, err
	}
	return web.FetchResponse{FinalURL: r.URL, Status: 200, ContentType: "text/plain", Body: []byte("page " + r.URL)}, nil
}

func (w *slowWeb) Search(ctx context.Context, q web.SearchQuery) ([]web.SearchHit, error) {
	if err := w.wait(ctx, q.Text); err != nil {
		return nil, err
	}
	return []web.SearchHit{{Title: q.Text, URL: "https://e.x/" + q.Text}}, nil
}

// webCatalog is the web tools on w, on the real clock (inside a synctest
// bubble, its fake time).
func webCatalog(t *testing.T, w *slowWeb) *app.Catalog {
	t.Helper()
	cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}}, apptest.WebTools(w, w))
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

var webRound atomic.Int32

// webCall is a call of name in a round that can move it: it holds its exec
// and the batch's send-now channel is yieldNow.
func webCall(name, args string, yieldNow <-chan struct{}) toolrt.Invocation {
	pos := tool.Pos{Path: "t", Round: int(webRound.Add(1))}
	exec := kernel.DeriveExecID("run-web", pos)
	return toolrt.Invocation{
		Scope: toolrt.Scope{Owner: owner, Run: "run", RunExec: "run-web", Branch: "b", Exec: exec, Pos: pos,
			Lease:     &kernel.LeaseRef{Key: kernel.ExecFenceKey(exec), Gen: 1},
			Selection: tool.Selection{Mode: "agent", Groups: []string{app.GroupWeb}}, Emit: &recorder{}, YieldNow: yieldNow},
		Name: name, Args: args,
	}
}

func fetchArgs(d time.Duration) string { return fmt.Sprintf(`{"url":"https://e.x/%s"}`, d) }

// awaitMoved continues a moved call as its tools.await_local attempt does.
func awaitMoved(ctx context.Context, cat *app.Catalog, inv toolrt.Invocation, o toolrt.Outcome) (toolrt.Outcome, error) {
	return cat.AwaitCall(ctx, awaitScope(inv.Scope), *o.Deferred, &recorder{})
}

// Port of TestBackgroundWebToolsStartInForeground: a web call starts in the
// foreground whatever its arguments say (run_in_background is no
// parameter of theirs); a fast one returns its result, a slow one moves to
// the background at exactly 2 minutes with the automatic receipt, keeps
// running there and gives its result to its await; it runs once.
func TestWebCallsMoveAfterTwoMinutes(t *testing.T) {
	t.Parallel()
	for _, name := range []string{app.ToolWebFetch, app.ToolWebSearch} {
		for _, extra := range []string{``, `,"run_in_background":true`, `,"run_in_background":false`} {
			for _, d := range []time.Duration{time.Second, domain.AutoBackgroundAfter + time.Second} {
				t.Run(fmt.Sprintf("%s/%s/%s", name, extra, d), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						w := &slowWeb{}
						cat := webCatalog(t, w)
						args := fmt.Sprintf(`{"url":"https://e.x/%s"%s}`, d, extra)
						if name == app.ToolWebSearch {
							args = fmt.Sprintf(`{"query":"%s"%s}`, d, extra)
						}
						inv := webCall(name, args, make(chan struct{}))
						start := time.Now()
						o, err := cat.Execute(t.Context(), inv)
						if err != nil {
							t.Fatal(err)
						}
						if d < domain.AutoBackgroundAfter {
							if o.Deferred != nil || o.IsError || time.Since(start) != d {
								t.Fatalf("fast call: deferred %v error %v after %s", o.Deferred != nil, o.IsError, time.Since(start))
							}
						} else {
							want := domain.Receipt(domain.AutoMoved, inv.Exec, domain.AutoBackgroundAfter)
							if o.Deferred == nil || text(o) != want || time.Since(start) != domain.AutoBackgroundAfter {
								t.Fatalf("slow call: %q after %s; want %q at 2 minutes", text(o), time.Since(start), want)
							}
							if app.AwaitKind(*o.Deferred) != app.KindAwaitLocal {
								t.Fatalf("kind %s; want %s", app.AwaitKind(*o.Deferred), app.KindAwaitLocal)
							}
							if o, err = awaitMoved(t.Context(), cat, inv, o); err != nil || o.IsError || time.Since(start) != d {
								t.Fatalf("background result %q, %v after %s", text(o), err, time.Since(start))
							}
						}
						if !strings.Contains(text(o), d.String()) || w.calls.Load() != 1 {
							t.Fatalf("result %q after %d calls", text(o), w.calls.Load())
						}
					})
				})
			}
		}
	}
}

// A drain does not move a call that runs in this process's memory: it
// cannot go to another process, so it keeps its foreground and returns its
// own result.
func TestDrainKeepsTheWebCallInTheForeground(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := &slowWeb{}
		cat := webCatalog(t, w)
		inv := webCall(app.ToolWebFetch, fetchArgs(time.Second), make(chan struct{}))
		drain := make(chan struct{})
		close(drain)
		inv.Drain = drain
		o, err := cat.Execute(t.Context(), inv)
		if err != nil || o.Deferred != nil || o.IsError || !strings.Contains(text(o), time.Second.String()) {
			t.Fatalf("result %q (deferred %v), %v; want its own result", text(o), o.Deferred != nil, err)
		}
	})
}

// Port of TestBackgroundAutomaticOnlySlowCall: the 2 minutes count from
// each call's own start; only the call that runs past them moves, the
// faster ones and one started later return their own results.
func TestOnlyTheSlowCallMoves(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := &slowWeb{}
		cat := webCatalog(t, w)
		batch := make(chan struct{})
		run := func(d time.Duration) (toolrt.Invocation, <-chan toolrt.Outcome) {
			inv := webCall(app.ToolWebFetch, fetchArgs(d), batch)
			out := make(chan toolrt.Outcome, 1)
			go func() {
				o, err := cat.Execute(t.Context(), inv)
				if err != nil {
					t.Error(err)
				}
				out <- o
			}()
			return inv, out
		}
		_, fast := run(time.Second)
		slowInv, slow := run(125 * time.Second)
		time.Sleep(119 * time.Second)
		if o := <-fast; o.Deferred != nil {
			t.Fatalf("the fast call moved: %q", text(o))
		}
		select {
		case o := <-slow:
			t.Fatalf("early move: %q", text(o))
		default:
		}
		_, late := run(5 * time.Second)
		o := <-slow
		if o.Deferred == nil || !strings.Contains(text(o), "after running for over 2 minutes (ID: "+string(slowInv.Exec)+")") {
			t.Fatalf("slow call %q; want the automatic receipt", text(o))
		}
		if l := <-late; l.Deferred != nil {
			t.Fatalf("the later call moved: %q", text(l))
		}
		if r, err := awaitMoved(t.Context(), cat, slowInv, o); err != nil || !strings.Contains(text(r), (125*time.Second).String()) {
			t.Fatalf("slow result %q, %v", text(r), err)
		}
		if w.calls.Load() != 3 {
			t.Fatalf("%d calls; want 3", w.calls.Load())
		}
	})
}

// Port of TestToolDetachAssignsUniqueTaskIDsAndSurvivesRunCancellation:
// send-now moves every running call of the batch, each under its own
// task id, and a moved call goes on after the round's ctx ended.
func TestSendNowMovesCallsThatOutliveTheRound(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := &slowWeb{release: make(chan struct{})}
		cat := webCatalog(t, w)
		round, endRound := context.WithCancel(t.Context())
		batch := make(chan struct{})
		var invs [2]toolrt.Invocation
		var outs [2]toolrt.Outcome
		var wg sync.WaitGroup
		for i := range invs {
			invs[i] = webCall(app.ToolWebFetch, fetchArgs(time.Hour), batch)
			wg.Go(func() {
				var err error
				if outs[i], err = cat.Execute(round, invs[i]); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		close(batch)
		wg.Wait()
		endRound()
		for i, o := range outs {
			if o.Deferred == nil || text(o) != domain.Receipt(domain.Moved, invs[i].Exec, 0) {
				t.Fatalf("call %d: %q; want the send-now receipt", i, text(o))
			}
		}
		if invs[0].Exec == invs[1].Exec {
			t.Fatal("two calls share a task id")
		}
		close(w.release)
		for i, o := range outs {
			if r, err := awaitMoved(t.Context(), cat, invs[i], o); err != nil || r.IsError || !strings.Contains(text(r), "page") {
				t.Fatalf("call %d result %q, %v", i, text(r), err)
			}
		}
	})
}

// Port of TestBackgroundSendNowCompletionAndCancellationRace: a send-now
// racing the call's end never loses the result nor runs the call twice;
// it is either the call's own result or a receipt whose await has it.
func TestSendNowRacingTheEndLosesNothing(t *testing.T) {
	t.Parallel()
	for range 100 {
		w := &slowWeb{release: make(chan struct{})}
		cat := webCatalog(t, w)
		batch := make(chan struct{})
		inv := webCall(app.ToolWebFetch, fetchArgs(time.Hour), batch)
		done := make(chan toolrt.Outcome, 1)
		go func() {
			o, err := cat.Execute(t.Context(), inv)
			if err != nil {
				t.Error(err)
			}
			done <- o
		}()
		testkit.Eventually(t, "the call to start", testkit.Patience, func() bool { return w.calls.Load() > 0 })
		var race sync.WaitGroup
		race.Go(func() { close(w.release) })
		race.Go(func() { close(batch) })
		race.Wait()
		o := <-done
		if o.Deferred != nil {
			var err error
			if o, err = awaitMoved(t.Context(), cat, inv, o); err != nil {
				t.Fatal(err)
			}
		}
		if o.IsError || !strings.Contains(text(o), "page") || w.calls.Load() != 1 {
			t.Fatalf("result %q after %d calls", text(o), w.calls.Load())
		}
	}
}

// A moved call that a stop reaches ends cancelled with the call's own
// error, the end TaskStop and the task view show (old cancelBackground of
// a task that is not a session). Any other end of the await (this
// process stopping) ends the call and keeps no result: it went with the
// process.
func TestStoppingAMovedCall(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		cause error
	}{
		{"stop", execdomain.ErrStopped},
		{"process stops", errors.New("process stopped")},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := &slowWeb{}
				cat := webCatalog(t, w)
				batch := make(chan struct{})
				close(batch)
				inv := webCall(app.ToolWebFetch, fetchArgs(time.Hour), batch)
				o, err := cat.Execute(t.Context(), inv)
				if err != nil || o.Deferred == nil {
					t.Fatalf("not moved: %+v, %v", o, err)
				}
				actx, stop := context.WithCancelCause(t.Context())
				stop(c.cause)
				r, err := awaitMoved(actx, cat, inv, o)
				if c.cause == execdomain.ErrStopped {
					if err != nil || !r.IsError || app.CallOutcome(r).Status != execdomain.Cancelled {
						t.Fatalf("stopped call %+v, %v; want a cancelled error result", r, err)
					}
				} else if !errors.Is(err, c.cause) || r.Result != nil {
					t.Fatalf("await %+v, %v; want no result and the cause", r, err)
				}
				synctest.Wait()
				if w.calls.Load() != 1 {
					t.Fatalf("%d calls", w.calls.Load())
				}
			})
		})
	}
}

// A stop before the call moved ends it in the foreground: the round sees
// the tool's error as for any call, and nothing is left to await.
func TestStopBeforeTheMove(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := &slowWeb{}
		cat := webCatalog(t, w)
		round, stop := context.WithCancelCause(t.Context())
		inv := webCall(app.ToolWebFetch, fetchArgs(time.Hour), make(chan struct{}))
		go func() { time.Sleep(time.Second); stop(execdomain.ErrStopped) }()
		o, err := cat.Execute(round, inv)
		if o.Deferred != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("stopped call %+v, %v; want the tool's error", o, err)
		}
		d, _ := domain.BackgroundDeferred(inv.Exec, inv.Pos, domain.AwaitHandle{Tool: app.ToolWebFetch, Local: true}, domain.Moved)
		if _, err := cat.AwaitCall(t.Context(), awaitScope(inv.Scope), d, &recorder{}); err == nil {
			t.Fatal("a call that never moved was awaited")
		}
	})
}

// Port of TestBackgroundUnsupportedToolStaysSynchronous: a call that is not
// yieldable, or a yieldable one in a round that cannot move it (no exec
// held), never moves, however long it runs.
func TestCallsThatCannotMoveStayInTheForeground(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := &slowWeb{}
		cat := webCatalog(t, w)
		inv := webCall(app.ToolWebFetch, fetchArgs(3*domain.AutoBackgroundAfter), nil)
		start := time.Now()
		if o, err := cat.Execute(t.Context(), inv); err != nil || o.Deferred != nil || time.Since(start) != 3*domain.AutoBackgroundAfter {
			t.Fatalf("call without send-now %+v, %v after %s", o, err, time.Since(start))
		}
		plain, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}}, []toolrt.Tool{sleeper{}})
		if err != nil {
			t.Fatal(err)
		}
		batch := make(chan struct{})
		close(batch)
		start = time.Now()
		o, err := plain.Execute(t.Context(), webCall("Sleep", `{}`, batch))
		if err != nil || o.Deferred != nil || text(o) != "slept" || time.Since(start) != 3*domain.AutoBackgroundAfter {
			t.Fatalf("plain call %+v, %v after %s", o, err, time.Since(start))
		}
	})
}

// sleeper is a plain tool that does not yield.
type sleeper struct{}

func (sleeper) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "Sleep"}, nil
}
func (sleeper) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: app.GroupWeb}
}
func (sleeper) InvokableRun(context.Context, string, ...einotool.Option) (string, error) {
	time.Sleep(3 * domain.AutoBackgroundAfter)
	return "slept", nil
}

// Port of TestToolDetachRecoversPanic: a panic in a call that may move is
// that call's error result; the process goes on.
func TestPanicInAMovableCallIsItsResult(t *testing.T) {
	t.Parallel()
	w := &slowWeb{panics: true}
	cat := webCatalog(t, w)
	o, err := cat.Execute(t.Context(), webCall(app.ToolWebFetch, fetchArgs(time.Second), make(chan struct{})))
	if err != nil || !o.IsError || !strings.Contains(text(o), "panicked: broken tool") {
		t.Fatalf("panic result %q, %v", text(o), err)
	}
}

// Port of TestBackgroundToolMalformedArgsAreToolErrors: arguments that are
// not a JSON object are the call's tool error; it never runs.
func TestMovableCallMalformedArgs(t *testing.T) {
	t.Parallel()
	w := &slowWeb{}
	cat := webCatalog(t, w)
	for _, args := range []string{`[]`, `{bad`} {
		o, err := cat.Execute(t.Context(), webCall(app.ToolWebFetch, args, make(chan struct{})))
		if err != nil || !o.IsError || !strings.HasPrefix(text(o), `{"error":`) {
			t.Fatalf("%s: %q, %v", args, text(o), err)
		}
	}
	if w.calls.Load() != 0 {
		t.Fatalf("%d calls with malformed arguments", w.calls.Load())
	}
}

type blockedSpace struct {
	*memSpace
	release <-chan struct{}
}

func (s blockedSpace) Read(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, offset, length int64) (filesdomain.EntryView, io.ReadCloser, error) {
	select {
	case <-s.release:
		return s.memSpace.Read(ctx, owner, p, offset, length)
	case <-ctx.Done():
		return filesdomain.EntryView{}, nil, ctx.Err()
	}
}

// Once a cloud transfer starts in or moves to the background, its progress
// reports go to the background attempt's Emitter passed to AwaitCall rather
// than to the retired foreground Emitter, and a nil Emitter is ignored.
func TestDetachedTransferForwardsProgressToCurrentEmitter(t *testing.T) {
	t.Parallel()
	t.Run("started_in_background", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			space := newMemSpace()
			space.seed("a.txt", "aaa")
			release := make(chan struct{})
			cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}},
				app.GeneralTools(app.GeneralDeps{CloudSpace: blockedSpace{space, release}, Clock: wallClock{}, MaxFileSize: 1 << 20}))
			if err != nil {
				t.Fatal(err)
			}
			retired, current := &progressLog{}, &progressLog{}
			inv := cloudCall(domain.ToolCopy, `{"source":"space:/","dest":"/cloud","run_in_background":true}`, memWorld{newMemFS(false, nil)}, retired, make(chan struct{}))
			out, err := cat.Execute(t.Context(), inv)
			if err != nil || out.Deferred == nil {
				t.Fatalf("start: %+v, %v", out, err)
			}
			done := make(chan struct{})
			var result toolrt.Outcome
			go func() {
				defer close(done)
				result, err = cat.AwaitCall(t.Context(), awaitScope(inv.Scope), *out.Deferred, current)
			}()
			synctest.Wait()
			close(release)
			<-done
			if err != nil || result.IsError {
				t.Fatalf("await: %+v, %v", result, err)
			}
			if len(retired.got) != 0 {
				t.Fatalf("retired emitter got progress %+v, want none", retired.got)
			}
			if got := current.last(t); got != (tool.Progress{Done: 1, Total: 1, Bytes: 3, TotalBytes: 3}) {
				t.Fatalf("background progress = %+v", got)
			}
		})
	})

	t.Run("moved_from_foreground", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			space := newMemSpace()
			space.seed("a.txt", "aaa")
			release := make(chan struct{})
			cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}},
				app.GeneralTools(app.GeneralDeps{CloudSpace: blockedSpace{space, release}, Clock: wallClock{}, MaxFileSize: 1 << 20}))
			if err != nil {
				t.Fatal(err)
			}
			retired, current := &progressLog{}, &progressLog{}
			batch := make(chan struct{})
			inv := cloudCall(domain.ToolCopy, `{"source":"space:/","dest":"/cloud"}`, memWorld{newMemFS(false, nil)}, retired, batch)
			fgDone := make(chan struct{})
			var out toolrt.Outcome
			var fgErr error
			go func() {
				defer close(fgDone)
				out, fgErr = cat.Execute(t.Context(), inv)
			}()
			synctest.Wait()
			close(batch)
			<-fgDone
			if fgErr != nil || out.Deferred == nil {
				t.Fatalf("move: %+v, %v", out, fgErr)
			}
			fgCount := len(retired.got)
			if fgCount == 0 {
				t.Fatal("foreground emitter got no initial progress before move")
			}

			done := make(chan struct{})
			var result toolrt.Outcome
			go func() {
				defer close(done)
				result, err = cat.AwaitCall(t.Context(), awaitScope(inv.Scope), *out.Deferred, current)
			}()
			synctest.Wait()
			close(release)
			<-done
			if err != nil || result.IsError {
				t.Fatalf("await: %+v, %v", result, err)
			}
			if len(retired.got) != fgCount {
				t.Fatalf("retired emitter got post-move progress: %+v (before move: %d)", retired.got, fgCount)
			}
			if got := current.last(t); got != (tool.Progress{Done: 1, Total: 1, Bytes: 3, TotalBytes: 3}) {
				t.Fatalf("background progress = %+v", got)
			}
		})
	})

	t.Run("nil_await_emitter", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			space := newMemSpace()
			space.seed("a.txt", "aaa")
			release := make(chan struct{})
			cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}},
				app.GeneralTools(app.GeneralDeps{CloudSpace: blockedSpace{space, release}, Clock: wallClock{}, MaxFileSize: 1 << 20}))
			if err != nil {
				t.Fatal(err)
			}
			retired := &progressLog{}
			inv := cloudCall(domain.ToolCopy, `{"source":"space:/","dest":"/cloud","run_in_background":true}`, memWorld{newMemFS(false, nil)}, retired, make(chan struct{}))
			out, err := cat.Execute(t.Context(), inv)
			if err != nil || out.Deferred == nil {
				t.Fatalf("start: %+v, %v", out, err)
			}
			done := make(chan struct{})
			var result toolrt.Outcome
			go func() {
				defer close(done)
				result, err = cat.AwaitCall(t.Context(), awaitScope(inv.Scope), *out.Deferred, nil)
			}()
			synctest.Wait()
			close(release)
			<-done
			if err != nil || result.IsError || len(retired.got) != 0 {
				t.Fatalf("await with nil emitter: %+v, %v, retired=%+v", result, err, retired.got)
			}
		})
	})
}

type chunkTool struct {
	gate <-chan struct{}
}

func (chunkTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "Chunks"}, nil
}

func (chunkTool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.Yes, Group: app.GroupWeb}
}

func (c chunkTool) InvokableRun(_ context.Context, _ string, opts ...einotool.Option) (string, error) {
	sc, _ := toolrt.ScopeOf(opts...)
	_ = sc.Emit.Output(sc.Exec, []byte("before\n"))
	<-c.gate
	_ = sc.Emit.Output(sc.Exec, []byte("after\n"))
	return "ok", nil
}

// Output emitted by a detachable tool switches from the foreground Emitter to
// the background attempt's Emitter once moved.
func TestDetachedCallForwardsOutputToCurrentEmitter(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}}, []toolrt.Tool{chunkTool{gate: gate}})
		if err != nil {
			t.Fatal(err)
		}
		fgRec, bgRec := &recorder{}, &recorder{}
		batch := make(chan struct{})
		inv := webCall("Chunks", `{}`, batch)
		inv.Emit = fgRec
		fgDone := make(chan struct{})
		var out toolrt.Outcome
		go func() {
			defer close(fgDone)
			out, err = cat.Execute(t.Context(), inv)
		}()
		synctest.Wait()
		close(batch)
		<-fgDone
		if err != nil || out.Deferred == nil {
			t.Fatalf("move: %+v, %v", out, err)
		}
		done := make(chan struct{})
		var res toolrt.Outcome
		go func() {
			defer close(done)
			res, err = cat.AwaitCall(t.Context(), awaitScope(inv.Scope), *out.Deferred, bgRec)
		}()
		synctest.Wait()
		close(gate)
		<-done
		if err != nil || res.IsError {
			t.Fatalf("await: %+v, %v", res, err)
		}
		if string(fgRec.out) != "before\n" || string(bgRec.out) != "after\n" {
			t.Fatalf("fg=%q bg=%q, want before/after split", fgRec.out, bgRec.out)
		}
	})
}

type leaseTool struct {
	fgSeen chan kernel.LeaseRef
	gate   <-chan struct{}
	bgSeen chan kernel.LeaseRef
}

func (leaseTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "LeaseCheck"}, nil
}

func (leaseTool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.Yes, Group: app.GroupWeb}
}

func (l leaseTool) InvokableRun(ctx context.Context, _ string, opts ...einotool.Option) (string, error) {
	sc, _ := toolrt.ScopeOf(opts...)
	first, err := sc.LeaseSource.CurrentLease(ctx)
	if err != nil {
		return "", err
	}
	l.fgSeen <- first
	<-l.gate
	next, err := sc.LeaseSource.CurrentLease(ctx)
	if err != nil {
		return "", err
	}
	l.bgSeen <- next
	return "ok", nil
}

// When a detachable in-process call moves to the background, its LeaseSource
// pauses reads during the handoff, returns the background attempt's new
// lease generation once AwaitCall delivers it, and unblocks on AbortDetached.
func TestDetachedCallAdvancesLeaseSourceOnBackgroundHandoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		tl := leaseTool{fgSeen: make(chan kernel.LeaseRef, 1), gate: gate, bgSeen: make(chan kernel.LeaseRef, 1)}
		cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}}, []toolrt.Tool{tl})
		if err != nil {
			t.Fatal(err)
		}
		batch := make(chan struct{})
		inv := webCall("LeaseCheck", `{}`, batch)
		fgLease := *inv.Lease
		bgLease := kernel.LeaseRef{Key: fgLease.Key, Gen: fgLease.Gen + 1}

		fgDone := make(chan struct{})
		var out toolrt.Outcome
		var fgErr error
		go func() {
			defer close(fgDone)
			out, fgErr = cat.Execute(t.Context(), inv)
		}()
		if got := <-tl.fgSeen; got != fgLease {
			t.Fatalf("foreground lease = %v, want %v", got, fgLease)
		}
		close(batch)
		<-fgDone
		if fgErr != nil || out.Deferred == nil {
			t.Fatalf("move: %+v, %v", out, fgErr)
		}

		// Unblock the call before AwaitCall runs: LeaseSource must wait for bgLease.
		close(gate)
		synctest.Wait()
		select {
		case got := <-tl.bgSeen:
			t.Fatalf("LeaseSource returned %v before background handoff installed %v", got, bgLease)
		default:
		}

		sc := awaitScope(inv.Scope)
		sc.Lease = &bgLease
		res, err := cat.AwaitCall(t.Context(), sc, *out.Deferred, &recorder{})
		if err != nil || res.IsError {
			t.Fatalf("await: %+v, %v", res, err)
		}
		if got := <-tl.bgSeen; got != bgLease {
			t.Fatalf("background lease = %v, want %v", got, bgLease)
		}
	})

	// Aborting a detached call while blocked in LeaseSource handoff exits cleanly.
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		tl := leaseTool{fgSeen: make(chan kernel.LeaseRef, 1), gate: gate, bgSeen: make(chan kernel.LeaseRef, 1)}
		cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}}, []toolrt.Tool{tl})
		if err != nil {
			t.Fatal(err)
		}
		batch := make(chan struct{})
		inv := webCall("LeaseCheck", `{}`, batch)
		fgDone := make(chan struct{})
		go func() {
			defer close(fgDone)
			_, _ = cat.Execute(t.Context(), inv)
		}()
		<-tl.fgSeen
		close(batch)
		<-fgDone
		close(gate)
		synctest.Wait()
		cat.AbortDetached(inv.Exec)
	})
}

type blockingFetcher struct {
	started  chan struct{}
	canceled chan struct{}
	release  chan struct{}
}

func (f blockingFetcher) Fetch(ctx context.Context, r web.FetchRequest) (web.FetchResponse, error) {
	close(f.started)
	select {
	case <-ctx.Done():
		close(f.canceled)
		return web.FetchResponse{}, ctx.Err()
	case <-f.release:
		return web.FetchResponse{FinalURL: r.URL, Status: 200, ContentType: "text/plain", Body: []byte("ok")}, nil
	}
}

// A detached in-process call whose handoff commit fails or whose await work
// item is cancelled before running is cancelled and waited for by
// AbortDetached and by ReleaseCancelled, leaving nothing to await.
func TestAbortDetachedCancelsBackgroundCall(t *testing.T) {
	t.Parallel()
	t.Run("abort_uncommitted_handoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := blockingFetcher{started: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
			defer close(f.release)
			cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}}, apptest.WebTools(nil, f))
			if err != nil {
				t.Fatal(err)
			}
			batch := make(chan struct{})
			close(batch)
			inv := webCall(app.ToolWebFetch, `{"url":"https://e.x/slow"}`, batch)
			out, err := cat.Execute(t.Context(), inv)
			if err != nil || out.Deferred == nil {
				t.Fatalf("move: %+v, %v", out, err)
			}
			<-f.started
			cat.AbortDetached(inv.Exec)
			select {
			case <-f.canceled:
			default:
				t.Fatal("AbortDetached returned before the detached call exited")
			}
			cat.AbortDetached(inv.Exec) // repeating is a no-op
			if _, err := cat.AwaitCall(t.Context(), awaitScope(inv.Scope), *out.Deferred, &recorder{}); err == nil {
				t.Fatal("aborted detached call was still awaitable")
			}
		})
	})

	t.Run("release_cancelled_local_payload", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := blockingFetcher{started: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
			defer close(f.release)
			cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}}, apptest.WebTools(nil, f))
			if err != nil {
				t.Fatal(err)
			}
			batch := make(chan struct{})
			close(batch)
			inv := webCall(app.ToolWebFetch, `{"url":"https://e.x/slow"}`, batch)
			out, err := cat.Execute(t.Context(), inv)
			if err != nil || out.Deferred == nil {
				t.Fatalf("move: %+v, %v", out, err)
			}
			<-f.started
			payload, err := app.EncodeAwait(app.AwaitPayload{Scope: awaitScope(inv.Scope), Deferred: *out.Deferred})
			if err != nil {
				t.Fatal(err)
			}
			if err := cat.ReleaseCancelled(t.Context(), payload); err != nil {
				t.Fatalf("ReleaseCancelled: %v", err)
			}
			select {
			case <-f.canceled:
			default:
				t.Fatal("ReleaseCancelled returned before the local call exited")
			}
			if _, err := cat.AwaitCall(t.Context(), awaitScope(inv.Scope), *out.Deferred, &recorder{}); err == nil {
				t.Fatal("released local call was still awaitable")
			}
		})
	})
}
