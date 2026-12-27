package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	captureapp "github.com/mochyai/mochy/internal/capture/app"
	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/capture/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type storedTurn struct {
	capture domain.Capture
	events  []domain.Event
}

type fakeRecordingStore struct {
	mu          sync.Mutex
	puts        []storedTurn
	queries     []domain.CaptureQuery
	rows        []domain.Capture
	next        *domain.CaptureCursor
	bundles     map[string][]byte
	bundleErrAt map[string]error
	annotate    map[string]string
	putErr      error
	reads       atomic.Int32
}

func (s *fakeRecordingStore) Put(_ context.Context, c domain.Capture, events []domain.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.putErr != nil {
		return s.putErr
	}
	s.puts = append(s.puts, storedTurn{c, slices.Clone(events)})
	return nil
}

func (s *fakeRecordingStore) List(_ context.Context, q domain.CaptureQuery) ([]domain.Capture, *domain.CaptureCursor, error) {
	s.reads.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries = append(s.queries, q)
	return s.rows, s.next, nil
}

type errReader struct {
	prefix []byte
	err    error
	sent   bool
}

func (e *errReader) Read(p []byte) (int, error) {
	if !e.sent {
		e.sent = true
		n := copy(p, e.prefix)
		return n, nil
	}
	return 0, e.err
}

func (s *fakeRecordingStore) Bundle(_ context.Context, id string) (io.ReadCloser, error) {
	s.reads.Add(1)
	if err, ok := s.bundleErrAt[id]; ok {
		return io.NopCloser(&errReader{prefix: []byte{0x1f, 0x8b}, err: err}), nil
	}
	raw, ok := s.bundles[id]
	if !ok {
		return nil, domain.ErrCaptureNotFound
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

func (s *fakeRecordingStore) Annotate(_ context.Context, id, name, notes string, regression bool) error {
	s.reads.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.annotate[id]; !ok {
		return domain.ErrCaptureNotFound
	}
	s.annotate[id] = fmt.Sprint(name, "|", notes, "|", regression)
	return nil
}

func (s *fakeRecordingStore) Sweep(context.Context, time.Time) error { return nil }

type fakeConsentStore struct {
	mu      sync.Mutex
	ledgers map[kernel.OwnerID]domain.ConsentLedger
	ver     map[kernel.OwnerID]captureapp.Version
	getErr  error
	saveErr error
	saves   int
}

func newFakeConsentStore() *fakeConsentStore {
	return &fakeConsentStore{
		ledgers: map[kernel.OwnerID]domain.ConsentLedger{},
		ver:     map[kernel.OwnerID]captureapp.Version{},
	}
}

func (c *fakeConsentStore) Get(_ context.Context, o kernel.OwnerID) (domain.ConsentLedger, captureapp.Version, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.getErr != nil {
		return domain.ConsentLedger{}, 0, c.getErr
	}
	l, ok := c.ledgers[o]
	if !ok {
		return domain.NewConsentLedger(o), 0, nil
	}
	return l, c.ver[o], nil
}

func (c *fakeConsentStore) Save(_ context.Context, l domain.ConsentLedger, expected captureapp.Version, _ []domain.ConsentEvent) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.saveErr != nil {
		return c.saveErr
	}
	if c.ver[l.Owner()] != expected {
		return captureapp.ErrVersionConflict
	}
	c.ledgers[l.Owner()] = l
	c.ver[l.Owner()] = expected + 1
	c.saves++
	return nil
}

func (c *fakeConsentStore) GetIn(_ store.Tx, o kernel.OwnerID) (domain.ConsentLedger, captureapp.Version, error) {
	return c.Get(context.Background(), o)
}

func (c *fakeConsentStore) SaveIn(_ store.Tx, l domain.ConsentLedger, expected captureapp.Version, evs []domain.ConsentEvent) error {
	return c.Save(context.Background(), l, expected, evs)
}

type fakeTrees struct {
	owned bool
	mine  map[string]bool
	err   error
}

func (f *fakeTrees) TreeOwner(_ context.Context, id kernel.TreeID) (kernel.OwnerID, error) {
	if f.err != nil {
		return "", f.err
	}
	if f.owned || f.mine[string(id)] {
		return "alice", nil
	}
	return "bob", nil
}

var (
	baseTime = time.Date(2026, 10, 7, 9, 0, 0, 0, time.UTC)
	turnID   = "6f1c2a52-3b5e-4c55-9f61-6f1f3a1d2e7b"
)

func asUser(r *http.Request, user string, admin bool) *http.Request {
	if user == "" {
		return r
	}
	return r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: kernel.OwnerID(user), Admin: admin}))
}

