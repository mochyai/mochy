package app_test

import (
	"errors"
	"reflect"
	"testing"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// agentOn selects an agent run of model.
func agentOn(model string) *runapp.AgentSelection {
	return &runapp.AgentSelection{PresetID: agentdomain.BuiltinPrefix + string(agentdomain.ModeAgent), Model: model}
}

// recordDrives makes the rig's attempts end done, appending what each was
// driven with to got.
func recordDrives(r *rig, got *[]loop.DriveInput) {
	r.drive = func(in loop.DriveInput) (loop.DriveResult, error) {
		*got = append(*got, in)
		return ended(ldomain.OutcomeDone), nil
	}
}

// pendingItem is b's pending item id.
func pendingItem(t *testing.T, r *rig, b kernel.BranchID, id string) inboxdomain.Item {
	t.Helper()
	items, err := r.Inbox.Pending(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.ID() == inboxdomain.ItemID(id) {
			return it
		}
	}
	t.Fatalf("item %s not pending among %d", id, len(items))
	return inboxdomain.Item{}
}

// A text turn reads its model's catalog entry once, to resolve its config:
// neither its admission, nor a turn's queueing behind it, nor the start of
// its attempt reads it again.
func TestTextTurnReadsCatalogOnlyToResolve(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		cat := testCatalog()
		a := r.resolving(cat)
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "k1", Message: text("hi"), Agent: agentOn("m-text")})
		if err != nil {
			t.Fatal(err)
		}
		q, err := a.Send(ctx, p1, runapp.SendInput{Branch: out.Branch, Key: "k2", Message: text("and then"), Agent: agentOn("m-text")})
		if err != nil || !q.Queued {
			t.Fatalf("send to the busy branch = %+v, %v", q, err)
		}
		var got []loop.DriveInput
		recordDrives(r, &got)
		r.attempt(t, runapp.Attempt{Run: out.Run, Lease: r.lease(t, out.Run)})
		if n := cat.read(); n != 2 {
			t.Fatalf("catalog reads = %d, want 2: one per resolved request", n)
		}
		if it := pendingItem(t, r, out.Branch, q.Item); it.Delivery() != inboxdomain.DeliverNextCall || it.Content().Isolated {
			t.Fatalf("queued text turn = %s isolated %v, want next_call", it.Delivery(), it.Content().Isolated)
		}
		c := got[0].Spec.Config
		if !c.Caps.ToolsSupported() || c.Caps.IsPureImage() || c.ModelKey != "text-llm" || c.ModelName != "Text LLM" {
			t.Fatalf("attempt config = %+v", c)
		}
	})
}

// A request's image_params are checked against the image capabilities its
// resolution froze: an unsupported one is refused before anything is
// written, and a valid request reads the catalog only to resolve, as its
// attempt reads it not at all.
func TestImageParamsCheckedOnFrozenCapabilities(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		cat := testCatalog()
		a := r.resolving(cat)
		before := r.runCount(t)
		_, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "bad", Message: text("draw"),
			Agent: chatOn("m-t2i", &agentdomain.ImageParams{AspectRatio: "99:1"})})
		if !errors.Is(err, domain.ErrInvalidImageParams) || r.runCount(t) != before {
			t.Fatalf("unsupported aspect ratio: %v, runs %d -> %d", err, before, r.runCount(t))
		}
		reads := cat.read()
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "ok", Message: text("draw"),
			Agent: chatOn("m-t2i", &agentdomain.ImageParams{AspectRatio: "16:9"})})
		if err != nil {
			t.Fatal(err)
		}
		if n := cat.read() - reads; n != 1 {
			t.Fatalf("catalog reads = %d, want 1: the resolution alone", n)
		}
		reads = cat.read()
		r.attempt(t, runapp.Attempt{Run: out.Run, Lease: r.lease(t, out.Run)})
		if n := cat.read() - reads; n != 0 {
			t.Fatalf("attempt read the catalog %d times", n)
		}
	})
}

