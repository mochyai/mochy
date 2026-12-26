//go:build darwin || linux || windows

package wire

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/transport/inproc"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func openAISSE(text string) string {
	b, _ := json.Marshal(map[string]any{
		"id":     "chatcmpl-1",
		"object": "chat.completion.chunk",
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{"content": text}},
			{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"},
		},
	})
	return "data: " + string(b) + "\n\ndata: [DONE]\n\n"
}

func openAIImageJSON() string {
	// Valid 1x1 PNG payload for OpenAI image generation responses.
	b, _ := json.Marshal(map[string]any{
		"created": 1700000000,
		"data": []map[string]any{
			{"b64_json": "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="},
		},
	})
	return string(b)
}

func runBoundStream(ctx context.Context, b modelapp.Bound) (string, error) {
	var m einomodel.BaseChatModel = b.Model
	in := []*schema.Message{schema.UserMessage("hi")}
	for {
		sr, err := m.Stream(ctx, in)
		var out strings.Builder
		if err == nil {
			for {
				chunk, rerr := sr.Recv()
				if errors.Is(rerr, io.EOF) {
					break
				}
				if rerr != nil {
					err = rerr
					break
				}
				out.WriteString(chunk.Content)
			}
			sr.Close()
		}
		if err == nil {
			return out.String(), nil
		}
		if !b.Failover.ShouldFailover(ctx, nil, err) {
			return "", err
		}
		next, _, ferr := b.Failover.GetFailoverModel(ctx, &adk.FailoverContext[*schema.Message]{LastErr: err})
		if ferr != nil {
			return "", ferr
		}
		m = next
	}
}

func runBoundGenerate(ctx context.Context, b modelapp.Bound) (*schema.Message, error) {
	var m einomodel.BaseChatModel = b.Model
	in := []*schema.Message{schema.UserMessage("draw")}
	for {
		msg, err := m.Generate(ctx, in)
		if err == nil {
			return msg, nil
		}
		if !b.Failover.ShouldFailover(ctx, nil, err) {
			return nil, err
		}
		next, _, ferr := b.Failover.GetFailoverModel(ctx, &adk.FailoverContext[*schema.Message]{LastErr: err})
		if ferr != nil {
			return nil, ferr
		}
		m = next
	}
}

