//go:build darwin || linux

package wire

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg"
	msgwire "github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestDisableCloudSpaceCapabilitiesRoutesToolsAndRead verifies that setting
// Options.DisableCloudSpace turns off cloud space cleanly across capabilities,
// routes (/api/cloud-space/* and /api/signed/cloud-space/*), tool
// registration, and Read of a space reference, while keeping local image
// reads via ImageStore working.
func TestDisableCloudSpaceCapabilitiesRoutesToolsAndRead(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		p := newWireProcWith(t, db, Options{DisableCloudSpace: true})

		// 1. /capabilities reports cloud_space: false (vs true when enabled).
		var caps struct {
			CloudSpace bool `json:"cloud_space"`
		}
		p.call(http.MethodGet, "/capabilities", nil, http.StatusOK, &caps)
		if caps.CloudSpace {
			t.Fatalf("capabilities.cloud_space = true with DisableCloudSpace, want false")
		}
		pOn := newWireProcWith(t, db, Options{})
		pOn.call(http.MethodGet, "/capabilities", nil, http.StatusOK, &caps)
		if !caps.CloudSpace {
			t.Fatalf("capabilities.cloud_space = false by default, want true")
		}

		// 2. Cloud space API and signed upload routes are not mounted (404).
		for _, rt := range []struct{ method, path string }{
			{http.MethodGet, "/api/cloud-space/files"},
			{http.MethodPost, "/api/cloud-space/upload-plan"},
			{http.MethodPut, "/api/signed/cloud-space/any-grant"},
		} {
			if code, isFallback := fallback(t, p, rt.method, rt.path, ""); !isFallback {
				t.Fatalf("%s %s = %d with DisableCloudSpace, want fallback 404", rt.method, rt.path, code)
			}
		}
		// Unauthenticated signed route must not hit cloudspace.Signed (would be 400);
		// falling through to /api/ Rest middleware returns 401.
		unauthReq, err := http.NewRequestWithContext(t.Context(), http.MethodPut, p.srv.URL+"/api/signed/cloud-space/any-grant", nil)
		if err != nil {
			t.Fatal(err)
		}
		unauthResp, err := testClient.Do(unauthReq)
		if err != nil {
			t.Fatal(err)
		}
		unauthResp.Body.Close()
		if unauthResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated PUT /api/signed/cloud-space/any-grant = %d, want 401 (unmounted)", unauthResp.StatusCode)
		}

		// 2b. Unmeasured attachment presign (used by the web composer) still
		// succeeds with 200 OK when DisableCloudSpace is set (no 400 fallback).
		var preResp struct {
			UploadURL string `json:"upload_url"`
			S3Key     string `json:"s3_key"`
		}
		p.call(http.MethodPost, "/api/files/presign-upload", map[string]string{
			"filename":     "pic.png",
			"content_type": "image/png",
		}, http.StatusOK, &preResp)
		if preResp.UploadURL == "" || preResp.S3Key == "" {
			t.Fatalf("presign-upload with DisableCloudSpace = %+v, want upload_url and s3_key", preResp)
		}

		// 3. GET /api/tools omits all cloud tools.
		var toolsResp struct {
			Tools []toolsapp.ToolEntry `json:"tools"`
		}
		p.call(http.MethodGet, "/api/tools", nil, http.StatusOK, &toolsResp)
		registered := map[string]bool{}
		for _, e := range toolsResp.Tools {
			registered[e.Name] = true
		}
		for _, omitted := range []string{
			toolsdomain.ToolFileInfo, toolsdomain.ToolFileDownloadLink,
			toolsdomain.ToolCloudPull, toolsdomain.ToolCloudPush, toolsdomain.ToolCloudTree,
			toolsdomain.ToolGetDownloadURL, toolsdomain.ToolGetObjectInfo, toolsdomain.ToolDeleteObject,
		} {
			if registered[omitted] {
				t.Errorf("GET /api/tools still registered cloud tool %q with DisableCloudSpace", omitted)
			}
		}
		for _, present := range []string{toolsapp.ToolReadFile, toolsdomain.ToolCopy, toolsdomain.ToolMove} {
			if !registered[present] {
				t.Errorf("GET /api/tools missing %q with DisableCloudSpace", present)
			}
		}

		// With CloudSpace enabled, FileInfo is registered while retired
		// FileDownloadLink remains omitted.
		var toolsOnResp struct {
			Tools []toolsapp.ToolEntry `json:"tools"`
		}
		pOn.call(http.MethodGet, "/api/tools", nil, http.StatusOK, &toolsOnResp)
		registeredOn := map[string]bool{}
		for _, e := range toolsOnResp.Tools {
			registeredOn[e.Name] = true
		}
		if !registeredOn[toolsdomain.ToolFileInfo] {
			t.Errorf("GET /api/tools missing %q with CloudSpace enabled", toolsdomain.ToolFileInfo)
		}
		if registeredOn[toolsdomain.ToolFileDownloadLink] {
			t.Errorf("GET /api/tools registered retired tool %q with CloudSpace enabled", toolsdomain.ToolFileDownloadLink)
		}

		// 4. Read of a space reference is refused, a retired files:// one names
		// the form to use, and Read("pic.png") succeeds via ImageStore.
		s, scope := toolStack(t, db, Options{DisableCloudSpace: true})
		w := scope.World
		target, err := w.FS().Resolve(t.Context(), "pic.png")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target.Path, tinyPNG(t), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct{ path, want string }{
			{"space:/notes/a.txt", "File Space is unavailable"},
			{"space:/", "File Space is unavailable"},
			{"files://notes/a.txt", "use space:/notes/a.txt"},
		} {
			o, err := s.Tools.Execute(t.Context(), toolrt.Invocation{
				Scope: scope, Name: toolsapp.ToolReadFile, Args: `{"file_path":"` + c.path + `"}`,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !o.IsError || len(o.Result.Parts) == 0 || !strings.Contains(o.Result.Parts[0].Text, c.want) {
				t.Fatalf("Read(%s) = %+v (isErr=%v), want %q", c.path, o.Result, o.IsError, c.want)
			}
		}
		oImg, err := s.Tools.Execute(t.Context(), toolrt.Invocation{
			Scope: scope, Name: toolsapp.ToolReadFile, Args: `{"file_path":"pic.png"}`,
		})
		if err != nil {
			t.Fatal(err)
		}
		if oImg.IsError || !slices.ContainsFunc(oImg.Result.Parts, func(pt llm.ToolOutputPart) bool {
			key, ok := msg.ToolBlobKey(pt)
			return pt.Type == llm.ToolPartTypeImage && pt.Image != nil && pt.Image.URL == nil && ok && key != ""
		}) {
			t.Fatalf("Read(pic.png) with DisableCloudSpace = %+v (isErr=%v), want stored image part", oImg.Result, oImg.IsError)
		}
	})
}

