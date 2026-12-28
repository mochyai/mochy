package httpapi_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/run/httpapi"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func newTestSpace(t *testing.T, s *richServer) *filesapp.Space {
	t.Helper()
	fcfg, err := filesapp.DeploymentConfig(10<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return filesapp.NewSpace(
		s.w.DB,
		filesapp.Binder{Rows: filesdata.Bind, Work: s.w.Work},
		s.blobs,
		s.w.Clock,
		fcfg,
		[]byte("test-grant-key-32-bytes-long!!!!"),
		5*time.Minute,
	)
}

func TestAttachExistingFileByFileID(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		s := newRichServer(t, db, true)
		space := newTestSpace(t, s)

		pdfPath, err := filesdomain.ParsePath("reports/q1.pdf")
		if err != nil {
			t.Fatal(err)
		}
		pdfEntry, err := space.Put(ctx, "o1", pdfPath, []byte("%PDF-1.4\nhello"), "application/pdf", nil)
		if err != nil {
			t.Fatal(err)
		}

		pngPath, err := filesdomain.ParsePath("images/chart.png")
		if err != nil {
			t.Fatal(err)
		}
		pngEntry, err := space.Put(ctx, "o1", pngPath, testPNGBytes(t, 5, 10, 15), "image/png", nil)
		if err != nil {
			t.Fatal(err)
		}

		otherPath, err := filesdomain.ParsePath("secret/other.pdf")
		if err != nil {
			t.Fatal(err)
		}
		otherEntry, err := space.Put(ctx, "o2", otherPath, []byte("%PDF-1.4\nsecret"), "application/pdf", nil)
		if err != nil {
			t.Fatal(err)
		}

		// 1. Agent mode: attach File Space PDF by file_id without key.
		pdfBody := fmt.Sprintf(`{"key":"fid-pdf","agent":{"preset_id":"agent_custom"},"message":{"parts":[{"t":"text","text":"summarize"},{"t":"file","file_id":%q}]}}`, pdfEntry.FileID)
		res := s.do(t, "POST", "/trees", "o1", pdfBody)
		if res.Code != http.StatusAccepted {
			t.Fatalf("attach pdf by file_id = %d %v", res.Code, res.Body)
		}
		parts := userParts(t, s, kernel.BranchID(res.Body["branch"].(string)))
		if len(parts) != 2 {
			t.Fatalf("stored parts = %#v, want 2 parts", parts)
		}
		fpart, ok := parts[1].(wire.File)
		if !ok || fpart.FileID != string(pdfEntry.FileID) || fpart.Key == "" || fpart.Name != "q1.pdf" || fpart.Mime != "application/pdf" || fpart.Size != int64(len("%PDF-1.4\nhello")) {
			t.Fatalf("stored file part = %#v, want resolved File Space entry", parts[1])
		}

		// Idempotency replay with same key & same file_id succeeds; different file_id conflicts.
		replay := s.do(t, "POST", "/trees", "o1", pdfBody)
		if replay.Code != http.StatusAccepted || replay.Body["replayed"] != true || replay.Body["branch"] != res.Body["branch"] {
			t.Fatalf("replay pdf file_id = %d %v", replay.Code, replay.Body)
		}
		conflictBody := fmt.Sprintf(`{"key":"fid-pdf","agent":{"preset_id":"agent_custom"},"message":{"parts":[{"t":"text","text":"summarize"},{"t":"file","file_id":%q}]}}`, pngEntry.FileID)
		if conflict := s.do(t, "POST", "/trees", "o1", conflictBody); conflict.Code != http.StatusConflict {
			t.Fatalf("different file_id under same key = %d %v, want 409", conflict.Code, conflict.Body)
		}

		// 2. Agent mode: attach File Space PNG as image by file_id.
		imgBody := fmt.Sprintf(`{"key":"fid-img-agent","agent":{"preset_id":"agent_custom"},"message":{"parts":[{"t":"image","file_id":%q}]}}`, pngEntry.FileID)
		imgRes := s.do(t, "POST", "/trees", "o1", imgBody)
		if imgRes.Code != http.StatusAccepted {
			t.Fatalf("attach png by file_id = %d %v", imgRes.Code, imgRes.Body)
		}
		imgParts := userParts(t, s, kernel.BranchID(imgRes.Body["branch"].(string)))
		img, ok := imgParts[0].(wire.Image)
		if !ok || img.FileID != string(pngEntry.FileID) || img.Key == "" || img.Mime != "image/png" || img.Size == 0 {
			t.Fatalf("stored image part = %#v, want resolved File Space PNG", imgParts[0])
		}

		// 3. Reject non-image File Space entry sent as t:"image".
		badImgBody := fmt.Sprintf(`{"key":"fid-bad-img","agent":{"preset_id":"agent_custom"},"message":{"parts":[{"t":"image","file_id":%q}]}}`, pdfEntry.FileID)
		if r := s.do(t, "POST", "/trees", "o1", badImgBody); r.Code != http.StatusBadRequest {
			t.Fatalf("pdf as image file_id = %d %v, want 400", r.Code, r.Body)
		}

		// 4. Reject another owner's file_id.
		crossOwnerBody := fmt.Sprintf(`{"key":"fid-other","agent":{"preset_id":"agent_custom"},"message":{"parts":[{"t":"file","file_id":%q}]}}`, otherEntry.FileID)
		if r := s.do(t, "POST", "/trees", "o1", crossOwnerBody); r.Code != http.StatusBadRequest && r.Code != http.StatusForbidden {
			t.Fatalf("other owner file_id = %d %v, want 400/403", r.Code, r.Body)
		}

		// 5. Chat mode: PNG by file_id succeeds, while t:"file" by file_id is rejected.
		s.cfg.mode = agentdomain.ModeChat
		chatImgBody := fmt.Sprintf(`{"key":"fid-img-chat","message":{"parts":[{"t":"image","file_id":%q}]}}`, pngEntry.FileID)
		if r := s.do(t, "POST", "/trees", "o1", chatImgBody); r.Code != http.StatusAccepted {
			t.Fatalf("chat mode png file_id = %d %v, want 202", r.Code, r.Body)
		}
		chatFileBody := fmt.Sprintf(`{"key":"fid-file-chat","message":{"parts":[{"t":"file","file_id":%q}]}}`, pdfEntry.FileID)
		if r := s.do(t, "POST", "/trees", "o1", chatFileBody); r.Code != http.StatusBadRequest {
			t.Fatalf("chat mode file by file_id = %d %v, want 400", r.Code, r.Body)
		}
		// Also verify admission rejects file parts on an existing branch when resolved mode is Chat.
		if r := s.do(t, "POST", "/branches/b1/messages", "o1", fmt.Sprintf(`{"key":"fid-file-chat-br","message":{"parts":[{"t":"file","file_id":%q}]}}`, pdfEntry.FileID)); r.Code != http.StatusBadRequest {
			t.Fatalf("chat mode branch file by file_id = %d %v, want 400", r.Code, r.Body)
		}
		s.cfg.mode = agentdomain.ModeAgent
	})
}

