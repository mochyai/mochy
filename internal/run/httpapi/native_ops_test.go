package httpapi_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/egress"
	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/identity"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/run/httpapi"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// richConfig encodes a real agentdomain.RunConfig snapshot so switch-channel
// and GET /runs/{id} decode model, agent_id, agent_name and mode cleanly. Like
// resolution, it freezes the model's facts as the server's catalog has them.
type richConfig struct {
	model     string
	agentID   agentdomain.PresetID
	agentName string
	mode      agentdomain.Mode
	lastSel   *app.AgentSelection
	models    imgModels
}

func (c *richConfig) ResolveWithLast(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, last *domain.Record) (domain.ConfigSnapshot, error) {
	if last != nil {
		return last.Config, nil
	}
	return c.Resolve(ctx, o, b, nil)
}

func (c *richConfig) Resolve(ctx context.Context, o kernel.OwnerID, _ kernel.BranchID, sel *app.AgentSelection) (domain.ConfigSnapshot, error) {
	c.lastSel = sel
	mode := c.mode
	if mode == "" {
		mode = agentdomain.ModeAgent
	}
	modelID := c.model
	if sel != nil && sel.Model != "" {
		modelID = sel.Model
	}
	caps, err := c.models.Capabilities(ctx, o, modeldomain.ModelID(modelID))
	if err != nil {
		return domain.ConfigSnapshot{}, err
	}
	rc := agentdomain.RunConfig{
		Source:     agentdomain.PresetRef{ID: c.agentID},
		Name:       c.agentName,
		Mode:       mode,
		Model:      agentdomain.CatalogModelID(modelID),
		ModelFacts: agentapp.FactsOf(caps),
	}
	body, err := agentapp.EncodeRunConfig(rc, nil)
	if err != nil {
		return domain.ConfigSnapshot{}, err
	}
	return domain.ConfigSnapshot{Body: body, Mode: mode}, nil
}

type richServer struct {
	*server
	cfg       *richConfig
	admission *app.Admission
	files     *filesapp.Keys
	blobs     *flakyBlobs
	catalog   *modelapp.Catalog
	routes    *modelsql.Routes
	channels  *modelsql.Channels
	modelID   modeldomain.ModelID
}