func serve(h http.Handler, method, path, body, user string, admin bool) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, asUser(httptest.NewRequest(method, path, strings.NewReader(body)), user, admin))
	return rec
}

func clientEvent(id, kind string, at time.Time) domain.Event {
	return domain.Event{ID: id, RecordingID: turnID, Kind: kind, At: at}
}

func turnBody(t *testing.T, events ...domain.Event) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"schema_version": domain.SchemaVersion,
		"summary":        map[string]string{"title": "T", "preview": "hi", "model": "m"},
		"events":         events,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newTestHandler(consentStore *fakeConsentStore, recStore *fakeRecordingStore, trees *fakeTrees, withUpload bool) (http.Handler, *logicalclock.Clock) {
	clk := logicalclock.New(baseTime.Add(30 * time.Minute))
	s := httpapi.Services{
		Consent: captureapp.NewConsent(consentStore, clk),
		Clock:   clk,
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if withUpload {
		s.Upload = &captureapp.UploadTurn{
			Store:     recStore,
			Consent:   consentStore,
			Trees:     trees,
			Clock:     clk,
			Retention: 30 * 24 * time.Hour,
		}
		s.Recordings = captureapp.Recordings{Store: recStore}
	}
	mux := http.NewServeMux()
	httpapi.Register(mux, s)
	return mux, clk
}

func TestConsentRoutesAndStrictJSON(t *testing.T) {
	cs := newFakeConsentStore()
	h, _ := newTestHandler(cs, nil, nil, false)

	// Unauthenticated callers get 401.
	if w := serve(h, http.MethodGet, "/experience/consent", "", "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("GET signed out = %d; want 401", w.Code)
	}
	if w := serve(h, http.MethodPut, "/experience/consent", `{"enabled":true}`, "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("PUT signed out = %d; want 401", w.Code)
	}

	// Default is false; PUT toggles on and back off.
	var got struct {
		Enabled bool `json:"enabled"`
	}
	w := serve(h, http.MethodGet, "/experience/consent", "", "alice", false)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Enabled {
		t.Fatalf("initial GET = %d %s", w.Code, w.Body)
	}
	w = serve(h, http.MethodPut, "/experience/consent", `{"enabled":true}`, "alice", false)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Enabled {
		t.Fatalf("PUT true = %d %s", w.Code, w.Body)
	}
	w = serve(h, http.MethodGet, "/experience/consent", "", "alice", false)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Enabled {
		t.Fatalf("GET after true = %d %s", w.Code, w.Body)
	}

	// Strict JSON and 4 KiB cap checks.
	savesBefore := cs.saves
	for _, bad := range []string{
		`{}`,
		`{"enabled":"yes"}`,
		`{"enabled":true,"extra":1}`,
		`{"enabled":true}{"enabled":false}`,
		`{`,
		strings.Repeat(" ", 4097-len(`{"enabled":false}`)) + `{"enabled":false}`,
	} {
		if w := serve(h, http.MethodPut, "/experience/consent", bad, "alice", false); w.Code != http.StatusBadRequest {
			t.Fatalf("bad body %q: got %d; want 400", bad[:min(len(bad), 40)], w.Code)
		}
	}
	if cs.saves != savesBefore {
		t.Fatalf("rejected bodies mutated store: saves %d -> %d", savesBefore, cs.saves)
	}

	// Exact 4 KiB body succeeds.
	exact := strings.Repeat(" ", 4096-len(`{"enabled":false}`)) + `{"enabled":false}`
	w = serve(h, http.MethodPut, "/experience/consent", exact, "alice", false)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Enabled {
		t.Fatalf("exact 4KiB PUT = %d %s", w.Code, w.Body)
	}

	// Store failure maps to 500.
	cs.getErr = errors.New("db down")
	if w := serve(h, http.MethodGet, "/experience/consent", "", "alice", false); w.Code != http.StatusInternalServerError {
		t.Fatalf("GET error = %d; want 500", w.Code)
	}
	if w := serve(h, http.MethodPut, "/experience/consent", `{"enabled":true}`, "alice", false); w.Code != http.StatusInternalServerError {
		t.Fatalf("PUT error = %d; want 500", w.Code)
	}
}

// When Upload is nil, consent stays mounted while upload and recording routes are 404.
func TestUploadNilMountsConsentOnly(t *testing.T) {
	cs := newFakeConsentStore()
	h, _ := newTestHandler(cs, nil, nil, false)
	if w := serve(h, http.MethodGet, "/experience/consent", "", "alice", false); w.Code != http.StatusOK {
		t.Fatalf("consent GET = %d; want 200", w.Code)
	}
	for _, rt := range [][2]string{
		{http.MethodPut, "/experience/turns/" + turnID},
		{http.MethodGet, "/experience/recordings"},
		{http.MethodGet, "/experience/recordings/r1/bundle"},
		{http.MethodPatch, "/experience/recordings/r1"},
	} {
		if w := serve(h, rt[0], rt[1], `{}`, "admin", true); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s with Upload==nil = %d; want 404", rt[0], rt[1], w.Code)
		}
	}
}

