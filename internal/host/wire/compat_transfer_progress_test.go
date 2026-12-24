//go:build darwin || linux

package wire

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// asDocker is a fake sandbox under the docker provider id, so the plan's
// registry opens its worlds.
type asDocker struct{ p *fake.Provisioner }

func toDocker(r execenv.Ref) execenv.Ref {
	if r.Provider == fake.ProviderID {
		r.Provider = string(hostdomain.SandboxDocker)
	}
	return r
}

func toFake(r execenv.Ref) execenv.Ref {
	if r.Provider == string(hostdomain.SandboxDocker) {
		r.Provider = fake.ProviderID
	}
	return r
}

func (a asDocker) Ensure(ctx context.Context, k execenv.WorldKey, s execenv.Spec) (execenv.Ref, error) {
	r, err := a.p.Ensure(ctx, k, s)
	return toDocker(r), err
}
func (a asDocker) Inspect(ctx context.Context, r execenv.Ref) (execenv.Status, error) {
	return a.p.Inspect(ctx, toFake(r))
}
func (a asDocker) List(ctx context.Context, l execenv.Label) ([]execenv.Ref, error) {
	rs, err := a.p.List(ctx, l)
	for i := range rs {
		rs[i] = toDocker(rs[i])
	}
	return rs, err
}
func (a asDocker) Destroy(ctx context.Context, r execenv.Ref) error {
	return a.p.Destroy(ctx, toFake(r))
}
func (a asDocker) Open(ctx context.Context, r execenv.Ref) (execenv.World, error) {
	w, err := a.p.Open(ctx, toFake(r))
	if err != nil {
		return nil, err
	}
	return dockerWorld{w}, nil
}
func (a asDocker) AttachTerminal(ctx context.Context, r execenv.Ref, t execenv.TermSpec) (execenv.Terminal, error) {
	return a.p.AttachTerminal(ctx, toFake(r), t)
}

type dockerWorld struct{ execenv.World }

func (w dockerWorld) Ref() execenv.Ref { return toDocker(w.World.Ref()) }

// Requirement (old cloud_pull progress on the call's card): a foreground
// cloud_pull's transfer progress reaches the old stream as tool_progress
// named by its call, in the old shape, after the call's start and before
// its result, and the result is the pull's counts.
func TestCloudPullProgressReachesTheCard(t *testing.T) {
	t.Parallel()
	cat := catalog(nil)
	b := fake.NewBackend(t.TempDir())
	cat.Exec = map[hostdomain.SandboxProviderID]func(hostdomain.DeploymentPlan) (execenv.Provisioner, error){
		hostdomain.SandboxDocker: func(hostdomain.DeploymentPlan) (execenv.Provisioner, error) { return asDocker{b.New()}, nil },
	}
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		// A relative dest stays inside the fake world's root.
		args, _ := json.Marshal(map[string]any{"source": "space:/docs", "dest": "pulled"})
		up := fakeoai.New(t, fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_pull", Name: "Copy", Arguments: string(args)}}},
			fakeoai.Text("pulled"))
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "compat-root")
		plan.Sandbox = hostdomain.SandboxDocker
		p := &compatProc{t: t, proc: &readiness{}}
		rt, err := New(cat, nil, &keyStore{}, Options{Deploy: upDeploy(up)}).Assemble(t.Context(), plan, db, p.proc.get)
		if err != nil {
			t.Fatal(err)
		}
		p.rt = rt.(*Runtime)
		p.srv = httptest.NewServer(p.rt.Handler())
		t.Cleanup(func() { stop(t, p.rt) })
		t.Cleanup(p.srv.Close)
		p.start()
		p.spaceUpload("docs", "a.txt", "text/plain", []byte("aaa"), http.StatusCreated)

		body := agentChat("run-pull", "", "pull docs")
		body["forwardedProps"].(map[string]any)["agent_config"].(map[string]any)["tools"] = []any{"runner"}
		fs := awaitFrame(t, p.open(p.request(http.MethodPost, "/api/v1/chat", body)).frames(), "the run's end",
			func(f frame) bool { return f.typ() == "RUN_FINISHED" })
		start, result, last := -1, -1, map[string]any(nil)
		for i, f := range fs {
			v, _ := f.ev["value"].(map[string]any)
			switch {
			case f.typ() == "TOOL_CALL_START" && f.ev["toolCallId"] == "call_pull":
				start = i
			case f.typ() == "TOOL_CALL_RESULT" && f.ev["toolCallId"] == "call_pull":
				result = i
				if c, _ := f.ev["content"].(string); !strings.Contains(c, `"new":1`) {
					t.Fatalf("result %v", f.ev)
				}
			case f.typ() == "CUSTOM" && f.ev["name"] == "tool_progress" && v["tool_call_id"] == "call_pull":
				if start < 0 || result >= 0 || f.id != "" {
					t.Fatalf("progress at %d (start %d, result %d, id %q): %v", i, start, result, f.id, types(fs))
				}
				if _, ok := v["round"]; ok {
					t.Fatalf("transfer progress carries a round: %v", v)
				}
				last = v
			}
		}
		if last == nil || last["done"] != 1.0 || last["total"] != 1.0 || last["bytes"] != 3.0 || last["total_bytes"] != 3.0 {
			t.Fatalf("last progress %v: %v", last, types(fs))
		}
	})
}