func newRichServer(t *testing.T, db store.DB, acceptImages bool) *richServer {
	t.Helper()
	w := newWorld(t, db)
	w.seed(t)
	blobs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blobs.Close() })
	fcfg, err := filesapp.DeploymentConfig(10<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	flaky := &flakyBlobs{Store: blobs}
	fkeys := filesapp.NewKeys(db, filesapp.Binder{Rows: filesdata.Bind, Work: w.Work}, flaky, true, w.Clock, fcfg)

	chRepo := modelsql.NewChannels(db)
	catRepo := modelsql.NewCatalog(db)
	rtRepo := modelsql.NewRoutes(db)
	catalog := modelapp.NewCatalog(catRepo, chRepo, rtRepo)
	creds := modelapp.NewCredentials(stubCreds{}, nil, nil, stubCreds{})
	router := modelapp.NewRouter(rtRepo, rtRepo, stubSender{}, nil, creds, nil, modelapp.UsageLog{}, true, modelapp.WithClock(w.Clock))

	chOps := modelapp.NewChannels(chRepo, creds, nil)
	ctx := context.Background()
	ch, err := chOps.Create(ctx, modelapp.CreateChannelInput{
		Scope:     modeldomain.OwnerScope("o1"),
		ClientKey: "prov-a",
		Name:      "Provider A",
		BaseURL:   "https://api.example.com/v1",
		Format:    modeldomain.FormatOpenAI,
		Location:  modeldomain.Location{Kind: egressdomain.LocationServer},
		Key:       modelapp.Key{Plain: kernel.NewSecret("sk-test")},
	})
	if err != nil {
		t.Fatal(err)
	}
	mv, err := catalog.CreateModel(ctx, modelapp.CreateModelInput{
		Scope: modeldomain.OwnerScope("o1"),
		Key:   "gpt-test",
		Name:  "GPT Test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.BindChannel(ctx, modeldomain.OwnerScope("o1"), mv.ID, mv.Version, ch.ID, "gpt-upstream"); err != nil {
		t.Fatal(err)
	}

	imgModel := imgModels{accept: acceptImages}
	rcfg := &richConfig{model: string(mv.ID), agentID: "agent_custom", agentName: "Coder", mode: agentdomain.ModeAgent, models: imgModel}
	w.Stores.Models = router
	admission := app.NewAdmission(w.runs, w.Stores.Conversation, rcfg, w.Stores, fkeys, imgModel)
	sendNow := app.NewSendNow(admission)
	queries := app.NewQueries(w.runs)
	inboxDeps := inboxapp.Deps{Tx: db, Bind: w.inbox.Bind, Activity: w.Activity}
	stop := app.NewStopByKey(w.runs, inboxapp.NewWithdrawItem(inboxDeps).Do, w.Exec)

	h := http.NewServeMux()
	httpapi.Register(h, httpapi.UseCases{
		Admission:    admission,
		SendNow:      sendNow,
		Queries:      queries,
		Stop:         stop,
		Delete:       app.NewDeleteBranch(w.DeleteDeps()),
		Files:        fkeys,
		Router:       router,
		Models:       catalog,
		SetDelivery:  inboxapp.NewSetDelivery(inboxDeps),
		Turns:        inboxapp.NewListTurns(w.inbox),
		Exec:         w.Exec,
		Conversation: w.Conversation,
	})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("X-Owner"); o != "" {
			r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: kernel.OwnerID(o)}))
		}
		h.ServeHTTP(rw, r)
	}))
	t.Cleanup(srv.Close)
	return &richServer{
		server:    &server{Server: srv, w: w},
		cfg:       rcfg,
		admission: admission,
		files:     fkeys,
		blobs:     flaky,
		catalog:   catalog,
		routes:    rtRepo,
		channels:  chRepo,
		modelID:   mv.ID,
	}
}

type imgModels struct{ accept bool }

// pureImageModel only outputs images, so the turns it answers run isolated.
const pureImageModel = "img-only"

func (m imgModels) Capabilities(_ context.Context, _ kernel.OwnerID, id modeldomain.ModelID) (modelapp.Capabilities, error) {
	if id == pureImageModel {
		return modelapp.Capabilities{In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityImage}}, nil
	}
	c := modelapp.Capabilities{Out: []modeldomain.Modality{modeldomain.ModalityText}, SupportsTools: true}
	if !m.accept {
		c.In = []modeldomain.Modality{modeldomain.ModalityText}
	}
	return c, nil
}

func (m imgModels) List(_ context.Context, _ kernel.OwnerID) ([]modelapp.ModelEntry, error) {
	return nil, nil
}

type stubSender struct{}

func (stubSender) Ready(context.Context, egress.Target) egress.Readiness {
	return egress.Readiness{OK: true}
}

func (stubSender) Send(context.Context, egress.Target, egress.Request) (*egress.Response, error) {
	return nil, nil
}

type stubCreds struct{}

func (stubCreds) Resolve(_ context.Context, _ modeldomain.Binding, ref modeldomain.CredentialRef) (kernel.Secret, error) {
	return kernel.NewSecret(string(ref.Payload)), nil
}

func (stubCreds) Seal(_ context.Context, _ modeldomain.Binding, plaintext kernel.Secret) (modeldomain.CredentialRef, error) {
	return modeldomain.CredentialRef{Kind: modeldomain.RefSealed, KeyID: "k1", Payload: []byte(plaintext.Reveal())}, nil
}

func richMigrations() []store.Migrations {
	return append(append([]store.Migrations(nil), migrations...), filesdata.Migrations())
}