func TestUploadTurnLifecycleAndErrors(t *testing.T) {
	cs := newFakeConsentStore()
	l := domain.NewConsentLedger("alice")
	l.OptIn(baseTime)
	cs.ledgers["alice"] = l
	cs.ver["alice"] = 1

	rs := &fakeRecordingStore{}
	tr := &fakeTrees{owned: true}
	h, _ := newTestHandler(cs, rs, tr, true)

	// Unauthenticated is 401.
	if w := serve(h, http.MethodPut, "/experience/turns/"+turnID, `{}`, "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out upload = %d; want 401", w.Code)
	}

	// Non-admin user uploads turn successfully; UUID normalized.
	body := turnBody(t, clientEvent("e1", "ui_action", baseTime.Add(time.Minute)))
	w := serve(h, http.MethodPut, "/experience/turns/"+strings.ToUpper(turnID), body, "alice", false)
	var res captureapp.UploadResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.Accepted != 1 || len(rs.puts) != 1 {
		t.Fatalf("upload = %d %s, puts %d", w.Code, w.Body, len(rs.puts))
	}
	if rs.puts[0].capture.ID != "client:alice:"+turnID {
		t.Fatalf("normalized capture id = %q", rs.puts[0].capture.ID)
	}

	// Malformed UUID, malformed JSON, empty events, wrong schema, over 20 MiB -> 400.
	const maxTurn = 20 << 20
	for name, tc := range map[string]struct{ id, payload string }{
		"bad uuid":     {"not-a-uuid", body},
		"bad json":     {turnID, `{`},
		"wrong schema": {turnID, `{"schema_version":99,"events":[{"id":"a","kind":"ui_action","at":"2026-10-07T09:01:00Z"}]}`},
		"no events":    {turnID, turnBody(t)},
		"over 20MiB":   {turnID, strings.Repeat(" ", maxTurn-len(body)+1) + body},
	} {
		if w := serve(h, http.MethodPut, "/experience/turns/"+tc.id, tc.payload, "alice", false); w.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d; want 400", name, w.Code)
		}
	}

	// Outages map to retryable 503.
	rs.putErr = errors.New("blob down")
	if w := serve(h, http.MethodPut, "/experience/turns/"+turnID, body, "alice", false); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("store outage = %d; want 503", w.Code)
	}
	rs.putErr = nil
	cs.getErr = errors.New("consent db down")
	if w := serve(h, http.MethodPut, "/experience/turns/"+turnID, body, "alice", false); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("consent outage = %d; want 503", w.Code)
	}
	cs.getErr = nil
	tr.err = errors.New("tree db down")
	ev := clientEvent("e2", "ui_action", baseTime.Add(time.Minute))
	ev.ThreadID = "tree1"
	if w := serve(h, http.MethodPut, "/experience/turns/"+turnID, turnBody(t, ev), "alice", false); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("ownership outage = %d; want 503", w.Code)
	}
}