// toolStack is a stack built with opt and a tool scope of owner o1 on a
// fake World, in the agent mode with the fs group on.
func toolStack(t *testing.T, db store.DB, opt Options) (*stack, toolrt.Scope) {
	t.Helper()
	plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "wire-root")
	s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), opt, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterKinds(s.Kinds, s.Jobs, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.releaseBlob)
	fb := fake.NewBackend(t.TempDir())
	ref, err := fb.New().Ensure(t.Context(), "w", execenv.Spec{Owner: "o1", Label: "t"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := fb.New().Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	pos := tool.Pos{Path: "t", Round: 1}
	return s, toolrt.Scope{
		Owner: "o1", Run: "r1", RunExec: "x1", Branch: "b1",
		Exec: kernel.DeriveExecID("x1", pos), Pos: pos,
		Selection: tool.Selection{Mode: "agent", Groups: []string{toolsapp.GroupFS}},
		World:     w,
	}
}

// With the cloud space off, a chat attachment still uploads through the
// presigned PUT and reaches the model with the message.
func TestDisableCloudSpaceKeepsChatAttachments(t *testing.T) {
	t.Parallel()
	matrix.Run(t, Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Reply{Content: []string{"a dot"}})
		p := newWireProcWith(t, db, Options{DisableCloudSpace: true})
		p.start()
		p.configureModel(up, []string{"text", "image"})
		data := testPNG(t, 120)
		var pre struct {
			UploadURL string `json:"upload_url"`
			S3Key     string `json:"s3_key"`
		}
		p.call(http.MethodPost, "/api/files/presign-upload", map[string]any{"filename": "dot.png", "content_type": "image/png"}, http.StatusOK, &pre)
		put, err := http.NewRequestWithContext(t.Context(), http.MethodPut, p.srv.URL+pre.UploadURL, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		put.Header.Set("Content-Type", "image/png")
		p.do(put, http.StatusCreated, nil)

		var adm struct {
			Run    string `json:"run"`
			Branch string `json:"branch"`
		}
		p.call(http.MethodPost, "/api/trees", map[string]any{
			"key":   "run-img",
			"agent": map[string]any{"preset_id": p.agent},
			"message": map[string]any{
				"parts": []map[string]any{
					{"t": "text", "text": "what is it"},
					{"t": "image", "key": pre.S3Key, "mime": "image/png"},
				},
			},
		}, http.StatusAccepted, &adm)
		if end := readNativeTerminalType(t, p, adm.Branch, adm.Run, testClient); end != "RUN_FINISHED" {
			t.Fatalf("chat ended %s, want RUN_FINISHED", end)
		}
		want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
		if urls := dataURLs(t, up); len(urls) != 1 || urls[0] != want {
			t.Fatalf("upstream image URLs = %.80q, want the attachment inline", urls)
		}
	})
}

