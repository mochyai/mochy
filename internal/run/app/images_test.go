package app_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

// ownKeys allows only keys under the owner's own prefix.
type ownKeys struct {
	fail     error
	probeErr error
}

func (k ownKeys) Allowed(_ context.Context, o kernel.OwnerID, key string) (bool, error) {
	if k.fail != nil {
		return false, k.fail
	}
	p := "u/" + string(o) + "/"
	return len(key) > len(p) && key[:len(p)] == p, nil
}

func (k ownKeys) ProbeImage(_ context.Context, o kernel.OwnerID, key string) (filesapp.ImageProbe, error) {
	if k.probeErr != nil {
		return filesapp.ImageProbe{}, k.probeErr
	}
	if ok, err := k.Allowed(context.Background(), o, key); err != nil || !ok {
		return filesapp.ImageProbe{}, err
	}
	return filesapp.ImageProbe{Format: "png", MIME: "image/png", Width: 16, Height: 16}, nil
}

func (k ownKeys) VerifyFileIDTarget(_ context.Context, _ kernel.OwnerID, _ filesapp.FileShareTarget) error {
	return k.fail
}

func (k ownKeys) ProbeFileIDImage(_ context.Context, _ kernel.OwnerID, _ filesapp.FileShareTarget) (filesapp.ImageProbe, error) {
	if k.probeErr != nil {
		return filesapp.ImageProbe{}, k.probeErr
	}
	return filesapp.ImageProbe{Format: "png", MIME: "image/png", Width: 16, Height: 16}, nil
}

func (k ownKeys) ShareFileIDs(_ context.Context, _ store.Tx, _ kernel.OwnerID, _ []filesapp.FileShareTarget) error {
	return k.fail
}

// textOnly is a model whose catalog entry declares only text input when
// declared is set, and nothing otherwise; pureT2I makes it a reference-less
// text-to-image pure-image model.
type textOnly struct {
	declared bool
	pureT2I  bool
}

func (m textOnly) Capabilities(context.Context, kernel.OwnerID, modeldomain.ModelID) (modelapp.Capabilities, error) {
	if m.pureT2I {
		return modelapp.Capabilities{Key: "m-t2i", Name: "m-t2i", In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityImage}}, nil
	}
	c := modelapp.Capabilities{Key: "m-text", Name: "m-text", Out: []modeldomain.Modality{modeldomain.ModalityText}, SupportsTools: true}
	if m.declared {
		c.In = []modeldomain.Modality{modeldomain.ModalityText}
	}
	return c, nil
}

// withModel makes the rig resolve configs that name model m-text.
func withModel(t *testing.T, r *rig) *rig {
	t.Helper()
	body, err := agentapp.EncodeRunConfig(agentdomain.RunConfig{Model: "m-text", Mode: agentdomain.ModeAgent}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.config.Body = body
	return r
}

// imagePart builds an image part from its JSON, as a client posts it;
// tests may not name eino's part types.
func imageOf(fields map[string]string) msg.MessageInputPart {
	b, _ := json.Marshal(map[string]any{"type": "image_url", "image": fields})
	var p msg.MessageInputPart
	if err := json.Unmarshal(b, &p); err != nil {
		panic(err)
	}
	return p
}

func keyImage(key string) msg.MessageInputPart {
	p := imageOf(map[string]string{"mime_type": "image/png"})
	msg.SetInputBlobKey(&p, key)
	return p
}

func binImage(n int, mime string) msg.MessageInputPart {
	return imageOf(map[string]string{"base64data": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, n)), "mime_type": mime})
}

func withImages(ps ...msg.MessageInputPart) *msg.Message {
	return &msg.Message{Role: "user", UserInputMultiContent: append([]msg.MessageInputPart{{Type: "text", Text: "look"}}, ps...)}
}