func TestAdminRoutesRejectNonAdminBeforeStoreRead(t *testing.T) {
	for name, user := range map[string]string{"non-admin": "ordinary", "signed-out": ""} {
		rs := &fakeRecordingStore{}
		h, _ := newTestHandler(newFakeConsentStore(), rs, &fakeTrees{owned: true}, true)
		for _, rt := range [][3]string{
			{http.MethodGet, "/experience/recordings", ""},
			{http.MethodGet, "/experience/recordings?limit=-1", ""},
			{http.MethodGet, "/experience/recordings/r1/bundle", ""},
			{http.MethodPatch, "/experience/recordings/r1", `{}`},
			{http.MethodPatch, "/experience/recordings/r1", `{`},
		} {
			w := serve(h, rt[0], rt[1], rt[2], user, false)
			if w.Code != http.StatusForbidden || rs.reads.Load() != 0 {
				t.Fatalf("%s %s %s: code %d reads %d; want 403 and 0 reads", name, rt[0], rt[1], w.Code, rs.reads.Load())
			}
		}
	}
}

func TestListRecordingsQueryAndPagination(t *testing.T) {
	cursor := &domain.CaptureCursor{StartedAt: baseTime.Add(123456 * time.Microsecond), ID: "client:alice:x"}
	rs := &fakeRecordingStore{rows: []domain.Capture{{ID: "r1", Incomplete: []string{}}}, next: cursor}
	h, _ := newTestHandler(newFakeConsentStore(), rs, &fakeTrees{owned: true}, true)

	w := serve(h, http.MethodGet, "/experience/recordings?id=client:alice:x&source=server&run=run-1&thread=t&user=bob&model=m&regression=true&errors_only=true&from=2026-10-07T09:00:00Z&to=2026-10-08T09:00:00.5Z&limit=7", "", "admin", true)
	if w.Code != http.StatusOK {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	var page struct {
		Items      []map[string]any `json:"items"`
		NextCursor string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0]["id"] != "r1" || page.NextCursor == "" {
		t.Fatalf("page %s", w.Body)
	}
	if _, leaked := page.Items[0]["blob_key"]; leaked {
		t.Fatal("blob_key leaked in response")
	}
	q := rs.queries[0]
	if q.ID != "client:alice:x" || q.Source != "server" || q.RunID != "run-1" || q.ThreadID != "t" || q.UserID != "bob" || q.Model != "m" ||
		q.Regression == nil || !*q.Regression || !q.ErrorsOnly ||
		!q.From.Equal(baseTime) || !q.To.Equal(baseTime.Add(24*time.Hour+500*time.Millisecond)) || q.Limit != 7 || q.After != nil {
		t.Fatalf("query = %+v", q)
	}

	// The token an earlier server minted for the same place: servers of
	// adjacent versions read each other's tokens.
	earlier := `{"started_at":"` + cursor.StartedAt.Format(time.RFC3339Nano) + `","id":"client:alice:x"}`
	if want := base64.RawURLEncoding.EncodeToString([]byte(earlier)); page.NextCursor != want {
		t.Fatalf("next_cursor = %q, an earlier server minted %q", page.NextCursor, want)
	}

	rs.next = nil
	w = serve(h, http.MethodGet, "/experience/recordings?cursor="+page.NextCursor, "", "admin", true)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "next_cursor") {
		t.Fatalf("second page = %d %s", w.Code, w.Body)
	}
	if after := rs.queries[1].After; after == nil || !after.StartedAt.Equal(cursor.StartedAt) || after.ID != cursor.ID {
		t.Fatalf("cursor round trip = %+v", after)
	}

	for _, bad := range []string{"regression=maybe", "errors_only=maybe", "from=yesterday", "limit=0", "limit=-1", "cursor=***", "cursor=bm90IGpzb24"} {
		if w := serve(h, http.MethodGet, "/experience/recordings?"+bad, "", "admin", true); w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d; want 400", bad, w.Code)
		}
	}
}