// Once a request is admitted, its run and the turn it queues keep the
// model facts its resolution froze: a catalog entry changed afterwards
// changes neither how turns queue behind the run and wake after it nor the
// capabilities its attempts run with, and none of that reads the catalog.
func TestFrozenModelFactsOutliveCatalogChange(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		cat := testCatalog()
		a := r.resolving(cat)
		active, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "pure", Message: text("draw a cat"), Agent: chatOn("m-t2i", nil)})
		if err != nil {
			t.Fatal(err)
		}
		b := active.Branch
		qPure, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "q-pure", Message: text("draw a dog"), Agent: chatOn("m-i2i", nil)})
		if err != nil || !qPure.Queued {
			t.Fatalf("pure-image turn = %+v, %v", qPure, err)
		}
		textModel := modelapp.Capabilities{In: []modeldomain.Modality{modeldomain.ModalityText},
			Out: []modeldomain.Modality{modeldomain.ModalityText}, SupportsTools: true}
		cat.set("m-t2i", textModel)
		cat.set("m-i2i", textModel)

		qText, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "q-text", Message: text("summarize"), Agent: chatOn("m-text", nil)})
		if err != nil || !qText.Queued {
			t.Fatalf("text turn = %+v, %v", qText, err)
		}
		if it := pendingItem(t, r, b, qPure.Item); it.Delivery() != inboxdomain.DeliverRunEnd || !it.Content().Isolated {
			t.Fatalf("pure-image turn = %s isolated %v, want an isolated run_end turn", it.Delivery(), it.Content().Isolated)
		}
		if it := pendingItem(t, r, b, qText.Item); it.Delivery() != inboxdomain.DeliverRunEnd {
			t.Fatalf("text turn behind the pure-image run = %s, want run_end", it.Delivery())
		}

		reads := cat.read()
		var got []loop.DriveInput
		recordDrives(r, &got)
		r.attempt(t, runapp.Attempt{Run: active.Run, Lease: r.lease(t, active.Run)})
		job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}
		if err := runapp.NewWakes(a, r.Stores.Inbox).WakeOnFacts(ctx, job, "wake-1"); err != nil {
			t.Fatal(err)
		}
		if rem := r.pendingTurns(t, b); rem != 1 {
			t.Fatalf("pending after the wake = %d, want the text turn alone", rem)
		}
		woken, err := r.Runs.Last(ctx, b)
		if err != nil || woken.ID == active.Run {
			t.Fatalf("wake run = %+v, %v", woken, err)
		}
		r.attempt(t, runapp.Attempt{Run: woken.ID, Lease: r.lease(t, woken.ID)})
		if n := cat.read() - reads; n != 0 {
			t.Fatalf("attempts and wake read the catalog %d times", n)
		}
		if len(got) != 2 || !got[0].Spec.Config.Caps.IsPureImage() || !got[1].Spec.Config.Caps.IsPureImage() ||
			got[1].Spec.Config.ModelKey != "i2i-model" {
			t.Fatalf("attempts drove %+v, want both pure-image as admitted", got)
		}
	})
}

// A run config an older server wrote froze no model facts and is decided
// as it was before facts were frozen: a text turn reads nothing and meets
// no tool check, in either mode; an image is decided on the catalog as it
// is now, in the one read it takes; and the attempt reads the catalog, so
// an agent run on a model it declares text-input-only is offered no image
// input.
func TestConfigWithoutFactsReadsTheCatalog(t *testing.T) {
	t.Parallel()
	older := func(model, mode string) []byte {
		return []byte(`{"v":1,"source":{"kind":"user","id":"p1","version":1},"model":"` + model + `","thinking":"","mode":"` + mode + `"}`)
	}
	oneRig(t, func(t *testing.T, r *rig) {
		cat := testCatalog()
		r.models = cat
		a := r.imageAdmission(ownKeys{}, cat)
		for _, c := range []struct{ model, mode string }{{"m-text", "chat"}, {"m-t2i", "agent"}, {"m-text", "agent"}} {
			r.config.Body = older(c.model, c.mode)
			reads := cat.read()
			if _, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: domain.AdmitKey("text-" + c.model + "-" + c.mode),
				Message: text("hi")}); err != nil || cat.read() != reads {
				t.Fatalf("text turn on an older %s config of %s = %v after %d catalog reads, want admitted after none",
					c.mode, c.model, err, cat.read()-reads)
			}
		}

		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "k1", Message: text("hi")})
		if err != nil {
			t.Fatalf("agent run = %v", err)
		}
		reads := cat.read()
		if _, err := a.Send(ctx, p1, runapp.SendInput{Branch: out.Branch, Key: "k2",
			Message: withImages(keyImage("u/" + string(owner) + "/images/uploaded/a.png"))}); err != nil || cat.read()-reads != 1 {
			t.Fatalf("image to conversational text-input model = %v after %d catalog reads, want admitted after 1", err, cat.read()-reads)
		}
		// An older pure-image T2I config still refuses image input after 1 catalog read.
		r.config.Body = older("m-t2i", "chat")
		outT2I, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "k-t2i", Message: text("draw")})
		if err != nil {
			t.Fatalf("t2i run = %v", err)
		}
		reads = cat.read()
		_, err = a.Send(ctx, p1, runapp.SendInput{Branch: outT2I.Branch, Key: "k-t2i-img",
			Message: withImages(keyImage("u/" + string(owner) + "/images/uploaded/a.png"))})
		if n := cat.read() - reads; !errors.Is(err, domain.ErrModelImageUnsupported) || n != 1 {
			t.Fatalf("image to an older T2I model = %v after %d catalog reads, want refused after 1", err, n)
		}

		var got []loop.DriveInput
		recordDrives(r, &got)
		reads = cat.read()
		r.attempt(t, runapp.Attempt{Run: out.Run, Lease: r.lease(t, out.Run)})
		if n := cat.read() - reads; n != 1 {
			t.Fatalf("attempt catalog reads = %d, want 1", n)
		}
		tools := true
		textIn := []modeldomain.Modality{modeldomain.ModalityText}
		want := modeldomain.Capabilities{Modalities: modeldomain.Modalities{In: textIn, Out: textIn}, SupportsTools: &tools}
		c := got[0].Spec.Config
		if c.Selection.MainAcceptsImages || !reflect.DeepEqual(c.Caps, want) || c.ModelKey != "text-llm" || c.ModelName != "Text LLM" {
			t.Fatalf("attempt config = %+v, want the catalog's text-input model", c)
		}
	})
}