func TestAdmitImageLimits(t *testing.T) {
	t.Parallel()
	own := func(n string) msg.MessageInputPart {
		return keyImage("u/" + string(owner) + "/images/uploaded/" + n + ".png")
	}
	cases := []struct {
		name   string
		m      *msg.Message
		models runapp.ImageModels
		want   error
	}{
		{"four own keys", withImages(own("a"), own("b"), own("c"), own("d")), textOnly{}, nil},
		{"another owner's key", withImages(keyImage("u/" + string(owner) + "0/images/uploaded/a.png")), textOnly{}, domain.ErrImageKeyForbidden},
		{"five parts", withImages(own("a"), own("b"), own("c"), own("d"), own("e")), textOnly{}, domain.ErrImageTooMany},
		{"binary 5 MiB+1", withImages(binImage(domain.MaxImageBytes+1, "image/png")), textOnly{}, domain.ErrImageTooLarge},
		{"total 10 MiB+1", withImages(binImage(domain.MaxImageBytes, "image/png"), binImage(domain.MaxImageBytes, "image/png"),
			binImage(1, "image/png")), textOnly{}, domain.ErrImageTotalTooLarge},
		{"svg", withImages(binImage(1, "image/svg+xml")), textOnly{}, domain.ErrImageMIME},
		{"foreign url", withImages(imageOf(map[string]string{"url": "https://x/y.png"})), textOnly{}, runapp.ErrUnsupportedContent},
		{"both data and url", withImages(imageOf(map[string]string{"base64data": base64.StdEncoding.EncodeToString([]byte{1}), "url": "https://x/y.png", "mime_type": "image/png"})), textOnly{}, runapp.ErrUnsupportedContent},
		{"both data and key", func() *msg.Message {
			p := binImage(1, "image/png")
			msg.SetInputBlobKey(&p, "u/"+string(owner)+"/images/uploaded/a.png")
			return withImages(p)
		}(), textOnly{}, runapp.ErrUnsupportedContent},
		{"declared text only conversational accepts", withImages(own("a")), textOnly{declared: true}, nil},
		{"pure image text-to-image refuses", withImages(own("a")), textOnly{pureT2I: true}, domain.ErrModelImageUnsupported},
		{"undeclared accepts", withImages(own("a")), textOnly{}, nil},
		{"text only never asks the model", text("hi"), textOnly{declared: true}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				withModel(t, r)
				b := r.idle(t, "1").Branch
				before := r.runCount(t)
				_, err := r.imageAdmission(ownKeys{}, c.models).Send(ctx, p1, runapp.SendInput{Branch: b, Key: "k", Message: c.m})
				if !errors.Is(err, c.want) || (c.want == nil && err != nil) {
					t.Fatalf("err = %v, want %v", err, c.want)
				}
				if c.want != nil && (r.runCount(t) != before || r.pendingTurns(t, b) != 0) {
					t.Fatal("a refused message reached the Tx")
				}
			})
		})
	}
}

// A key the port refuses is ErrImageKeyForbidden; a failing check is an
// error of its own, not a refusal.
func TestAdmitImageKeysPort(t *testing.T) {
	t.Parallel()
	m := withImages(keyImage("u/other/images/uploaded/a.png"))
	oneRig(t, func(t *testing.T, r *rig) {
		b := r.idle(t, "1").Branch
		if _, err := r.admission().Send(ctx, p1, runapp.SendInput{Branch: b, Key: "k", Message: m}); !errors.Is(err, domain.ErrImageKeyForbidden) {
			t.Fatalf("refused key: err = %v, want ErrImageKeyForbidden", err)
		}
		boom := errors.New("files down")
		a := r.imageAdmission(ownKeys{fail: boom}, textOnly{})
		if _, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "k", Message: m}); !errors.Is(err, boom) || errors.Is(err, domain.ErrImageKeyForbidden) {
			t.Fatalf("failing port: err = %v", err)
		}
	})
}

// Send-now onto a busy branch checks the image against the active run's
// model: text-only conversational models admit images (folded at projection),
// while reference-less pure-image models refuse them without releasing.
func TestSendNowImageChecked(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		withModel(t, r)
		a := r.imageAdmission(ownKeys{}, textOnly{declared: true})
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "k0", Message: text("hi")})
		if err != nil {
			t.Fatal(err)
		}
		sn := runapp.NewSendNow(a)
		if _, err := sn.Do(ctx, p1, runapp.SendInput{Branch: out.Branch, Key: "k1",
			Message: withImages(keyImage("u/" + string(owner) + "/images/uploaded/a.png"))}); err != nil {
			t.Fatalf("text-only conversational send-now err = %v, want nil", err)
		}
	})
	oneRig(t, func(t *testing.T, r *rig) {
		body, err := agentapp.EncodeRunConfig(agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeChat}, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.config.Body = body
		r.config.Mode = agentdomain.ModeChat
		a := r.imageAdmission(ownKeys{}, textOnly{pureT2I: true})
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "k0", Message: text("hi")})
		if err != nil {
			t.Fatal(err)
		}
		pending := r.pendingTurns(t, out.Branch)
		sn := runapp.NewSendNow(a)
		_, err = sn.Do(ctx, p1, runapp.SendInput{Branch: out.Branch, Key: "k1",
			Message: withImages(keyImage("u/" + string(owner) + "/images/uploaded/a.png"))})
		if !errors.Is(err, domain.ErrModelImageUnsupported) {
			t.Fatalf("pure-image T2I send-now err = %v, want ErrModelImageUnsupported", err)
		}
		if r.pendingTurns(t, out.Branch) != pending {
			t.Fatal("refused send-now released")
		}
	})
}

// The inline spec and system prompt reach the resolver as the client gave
// them, an empty tool list included, and the request hash covers them.

// The inline spec and system prompt reach the resolver as the client gave
// them, an empty tool list included.
func TestInlineSelectionPassesThrough(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		b := r.idle(t, "1").Branch
		sel := &runapp.AgentSelection{Inline: &runapp.InlineAgent{Tools: []string{}}, SystemPrompt: "be brief"}
		if _, err := r.admission().Send(ctx, p1, runapp.SendInput{Branch: b, Key: "k", Message: text("hi"), Agent: sel}); err != nil {
			t.Fatal(err)
		}
		got := r.resolved[len(r.resolved)-1].sel
		if got == nil || got.Inline == nil || got.Inline.Tools == nil || len(got.Inline.Tools) != 0 || got.SystemPrompt != "be brief" || got.Model != "" {
			t.Fatalf("resolver got %+v", got)
		}
	})
}
