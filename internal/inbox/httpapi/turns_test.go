package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/blob"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/inbox/httpapi"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type turnsFake struct {
	fake
	turns    []domain.Item
	lastKey  domain.IdempotencyKey
	turnsHit bool
	queueHit bool
	branches map[kernel.BranchID]kernel.OwnerID
}

func (f *turnsFake) Engine() store.Engine { return store.EngineSQLite }

func (f *turnsFake) Queue(ctx context.Context, o kernel.OwnerID, b kernel.BranchID) ([]domain.Item, error) {
	f.queueHit = true
	return f.fake.Queue(ctx, o, b)
}

func (f *turnsFake) Turns(_ context.Context, o kernel.OwnerID, b kernel.BranchID, key domain.IdempotencyKey) ([]domain.Item, error) {
	f.turnsHit = true
	f.lastKey = key
	if f.err != nil {
		return nil, f.err
	}
	var out []domain.Item
	for _, it := range f.turns {
		if it.Owner() != o || it.Branch() != b || it.Kind() != domain.Turn {
			continue
		}
		if key != "" && it.Key() != key {
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

type fakeReadDB struct {
	store.DB
	err error
}

func (d fakeReadDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	if d.err != nil {
		return d.err
	}
	return fn(ctx, fakeTx{})
}

type fakeFilesStore struct {
	filesapp.Store
}

func (fakeFilesStore) ObjectByKey(kernel.OwnerID, string) (filesdomain.Object, filesapp.Version, error) {
	return filesdomain.Object{}, 0, filesdomain.ErrNotFound
}

type fakeBlobs struct {
	filesapp.Blobs
	failKey string
}

func (b fakeBlobs) SignedURL(_ context.Context, key string, _ blob.SignOpts) (blob.Signed, error) {
	if key == b.failKey {
		return blob.Signed{}, errors.New("sign down")
	}
	return blob.Signed{URL: "https://signed.example/" + key, ExpiresAt: t0.Add(5 * time.Minute)}, nil
}

func makeItem(t *testing.T, snap domain.ItemSnapshot) domain.Item {
	t.Helper()
	it, err := domain.RestoreItem(snap)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func TestInboxTurnsSigningFilterAndBranchAccess(t *testing.T) {
	ownedKey := filesdomain.OwnerPrefix("o1") + "pic.png"
	brokenKey := filesdomain.OwnerPrefix("o1") + "broken.png"
	inline := domain.InlineImage("image/jpeg", "QUFB")

	f := &turnsFake{
		branches: map[kernel.BranchID]kernel.OwnerID{"b1": "o1", "b_bob": "o2"},
		turns: []domain.Item{
			makeItem(t, domain.ItemSnapshot{
				ID: "it_q", Owner: "o1", Branch: "b1", Kind: domain.Turn, Mode: domain.NextCall,
				Content: domain.Content{Text: "look", Files: []string{"image/png;" + ownedKey, "image/png;" + brokenKey, inline}},
				Key:     "sub_1", Seq: 3, State: domain.StatePending, QueuedAt: t0,
			}),
			makeItem(t, domain.ItemSnapshot{
				ID: "it_d", Owner: "o1", Branch: "b1", Kind: domain.Turn, Mode: domain.Queued,
				Content: domain.Content{Text: "sent"},
				Key:     "sub_2", Seq: 4, State: domain.StateClaimed, ClaimedBy: "r1", QueuedAt: t0,
			}),
			makeItem(t, domain.ItemSnapshot{
				ID: "it_w", Owner: "o1", Branch: "b1", Kind: domain.Turn, Mode: domain.SendNow,
				Content: domain.Content{Text: "never mind"},
				Key:     "sub_3", Seq: 5, State: domain.StateWithdrawn, QueuedAt: t0,
			}),
			makeItem(t, domain.ItemSnapshot{
				ID: "it_n", Owner: "o1", Branch: "b1", Kind: domain.TaskNotice, Mode: domain.NextCall,
				Content: domain.Content{Text: "done", Notice: domain.Notice{Source: "background_task:x1", Status: "completed"}},
				Key:     "notice_1", Seq: 6, State: domain.StatePending, QueuedAt: t0,
			}),
		},
	}

	keys := filesapp.NewKeys(f, filesapp.Binder{Rows: func(store.Snapshot) filesapp.Store { return fakeFilesStore{} }},
		fakeBlobs{failKey: brokenKey}, true, logicalclock.New(t0), filesapp.Config{})
	sessions := actapp.NewGetSessions(func(_ store.Snapshot, p actapp.SessionPage) ([]actapp.SessionEntry, error) {
		if f.branches[p.Branch] == p.Owner {
			return []actapp.SessionEntry{{Branch: p.Branch}}, nil
		}
		return nil, nil
	})
	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.UseCases{
		Withdraw: app.NewWithdrawItem(app.Deps{Tx: f, Bind: func(store.Tx, app.FactSink) app.Repos { return app.Repos{Items: f, Facts: f} }}),
		Turns:    app.NewListTurns(f),
		Files:    keys,
		Clock:    logicalclock.New(t0),
	}, actapp.NewBranchAccess(fakeReadDB{}, sessions))

	do := func(owner kernel.OwnerID, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: owner}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Missing and foreign branches return 404.
	if rec := do("o1", "/branches/missing/inbox"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing branch = %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := do("o1", "/branches/b_bob/inbox"); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign branch = %d %s, want 404", rec.Code, rec.Body)
	}

	// Full listing uses ListTurns (excludes TaskNotice, includes settled turns) and signs files.
	rec := do("o1", "/branches/b1/inbox")
	if rec.Code != http.StatusOK || !f.turnsHit || f.queueHit {
		t.Fatalf("list = %d turns=%v queue=%v body=%s", rec.Code, f.turnsHit, f.queueHit, rec.Body)
	}
	var body struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) != 3 {
		t.Fatalf("got %d items (want 3 turns, no task_notice): %s", len(body.Items), rec.Body)
	}

	// Queued turn with signed image, failed-sign image, and inline image.
	q := body.Items[0]
	if q["item"] != "it_q" || q["branch"] != "b1" || q["seq"] != float64(3) ||
		q["status"] != "queued" || q["key"] != "sub_1" || q["deliver"] != "next_call" ||
		q["queued_at"] != t0.Format(time.RFC3339) {
		t.Fatalf("queued item = %v", q)
	}
	for _, forbidden := range []string{"id", "content", "kind", "mode", "message_id"} {
		if _, has := q[forbidden]; has {
			t.Fatalf("queued item should omit %q: %v", forbidden, q)
		}
	}
	msgObj := q["message"].(map[string]any)
	if msgObj["text"] != "look" {
		t.Fatalf("queued message = %v", msgObj)
	}
	images := msgObj["images"].([]any)
	if len(images) != 3 {
		t.Fatalf("images = %v", images)
	}
	img0 := images[0].(map[string]any)
	if img0["mime_type"] != "image/png" || img0["key"] != ownedKey || img0["url"] != "https://signed.example/"+ownedKey {
		t.Fatalf("signed image = %v", img0)
	}
	img1 := images[1].(map[string]any)
	if img1["key"] != brokenKey || img1["url"] != nil {
		t.Fatalf("failed-sign image should keep key without url: %v", img1)
	}
	img2 := images[2].(map[string]any)
	if img2["mime_type"] != "image/jpeg" || img2["data"] != "QUFB" || img2["url"] != nil || img2["base64data"] != nil {
		t.Fatalf("inline image = %v", img2)
	}

	// Delivered turn carries message_id inbox_<seq> and deliver run_end.
	d := body.Items[1]
	if d["item"] != "it_d" || d["status"] != "delivered" || d["deliver"] != "run_end" ||
		d["key"] != "sub_2" || d["message_id"] != "inbox_4" {
		t.Fatalf("delivered item = %v", d)
	}

	// Withdrawn SendNow turn shows deliver next_call and status withdrawn.
	w := body.Items[2]
	if w["item"] != "it_w" || w["status"] != "withdrawn" || w["deliver"] != "next_call" || w["key"] != "sub_3" {
		t.Fatalf("withdrawn item = %v", w)
	}
	if _, hasMsgID := w["message_id"]; hasMsgID {
		t.Fatalf("withdrawn item should omit message_id: %v", w)
	}

	// Filter accepts canonical ?key= only (?submission_id= is ignored).
	rec = do("o1", "/branches/b1/inbox?key=sub_3")
	if rec.Code != http.StatusOK || f.lastKey != "sub_3" {
		t.Fatalf("key filter = %d key=%q body=%s", rec.Code, f.lastKey, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Items) != 1 || body.Items[0]["item"] != "it_w" {
		t.Fatalf("key body = %s", rec.Body)
	}
	rec = do("o1", "/branches/b1/inbox?submission_id=sub_2")
	if rec.Code != http.StatusOK || f.lastKey != "" {
		t.Fatalf("submission_id should not filter: code=%d key=%q body=%s", rec.Code, f.lastKey, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Items) != 3 {
		t.Fatalf("submission_id body = %s, want all 3 unfiltered items", rec.Body)
	}
}