// An image sent on a config its request did not resolve (a send naming no
// agent reuses the branch's last run's) must suit the model both as the
// run's frozen facts have it, since the run drives with them, and as the
// catalog declares it now, since its owner may have changed it since the
// config was frozen. The second check is the send's one catalog read; a
// model the catalog no longer shows is left to the run.
func TestImageOnReusedConfigCheckedAgainstCatalogNow(t *testing.T) {
	t.Parallel()
	textIn := []modeldomain.Modality{modeldomain.ModalityText}
	textImageIn := []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage}
	imageOut := []modeldomain.Modality{modeldomain.ModalityImage}
	img := func(n string) msg.MessageInputPart {
		return keyImage("u/" + string(owner) + "/images/uploaded/" + n + ".png")
	}
	one, two := withImages(img("a")), withImages(img("a"), img("b"))
	cases := []struct {
		name   string
		model  string
		change func(*catalogStub)
		send   *msg.Message
		want   error
		reads  int
	}{
		{"unchanged", "m-i2i", func(*catalogStub) {}, two, nil, 1},
		{"image input removed", "m-i2i", func(c *catalogStub) {
			c.set("m-i2i", modelapp.Capabilities{In: textIn, Out: imageOut})
		}, one, domain.ErrModelImageUnsupported, 1},
		{"fewer input images", "m-i2i", func(c *catalogStub) {
			c.set("m-i2i", modelapp.Capabilities{In: textImageIn, Out: imageOut, Image: &modeldomain.ImageCapabilities{MaxInputImages: 1}})
		}, two, domain.ErrImageTooMany, 1},
		{"entry gone", "m-i2i", func(c *catalogStub) { c.drop("m-i2i") }, one, nil, 1},
		{"conversational text-only accepts image", "m-text", func(c *catalogStub) {
			c.set("m-text", modelapp.Capabilities{In: textImageIn, Out: textIn, SupportsTools: true})
		}, one, nil, 1},
		{"pure-image input added after freezing", "m-t2i", func(c *catalogStub) {
			c.set("m-t2i", modelapp.Capabilities{In: textImageIn, Out: imageOut})
		}, one, domain.ErrModelImageUnsupported, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				cat := testCatalog()
				a := r.resolving(cat)
				out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "k1", Message: text("hi"), Agent: chatOn(tc.model, nil)})
				if err != nil {
					t.Fatal(err)
				}
				tc.change(cat)
				reads := cat.read()
				q, err := a.Send(ctx, p1, runapp.SendInput{Branch: out.Branch, Key: "k2", Message: tc.send})
				if tc.want == nil && (err != nil || !q.Queued) || tc.want != nil && !errors.Is(err, tc.want) {
					t.Fatalf("send = %+v, %v; want %v", q, err, tc.want)
				}
				if n := cat.read() - reads; n != tc.reads {
					t.Fatalf("catalog reads = %d, want %d", n, tc.reads)
				}
			})
		})
	}
}