// Read of a space reference reads the owner's space by path, never an
// attachment key: the key of a stored chat image is no space path.
func TestReadSpaceReferenceReadsSpacePathsOnly(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		s, scope := toolStack(t, db, Options{})
		p, err := filesdomain.ParsePath("docs/a b#1.md")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Files.Space.Put(t.Context(), "o1", p, []byte("space body\n"), "text/markdown", nil); err != nil {
			t.Fatal(err)
		}
		key, err := s.Files.Keys.PutImage(t.Context(), "o1", "image/png", bytes.NewReader(tinyPNG(t)))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			path    string
			isError bool
			want    string
		}{
			{"space:/docs/a b%231.md", false, "1\tspace body"},
			{"space:/" + key, true, "File does not exist"},
		} {
			o, err := s.Tools.Execute(t.Context(), toolrt.Invocation{
				Scope: scope, Name: toolsapp.ToolReadFile, Args: `{"file_path":"` + c.path + `"}`,
			})
			if err != nil {
				t.Fatal(err)
			}
			if o.IsError != c.isError || len(o.Result.Parts) == 0 || !strings.Contains(o.Result.Parts[0].Text, c.want) {
				t.Fatalf("Read(%s) = %+v (isErr=%v), want %q", c.path, o.Result, o.IsError, c.want)
			}
		}
	})
}

// TestNativeChatContextStateAndHistoryInstructionsHash verifies that a live
// chat run streams the AG-UI CUSTOM context_state event and native history and
// messages endpoints expose the matching instructions_hash.
func TestNativeChatContextStateAndHistoryInstructionsHash(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Text("hello"))
		p := newWireProc(t, db)
		p.start()
		p.configure(up)

		var adm struct {
			Run    string `json:"run"`
			Branch string `json:"branch"`
		}
		p.call(http.MethodPost, "/api/trees", map[string]any{
			"key":     "run-ctx",
			"message": map[string]any{"content": "hi"},
			"agent":   map[string]any{"preset_id": p.agent},
		}, http.StatusAccepted, &adm)
		frames := readNativeEvents(t, p, adm.Branch, adm.Run, testClient)
		var gotHash string
		for _, f := range frames {
			if f.typ() == "CUSTOM" && f.ev["name"] == "mochy.context_state" {
				b, err := json.Marshal(f.ev["value"])
				if err != nil {
					t.Fatal(err)
				}
				var cs struct {
					InstructionsHash string `json:"instructions_hash"`
				}
				if err := json.Unmarshal(b, &cs); err != nil {
					t.Fatal(err)
				}
				gotHash = cs.InstructionsHash
			}
		}
		wantHash := msgwire.InstructionsHash("test")
		if gotHash != wantHash {
			t.Fatalf("SSE context_state instructions_hash = %q, want %q", gotHash, wantHash)
		}
		var nativeHist struct {
			InstructionsHash string `json:"instructions_hash"`
		}
		p.call(http.MethodGet, "/api/branches/"+adm.Branch+"/history", nil, http.StatusOK, &nativeHist)
		if nativeHist.InstructionsHash != wantHash {
			t.Fatalf("GET /api/branches/%s/history instructions_hash = %q, want %q", adm.Branch, nativeHist.InstructionsHash, wantHash)
		}
		var nativeMsgs struct {
			InstructionsHash string `json:"instructions_hash"`
		}
		p.call(http.MethodGet, "/api/branches/"+adm.Branch+"/messages", nil, http.StatusOK, &nativeMsgs)
		if nativeMsgs.InstructionsHash != wantHash {
			t.Fatalf("GET /api/branches/%s/messages instructions_hash = %q, want %q", adm.Branch, nativeMsgs.InstructionsHash, wantHash)
		}
	})
}