func TestBundleStreamsRawGzipAndAbortsMidStreamError(t *testing.T) {
	stored := []byte{0x1f, 0x8b, 0x08, 'r', 'a', 'w'}
	rs := &fakeRecordingStore{
		bundles:     map[string][]byte{"client:alice:x": stored},
		bundleErrAt: map[string]error{"broken": errors.New("storage read failed")},
	}
	h, _ := newTestHandler(newFakeConsentStore(), rs, &fakeTrees{owned: true}, true)

	w := serve(h, http.MethodGet, "/experience/recordings/client:alice:x/bundle", "", "admin", true)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), stored) ||
		w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Content-Type") != "application/json" ||
		w.Header().Get("Content-Disposition") != "" {
		t.Fatalf("bundle = %d %v %q", w.Code, w.Header(), w.Body.Bytes())
	}

	w = serve(h, http.MethodGet, "/experience/recordings/client:alice:x/bundle?download=1", "", "admin", true)
	if got := w.Header().Get("Content-Disposition"); got != `attachment; filename="experience-client-alice-x.json"` {
		t.Fatalf("Content-Disposition = %q", got)
	}

	if w := serve(h, http.MethodGet, "/experience/recordings/missing/bundle", "", "admin", true); w.Code != http.StatusNotFound {
		t.Fatalf("missing bundle = %d; want 404", w.Code)
	}

	// Mid-stream failure must panic(http.ErrAbortHandler).
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		_ = serve(h, http.MethodGet, "/experience/recordings/broken/bundle", "", "admin", true)
	}()
	if panicked != http.ErrAbortHandler {
		t.Fatalf("mid-stream panic = %v; want http.ErrAbortHandler", panicked)
	}
}

func TestAnnotateRecordingAndClock(t *testing.T) {
	rs := &fakeRecordingStore{annotate: map[string]string{"r1": ""}}
	h, clk := newTestHandler(newFakeConsentStore(), rs, &fakeTrees{owned: true}, true)

	w := serve(h, http.MethodPatch, "/experience/recordings/r1", `{"name":"n\u0000","notes":"x","regression":true}`, "admin", true)
	if w.Code != http.StatusOK || rs.annotate["r1"] != "n\ufffd|x|true" {
		t.Fatalf("annotate = %d %s, stored %q", w.Code, w.Body, rs.annotate["r1"])
	}
	var resp struct {
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || !resp.UpdatedAt.Equal(clk.Now().UTC()) {
		t.Fatalf("updated_at = %v, want %v (err %v)", resp.UpdatedAt, clk.Now().UTC(), err)
	}

	if w := serve(h, http.MethodPatch, "/experience/recordings/missing", `{}`, "admin", true); w.Code != http.StatusNotFound {
		t.Fatalf("missing = %d; want 404", w.Code)
	}
	if w := serve(h, http.MethodPatch, "/experience/recordings/r1", `{`, "admin", true); w.Code != http.StatusBadRequest {
		t.Fatalf("malformed = %d; want 400", w.Code)
	}

	const maxAnn = 64 << 10
	valid := `{"name":"ok","notes":"n","regression":false}`
	if w := serve(h, http.MethodPatch, "/experience/recordings/r1", strings.Repeat(" ", maxAnn-len(valid))+valid, "admin", true); w.Code != http.StatusOK {
		t.Fatalf("exact 64KiB = %d; want 200", w.Code)
	}
	if w := serve(h, http.MethodPatch, "/experience/recordings/r1", strings.Repeat(" ", maxAnn-len(valid)+1)+valid, "admin", true); w.Code != http.StatusBadRequest {
		t.Fatalf("over 64KiB = %d; want 400", w.Code)
	}
}

func TestAnnotateWithNilClockUsesWallClock(t *testing.T) {
	rs := &fakeRecordingStore{annotate: map[string]string{"r1": ""}}
	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.Services{
		Consent:    captureapp.NewConsent(newFakeConsentStore(), nil),
		Upload:     &captureapp.UploadTurn{Store: rs, Consent: newFakeConsentStore(), Trees: &fakeTrees{owned: true}, Retention: time.Hour},
		Recordings: captureapp.Recordings{Store: rs},
	})
	w := serve(mux, http.MethodPatch, "/experience/recordings/r1", `{"name":"n","notes":"ok","regression":false}`, "admin", true)
	if w.Code != http.StatusOK {
		t.Fatalf("annotate with nil clock = %d %s", w.Code, w.Body)
	}
	var resp struct {
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.UpdatedAt.IsZero() {
		t.Fatalf("updated_at = %v (err %v), want non-zero timestamp", resp.UpdatedAt, err)
	}
}