// Regenerating with no selection reuses the source branch's last config,
// so the anchor's images follow the rule of images sent on a reused
// config: they must suit the model as the catalog has it now as well as the
// facts the run drives with. With a selection the request resolves its
// config afresh, and the facts it froze alone decide.
func TestRegenerateAnchorOnReusedConfig(t *testing.T) {
	t.Parallel()
	img := func(n string) msg.MessageInputPart {
		return keyImage("u/" + string(owner) + "/images/uploaded/" + n + ".png")
	}
	oneRig(t, func(t *testing.T, r *rig) {
		cat := testCatalog()
		a := r.resolving(cat)
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "seed",
			Message: withImages(img("a"), img("b")), Agent: chatOn("m-i2i", nil)})
		if err != nil {
			t.Fatal(err)
		}
		r.attempt(t, runapp.Attempt{Run: out.Run, Lease: r.lease(t, out.Run)})
		takesImages, err := cat.Capabilities(ctx, owner, "m-i2i")
		if err != nil {
			t.Fatal(err)
		}
		textIn := takesImages
		textIn.In = []modeldomain.Modality{modeldomain.ModalityText}
		cat.set("m-i2i", textIn)

		before, reads := r.runCount(t), cat.read()
		_, err = a.Regenerate(ctx, p1, runapp.RegenerateInput{Branch: out.Branch, Key: "reused"})
		if !errors.Is(err, domain.ErrModelImageUnsupported) || r.runCount(t) != before {
			t.Fatalf("regenerate on the reused config = %v, runs %d -> %d; want refused", err, before, r.runCount(t))
		}
		if n := cat.read() - reads; n != 1 {
			t.Fatalf("catalog reads = %d, want 1: the look at the model now", n)
		}

		cat.set("m-i2i", takesImages)
		reads = cat.read()
		if _, err := a.Regenerate(ctx, p1, runapp.RegenerateInput{Branch: out.Branch, Key: "fresh", Agent: chatOn("m-i2i", nil)}); err != nil {
			t.Fatalf("regenerate with a selection = %v", err)
		}
		if n := cat.read() - reads; n != 1 {
			t.Fatalf("catalog reads = %d, want 1: the resolution alone", n)
		}
	})
}

// Send-now naming the model the run already runs joins it without reading
// the catalog; naming another model reads that model's entry: one the
// catalog lacks joins as before, and a pure-image one is queued for the
// run's end, isolated, instead of joining.
func TestSendNowModelSwitch(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		cat := testCatalog()
		a := r.resolving(cat)
		sn := runapp.NewSendNow(a)
		active, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "k1", Message: text("hi"), Agent: chatOn("m-text", nil)})
		if err != nil {
			t.Fatal(err)
		}
		reads := cat.read()
		same, err := sn.Do(ctx, p1, runapp.SendInput{Branch: active.Branch, Key: "same", Message: text("this too"), Agent: chatOn("m-text", nil)})
		if err != nil || !same.Queued || same.Run != active.Run {
			t.Fatalf("send-now on the same model = %+v, %v; want it to join %s", same, err, active.Run)
		}
		if n := cat.read() - reads; n != 0 {
			t.Fatalf("send-now on the same model read the catalog %d times", n)
		}
		gone, err := sn.Do(ctx, p1, runapp.SendInput{Branch: active.Branch, Key: "gone", Message: text("and this"), Agent: chatOn("m-missing", nil)})
		if err != nil || !gone.Queued || gone.Run != active.Run {
			t.Fatalf("send-now naming a model the catalog lacks = %+v, %v; want it to join %s", gone, err, active.Run)
		}
		pure, err := sn.Do(ctx, p1, runapp.SendInput{Branch: active.Branch, Key: "pure", Message: text("draw"), Agent: chatOn("m-t2i", nil)})
		if err != nil || !pure.Queued || pure.Run != "" {
			t.Fatalf("send-now switching to a pure-image model = %+v, %v; want it queued", pure, err)
		}
		if it := pendingItem(t, r, active.Branch, pure.Item); it.Delivery() != inboxdomain.DeliverRunEnd || !it.Content().Isolated {
			t.Fatalf("switched turn = %s isolated %v, want an isolated run_end turn", it.Delivery(), it.Content().Isolated)
		}
	})
}
