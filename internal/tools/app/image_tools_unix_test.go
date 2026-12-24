//go:build darwin || linux

package app_test

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/cloudwego/eino/schema"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
)

func TestGenerateImageWorkspaceReferenceRequiresFSGroup(t *testing.T) {
	t.Parallel()
	blobs := newFakeImageBlobs()
	refPNG := makePNGBytes(t, 32, 32)
	outB64 := base64.StdEncoding.EncodeToString(refPNG)

	runner := &fakeImageRunner{
		fn: func(_ context.Context, _ []*schema.Message, _ modelapp.InternalRun) ([]*schema.Message, error) {
			b64 := outB64
			return []*schema.Message{{
				Role: schema.Assistant,
				AssistantGenMultiContent: []schema.MessageOutputPart{{
					Type:  schema.ChatMessagePartTypeImageURL,
					Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"}},
				}},
			}}, nil
		},
	}

	e := newEnv(t, app.ImageTools(app.ImageDeps{
		Images:       blobs,
		Conversation: &fakeConvImages{},
		Models:       fakeImageCatalog{entries: testImageModels()},
		Runner:       runner,
	}))
	(&session{e: e, world: e.world}).put(t, "sketch.png", string(refPNG))

	// Without GroupFS, workspace file path is denied even when World is attached.
	o, err := e.cat.Execute(context.Background(), toolrt.Invocation{
		Scope: toolrt.Scope{
			Owner:     owner,
			Branch:    "b1",
			Run:       "r-ws",
			World:     e.world,
			Selection: tool.Selection{Mode: "agent", Groups: []string{app.GroupImage}, ImageModel: "img-gen-pro"},
		},
		Name: app.ToolGenerateImage,
		Args: `{"prompt":"refine","reference_images":["sketch.png"]}`,
	})
	if err != nil || !o.IsError {
		t.Fatalf("workspace ref without GroupFS = (%+v, %v), want error", o, err)
	}
	if runner.count() != 0 {
		t.Fatalf("runner invoked %d times without GroupFS", runner.count())
	}

	// With GroupFS (via "runner" alias), workspace file path succeeds and passes blob URL to model.
	o, err = e.cat.Execute(context.Background(), toolrt.Invocation{
		Scope: toolrt.Scope{
			Owner:     owner,
			Branch:    "b1",
			Run:       "r-ws",
			World:     e.world,
			Selection: tool.Selection{Mode: "agent", Groups: []string{"runner", app.GroupImage}, ImageModel: "img-gen-pro"},
		},
		Name: app.ToolGenerateImage,
		Args: `{"prompt":"refine","reference_images":["sketch.png"]}`,
	})
	if err != nil || o.IsError {
		t.Fatalf("workspace ref with GroupFS = (%+v, %v)", o, err)
	}
	if runner.count() != 1 {
		t.Fatalf("runner count = %d, want 1", runner.count())
	}
	inParts := runner.calls[0].messages[0].UserInputMultiContent
	if len(inParts) != 2 || inParts[1].Image == nil || inParts[1].Image.URL != nil {
		t.Fatalf("forwarded parts = %+v", inParts)
	}
	if _, ok := msg.InputBlobKey(inParts[1]); !ok {
		t.Fatalf("forwarded ref = %+v, want a stored key", inParts[1])
	}
}
