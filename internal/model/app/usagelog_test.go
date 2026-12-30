package app

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/domain"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// usageInputs records what usage's Begin and Finish received.
type usageInputs struct {
	begins   []usageapp.BeginInput
	finishes []usageapp.FinishInput
}

func (u *usageInputs) log() UsageLog {
	return UsageLog{
		Begin: beginFunc(func(_ context.Context, in usageapp.BeginInput) error { u.begins = append(u.begins, in); return nil }),
		Finish: finishFunc(func(_ context.Context, in usageapp.FinishInput) error {
			u.finishes = append(u.finishes, in)
			return nil
		}),
	}
}

// The row records the thinking level the attempt sends: the candidate's,
// which the route placed on the model's ladder, not the one asked for.
func TestUsageBeginAttribution(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	m := domain.RestoreCatalogModel(e.routes.model)
	caps := m.Capabilities()
	caps.Thinking = domain.ThinkingSupport{Levels: []kernel.ThinkingLevel{kernel.ThinkingLow, kernel.ThinkingHigh}}
	if err := m.SetCapabilities(caps); err != nil {
		t.Fatal(err)
	}
	e.routes.model = m.Snapshot()
	e.spec.Tree, e.spec.Run, e.spec.Root, e.spec.Parent = "tree", "child", "root", "parent"
	e.spec.Thinking = kernel.ThinkingMax
	u := &usageInputs{}
	e.router.usage = u.log()
	if _, err := generate(t, e); err != nil {
		t.Fatal(err)
	}
	if len(u.begins) != 1 || len(u.finishes) != 1 {
		t.Fatalf("begins=%+v finishes=%+v", u.begins, u.finishes)
	}
	b, f := u.begins[0], u.finishes[0]
	if b.RequestID == "" || f.RequestID != b.RequestID || b.Lease != e.spec.Lease {
		t.Fatalf("begin=%+v finish=%+v", b, f)
	}
	want := usagedomain.Attribution{Owner: owner, TreeID: "tree", BranchID: e.spec.Branch,
		Lineage: usagedomain.Lineage{RunID: "child", RootRunID: "root", ParentRunID: "parent"},
		Purpose: "chat", CatalogModelID: "m1", ChannelID: "a", UpstreamModel: "up-a", ThinkingLevel: kernel.ThinkingHigh}
	if !b.Attribution.Equal(want) {
		t.Fatalf("attribution=%+v, want %+v", b.Attribution, want)
	}
	if sent := e.chats.configs[0].Thinking; sent != b.Attribution.ThinkingLevel {
		t.Fatalf("sent %s, recorded %s", sent, b.Attribution.ThinkingLevel)
	}
}