// TestFileSpaceConvergenceWiring verifies the assembled stack wires WithFiles,
// convhttp Space routes, RefBackfiller startup, ref-count delete protection, and
// centralized 410 attachment revocation end to end.
func TestFileSpaceConvergenceWiring(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Reply{Content: []string{"looks good"}})
		p := newWireProc(t, db)
		p.start()
		p.configureModel(up, []string{"text", "image"})

		data := testPNG(t, 64)
		sum := sha256.Sum256(data)
		var pre struct {
			UploadURL string            `json:"upload_url"`
			ObjectID  string            `json:"object_id"`
			S3Key     string            `json:"s3_key"`
			Headers   map[string]string `json:"headers"`
		}
		p.call(http.MethodPost, "/api/files/presign-upload", map[string]any{
			"filename":     "diagram.png",
			"content_type": "image/png",
			"size":         len(data),
			"sha256":       hex.EncodeToString(sum[:]),
			"idem_key":     "wire-conv-1",
		}, http.StatusOK, &pre)

		put, err := http.NewRequestWithContext(t.Context(), http.MethodPut, p.srv.URL+pre.UploadURL, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range pre.Headers {
			put.Header.Set(k, v)
		}
		if put.Header.Get("Content-Type") == "" {
			put.Header.Set("Content-Type", "image/png")
		}
		p.do(put, http.StatusCreated, nil)

		var committed struct {
			ObjectID string `json:"object_id"`
			S3Key    string `json:"s3_key"`
		}
		p.call(http.MethodPost, "/api/files/commit", map[string]string{"object_id": pre.ObjectID}, http.StatusOK, &committed)

		var adm struct {
			Run    string `json:"run"`
			Branch string `json:"branch"`
		}
		p.call(http.MethodPost, "/api/trees", map[string]any{
			"key":   "run-conv",
			"agent": map[string]any{"preset_id": p.agent},
			"message": map[string]any{
				"parts": []map[string]any{
					{"t": "text", "text": "inspect diagram"},
					{"t": "image", "key": committed.S3Key, "mime": "image/png"},
				},
			},
		}, http.StatusAccepted, &adm)
		if end := readNativeTerminalType(t, p, adm.Branch, adm.Run, testClient); end != "RUN_FINISHED" {
			t.Fatalf("chat run ended with %s, want RUN_FINISHED", end)
		}
		branch := adm.Branch

		// GET /api/branches/{id}/files lists the bound upload with its file_id & path.
		var bf struct {
			Files []struct {
				FileID  string `json:"file_id"`
				Ref     string `json:"ref"`
				Path    string `json:"path"`
				Deleted bool   `json:"deleted"`
			} `json:"files"`
		}
		p.call(http.MethodGet, "/api/branches/"+branch+"/files", nil, http.StatusOK, &bf)
		if len(bf.Files) != 1 || bf.Files[0].FileID == "" || bf.Files[0].Path == "" || bf.Files[0].Ref == "" {
			t.Fatalf("GET /api/branches/%s/files = %+v, want 1 bound upload", branch, bf.Files)
		}
		fileID, ref := bf.Files[0].FileID, bf.Files[0].Ref

		type uploadDir struct {
			Version int64  `json:"session_version"`
			Name    string `json:"name"`
			Path    string `json:"path"`
			Tree    string `json:"session_tree"`
			Title   string `json:"session_title"`
		}
		listUpload := func() uploadDir {
			t.Helper()
			var folders struct {
				Files []uploadDir `json:"files"`
			}
			p.call(http.MethodGet, "/api/cloud-space/files?path=Uploads", nil, http.StatusOK, &folders)
			if len(folders.Files) != 1 {
				t.Fatalf("upload folders = %+v", folders.Files)
			}
			return folders.Files[0]
		}
		before := listUpload()
		if before.Tree == "" || before.Title != "inspect diagram" || before.Path != "Uploads/"+before.Name+"/" || !strings.HasPrefix(bf.Files[0].Path, before.Path) {
			t.Fatalf("folder = %+v for %s", before, bf.Files[0].Path)
		}
		p.call(http.MethodPatch, "/api/branches/"+branch, map[string]string{"title": "Budget / revised"}, http.StatusNoContent, nil)
		after := listUpload()
		if before.Version == 0 || after.Version <= before.Version || after.Title != "Budget / revised" || after.Name != before.Name || after.Path != before.Path || after.Tree != before.Tree {
			t.Fatalf("rename changed folder binding or left stale title: %+v -> %+v", before, after)
		}
		var contents struct {
			Files []uploadDir `json:"files"`
		}
		p.call(http.MethodGet, "/api/cloud-space/files?path="+url.QueryEscape(strings.TrimSuffix(before.Path, "/")), nil, http.StatusOK, &contents)
		if len(contents.Files) != 1 || contents.Files[0].Path != bf.Files[0].Path {
			t.Fatalf("original path after rename: %+v", contents.Files)
		}

		// GET /api/cloud-space/entries/{id}/references returns the referencing branch.
		var refs struct {
			References []struct {
				BranchID string `json:"branch_id"`
			} `json:"references"`
		}
		p.call(http.MethodGet, "/api/cloud-space/entries/"+fileID+"/references", nil, http.StatusOK, &refs)
		if len(refs.References) != 1 || refs.References[0].BranchID != branch {
			t.Fatalf("GET references = %+v, want branch %q", refs.References, branch)
		}

		// Unforced delete is blocked with 409; forced delete with impact_token succeeds and revokes content to 410 Gone.
		var conflict struct {
			Error  string `json:"error"`
			Impact struct {
				TotalRefs   int    `json:"total_refs"`
				ImpactToken string `json:"impact_token"`
			} `json:"impact"`
		}
		p.call(http.MethodDelete, "/api/cloud-space/entries/"+fileID, nil, http.StatusConflict, &conflict)
		if conflict.Error != "delete_confirmation_required" || conflict.Impact.TotalRefs < 1 || conflict.Impact.ImpactToken == "" {
			t.Fatalf("unforced delete = %+v, want delete_confirmation_required with impact_token", conflict)
		}
		p.call(http.MethodDelete, "/api/cloud-space/entries/"+fileID+"?force=true&impact_token="+url.QueryEscape(conflict.Impact.ImpactToken), nil, http.StatusNoContent, nil)

		var gone struct {
			Error string `json:"error"`
		}
		p.call(http.MethodGet, "/api/branches/"+branch+"/attachments/content?ref="+url.QueryEscape(ref), nil, http.StatusGone, &gone)
		if gone.Error != "attachment_deleted" {
			t.Fatalf("revoked attachment content = %+v, want attachment_deleted", gone)
		}
	})
}