func TestFileIDHardeningNoGrantLeakCapAndTOCTOU(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		s := newRichServer(t, db, true)
		space := newTestSpace(t, s)
		ka := filesapp.NewKeyAccess(db, filesapp.Binder{Rows: filesdata.Bind, Work: s.w.Work})

		putSpaceFile := func(rel string, body []byte, mt string) filesdomain.EntryView {
			t.Helper()
			p, err := filesdomain.ParsePath(rel)
			if err != nil {
				t.Fatal(err)
			}
			ev, err := space.Put(ctx, "o1", p, body, mt, nil)
			if err != nil {
				t.Fatal(err)
			}
			return ev
		}
		assertUnshared := func(where string, ev filesdomain.EntryView) {
			t.Helper()
			key := filesdomain.ObjectKey("o1", ev.ObjectID)
			if _, err := ka.Do(ctx, "o1", key); !errors.Is(err, filesdomain.ErrForbiddenKey) {
				t.Fatalf("%s: UseEntry %s (%s) leaked share grant: err=%v, want ErrForbiddenKey", where, ev.FileID, key, err)
			}
		}
		assertShared := func(where string, ev filesdomain.EntryView) {
			t.Helper()
			key := filesdomain.ObjectKey("o1", ev.ObjectID)
			if got, err := ka.Do(ctx, "o1", key); err != nil || got.ID != ev.ObjectID {
				t.Fatalf("%s: expected UseEntry %s (%s) to be shared, got (%+v, %v)", where, ev.FileID, key, got, err)
			}
		}

		// 1. Rejected requests MUST NEVER leak shared grants:
		//    (a) Chat-mode rejection on existing branch (/branches/b1/messages)
		chatFile := putSpaceFile("docs/chat-reject.pdf", []byte("%PDF-1.4\nchat"), "application/pdf")
		s.cfg.mode = agentdomain.ModeChat
		if r := s.do(t, "POST", "/branches/b1/messages", "o1", fmt.Sprintf(`{"key":"leak-chat-br","message":{"parts":[{"t":"file","file_id":%q}]}}`, chatFile.FileID)); r.Code != http.StatusBadRequest {
			t.Fatalf("chat branch reject = %d %v, want 400", r.Code, r.Body)
		}
		assertUnshared("chat branch reject", chatFile)

		//    (b) Chat-mode rejection on SendNow onto an active Chat run
		chatRun := s.do(t, "POST", "/trees", "o1", `{"key":"chat-active","message":{"content":"hi"}}`)
		if chatRun.Code != http.StatusAccepted {
			t.Fatalf("start chat run = %d %v", chatRun.Code, chatRun.Body)
		}
		chatBranch := chatRun.Body["branch"].(string)
		chatSendNowFile := putSpaceFile("docs/chat-sendnow.pdf", []byte("%PDF-1.4\nsendnow"), "application/pdf")
		if r := s.do(t, "POST", "/branches/"+chatBranch+"/send-now", "o1", fmt.Sprintf(`{"key":"leak-chat-sn","message":{"parts":[{"t":"file","file_id":%q}]}}`, chatSendNowFile.FileID)); r.Code != http.StatusBadRequest {
			t.Fatalf("chat send-now reject = %d %v, want 400", r.Code, r.Body)
		}
		assertUnshared("chat send-now reject", chatSendNowFile)
		s.cfg.mode = agentdomain.ModeAgent

		//    (c) Idempotency 409 conflict on /trees
		okFile := putSpaceFile("docs/ok-idem.pdf", []byte("%PDF-1.4\nok"), "application/pdf")
		conflictFile := putSpaceFile("docs/conflict-idem.pdf", []byte("%PDF-1.4\nconflict"), "application/pdf")
		first := s.do(t, "POST", "/trees", "o1", fmt.Sprintf(`{"key":"idem-k1","agent":{"preset_id":"agent_custom"},"message":{"parts":[{"t":"file","file_id":%q}]}}`, okFile.FileID))
		if first.Code != http.StatusAccepted {
			t.Fatalf("first admit = %d %v", first.Code, first.Body)
		}
		assertShared("accepted request", okFile)
		if r := s.do(t, "POST", "/trees", "o1", fmt.Sprintf(`{"key":"idem-k1","agent":{"preset_id":"agent_custom"},"message":{"parts":[{"t":"file","file_id":%q}]}}`, conflictFile.FileID)); r.Code != http.StatusConflict {
			t.Fatalf("idempotency 409 = %d %v, want 409", r.Code, r.Body)
		}
		assertUnshared("idempotency 409 run conflict", conflictFile)

		//    (d) Idempotency 409 conflict against a queued inbox turn on a busy branch
		busyBranch := first.Body["branch"].(string)
		queuedOk := putSpaceFile("docs/queued-ok.pdf", []byte("%PDF-1.4\nqok"), "application/pdf")
		queuedConflict := putSpaceFile("docs/queued-conflict.pdf", []byte("%PDF-1.4\nqconf"), "application/pdf")
		if r := s.do(t, "POST", "/branches/"+busyBranch+"/messages", "o1", fmt.Sprintf(`{"key":"idem-q1","message":{"parts":[{"t":"file","file_id":%q}]}}`, queuedOk.FileID)); r.Code != http.StatusAccepted {
			t.Fatalf("queue first = %d %v", r.Code, r.Body)
		}
		assertShared("queued first", queuedOk)
		if r := s.do(t, "POST", "/branches/"+busyBranch+"/messages", "o1", fmt.Sprintf(`{"key":"idem-q1","message":{"parts":[{"t":"file","file_id":%q}]}}`, queuedConflict.FileID)); r.Code != http.StatusConflict {
			t.Fatalf("queued idempotency 409 = %d %v, want 409", r.Code, r.Body)
		}
		assertUnshared("idempotency 409 queued conflict", queuedConflict)

		// 2. Backend 20 non-image file cap (mixed file_id + ordinary uploads),
		//    decoupled from the 4-image cap.
		spaceFiles := make([]filesdomain.EntryView, 11)
		for i := range spaceFiles {
			spaceFiles[i] = putSpaceFile(fmt.Sprintf("cap/s-%d.txt", i), []byte("space-file"), "text/plain")
		}
		uploadedKeys := make([]string, 10)
		for i := range uploadedKeys {
			meta, err := s.files.UploadDraft(ctx, filesapp.UploadRequest{
				Actor:     filesdomain.Actor{Owner: "o1"},
				Kind:      filesapp.UploadFile,
				Filename:  fmt.Sprintf("u-%d.txt", i),
				MediaType: "text/plain",
				Data:      []byte("uploaded-file"),
			}, fmt.Sprintf("cap-up-%d", i))
			if err != nil {
				t.Fatal(err)
			}
			uploadedKeys[i] = meta.Key
		}
		spaceImages := make([]filesdomain.EntryView, 4)
		for i := range spaceImages {
			spaceImages[i] = putSpaceFile(fmt.Sprintf("cap/img-%d.png", i), testPNGBytes(t, byte(i+1), 20, 30), "image/png")
		}

		// 21 non-image files (11 file_id + 10 ordinary keys) -> 400 and ZERO grants leaked.
		var parts21 []map[string]any
		for _, ev := range spaceFiles {
			parts21 = append(parts21, map[string]any{"t": "file", "file_id": string(ev.FileID)})
		}
		for i, k := range uploadedKeys {
			parts21 = append(parts21, map[string]any{"t": "file", "key": k, "name": fmt.Sprintf("u-%d.txt", i), "mime": "text/plain"})
		}
		body21, _ := json.Marshal(map[string]any{
			"key":     "cap-21-files",
			"agent":   map[string]any{"preset_id": "agent_custom"},
			"message": map[string]any{"parts": parts21},
		})
		if r := s.do(t, "POST", "/trees", "o1", string(body21)); r.Code != http.StatusBadRequest {
			t.Fatalf("21 non-image files = %d %v, want 400", r.Code, r.Body)
		}
		for _, ev := range spaceFiles {
			assertUnshared("21-file cap reject", ev)
		}

		// 20 non-image files (10 file_id + 10 ordinary keys) + 4 images -> 202 Accepted!
		var parts20And4 []map[string]any
		for _, ev := range spaceFiles[:10] {
			parts20And4 = append(parts20And4, map[string]any{"t": "file", "file_id": string(ev.FileID)})
		}
		for i, k := range uploadedKeys {
			parts20And4 = append(parts20And4, map[string]any{"t": "file", "key": k, "name": fmt.Sprintf("u-%d.txt", i), "mime": "text/plain"})
		}
		for _, imgEv := range spaceImages {
			parts20And4 = append(parts20And4, map[string]any{"t": "image", "file_id": string(imgEv.FileID)})
		}
		body20And4, _ := json.Marshal(map[string]any{
			"key":     "cap-20-files-4-imgs",
			"agent":   map[string]any{"preset_id": "agent_custom"},
			"message": map[string]any{"parts": parts20And4},
		})
		if r := s.do(t, "POST", "/trees", "o1", string(body20And4)); r.Code != http.StatusAccepted {
			t.Fatalf("20 files + 4 images = %d %v, want 202", r.Code, r.Body)
		}
		for _, ev := range spaceFiles[:10] {
			assertShared("20-file accepted", ev)
		}
		for _, imgEv := range spaceImages {
			assertShared("4-image accepted", imgEv)
		}
		assertUnshared("21st unused file", spaceFiles[10])

		// 3. DisableCloudSpace gates file_id lookup with 400 and zero grant leaks.
		disabledFile := putSpaceFile("docs/disabled-space.pdf", []byte("%PDF-1.4\ndisabled"), "application/pdf")
		disabledMux := http.NewServeMux()
		httpapi.Register(disabledMux, httpapi.UseCases{
			Admission:         s.admission,
			SendNow:           app.NewSendNow(s.admission),
			Files:             s.files,
			DisableCloudSpace: true,
			Router:            s.server.w.Stores.Models,
			Models:            s.catalog,
			Conversation:      s.w.Stores.Conversation,
		})
		disabledHTTP := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if o := r.Header.Get("X-Owner"); o != "" {
				r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: kernel.OwnerID(o)}))
			}
			disabledMux.ServeHTTP(rw, r)
		}))
		t.Cleanup(disabledHTTP.Close)
		disabledSrv := &server{Server: disabledHTTP, w: s.w}
		if r := disabledSrv.do(t, "POST", "/trees", "o1", fmt.Sprintf(`{"key":"disabled-fid","agent":{"preset_id":"agent_custom"},"message":{"parts":[{"t":"file","file_id":%q}]}}`, disabledFile.FileID)); r.Code != http.StatusBadRequest {
			t.Fatalf("DisableCloudSpace file_id = %d %v, want 400", r.Code, r.Body)
		}
		assertUnshared("DisableCloudSpace reject", disabledFile)

		// 4. Phase 1 -> Phase 3 TOCTOU mismatch: entry is replaced between
		//    LookupFileID and Admission/SendNow -> returns filesdomain.ErrVersionConflict,
		//    commits nothing, and leaks grants on neither old nor new ObjectID.
		toctouV1 := putSpaceFile("docs/race.pdf", []byte("%PDF-1.4\nv1"), "application/pdf")
		_, v1Key, err := s.files.LookupFileID(ctx, "o1", toctouV1.FileID)
		if err != nil {
			t.Fatal(err)
		}
		toctouV2 := putSpaceFile("docs/race.pdf", []byte("%PDF-1.4\nv2"), "application/pdf")
		if toctouV2.FileID != toctouV1.FileID || toctouV2.ObjectID == toctouV1.ObjectID {
			t.Fatalf("expected overwrite to keep file_id and replace object_id")
		}
		staleSent, err := msg.UserInput(wire.Parts{wire.File{FileID: string(toctouV1.FileID)}})
		if err != nil {
			t.Fatal(err)
		}
		staleStored, err := msg.UserInput(wire.Parts{wire.File{Key: v1Key, FileID: string(toctouV1.FileID), Name: "race.pdf", Mime: "application/pdf", Size: toctouV1.Size}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.admission.AdmitRun(ctx, kernel.Principal{Owner: "o1"}, app.AdmitRunInput{
			Target:       domain.NewTree(),
			Key:          "toctou-race",
			Message:      staleStored,
			Sent:         staleSent,
			Agent:        &app.AgentSelection{PresetID: "agent_custom"},
			ShareTargets: []filesapp.FileShareTarget{{FileID: toctouV1.FileID, ObjectID: toctouV1.ObjectID}},
		})
		if !errors.Is(err, filesdomain.ErrVersionConflict) {
			t.Fatalf("TOCTOU AdmitRun err = %v, want filesdomain.ErrVersionConflict", err)
		}
		assertUnshared("TOCTOU old object", toctouV1)
		assertUnshared("TOCTOU new object", toctouV2)
		if r, rerr := s.w.runs.ByAdmitKey(ctx, "o1", "toctou-race"); rerr != nil || r != nil {
			t.Fatalf("TOCTOU failed admission must not commit run: r=%+v err=%v", r, rerr)
		}

		// Also verify TOCTOU mismatch on SendNow onto a busy branch rolls back cleanly.
		sendNow := app.NewSendNow(s.admission)
		_, err = sendNow.Do(ctx, kernel.Principal{Owner: "o1"}, app.SendInput{
			Branch:       kernel.BranchID(busyBranch),
			Key:          "toctou-sendnow",
			Message:      staleStored,
			Sent:         staleSent,
			ShareTargets: []filesapp.FileShareTarget{{FileID: toctouV1.FileID, ObjectID: toctouV1.ObjectID}},
		})
		if !errors.Is(err, filesdomain.ErrVersionConflict) {
			t.Fatalf("TOCTOU SendNow err = %v, want filesdomain.ErrVersionConflict", err)
		}
		assertUnshared("TOCTOU SendNow old object", toctouV1)
		assertUnshared("TOCTOU SendNow new object", toctouV2)
	})
}