func TestRejectBusyAndQueueDelivery(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		// Queue on idle branch with deliver=run_end returns enriched queued turn view.
		q := s.do(t, "POST", "/branches/b2/messages", "o1",
			`{"key":"q-idle","queue":true,"deliver":"run_end","message":{"content":"queued msg"}}`)
		if q.Code != http.StatusAccepted || q.Body["queued"] != true {
			t.Fatalf("queue idle: %d %v", q.Code, q.Body)
		}
		if q.Body["deliver"] != "run_end" || q.Body["status"] != "queued" || q.Body["key"] != "q-idle" ||
			q.Body["message_id"] != nil || q.Body["seq"] != float64(1) || q.Body["queued_at"] == nil {
			t.Fatalf("queued metadata mismatch: %v", q.Body)
		}
		msgObj, ok := q.Body["message"].(map[string]any)
		if !ok || msgObj["text"] != "queued msg" || msgObj["content"] != nil || msgObj["role"] != nil {
			t.Fatalf("queued message = %v", q.Body["message"])
		}

		// Invalid combinations.
		if bad := s.do(t, "POST", "/branches/b1/messages", "o1",
			`{"key":"bad1","queue":true,"reject_busy":true,"message":{"content":"x"}}`); bad.Code != http.StatusBadRequest {
			t.Fatalf("queue+reject_busy = %d %v, want 400", bad.Code, bad.Body)
		}
		if bad := s.do(t, "POST", "/branches/b1/messages", "o1",
			`{"key":"bad2","deliver":"now","message":{"content":"x"}}`); bad.Code != http.StatusBadRequest || bad.Body["error"] != "invalid_delivery" {
			t.Fatalf("deliver=now on /messages = %d %v, want 400 invalid_delivery", bad.Code, bad.Body)
		}

		// Start run on b1 with reject_busy=true succeeds when idle.
		first := s.do(t, "POST", "/branches/b1/messages", "o1",
			`{"key":"r1","reject_busy":true,"client_id":"uid-1","message":{"content":"go"}}`)
		if first.Code != http.StatusAccepted || first.Body["queued"] != false {
			t.Fatalf("first reject_busy on idle = %d %v", first.Code, first.Body)
		}
		// Second send with reject_busy=true on busy b1 returns 409 RUN_ACTIVE.
		busy := s.do(t, "POST", "/branches/b1/messages", "o1",
			`{"key":"r2","reject_busy":true,"message":{"content":"collide"}}`)
		if busy.Code != http.StatusConflict || busy.Body["error"] != "RUN_ACTIVE" {
			t.Fatalf("second reject_busy on busy = %d %v, want 409 RUN_ACTIVE", busy.Code, busy.Body)
		}

		// PATCH /inbox/{item}/delivery changes queued item to next_call, then now.
		itemID := q.Body["item"].(string)
		patched := s.do(t, "PATCH", "/inbox/"+itemID+"/delivery", "o1", `{"deliver":"next_call"}`)
		patchMsg, _ := patched.Body["message"].(map[string]any)
		if patched.Code != http.StatusOK || patched.Body["deliver"] != "next_call" || patched.Body["item"] != itemID ||
			patched.Body["branch"] != "b2" || patched.Body["queued_at"] == nil || patchMsg["text"] != "queued msg" {
			t.Fatalf("patch delivery = %d %v", patched.Code, patched.Body)
		}
		nowPatch := s.do(t, "PATCH", "/inbox/"+itemID+"/delivery", "o1", `{"deliver":"now"}`)
		if nowPatch.Code != http.StatusOK || nowPatch.Body["deliver"] != "next_call" {
			t.Fatalf("patch delivery now = %d %v", nowPatch.Code, nowPatch.Body)
		}
		if foreign := s.do(t, "PATCH", "/inbox/"+itemID+"/delivery", "o2", `{"deliver":"run_end"}`); foreign.Code != http.StatusNotFound {
			t.Fatalf("foreign patch delivery = %d %v, want 404", foreign.Code, foreign.Body)
		}
	})
}