func TestFinishUsage(t *testing.T) {
	t.Parallel()
	tokens := usagedomain.TokenUsage{Known: true, Input: 10, Output: 5, CachedInput: 3, CacheWrite: 2, Reasoning: 1}
	for _, tc := range []struct {
		name                             string
		stream, noTokens, failed, cancel bool
	}{
		{name: "success"},
		{name: "success without tokens is known", noTokens: true},
		{name: "failure before tokens is unknown", noTokens: true, failed: true},
		{name: "failure mid-stream keeps tokens", stream: true, failed: true},
		{name: "cancel", noTokens: true, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBindEnv(t, "a")
			u := &usageInputs{}
			e.router.usage = u.log()
			frame := &llm.TokenUsage{PromptTokens: 10, CompletionTokens: 5}
			frame.PromptTokenDetails.CachedTokens = 3
			frame.PromptTokenDetails.CacheWriteTokens = 2
			frame.CompletionTokensDetails.ReasoningTokens = 1
			if tc.noTokens {
				frame = &llm.TokenUsage{}
			}
			e.chats.frames = []*llm.TokenUsage{frame}
			if tc.failed {
				if tc.stream {
					e.chats.streamErr = io.ErrUnexpectedEOF
				} else {
					e.sender.script["a"] = failing(1, 503, "busy")
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				e.sender.onSend = cancel
				e.sender.script["a"] = []reply{{sendErr: context.Canceled}}
			}
			b, err := e.router.Bind(ctx, e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			if tc.stream {
				sr, streamErr := b.Model.Stream(ctx, nil)
				err = streamErr
				if err == nil {
					defer sr.Close()
					for {
						if _, err = sr.Recv(); err != nil {
							if errors.Is(err, io.EOF) {
								err = nil
							}
							break
						}
					}
				}
			} else {
				_, err = b.Model.Generate(ctx, nil)
			}
			if (err != nil) != (tc.failed || tc.cancel) {
				t.Fatalf("call err=%v", err)
			}
			if tc.cancel && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel err=%v", err)
			}
			if len(u.begins) != 1 || len(u.finishes) != 1 {
				t.Fatalf("begins=%+v finishes=%+v", u.begins, u.finishes)
			}
			f := u.finishes[0]
			want := tokens
			if tc.noTokens {
				want = usagedomain.TokenUsage{Known: !tc.failed && !tc.cancel}
			}
			if f.RequestID != u.begins[0].RequestID || f.Usage != want {
				t.Fatalf("finish=%+v, want usage=%+v", f, want)
			}
			if tc.failed || tc.cancel {
				if f.Failure == nil || f.Failure.Cancelled != tc.cancel {
					t.Fatalf("failure=%+v", f.Failure)
				}
			} else if f.Failure != nil {
				t.Fatalf("success failure=%+v", f.Failure)
			}
		})
	}
}

type staticDefaultModel struct {
	DefaultsRepo
	model *domain.CatalogModel
}

func (r staticDefaultModel) Materialized(context.Context, kernel.OwnerID) (bool, error) {
	return true, nil
}

func (r staticDefaultModel) ModelByKey(context.Context, domain.Scope, string) (*domain.CatalogModel, error) {
	return r.model, nil
}

// A call whose spec leaves Model empty resolves the deployment default model
// in Bind and attributes both usage and egress to that resolved catalog id.
func TestDefaultModelAttribution(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"generate", "stream", "internal_direct", "internal_agent"} {
		t.Run(mode, func(t *testing.T) {
			e := newBindEnv(t, "a")
			d := NewDefaults(DeploymentDefaults{DefaultModel: "default"},
				staticDefaultModel{model: domain.RestoreCatalogModel(e.routes.model)})
			e.router.opts.Defaults = d
			e.spec.Model = ""

			var begins []usageapp.BeginInput
			e.router.usage.Begin = beginFunc(func(_ context.Context, in usageapp.BeginInput) error {
				in.Attribution.AttemptID = usagedomain.AttemptIDOf(in.Lease)
				if err := in.Attribution.Validate(); err != nil {
					return err
				}
				begins = append(begins, in)
				return nil
			})

			msgs := []*llm.Message{llm.UserMessage("hi")}
			var err error
			switch mode {
			case "generate":
				_, err = generate(t, e)
			case "stream":
				_, err = streamAll(t, e)
			case "internal_direct":
				_, err = e.router.RunInternal(t.Context(), msgs, InternalRun{Spec: e.spec, Direct: true})
			case "internal_agent":
				_, err = e.router.RunInternal(t.Context(), msgs, InternalRun{Spec: e.spec})
			}
			if err != nil {
				t.Fatalf("%s rejected: %v", mode, err)
			}
			if len(begins) != 1 || begins[0].Attribution.CatalogModelID != string(e.routes.model.ID) {
				t.Fatalf("begins = %+v, want catalog model %q", begins, e.routes.model.ID)
			}
			if len(e.sender.sent) != 1 || e.sender.sent[0].Attempt.CatalogModelID != string(e.routes.model.ID) {
				t.Fatalf("egress attempts = %+v, want catalog model %q", e.sender.sent, e.routes.model.ID)
			}
		})
	}
}
