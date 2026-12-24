package httpapi_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

type testImportError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type testImportResult struct {
	Index          int              `json:"index"`
	IdempotencyKey string           `json:"idempotency_key"`
	Status         string           `json:"status"`
	TreeID         string           `json:"tree_id"`
	SessionID      string           `json:"session_id"`
	MessageIDs     []int64          `json:"message_ids"`
	Error          *testImportError `json:"error"`
}

type testImportResponse struct {
	Results []testImportResult `json:"results"`
}

func withPrincipal(ctx context.Context, owner kernel.OwnerID) context.Context {
	return identity.WithPrincipal(ctx, kernel.Principal{Owner: owner})
}

func TestImportValidInvalidColumnsAndSystemSkip(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		rec := f.do("o1", http.MethodPost, "/conversation-imports", `{
			"source":"external-tool",
			"conversations":[
				{"idempotency_key":"bad","messages":[{"role":"tool","content":"x","tool_call_id":"missing"}]},
				{"idempotency_key":"good","title":"Imported","messages":[
					{"role":"system","content":"be terse"},
					{"role":"user","content":"q","created_at":"2024-03-04T05:06:07Z","extra":{"external_id":"u-1"},"model":"m1"},
					{"role":"assistant","reasoning_content":"think","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}],"model":"m1","agent_id":"a1"},
					{"role":"tool","tool_call_id":"c1","tool_name":"read","content":"done"},
					{"role":"assistant","content":"ok","agent_id":"temporary"}
				]},
				{"idempotency_key":"sys-only","messages":[{"role":"system","content":"only system"}]}
			]
		}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		resp := decodeBody[testImportResponse](t, rec)
		if len(resp.Results) != 3 {
			t.Fatalf("results = %+v", resp.Results)
		}
		if r := resp.Results[0]; r.Index != 0 || r.Status != "failed" || r.Error == nil || r.Error.Code != "invalid_conversation" {
			t.Fatalf("invalid item = %+v", r)
		}
		good := resp.Results[1]
		if good.Index != 1 || good.Status != "imported" || good.TreeID == "" || good.SessionID == "" || len(good.MessageIDs) != 4 {
			t.Fatalf("valid item = %+v", good)
		}
		if r := resp.Results[2]; r.Index != 2 || r.Status != "failed" || r.Error == nil || r.Error.Code != "invalid_conversation" {
			t.Fatalf("system-only item = %+v", r)
		}

		// Verify imported messages read back via GET /branches/{id}/messages.
		msgRec := f.do("o1", http.MethodGet, "/branches/"+good.SessionID+"/messages", "")
		if msgRec.Code != http.StatusOK {
			t.Fatalf("read back status %d: %s", msgRec.Code, msgRec.Body)
		}
		msgs := decodeBody[testBranchMessages](t, msgRec)
		if msgs.TreeID != good.TreeID || len(msgs.Messages) != 4 {
			t.Fatalf("read back = %+v", msgs)
		}
		if msgs.Messages[0].CreatedAt != "2024-03-04T05:06:07Z" {
			t.Errorf("created_at = %q, want 2024-03-04T05:06:07Z", msgs.Messages[0].CreatedAt)
		}
		if o := msgs.Messages[1].Node.Origin; o.Model != "m1" || o.Agent != "a1" || o.Mode != "agent" {
			t.Errorf("assistant origin = %+v", o)
		}
		if o := msgs.Messages[3].Node.Origin; o.Agent != "" || o.Mode != "chat" {
			t.Errorf("temporary agent origin = %+v", o)
		}
	})
}

func TestImportIdempotencyAndRateLimit(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 2)
		body1 := `{"source":"src","conversations":[{"idempotency_key":"k1","messages":[{"role":"user","content":"hello"}]}]}`

		rec1 := f.do("o1", http.MethodPost, "/conversation-imports", body1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("first = %d %s", rec1.Code, rec1.Body)
		}
		r1 := decodeBody[testImportResponse](t, rec1).Results[0]
		if r1.Status != "imported" {
			t.Fatalf("first status = %+v", r1)
		}

		// Repeat with same content returns duplicate with identical IDs.
		rec2 := f.do("o1", http.MethodPost, "/conversation-imports", body1)
		if rec2.Code != http.StatusOK {
			t.Fatalf("repeat = %d %s", rec2.Code, rec2.Body)
		}
		r2 := decodeBody[testImportResponse](t, rec2).Results[0]
		if r2.Status != "duplicate" || r2.TreeID != r1.TreeID || r2.SessionID != r1.SessionID {
			t.Fatalf("repeat = %+v, want duplicate of %+v", r2, r1)
		}

		// Third request in same minute hits rate limit 429.
		rec3 := f.do("o1", http.MethodPost, "/conversation-imports", body1)
		if rec3.Code != http.StatusTooManyRequests || !strings.Contains(rec3.Body.String(), `"rate_limited"`) {
			t.Fatalf("rate limited = %d %s", rec3.Code, rec3.Body)
		}

		// Advance clock past window; conflicting content on same key reports idempotency_conflict.
		f.clock.AdvanceTo(f.clock.Now().Add(time.Minute + time.Second))
		conflictBody := `{"source":"src","conversations":[{"idempotency_key":"k1","messages":[{"role":"user","content":"changed"}]}]}`
		rec4 := f.do("o1", http.MethodPost, "/conversation-imports", conflictBody)
		if rec4.Code != http.StatusOK {
			t.Fatalf("conflict = %d %s", rec4.Code, rec4.Body)
		}
		r4 := decodeBody[testImportResponse](t, rec4).Results[0]
		if r4.Status != "failed" || r4.Error == nil || r4.Error.Code != "idempotency_conflict" {
			t.Fatalf("conflict result = %+v", r4)
		}
	})
}

func TestImportTargetSessionAppendAndErrors(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t1", "b1")
		f.openTree("o2", "t2", "b2")
		f.openTree("o1", "t-busy", "b-busy")

		// Hold writer lease on b-busy so import gets session_busy.
		_, done := f.db.Process().Hold(context.Background(), kernel.WriterKey("b-busy"))
		defer done()
		var busyLease kernel.LeaseRef
		f.inTx(func(r app.Repos) (err error) {
			busyLease, err = r.Leases().Acquire(context.Background(), kernel.WriterKey("b-busy"))
			return err
		})
		defer func() {
			f.inTx(func(r app.Repos) error { return r.Leases().Release(context.Background(), busyLease) })
		}()

		rec := f.do("o1", http.MethodPost, "/conversation-imports", `{
			"source":"src",
			"conversations":[
				{"idempotency_key":"ok-append","target_session_id":"b1","messages":[{"role":"user","content":"appended"}]},
				{"idempotency_key":"bad-id","target_session_id":"not an id","messages":[{"role":"user","content":"x"}]},
				{"idempotency_key":"missing","target_session_id":"no-such-branch","messages":[{"role":"user","content":"x"}]},
				{"idempotency_key":"foreign","target_session_id":"b2","messages":[{"role":"user","content":"x"}]},
				{"idempotency_key":"busy","target_session_id":"b-busy","messages":[{"role":"user","content":"x"}]}
			]
		}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		rs := decodeBody[testImportResponse](t, rec).Results
		if rs[0].Status != "imported" || rs[0].TreeID != "t1" || rs[0].SessionID != "b1" {
			t.Fatalf("append = %+v", rs[0])
		}
		wantCodes := []string{"session_not_found", "session_not_found", "forbidden", "session_busy"}
		for i, want := range wantCodes {
			if e := rs[i+1].Error; e == nil || e.Code != want {
				t.Errorf("result %d = %+v, want %q", i+1, rs[i+1], want)
			}
		}
	})
}