func TestQueuedTurnViewCarriesIsolation(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		s.cfg.mode = agentdomain.ModeChat
		pure := s.do(t, "POST", "/branches/b2/messages", "o1",
			`{"key":"q-pure","queue":true,"message":{"content":"draw a cat"},"agent":{"model":"`+pureImageModel+`"}}`)
		if pure.Code != http.StatusAccepted || pure.Body["queued"] != true ||
			pure.Body["isolated"] != true || pure.Body["deliver"] != "run_end" {
			t.Fatalf("queued pure-image turn = %d %v, want isolated run_end", pure.Code, pure.Body)
		}
		itemID := pure.Body["item"].(string)
		kept := s.do(t, "PATCH", "/inbox/"+itemID+"/delivery", "o1", `{"deliver":"run_end"}`)
		if kept.Code != http.StatusOK || kept.Body["isolated"] != true {
			t.Fatalf("delivery view of isolated turn = %d %v, want isolated", kept.Code, kept.Body)
		}
		for _, deliver := range []string{"next_call", "now"} {
			moved := s.do(t, "PATCH", "/inbox/"+itemID+"/delivery", "o1", `{"deliver":"`+deliver+`"}`)
			if moved.Code != http.StatusBadRequest || moved.Body["error"] != "invalid_inbox_item" {
				t.Fatalf("isolated turn to %s = %d %v, want 400 invalid_inbox_item", deliver, moved.Code, moved.Body)
			}
		}

		text := s.do(t, "POST", "/branches/b2/messages", "o1",
			`{"key":"q-text","queue":true,"message":{"content":"and a summary"}}`)
		if text.Code != http.StatusAccepted || text.Body["queued"] != true {
			t.Fatalf("queued text turn = %d %v", text.Code, text.Body)
		}
		if _, ok := text.Body["isolated"]; ok {
			t.Fatalf("queued text turn = %v, want no isolated field", text.Body)
		}
	})
}