// End-to-end integration of real machine.Service + egressapp.MachineSender +
// modelapp.Router + hostexec.Executor + Sweep over SQLite and PostgreSQL with
// a shared logical clock:
//  1. FirstFrameTimeout (60s) < DefaultGrace (120s): disconnecting at 50s keeps
//     retrying across short timeout slices (60s, 120s) and recovers on reconnect
//     at 150s without touching the backup server channel.
//  2. Same timeline without reconnect: Sweep at GraceUntil (170s) moves the
//     machine to StateOffline and immediately fails over to the backup channel
//     with zero extra backoff.
//  3. Queued non-idempotent (image-output) cancel in StateGrace commits
//     CallEndedState before failover so immediate reconnect + DispatchQueued
//     never double-dispatches the canceled request.
func TestRealGraceTimingAndQueuedCancel(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		setup := func(t *testing.T, grace time.Duration, upAURL, upBURL string, imageOut bool) (
			*logicalclock.Clock, *machineStack, *modelStack, kernel.OwnerID, kernel.MachineID, modeldomain.ModelID,
		) {
			t.Helper()
			base := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
			clk := logicalclock.New(base)
			keys := testKeys(t)
			plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
			plan.Egress.BlockPrivateNetworks = false
			ms, err := buildMachine(db, keys, clk, &Machines{Grace: &grace}, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			hourBackoff := func(int) time.Duration { return time.Hour }
			mds, err := buildModel(db, keys, serverSender(plan, clk), clk, nil, "", "", ms.Service, ms.sender(clk),
				nil, false, hourBackoff, func(s egress.Sender) egress.Sender { return s }, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			owner := kernel.OwnerID("alice-" + kernel.NewID[string]("o"))
			scope := modeldomain.OwnerScope(owner)
			mid, err := ms.Service.RegisterLocal(t.Context(), owner, machinedomain.InstallID("inst-"+string(owner)), machinedomain.Metadata{DisplayName: "laptop"})
			if err != nil {
				t.Fatal(err)
			}
			chA, err := mds.ChannelOps.Create(t.Context(), modelapp.CreateChannelInput{
				Scope:     scope,
				Name:      "machine-a",
				ClientKey: "machine-a",
				BaseURL:   upAURL + "/v1",
				Format:    modeldomain.FormatOpenAI,
				Location:  modeldomain.Location{Kind: egressdomain.LocationMachine, Machine: mid},
				Key:       modelapp.Key{Plain: kernel.NewSecret("sk-machine")},
			})
			if err != nil {
				t.Fatal(err)
			}
			chB, err := mds.ChannelOps.Create(t.Context(), modelapp.CreateChannelInput{
				Scope:     scope,
				Name:      "server-b",
				ClientKey: "server-b",
				BaseURL:   upBURL + "/v1",
				Format:    modeldomain.FormatOpenAI,
				Location:  modeldomain.Location{Kind: egressdomain.LocationServer},
				Key:       modelapp.Key{Plain: kernel.NewSecret("sk-server")},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := mds.Settings.ReorderChannels(t.Context(), owner, []string{chA.Key, chB.Key}); err != nil {
				t.Fatal(err)
			}
			caps := modeldomain.Capabilities{
				Modalities: modeldomain.Modalities{
					In:  []modeldomain.Modality{modeldomain.ModalityText},
					Out: []modeldomain.Modality{modeldomain.ModalityText},
				},
				Limits: modeldomain.Limits{ContextWindow: 65536, MaxOutput: 4096},
			}
			if imageOut {
				caps.Modalities.Out = []modeldomain.Modality{modeldomain.ModalityImage}
			}
			mv, err := mds.Models.CreateModel(t.Context(), modelapp.CreateModelInput{
				Scope: scope,
				Key:   "m1",
				Name:  "Model 1",
				Caps:  caps,
			})
			if err != nil {
				t.Fatal(err)
			}
			mv, err = mds.Models.BindChannel(t.Context(), scope, mv.ID, mv.Version, chA.ID, "up-a")
			if err != nil {
				t.Fatal(err)
			}
			mv, err = mds.Models.BindChannel(t.Context(), scope, mv.ID, mv.Version, chB.ID, "up-b")
			if err != nil {
				t.Fatal(err)
			}
			ffSec := 60
			if _, err := mds.Settings.UpdateRoutingPolicy(t.Context(), owner, modeldomain.RoutingOverrides{
				FirstFrameTimeoutSec: &ffSec,
			}); err != nil {
				t.Fatal(err)
			}
			return clk, ms, mds, owner, mid, mv.ID
		}

		dial := func(t *testing.T, svc *machineapp.Service, clk kernel.Clock, mid kernel.MachineID) *inproc.Link {
			t.Helper()
			x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: kernel.NewID[string]("boot"), Clock: clk})
			if err != nil {
				t.Fatal(err)
			}
			caps := inproc.Capabilities()
			caps.HTTPRelay = true
			l, err := inproc.DialWith(t.Context(), svc, x, mid, caps)
			if err != nil {
				x.Close()
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = l.Close(context.Background())
				x.Close()
			})
			return l
		}

		waitQueued := func(t *testing.T, ms *machineStack, mid kernel.MachineID, exclude machinedomain.CallID) machinedomain.CallID {
			t.Helper()
			var cid machinedomain.CallID
			testkit.Eventually(t, "queued call on machine", testkit.Patience, func() bool {
				calls, err := ms.Store.ListCalls(t.Context(), machineapp.CallFilter{
					Machine: mid,
					States:  []machinedomain.CallState{machinedomain.CallQueuedState},
				})
				if err != nil {
					return false
				}
				for _, c := range calls {
					if c.ID() != exclude {
						cid = c.ID()
						return true
					}
				}
				return false
			})
			return cid
		}

		acquireLease := func(t *testing.T, key string) kernel.LeaseRef {
			t.Helper()
			_, release := db.Process().Hold(t.Context(), key)
			t.Cleanup(release)
			var ref kernel.LeaseRef
			if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
				r, err := db.Leases().Acquire(tx, key)
				if err != nil {
					return err
				}
				tx.OnCommit(func() { ref = r })
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			return ref
		}

		for _, reconnects := range []bool{true, false} {
			name := "reconnects within real grace before Sweep recovers on machine"
			if !reconnects {
				name = "Sweep at GraceUntil transitions to StateOffline and fails over immediately"
			}
			t.Run(name, func(t *testing.T) {
				firstHit := make(chan struct{})
				releaseFirst := make(chan struct{})
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
				var upAHits, upBHits atomic.Int32
				upA := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
					_, _ = io.ReadAll(r.Body)
					if upAHits.Add(1) == 1 {
						close(firstHit)
						select {
						case <-releaseFirst:
						case <-r.Context().Done():
						}
						return
					}
					rw.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(rw, openAISSE("ok-from-machine"))
				}))
				t.Cleanup(upA.Close)
				t.Cleanup(release)

				upB := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
					_, _ = io.ReadAll(r.Body)
					upBHits.Add(1)
					rw.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(rw, openAISSE("ok-from-backup"))
				}))
				t.Cleanup(upB.Close)

				clk, ms, mds, owner, mid, modelID := setup(t, machineapp.DefaultGrace, upA.URL, upB.URL, false)
				base := clk.Now()
				l1 := dial(t, ms.Service, clk, mid)

				lease := acquireLease(t, "run/"+kernel.NewID[string]("r"))
				b, err := mds.Router.Bind(t.Context(), modelapp.CallSpec{
					Owner: owner, Tree: "tree-1", Branch: "br-1", Run: "run-1", Root: "run-1", RunExec: "exec-1", Admit: "adm-1", Purpose: "run", Model: modelID, Lease: lease,
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(b.Release)

				type result struct {
					text string
					err  error
				}
				done := make(chan result, 1)
				go func() {
					text, err := runBoundStream(t.Context(), b)
					done <- result{text, err}
				}()

				select {
				case <-firstHit:
				case res := <-done:
					t.Fatalf("attempt 1 exited early before reaching machine upstream: text=%q err=%v", res.text, res.err)
				case <-time.After(testkit.Patience):
					t.Fatal("attempt 1 never reached machine upstream")
				}
				// Wait for the protocol 1.4 write-progress chunk to move attempt 1 into
				// Stage 2 at t=0 (arming SlowTTFT at +20s, distinct from KeepHolding's
				// +30s resync timer) before advancing to t=50s.
				testkit.Eventually(t, "attempt 1 entered Stage 2", testkit.Patience, func() bool {
					dl, ok := clk.NextDeadline()
					return ok && dl.Equal(base.Add(20*time.Second))
				})

				// Disconnect at t=50s -> real StateGrace with GraceUntil = t+170s.
				clk.AdvanceTo(base.Add(50 * time.Second))
				if err := l1.Close(t.Context()); err != nil {
					t.Fatal(err)
				}

				// t=60s: Attempt 1 hits 60s FirstFrameTimeout -> ExecutorLost -> Attempt 2 queues in StateGrace.
				testkit.Eventually(t, "60s attempt 1 timer armed", testkit.Patience, func() bool {
					dl, ok := clk.NextDeadline()
					return ok && dl.Equal(base.Add(60*time.Second))
				})
				clk.AdvanceTo(base.Add(60 * time.Second))
				q2 := waitQueued(t, ms, mid, "")

				// t=120s: Attempt 2 hits 60s SendTimeout while still in StateGrace -> confirmQueuedCancel + InGrace -> Attempt 3 queues.
				testkit.Eventually(t, "120s attempt 2 timer armed", testkit.Patience, func() bool {
					dl, ok := clk.NextDeadline()
					return ok && dl.Equal(base.Add(120*time.Second))
				})
				clk.AdvanceTo(base.Add(120 * time.Second))
				_ = waitQueued(t, ms, mid, q2)
				// Confirm Attempt 2 was committed ended before Attempt 3 started.
				if c2, _, err := ms.Store.GetCall(t.Context(), q2); err != nil || c2.State() != machinedomain.CallEndedState || c2.WasDispatched() {
					t.Fatalf("attempt 2 call = %+v err=%v, want CallEndedState && !dispatched", c2, err)
				}
				// Wait for Attempt 2's detached cancel to finish and Attempt 3's
				// 180s send timer to be armed before advancing the clock again.
				testkit.Eventually(t, "180s attempt 3 timer armed", testkit.Patience, func() bool {
					dl, ok := clk.NextDeadline()
					return ok && dl.Equal(base.Add(180*time.Second))
				})

				if reconnects {
					// t=150s (< 170s GraceUntil): reconnect dispatches Attempt 3 and recovers on machine.
					clk.AdvanceTo(base.Add(150 * time.Second))
					_ = dial(t, ms.Service, clk, mid)
					res := <-done
					if res.err != nil || res.text != "ok-from-machine" {
						t.Fatalf("result = %+v, want ok-from-machine", res)
					}
					if upAHits.Load() != 2 || upBHits.Load() != 0 {
						t.Fatalf("hits upA=%d upB=%d, want 2 and 0 (attempt 2 never dispatched)", upAHits.Load(), upBHits.Load())
					}
				} else {
					// t=170s (== GraceUntil): real Sweep expires Grace -> StateOffline -> immediate failover to backup with 0ms extra backoff.
					clk.AdvanceTo(base.Add(170 * time.Second))
					if err := ms.Service.Sweep(t.Context()); err != nil {
						t.Fatal(err)
					}
					res := <-done
					if res.err != nil || res.text != "ok-from-backup" {
						t.Fatalf("result = %+v, want ok-from-backup", res)
					}
					if upAHits.Load() != 1 || upBHits.Load() != 1 {
						t.Fatalf("hits upA=%d upB=%d, want 1 and 1", upAHits.Load(), upBHits.Load())
					}
					if elapsed := clk.Now().Sub(base); elapsed != 170*time.Second {
						t.Fatalf("elapsed = %v, want 170s (zero extra backoff)", elapsed)
					}
				}
			})
		}

		t.Run("queued non-idempotent image call commits cancel before failover so immediate reconnect never double-dispatches", func(t *testing.T) {
			var upAHits, upBHits atomic.Int32
			upA := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				upAHits.Add(1)
				rw.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(rw, openAIImageJSON())
			}))
			t.Cleanup(upA.Close)
			upB := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				upBHits.Add(1)
				rw.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(rw, openAIImageJSON())
			}))
			t.Cleanup(upB.Close)

			// Use Grace=240s so machine is still in StateGrace when imageTimeFloor (180s) fires.
			clk, ms, mds, owner, mid, modelID := setup(t, 240*time.Second, upA.URL, upB.URL, true)
			base := clk.Now()
			l1 := dial(t, ms.Service, clk, mid)
			if err := l1.Close(t.Context()); err != nil {
				t.Fatal(err)
			}

			lease := acquireLease(t, "run/"+kernel.NewID[string]("r"))
			b, err := mds.Router.Bind(t.Context(), modelapp.CallSpec{
				Owner: owner, Tree: "tree-img", Branch: "br-img", Run: "run-img", Root: "run-img", RunExec: "exec-img", Admit: "adm-img", Purpose: "run", Model: modelID, Lease: lease,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(b.Release)

			type result struct {
				msg *schema.Message
				err error
			}
			done := make(chan result, 1)
			go func() {
				msg, err := runBoundGenerate(t.Context(), b)
				done <- result{msg, err}
			}()

			q1 := waitQueued(t, ms, mid, "")
			testkit.Eventually(t, "180s image timer armed", testkit.Patience, func() bool {
				dl, ok := clk.NextDeadline()
				return ok && dl.Equal(base.Add(180*time.Second))
			})
			// Advance to imageTimeFloor (180s): brand-new image call queued in StateGrace
			// commits cancel in DB before returning Sent=false, allowing safe failover to backup.
			clk.AdvanceTo(base.Add(180 * time.Second))
			res := <-done
			if res.err != nil || res.msg == nil || len(res.msg.AssistantGenMultiContent) == 0 {
				t.Fatalf("result = msg:%v err:%v, want generated image from backup", res.msg, res.err)
			}
			if c1, _, err := ms.Store.GetCall(t.Context(), q1); err != nil || c1.State() != machinedomain.CallEndedState || c1.WasDispatched() {
				t.Fatalf("queued image call = %+v err=%v, want CallEndedState && !dispatched", c1, err)
			}
			// Wait for Attempt 1's detached cancel timer (185s) to finish cleanly
			// before reconnecting and closing the test DB.
			testkit.Eventually(t, "attempt 1 detached cancel finished", testkit.Patience, func() bool {
				_, ok := clk.NextDeadline()
				return !ok
			})
			// Immediately reconnect machine: DispatchQueued must NOT dispatch q1.
			_ = dial(t, ms.Service, clk, mid)
			if upAHits.Load() != 0 || upBHits.Load() != 1 {
				t.Fatalf("hits upA=%d upB=%d, want 0 and 1 (zero double-billing)", upAHits.Load(), upBHits.Load())
			}
		})
	})
}