// TestFilePartAdmissionRoundTrip verifies that a native Agent-mode turn with
// both image and non-image file parts survives inbox admission, binds both
// uploads under Uploads/, and replays the file part with its file_id.
func TestFilePartAdmissionRoundTrip(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Reply{Content: []string{"received both files"}})
		p := newWireProc(t, db)
		p.start()
		p.configureModel(up, []string{"text", "image"})
		var ag struct {
			ID string `json:"id"`
		}
		p.call(http.MethodPost, "/api/agents", map[string]any{
			"id": "file-agent",
			"spec": map[string]any{
				"name":         "file-agent",
				"instructions": "test",
				"model":        p.model.ID,
				"mode":         "agent",
				"tool_groups":  []string{},
				"skills":       []string{},
			},
		}, http.StatusCreated, &ag)

		upload := func(name, mime, idem string, data []byte) string {
			t.Helper()
			sum := sha256.Sum256(data)
			var pre struct {
				UploadURL string            `json:"upload_url"`
				ObjectID  string            `json:"object_id"`
				Headers   map[string]string `json:"headers"`
			}
			p.call(http.MethodPost, "/api/files/presign-upload", map[string]any{
				"filename":     name,
				"content_type": mime,
				"size":         len(data),
				"sha256":       hex.EncodeToString(sum[:]),
				"idem_key":     idem,
			}, http.StatusOK, &pre)

			put, err := http.NewRequestWithContext(t.Context(), http.MethodPut, p.srv.URL+pre.UploadURL, bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			for k, v := range pre.Headers {
				put.Header.Set(k, v)
			}
			if put.Header.Get("Content-Type") == "" {
				put.Header.Set("Content-Type", mime)
			}
			p.do(put, http.StatusCreated, nil)

			var committed struct {
				S3Key string `json:"s3_key"`
			}
			p.call(http.MethodPost, "/api/files/commit", map[string]string{"object_id": pre.ObjectID}, http.StatusOK, &committed)
			return committed.S3Key
		}

		imgKey := upload("diagram.png", "image/png", "file-turn-img-1", testPNG(t, 64))
		mdData := []byte("# Quarterly Draft\n\nSummary metrics.\n")
		mdKey := upload("notes.md", "text/markdown", "file-turn-md-1", mdData)

		var adm struct {
			Run    string `json:"run"`
			Branch string `json:"branch"`
		}
		p.call(http.MethodPost, "/api/trees", map[string]any{
			"key": "file-turn-roundtrip",
			"agent": map[string]any{
				"preset_id": ag.ID,
			},
			"message": map[string]any{
				"parts": []map[string]any{
					{"t": "text", "text": "review both attachments"},
					{"t": "image", "key": imgKey, "mime": "image/png"},
					{"t": "file", "key": mdKey, "name": "notes.md", "mime": "text/markdown", "size": len(mdData)},
				},
			},
		}, http.StatusAccepted, &adm)
		if end := readNativeTerminalType(t, p, adm.Branch, adm.Run, testClient); end != "RUN_FINISHED" {
			t.Fatalf("run %s ended with %s, want RUN_FINISHED", adm.Run, end)
		}

		var bf struct {
			Files []struct {
				FileID string `json:"file_id"`
				Path   string `json:"path"`
				Name   string `json:"name"`
			} `json:"files"`
		}
		p.call(http.MethodGet, "/api/branches/"+adm.Branch+"/files", nil, http.StatusOK, &bf)
		if len(bf.Files) != 2 {
			t.Fatalf("GET /api/branches/%s/files = %+v, want 2 bound uploads", adm.Branch, bf.Files)
		}
		var mdFileID string
		for _, f := range bf.Files {
			if f.FileID == "" || !strings.HasPrefix(f.Path, "Uploads/") {
				t.Fatalf("unexpected bound upload entry: %+v", f)
			}
			if f.Name == "notes.md" || strings.HasSuffix(f.Path, "notes.md") {
				mdFileID = f.FileID
			}
		}
		if mdFileID == "" {
			t.Fatalf("bound uploads missing notes.md: %+v", bf.Files)
		}

		var msgs struct {
			Messages []struct {
				Node struct {
					Role  string `json:"role"`
					Parts []struct {
						Type   string `json:"t"`
						FileID string `json:"file_id"`
						Name   string `json:"name"`
					} `json:"parts"`
				} `json:"node"`
			} `json:"messages"`
		}
		p.call(http.MethodGet, "/api/branches/"+adm.Branch+"/messages", nil, http.StatusOK, &msgs)
		foundFilePart := false
		for _, m := range msgs.Messages {
			if m.Node.Role != "user" {
				continue
			}
			for _, pt := range m.Node.Parts {
				if pt.Type == "file" && pt.FileID == mdFileID && pt.Name == "notes.md" {
					foundFilePart = true
				}
			}
		}
		if !foundFilePart {
			t.Fatalf("GET /api/branches/%s/messages missing persisted file part (want file_id=%q): %+v", adm.Branch, mdFileID, msgs.Messages)
		}
	})
}