func TestInlineImagesAndModelCheck(t *testing.T) {
	t.Parallel()
	png := base64.StdEncoding.EncodeToString(testPNGBytes(t, 7, 8, 9))
	body := `{"key":"img1","queue":true,"message":{"parts":[{"t":"text","text":"look"},` +
		`{"t":"image","data":"` + png + `","mime":"image/png"}]}}`

	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		got := s.do(t, "POST", "/branches/b1/messages", "o1", body)
		if got.Code != http.StatusAccepted || got.Body["queued"] != true {
			t.Fatalf("inline image queue = %d %v", got.Code, got.Body)
		}
		msgObj := got.Body["message"].(map[string]any)
		imgs, ok := msgObj["images"].([]any)
		if !ok || len(imgs) != 1 {
			t.Fatalf("signed images = %v", msgObj)
		}
		img := imgs[0].(map[string]any)
		url, _ := img["url"].(string)
		if !strings.HasPrefix(url, "/api/blob/") || img["key"] == "" || img["mime_type"] != "image/png" {
			t.Fatalf("image view = %v, want signed /api/blob/ url", img)
		}

		// POST /trees/{id}/fork with inline image + client_id succeeds; forwarding mount reaches Admission.prepareMount (403 when unmounted).
		if r := s.do(t, "POST", "/trees/t1/fork", "o1",
			`{"key":"fork-img","from":"n1","client_id":"cid-fork",`+
				`"message":{"parts":[{"t":"text","text":"forked"},`+
				`{"t":"image","data":"`+png+`","mime":"image/png"}]}}`); r.Code != http.StatusAccepted {
			t.Fatalf("fork image = %d %v", r.Code, r.Body)
		}
		if r := s.do(t, "POST", "/trees/t1/fork", "o1",
			`{"key":"fork-mount","from":"n1","mount":"mach-2","message":{"content":"x"}}`); r.Code != http.StatusForbidden || r.Body["error"] != "forbidden" {
			t.Fatalf("fork mount without mounts = %d %v, want 403 forbidden", r.Code, r.Body)
		}

		// New tree with inline image + client_id stores it cleanly; mount reaches prepareMount.
		if r := s.do(t, "POST", "/trees", "o1",
			`{"key":"img3","client_id":"cid-new",`+
				`"message":{"parts":[{"t":"text","text":"new"},`+
				`{"t":"image","data":"`+png+`","mime":"image/png"}]}}`); r.Code != http.StatusAccepted {
			t.Fatalf("new tree image = %d %v", r.Code, r.Body)
		}
		if r := s.do(t, "POST", "/trees", "o1",
			`{"key":"tree-mount","mount":"mach-3","message":{"content":"x"}}`); r.Code != http.StatusForbidden || r.Body["error"] != "forbidden" {
			t.Fatalf("new tree mount without mounts = %d %v, want 403 forbidden", r.Code, r.Body)
		}
	})

	// Text-only conversational model accepts inline images (projected as text notes);
	// pure-image T2I model refuses inline images with 400 model_image_unsupported.
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, false)
		got := s.do(t, "POST", "/branches/b1/messages", "o1", body)
		if got.Code != http.StatusAccepted {
			t.Fatalf("text conversational model image = %d %v, want 202", got.Code, got.Body)
		}
		s.cfg.mode = agentdomain.ModeChat
		s.cfg.model = pureImageModel
		t2iBody := `{"key":"img-t2i","message":{"parts":[{"t":"text","text":"draw"},{"t":"image","data":"` + png + `","mime":"image/png"}]},"agent":{"model":"` + pureImageModel + `"}}`
		refused := s.do(t, "POST", "/branches/b1/messages", "o1", t2iBody)
		if refused.Code != http.StatusBadRequest || refused.Body["error"] != "model_image_unsupported" {
			t.Fatalf("T2I model image = %d %v, want 400 model_image_unsupported", refused.Code, refused.Body)
		}
	})
}