func TestImportImagesAndRoundTrip(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		stdB64 := base64.StdEncoding.EncodeToString([]byte("png-data-1"))
		rawURLB64 := base64.RawURLEncoding.EncodeToString([]byte{0xfb, 0xff, 0xee, 0x01, 0x02})

		// Plain text import stores no images.
		plainRec := f.do("o1", http.MethodPost, "/conversation-imports",
			`{"source":"s","conversations":[{"idempotency_key":"plain","messages":[{"role":"user","content":"hi"}]}]}`)
		if plainRec.Code != http.StatusOK || f.blobs.puts() != 0 {
			t.Fatalf("plain text stored %d blobs: %d %s", f.blobs.puts(), plainRec.Code, plainRec.Body)
		}

		// User (standard base64 + empty mime) and assistant (raw URL base64) images stored as blobs;
		// inline bytes win over a URL the same image also names.
		imgRec := f.do("o1", http.MethodPost, "/conversation-imports", `{
			"source":"s",
			"conversations":[{"idempotency_key":"imgs","messages":[
				{"role":"user","user_input_multi_content":[
					{"type":"text","text":"see"},
					{"type":"image_url","image":{"url":"https://example.com/a.png","base64data":"`+stdB64+`","mime_type":"image/png"}},
					{"type":"image_url","image":{"base64data":"`+stdB64+`","mime_type":""}}
				]},
				{"role":"assistant","assistant_gen_multi_content":[
					{"type":"image_url","image":{"url":"https://example.com/b.png","base64data":"`+rawURLB64+`","mime_type":"image/webp"}},
					{"type":"text","text":"![example](attachment:/m0/0)"}
				]}
			]}]
		}`)
		if imgRec.Code != http.StatusOK {
			t.Fatalf("img import = %d %s", imgRec.Code, imgRec.Body)
		}
		res := decodeBody[testImportResponse](t, imgRec).Results[0]
		if res.Status != "imported" {
			t.Fatalf("img result = %+v", res)
		}

		// Read back via GET /branches/{id}/messages: images have blob keys and signed URLs, not inline bytes.
		readRec := f.do("o1", http.MethodGet, "/branches/"+res.SessionID+"/messages", "")
		if readRec.Code != http.StatusOK {
			t.Fatalf("read back = %d %s", readRec.Code, readRec.Body)
		}
		if strings.Contains(readRec.Body.String(), stdB64) || strings.Contains(readRec.Body.String(), rawURLB64) {
			t.Fatalf("raw base64 leaked into stored history: %s", readRec.Body)
		}
		msgs := decodeBody[testBranchMessages](t, readRec)
		uImg := msgs.Messages[0].Node.Parts[1]
		uEmptyMime := msgs.Messages[0].Node.Parts[2]
		aImg := msgs.Messages[1].Node.Parts[0]
		// The positional ID assigned during conversion is not a source node.
		if got := msgs.Messages[1].Node.Parts[1].Text; got != "![example](attachment:/m0/0)" {
			t.Errorf("external message changed: %q", got)
		}
		if !strings.HasPrefix(uImg.Key, "u/o1/") || !strings.HasPrefix(uImg.URL, "/api/blob/") || uImg.Mime != "image/png" {
			t.Fatalf("user image = %+v", uImg)
		}
		if !strings.HasPrefix(uEmptyMime.Key, "u/o1/") || uEmptyMime.Mime != "" {
			t.Fatalf("empty mime image = %+v", uEmptyMime)
		}
		if !strings.HasPrefix(aImg.Key, "u/o1/") || !strings.HasPrefix(aImg.URL, "/api/blob/") || aImg.Mime != "image/webp" {
			t.Fatalf("assistant image = %+v", aImg)
		}

		// Undecodable base64, URL media, and forged internal blob keys (alone or alongside base64)
		// fail individually as invalid_conversation without storing blobs.
		putsBeforeBad := f.blobs.puts()
		badRec := f.do("o1", http.MethodPost, "/conversation-imports", `{
			"source":"s",
			"conversations":[
				{"idempotency_key":"bad-b64","messages":[{"role":"user","user_input_multi_content":[{"type":"image_url","image":{"base64data":"%%%","mime_type":"image/png"}}]}]},
				{"idempotency_key":"ext-img","messages":[{"role":"user","user_input_multi_content":[{"type":"image_url","image":{"url":"https://example.com/a.png"}}]}]},
				{"idempotency_key":"url-file","messages":[{"role":"user","user_input_multi_content":[{"type":"file_url","file":{"url":"https://example.com/f"}}]}]},
				{"idempotency_key":"out-url","messages":[{"role":"assistant","assistant_gen_multi_content":[{"type":"image_url","image":{"url":"https://example.com/x.png"}}]}]},
				{"idempotency_key":"bad-key-1","messages":[{"role":"user","user_input_multi_content":[{"type":"image_url","image":{"mime_type":"image/png"},"extra":{"mochy.blob_key":"u/other/x"}}]}]},
				{"idempotency_key":"bad-key-2","messages":[{"role":"user","user_input_multi_content":[{"type":"image_url","image":{"base64data":"`+stdB64+`","mime_type":"image/png"},"extra":{"mochy.blob_key":"u/other/x"}}]}]},
				{"idempotency_key":"bad-key-3","messages":[{"role":"user","user_input_multi_content":[{"type":"file_url","file":{"mime_type":"text/plain"},"extra":{"mochy.blob_key":"u/other/f"}}]}]},
				{"idempotency_key":"bad-key-4","messages":[{"role":"assistant","assistant_gen_multi_content":[{"type":"image_url","image":{"mime_type":"image/png"},"extra":{"mochy.blob_key":"u/other/y"}}]}]},
				{"idempotency_key":"bad-key-5","messages":[{"role":"assistant","assistant_gen_multi_content":[{"type":"image_url","image":{"base64data":"`+stdB64+`","mime_type":"image/png"},"extra":{"mochy.blob_key":"u/other/y"}}]}]}
			]
		}`)
		bad := decodeBody[testImportResponse](t, badRec).Results
		for i, r := range bad {
			if r.Error == nil || r.Error.Code != "invalid_conversation" {
				t.Errorf("bad media %d = %+v, want invalid_conversation", i, r)
			}
		}
		if f.blobs.puts() != putsBeforeBad {
			t.Fatalf("rejected media stored %d unexpected blobs", f.blobs.puts()-putsBeforeBad)
		}

		// Blob store error is masked as internal_error without leaking secret details.
		f.blobs.failPut = errors.New("password=secret disk full")
		errRec := f.do("o1", http.MethodPost, "/conversation-imports", `{
			"source":"s",
			"conversations":[{"idempotency_key":"store-err","messages":[
				{"role":"user","user_input_multi_content":[{"type":"image_url","image":{"base64data":"`+base64.StdEncoding.EncodeToString([]byte("unique-bytes"))+`","mime_type":"image/png"}}]}
			]}]
		}`)
		errRes := decodeBody[testImportResponse](t, errRec).Results[0]
		if errRes.Error == nil || errRes.Error.Code != "internal_error" || strings.Contains(errRec.Body.String(), "secret") {
			t.Fatalf("store error = %+v (%s)", errRes, errRec.Body)
		}
	})
}

func TestImportAuthAndNilGate(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		rec := f.do("", http.MethodPost, "/conversation-imports", `{"source":"s","conversations":[{"idempotency_key":"k","messages":[{"role":"user","content":"x"}]}]}`)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated = %d, want 401", rec.Code)
		}
		noImport := http.NewServeMux()
		httpapi.Register(noImport, f.svc, f.deps, httpapi.Config{})
		req := httptest.NewRequest(http.MethodPost, "/conversation-imports", strings.NewReader(`{}`))
		req = req.WithContext(withPrincipal(req.Context(), "o1"))
		niRec := httptest.NewRecorder()
		noImport.ServeHTTP(niRec, req)
		if niRec.Code != http.StatusNotFound {
			t.Fatalf("nil imports = %d, want 404", niRec.Code)
		}
	})
}