// testPNG encodes an n-by-n PNG image.
func testPNG(t *testing.T, n int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	for y := range n {
		for x := range n {
			img.SetRGBA(x, y, color.RGBA{R: byte(x), G: byte(y), B: 0x80, A: 0xff})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// dataURLs extracts image_url.url values from fakeoai chat completion requests.
func dataURLs(t *testing.T, up *fakeoai.Server) []string {
	t.Helper()
	var out []string
	for _, r := range up.ChatRequests() {
		var body struct {
			Messages []struct {
				Content any `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Fatal(err)
		}
		for _, m := range body.Messages {
			parts, _ := m.Content.([]any)
			for _, p := range parts {
				pm, _ := p.(map[string]any)
				if pm["type"] != "image_url" {
					continue
				}
				iu, _ := pm["image_url"].(map[string]any)
				if u, ok := iu["url"].(string); ok {
					out = append(out, u)
				}
			}
		}
	}
	return out
}

// fallback reports whether method path returned the host's JSON 404 fallback.
func fallback(t *testing.T, p *wireProc, method, path, body string) (int, bool) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, p.srv.URL+path, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return resp.StatusCode, false
	}
	return resp.StatusCode, resp.StatusCode == http.StatusNotFound && out.Error == "NOT_FOUND" && out.Message != ""
}