func TestCancelSwitchChannelLeafContinueAndRunView(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		// Start a run on b1 and inspect enriched GET /runs/{id}.
		started := s.do(t, "POST", "/branches/b1/messages", "o1",
			`{"key":"admit-k1","message":{"content":"hi"},"agent":{"model":"gpt-test"}}`)
		if started.Code != http.StatusAccepted {
			t.Fatalf("start = %d %v", started.Code, started.Body)
		}
		runID := started.Body["run"].(string)
		rv := s.do(t, "GET", "/runs/"+runID, "o1", "")
		if rv.Code != http.StatusOK {
			t.Fatalf("getRun = %d %v", rv.Code, rv.Body)
		}
		if rv.Body["model"] != "gpt-test" || rv.Body["agent_id"] != "agent_custom" ||
			rv.Body["agent_name"] != "Coder" || rv.Body["mode"] != "agent" ||
			rv.Body["admit_key"] != "admit-k1" || rv.Body["started_at"] == "" {
			t.Fatalf("enriched run view = %v", rv.Body)
		}

		// POST /branches/{id}/switch-channel: valid channel, empty body, unknown channel, foreign branch.
		if sw := s.do(t, "POST", "/branches/b1/switch-channel", "o1", `{"to":"prov-a"}`); sw.Code != http.StatusOK || sw.Body["channel"] != "prov-a" {
			t.Fatalf("switch-channel = %d %v", sw.Code, sw.Body)
		}
		if sw := s.do(t, "POST", "/branches/b1/switch-channel", "o1", ""); sw.Code != http.StatusOK || sw.Body["channel"] != "" {
			t.Fatalf("switch-channel empty body = %d %v", sw.Code, sw.Body)
		}
		if sw := s.do(t, "POST", "/branches/b1/switch-channel", "o1", `{"to":"missing-prov"}`); sw.Code != http.StatusBadRequest || sw.Body["error"] != "unknown_channel" {
			t.Fatalf("switch unknown = %d %v", sw.Code, sw.Body)
		}
		if sw := s.do(t, "POST", "/branches/b1/switch-channel", "o2", `{"to":"prov-a"}`); sw.Code != http.StatusNotFound {
			t.Fatalf("switch foreign = %d %v", sw.Code, sw.Body)
		}

		// GET /branches/{id}/leaf returns branch_id and prefers running descendant.
		if leaf := s.do(t, "GET", "/branches/b1/leaf", "o1", ""); leaf.Code != http.StatusOK || leaf.Body["branch_id"] != "b1" {
			t.Fatalf("leaf = %d %v", leaf.Code, leaf.Body)
		}
		if leaf := s.do(t, "GET", "/branches/b1/leaf", "o2", ""); leaf.Code != http.StatusNotFound {
			t.Fatalf("foreign leaf = %d %v, want 404", leaf.Code, leaf.Body)
		}

		if c := s.do(t, "POST", "/branches/b1/cancel?active_id=previous", "o1", ""); c.Code != http.StatusNoContent {
			t.Fatalf("stale cancel = %d %v", c.Code, c.Body)
		}
		if current := s.do(t, "GET", "/runs/"+runID, "o1", ""); current.Body["status"] != rv.Body["status"] {
			t.Fatalf("stale cancel changed the new run: %v", current.Body)
		}
		// POST /branches/{id}/cancel cancels active run -> 204; idle owned branch -> 204; foreign/missing -> 404.
		if c := s.do(t, "POST", "/branches/b1/cancel", "o1", ""); c.Code != http.StatusNoContent {
			t.Fatalf("cancel active = %d %v", c.Code, c.Body)
		}
		if rv2 := s.do(t, "GET", "/runs/"+runID, "o1", ""); rv2.Body["status"] != string(app.StatusStopping) {
			t.Fatalf("status after cancel = %v, want stopping", rv2.Body["status"])
		}
		if c := s.do(t, "POST", "/branches/b2/cancel", "o1", ""); c.Code != http.StatusNoContent {
			t.Fatalf("cancel idle = %d %v, want 204", c.Code, c.Body)
		}
		if c := s.do(t, "POST", "/branches/b1/cancel", "o2", ""); c.Code != http.StatusNotFound {
			t.Fatalf("cancel foreign = %d %v, want 404", c.Code, c.Body)
		}
		if c := s.do(t, "POST", "/branches/gone/cancel", "o1", ""); c.Code != http.StatusNotFound {
			t.Fatalf("cancel deleted = %d %v, want 404", c.Code, c.Body)
		}

		// Continuing a caller's deleted branch or busy branch returns 404/409 without mutating route state.
		if delCont := s.do(t, "POST", "/branches/gone/continue", "o1",
			`{"key":"c-gone","switch_channel":true,"channel":"prov-a"}`); delCont.Code != http.StatusNotFound {
			t.Fatalf("continue deleted = %d %v, want 404", delCont.Code, delCont.Body)
		}
		if orphan, _, err := s.routes.Route(context.Background(), "o1", "gone"); err != nil || orphan != nil {
			t.Fatalf("deleted branch wrote orphan route state = %+v, %v", orphan, err)
		}
		if foreignCont := s.do(t, "POST", "/branches/b2/continue", "o2",
			`{"key":"c-foreign","switch_channel":true,"channel":"prov-a"}`); foreignCont.Code != http.StatusForbidden {
			t.Fatalf("continue foreign = %d %v, want 403", foreignCont.Code, foreignCont.Body)
		}
		if orphan, _, err := s.routes.Route(context.Background(), "o2", "b2"); err != nil || orphan != nil {
			t.Fatalf("foreign branch wrote orphan route state = %+v, %v", orphan, err)
		}
		beforeBusy, _, err := s.routes.Route(context.Background(), "o1", "b1")
		if err != nil {
			t.Fatal(err)
		}
		if busyCont := s.do(t, "POST", "/branches/b1/continue", "o1",
			`{"key":"c-busy","switch_channel":true,"channel":"prov-a"}`); busyCont.Code != http.StatusConflict {
			t.Fatalf("continue busy = %d %v, want 409", busyCont.Code, busyCont.Body)
		}
		if busyRoute, _, err := s.routes.Route(context.Background(), "o1", "b1"); err != nil ||
			(busyRoute != nil && (beforeBusy == nil || busyRoute.Admit != beforeBusy.Admit)) {
			t.Fatalf("busy branch mutated route state = %+v (was %+v), %v", busyRoute, beforeBusy, err)
		}
		if mountCont := s.do(t, "POST", "/branches/b2/continue", "o1",
			`{"key":"c-badmount","mount":"mach-bad","switch_channel":true,"channel":"prov-a"}`); mountCont.Code != http.StatusForbidden {
			t.Fatalf("continue bad mount = %d %v, want 403", mountCont.Code, mountCont.Body)
		}
		if badMountRoute, _, err := s.routes.Route(context.Background(), "o1", "b2"); err != nil || badMountRoute != nil {
			t.Fatalf("rejected mount continue mutated route state = %+v, %v", badMountRoute, err)
		}

		// POST /branches/{id}/continue with switch_channel + channel + agent.
		if bad := s.do(t, "POST", "/branches/b2/continue", "o1", `{"key":"c-bad","channel":"prov-a"}`); bad.Code != http.StatusBadRequest {
			t.Fatalf("channel without switch_channel = %d %v, want 400", bad.Code, bad.Body)
		}
		cont := s.do(t, "POST", "/branches/b2/continue", "o1",
			`{"key":"c-sw","switch_channel":true,"channel":"prov-a","agent":{"model":"gpt-test"}}`)
		if cont.Code != http.StatusAccepted || cont.Body["queued"] != false {
			t.Fatalf("continue switch = %d %v", cont.Code, cont.Body)
		}
		rs, _, err := s.routes.Route(context.Background(), "o1", "b2")
		if err != nil || rs == nil || rs.Admit != "c-sw" || !rs.Switch || rs.Target != "prov-a" {
			t.Fatalf("route state after continue = %+v, %v", rs, err)
		}

		// POST /branches/{id}/regenerate forwards mount to Admission.prepareMount.
		if reg := s.do(t, "POST", "/branches/b1/regenerate", "o1", `{"key":"regen-mount","mount":"mach-regen"}`); reg.Code != http.StatusForbidden || reg.Body["error"] != "forbidden" {
			t.Fatalf("regenerate mount = %d %v, want 403 forbidden", reg.Code, reg.Body)
		}

		// POST /runs/stop on existing key returns 204.
		b, _ := json.Marshal(map[string]string{"key": "admit-k1"})
		if r := s.do(t, "POST", "/runs/stop", "o1", string(b)); r.Code != http.StatusNoContent {
			t.Fatalf("stop existing key = %d %v", r.Code, r.Body)
		}

		// Invalid JSON type inside agent.image_params maps to 400 invalid_image_params (compat parity).
		badImgParams := s.do(t, "POST", "/trees", "o1",
			`{"key":"bad-ip","message":{"content":"draw"},"agent":{"model":"gpt-test","image_params":{"n":"two"}}}`)
		if badImgParams.Code != http.StatusBadRequest || badImgParams.Body["error"] != "invalid_image_params" {
			t.Fatalf("bad image_params type = %d %v, want 400 invalid_image_params", badImgParams.Code, badImgParams.Body)
		}
	})
}
