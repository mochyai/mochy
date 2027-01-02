package httpapi_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/conversation/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
)

type testResolved struct {
	Kind      string `json:"kind"`
	Key       string `json:"key"`
	FileID    string `json:"file_id"`
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	SpacePath string `json:"space_path"`
	URL       string `json:"url"`
	Data      string `json:"data"`
	SourceRef string `json:"source_ref"`
	OriginKey string `json:"origin_key"`
	ExpiresIn *int   `json:"expires_in"`
	Deleted   bool   `json:"deleted"`
}

type testResolvedRow struct {
	BranchID string `json:"branch_id"`
	Node     struct {
		ID   string `json:"id"`
		View struct {
			Resolved map[string]testResolved `json:"resolved_attachments"`
		} `json:"view"`
	} `json:"node"`
}

type testResolveResponse struct {
	Resolved map[string]testResolved `json:"resolved"`
}

// ancestry is a tree of o1 whose branches b-x and b-y fork side by side
// from u4, beside a tree of o2:
//
//	b-root: u1 [image k1]; a1 [file, image kA]; a2 [call]; t3 [result, copy of a1/1]; u4 [inline-only image]
//	b-x:    ux [image kx]; ax "attachment:/ux/0"
//	b-y:    uy "attachment:/u1/0"; ay (every reference below); z9 [image kz], after ay
//	o2:     f1 [image kf]
type ancestry struct {
	*convFixture
	k1, kA, kCopy, kx string
}

// ayText references what ay reaches (u1/0, a1/1, t3/0) and what it does
// not: a file, an inline-only image, a sibling's node, another owner's,
// a node after it and one that does not exist.
const ayText = "look ![a](attachment:/u1/0) and attachment:/a1/1, the copy (attachment:/t3/0); " +
	"not attachment:/a1/0 attachment:/u4/0 attachment:/ux/0 attachment:/f1/0 attachment:/z9/0 attachment:/nope/0"

func newAncestry(t *testing.T, db store.DB, publicURLs bool) ancestry {
	f := newConvFixture(t, db, publicURLs, 100)
	a := ancestry{convFixture: f}
	f.openTree("o1", "t-anc", "b-root")
	f.openTree("o2", "t-o2", "b-o2")
	a.k1 = f.putImage("o1", "image/png", []byte("k1-bytes"))
	a.kA = f.putImage("o1", "image/png", []byte("kA-bytes"))
	a.kCopy = f.putImage("o1", "image/jpeg", []byte("copy"))
	a.kx = f.putImage("o1", "image/webp", []byte("kx"))
	kz := f.putImage("o1", "image/png", []byte("kz"))
	kf := f.putImage("o2", "image/png", []byte("kf"))
	f.appendEntries("b-root",
		wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: a.k1, Mime: "image/png"}}},
		wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{
			wire.File{Key: "u/o1/doc", Name: "a.pdf", Mime: "application/pdf"},
			wire.Image{Key: a.kA, Mime: "image/png"},
		}},
		wire.Node{ID: "a2", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "c1", Name: "Read", Args: `{}`}}},
		wire.Node{ID: "t3", Role: wire.RoleTool, Parts: wire.Parts{
			wire.ToolResult{CallID: "c1", Name: "Read", Status: wire.ToolOK, Content: "ok"},
			wire.Image{Key: a.kCopy, Mime: "image/jpeg", SourceRef: resourceuri.AttachmentRef{Node: "a1", Index: 1}},
		}},
		wire.Node{ID: "u4", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Mime: "image/gif", Data: "R0lGOD=="}}},
	)
	f.fork("o1", "b-root", "u4", "b-x", wire.BranchUser)
	f.appendEntries("b-x",
		wire.Node{ID: "ux", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: a.kx, Mime: "image/webp"}}},
		wire.Node{ID: "ax", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "mine: attachment:/ux/0"}}},
	)
	f.fork("o1", "b-root", "u4", "b-y", wire.BranchUser)
	f.appendEntries("b-y",
		wire.Node{ID: "uy", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "attachment:/u1/0"}}},
		wire.Node{ID: "ay", Role: wire.RoleAssistant, Parts: wire.Parts{
			wire.Reasoning{Text: "attachment:/ux/0"},
			wire.Text{Text: ayText},
		}},
		wire.Node{ID: "z9", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: kz, Mime: "image/png"}}},
	)
	f.appendEntries("b-o2", wire.Node{ID: "f1", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: kf, Mime: "image/png"}}})
	return a
}

// checkAyResolved checks what ay's references resolve to: exactly the three
// on its own path, each with a fresh URL, and the copy with its original.
func (a ancestry) checkAyResolved(t *testing.T, where string, got map[string]testResolved) {
	t.Helper()
	want := []string{"attachment:/a1/1", "attachment:/t3/0", "attachment:/u1/0"}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
		t.Fatalf("%s: resolved %v, want %v", where, keys, want)
	}
	for ref, r := range got {
		if !strings.HasPrefix(r.URL, "/api/blob/") || r.Data != "" || r.ExpiresIn == nil || *r.ExpiresIn != 300 {
			t.Errorf("%s: %s = %+v, want a fresh URL good for 300s", where, ref, r)
		}
	}
	check := func(ref, key, mime, source, origin string) {
		t.Helper()
		r := got[ref]
		if r.Key != key || r.Mime != mime || r.SourceRef != source || r.OriginKey != origin {
			t.Errorf("%s: %s = %+v, want key %q mime %q source_ref %q origin_key %q", where, ref, r, key, mime, source, origin)
		}
	}
	check("attachment:/u1/0", a.k1, "image/png", "", "key:"+a.k1)
	check("attachment:/a1/1", a.kA, "image/png", "", "key:"+a.kA)
	check("attachment:/t3/0", a.kCopy, "image/jpeg", "attachment:/a1/1", "key:"+a.kA)
}

func resolvedByNode(rows []testResolvedRow) map[string]map[string]testResolved {
	out := map[string]map[string]testResolved{}
	for _, r := range rows {
		if r.Node.View.Resolved != nil {
			out[r.Node.ID] = r.Node.View.Resolved
		}
	}
	return out
}

// History resolves the references in an assistant node's text against its
// own ancestors only: the branch view along the branch's path, the tree view
// up each row's parents, so a node the branches share resolves and a
// sibling branch's, another owner's, a later one's or a missing one never
// does, nor a file or an inline-only image. A user node's references are
// not resolved.
func TestMessagesResolveAncestorAttachments(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		a := newAncestry(t, db, true)

		rec := a.do("o1", http.MethodGet, "/branches/b-y/messages", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("branch messages: %d %s", rec.Code, rec.Body)
		}
		byNode := resolvedByNode(decodeBody[struct {
			Messages []testResolvedRow `json:"messages"`
		}](t, rec).Messages)
		if len(byNode) != 1 {
			t.Fatalf("branch view resolves on %v, want ay alone", slices.Sorted(maps.Keys(byNode)))
		}
		a.checkAyResolved(t, "branch view", byNode["ay"])

		rec = a.do("o1", http.MethodGet, "/trees/t-anc/messages", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("tree messages: %d %s", rec.Code, rec.Body)
		}
		var rows []testResolvedRow
		for _, br := range decodeBody[struct {
			Branches []struct {
				Messages []testResolvedRow `json:"messages"`
			} `json:"branches"`
		}](t, rec).Branches {
			rows = append(rows, br.Messages...)
		}
		byNode = resolvedByNode(rows)
		if keys := slices.Sorted(maps.Keys(byNode)); !slices.Equal(keys, []string{"ax", "ay"}) {
			t.Fatalf("tree view resolves on %v, want ax and ay", keys)
		}
		a.checkAyResolved(t, "tree view", byNode["ay"])
		if ax := byNode["ax"]; len(ax) != 1 || ax["attachment:/ux/0"].Key != a.kx {
			t.Fatalf("tree view ax = %+v, want its own branch's ux/0", ax)
		}
	})
}

// On a store without public URLs a resolved image is inlined within the
// response's budget, which the parts shown before it share, and signed once
// the budget is spent.
func TestMessagesResolvedAttachmentsShareTheInlineBudget(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		a := newAncestry(t, db, false)
		get := func(budget int64) map[string]testResolved {
			t.Helper()
			mux := http.NewServeMux()
			httpapi.Register(mux, a.svc, a.deps, httpapi.Config{
				Files: a.keys, Registry: a.reg, Branches: allowAllBranches(), Clock: a.clock, Log: slog.New(slog.DiscardHandler), MaxInlineBytes: budget,
			})
			req := httptest.NewRequest(http.MethodGet, "/branches/b-y/messages", nil)
			req = req.WithContext(withPrincipal(req.Context(), "o1"))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			return resolvedByNode(decodeBody[struct {
				Messages []testResolvedRow `json:"messages"`
			}](t, rec).Messages)["ay"]
		}

		got := get(0)
		if r := got["attachment:/u1/0"]; r.Data != base64.StdEncoding.EncodeToString([]byte("k1-bytes")) || r.URL != "" || r.ExpiresIn != nil {
			t.Fatalf("within the budget u1/0 = %+v, want its bytes inline", r)
		}

		// The parts before ay (k1, kA, the copy: 8+8+4 bytes) spend the budget.
		got = get(20)
		for ref, r := range got {
			if r.Data != "" || !strings.HasPrefix(r.URL, "/api/blob/") || r.ExpiresIn == nil {
				t.Errorf("over the budget %s = %+v, want a signed URL", ref, r)
			}
		}
		if len(got) != 3 {
			t.Fatalf("over the budget resolved %d, want 3", len(got))
		}
	})
}

func TestAttachmentContent(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		picture := func(side int) []byte {
			t.Helper()
			var buf bytes.Buffer
			enc := png.Encoder{CompressionLevel: png.NoCompression}
			if err := enc.Encode(&buf, image.NewRGBA(image.Rect(0, 0, side, side))); err != nil {
				t.Fatal(err)
			}
			return buf.Bytes()
		}
		large, small := picture(256), picture(1)
		original := f.putImage("o1", "image/png", large)
		preview := f.putImage("o1", "image/png", small)
		foreign := f.putImage("o2", "image/png", large)
		spoof := f.putImage("o1", "image/png", []byte("<svg onload='alert(1)'/>"))
		f.openTree("o1", "tree", "root")
		f.appendEntries("root", wire.Node{ID: "orig", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: original, Mime: "image/png"}}})
		f.fork("o1", "root", "orig", "child", wire.BranchUser)
		f.appendEntries("root", wire.Node{ID: "later", Role: wire.RoleAssistant, Parts: wire.Parts{
			wire.File{Key: preview, Name: "note.png", Mime: "image/png"},
			wire.Image{Key: preview, Mime: "image/png", SourceRef: resourceuri.AttachmentRef{Node: "orig"}},
			wire.Image{Key: foreign, Mime: "image/png"},
			wire.Image{Key: spoof, Mime: "image/png"},
			wire.Image{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(small)},
			wire.File{Key: spoof, Name: "report.html", Mime: "text/html"},
			wire.File{Key: foreign, Name: "other.pdf", Mime: "application/pdf"},
		}})
		get := func(owner kernel.OwnerID, branch, ref string, want int) *httptest.ResponseRecorder {
			t.Helper()
			rec := f.do(owner, http.MethodGet, "/branches/"+branch+"/attachments/content?ref="+url.QueryEscape(ref), "")
			if rec.Code != want {
				t.Errorf("%s %s %s: got %d, want %d", owner, branch, ref, rec.Code, want)
			}
			return rec
		}
		const orig, copyRef, fileRef, htmlFileRef = "attachment:/orig/0", "attachment:/later/1", "attachment:/later/0", "attachment:/later/5"
		get("", "root", orig, 401)
		get("o2", "root", orig, 403)
		get("o1", "missing", orig, 404)
		get("o1", "a:b", orig, 404)
		for _, ref := range []string{"", original, "space:/a.png", "https://example.org/a.png", "attachment:/orig/-1"} {
			get("o1", "root", ref, 400)
		}
		for _, ref := range []string{"attachment:/later/2", "attachment:/later/3", "attachment:/later/4", "attachment:/later/6", "attachment:/orig/1"} {
			get("o1", "root", ref, 404)
		}
		get("o1", "child", copyRef, 404)
		if f.blobs.gets(original)+f.blobs.gets(preview)+f.blobs.gets(foreign) != 0 {
			t.Fatal("opened an inaccessible attachment")
		}
		f.blobs.failSign[preview] = errors.New("signing unavailable")
		for _, tc := range []struct {
			branch, ref string
			want        []byte
		}{{"root", copyRef, small}, {"child", orig, large}} {
			rec := get("o1", tc.branch, tc.ref, 200)
			h := rec.Header()
			if !bytes.Equal(rec.Body.Bytes(), tc.want) || h.Get("Content-Length") != strconv.Itoa(len(tc.want)) ||
				h.Get("Content-Type") != "image/png" || h.Get("Content-Disposition") != "inline" ||
				h.Get("Cache-Control") != "private, no-store" || h.Get("X-Content-Type-Options") != "nosniff" ||
				h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
				t.Errorf("%s: headers %v, %d bytes, want %d original bytes", tc.ref, h, rec.Body.Len(), len(tc.want))
			}
		}
		// Non-image wire.File attachments stream as Content-Disposition: attachment
		// with active types coerced to application/octet-stream and sandbox CSP.
		fileRec := get("o1", "root", fileRef, 200)
		if fh := fileRec.Header(); !bytes.Equal(fileRec.Body.Bytes(), small) ||
			fh.Get("Content-Type") != "image/png" ||
			!strings.HasPrefix(fh.Get("Content-Disposition"), "attachment;") ||
			fh.Get("X-Content-Type-Options") != "nosniff" ||
			fh.Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
			t.Errorf("%s: unexpected file attachment response headers=%v len=%d", fileRef, fh, fileRec.Body.Len())
		}
		htmlRec := get("o1", "root", htmlFileRef, 200)
		if hh := htmlRec.Header(); hh.Get("Content-Type") != "application/octet-stream" ||
			!strings.HasPrefix(hh.Get("Content-Disposition"), "attachment;") ||
			hh.Get("X-Content-Type-Options") != "nosniff" ||
			hh.Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
			t.Errorf("%s: expected coerced octet-stream attachment, got headers=%v", htmlFileRef, hh)
		}
		if f.blobs.gets(original) != 1 || f.blobs.gets(preview) != 2 {
			t.Fatal("expected exact blob reads for image + file attachments")
		}
		f.deleteBranch("o1", "child")
		get("o1", "child", orig, 404)
		f.blobs.failGet[original] = blob.ErrNotFound
		get("o1", "root", orig, 404)
		f.blobs.failGet[original] = errors.New("storage unavailable")
		get("o1", "root", orig, 500)

		// Hide the same live branch from the session list, keeping the image readable.
		hidden := actapp.NewBranchAccess(allowAllReadDB{}, actapp.NewGetSessions(func(store.Snapshot, actapp.SessionPage) ([]actapp.SessionEntry, error) {
			return nil, nil
		}))
		mux := http.NewServeMux()
		httpapi.Register(mux, f.svc, f.deps, httpapi.Config{Files: f.keys, Branches: hidden})
		f.h = mux
		get("o1", "root", copyRef, 404)
		if f.blobs.gets(preview) != 2 {
			t.Fatal("opened an image on a hidden branch")
		}
	})
}

func refsBody(refs ...string) string {
	return `{"refs":["` + strings.Join(refs, `","`) + `"]}`
}

// The resolve endpoint takes 1..64 references of the caller's live branch:
// a body it cannot read is 400, a branch that is missing, deleted or
// malformed 404, and another owner's 403.
func TestResolveAttachmentsStatus(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		a := newAncestry(t, db, true)
		a.openTree("o1", "t-del", "b-del")
		a.deleteBranch("o1", "b-del")
		many := make([]string, 65)
		for i := range many {
			many[i] = fmt.Sprintf("attachment:/u1/%d", i)
		}
		ok := refsBody("attachment:/u1/0")
		cases := []struct {
			name         string
			owner        kernel.OwnerID
			branch, body string
			status       int
		}{
			{"unauthenticated", "", "b-y", ok, http.StatusUnauthorized},
			{"ok", "o1", "b-y", ok, http.StatusOK},
			{"64 refs", "o1", "b-y", refsBody(many[:64]...), http.StatusOK},
			{"65 refs", "o1", "b-y", refsBody(many...), http.StatusBadRequest},
			{"empty refs", "o1", "b-y", `{"refs":[]}`, http.StatusBadRequest},
			{"no refs", "o1", "b-y", `{}`, http.StatusBadRequest},
			{"bad JSON", "o1", "b-y", `{"refs":`, http.StatusBadRequest},
			{"refs not strings", "o1", "b-y", `{"refs":[1]}`, http.StatusBadRequest},
			{"unknown field", "o1", "b-y", `{"refs":["attachment:/u1/0"],"x":1}`, http.StatusBadRequest},
			{"foreign branch", "o2", "b-y", ok, http.StatusForbidden},
			{"missing branch", "o1", "missing", ok, http.StatusNotFound},
			{"deleted branch", "o1", "b-del", ok, http.StatusNotFound},
			{"malformed branch", "o1", "a:b", ok, http.StatusNotFound},
		}
		for _, c := range cases {
			rec := a.do(c.owner, http.MethodPost, "/branches/"+c.branch+"/attachments/resolve", c.body)
			if rec.Code != c.status {
				t.Errorf("%s: status %d %s, want %d", c.name, rec.Code, rec.Body, c.status)
			}
		}
	})
}

// A reference that does not resolve on the branch is left out of a 200,
// whatever the reason: a sibling's node, another owner's, a missing one, a
// file, an inline-only image, or no attachment reference at all. What
// resolves is keyed by the reference written lower case, each once. The
// branch's whole path counts, so its node after ay resolves here; a
// sibling's node resolves on its own branch only.
func TestResolveAttachmentsLeavesOutWhatDoesNotResolve(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		a := newAncestry(t, db, true)
		raw := []string{"ATTACHMENT:/u1/0", "not a reference", "space:/a.png", "attachment:/a1/1", ""}
		for _, r := range resourceuri.FindAttachments(ayText) {
			if r.Node != "z9" {
				raw = append(raw, r.Format())
			}
		}
		rec := a.do("o1", http.MethodPost, "/branches/b-y/attachments/resolve", refsBody(raw...))
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		gotResolved := decodeBody[testResolveResponse](t, rec).Resolved
		fileRes, hasFile := gotResolved["attachment:/a1/0"]
		if !hasFile {
			t.Fatalf("expected file attachment attachment:/a1/0 to resolve, got %+v", gotResolved)
		}
		if fileRes.Kind != "file" || fileRes.Key != "u/o1/doc" || fileRes.Name != "a.pdf" || fileRes.Mime != "application/pdf" ||
			fileRes.URL != "" || fileRes.Data != "" || fileRes.ExpiresIn != nil {
			t.Fatalf("file attachment:/a1/0 = %+v, want file metadata without image preview", fileRes)
		}
		delete(gotResolved, "attachment:/a1/0")
		a.checkAyResolved(t, "resolve", gotResolved)

		rec = a.do("o1", http.MethodPost, "/branches/b-y/attachments/resolve", refsBody("attachment:/z9/0"))
		if got := decodeBody[testResolveResponse](t, rec).Resolved; rec.Code != http.StatusOK || len(got) != 1 {
			t.Fatalf("b-y resolve of its last node = %d %s, want it resolved", rec.Code, rec.Body)
		}

		rec = a.do("o1", http.MethodPost, "/branches/b-x/attachments/resolve", refsBody("attachment:/ux/0", "attachment:/uy/0"))
		got := decodeBody[testResolveResponse](t, rec).Resolved
		if rec.Code != http.StatusOK || len(got) != 1 || got["attachment:/ux/0"].Key != a.kx {
			t.Fatalf("b-x resolve = %d %+v, want ux/0 alone", rec.Code, got)
		}

		rec = a.do("o1", http.MethodPost, "/branches/b-y/attachments/resolve", refsBody("attachment:/f1/0", "attachment:/u4/0"))
		if got := decodeBody[testResolveResponse](t, rec).Resolved; rec.Code != http.StatusOK || got == nil || len(got) != 0 {
			t.Fatalf("nothing resolves = %d %s, want 200 and an empty map", rec.Code, rec.Body)
		}
	})
}

// expires_in is what the URL handed out still has: a URL reused from the
// cache counts down, and a fresh one is signed once 80% of its life is gone.
func TestResolveAttachmentsExpiresIn(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		a := newAncestry(t, db, true)
		resolve := func() testResolved {
			t.Helper()
			rec := a.do("o1", http.MethodPost, "/branches/b-y/attachments/resolve", refsBody("attachment:/u1/0"))
			r, ok := decodeBody[testResolveResponse](t, rec).Resolved["attachment:/u1/0"]
			if rec.Code != http.StatusOK || !ok || r.ExpiresIn == nil {
				t.Fatalf("resolve = %d %s", rec.Code, rec.Body)
			}
			return r
		}
		first := resolve()
		if *first.ExpiresIn != 300 {
			t.Fatalf("fresh URL expires_in = %d, want 300", *first.ExpiresIn)
		}
		a.clock.AdvanceTo(baseTime.Add(2*time.Minute + 30*time.Second))
		cached := resolve()
		if cached.URL != first.URL || *cached.ExpiresIn != 150 {
			t.Fatalf("cached URL = %q expires_in %d, want %q with 150", cached.URL, *cached.ExpiresIn, first.URL)
		}
		a.clock.AdvanceTo(baseTime.Add(4*time.Minute + time.Second))
		if again := resolve(); *again.ExpiresIn != 300 {
			t.Fatalf("after 80%% of its life expires_in = %d, want a fresh 300", *again.ExpiresIn)
		}
	})
}

func TestAttachmentContentRangeAndInlinePDF(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, false, 0)
		pdfBody := []byte("%PDF-1.4\n0123456789abcdef")
		htmlBody := []byte("<html><body>hello</body></html>")
		pdfKey := f.putImage("o1", "application/pdf", pdfBody)
		htmlKey := f.putImage("o1", "text/html", htmlBody)
		f.openTree("o1", "tree-r", "root-r")
		f.appendEntries("root-r", wire.Node{ID: "n1", Role: wire.RoleUser, Parts: wire.Parts{
			wire.File{Key: pdfKey, Name: "doc.pdf", Mime: "application/pdf"},
			wire.File{Key: htmlKey, Name: "page.html", Mime: "text/html"},
		}})

		doReq := func(target, rangeHeader string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "o1"}))
			if rangeHeader != "" {
				req.Header.Set("Range", rangeHeader)
			}
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(rec, req)
			return rec
		}

		// Partial byte range returns 206 Partial Content with Content-Range.
		r206 := doReq("/branches/root-r/attachments/content?ref="+url.QueryEscape("attachment:/n1/0"), "bytes=0-8")
		if r206.Code != http.StatusPartialContent {
			t.Fatalf("range status = %d, want 206 (%s)", r206.Code, r206.Body.String())
		}
		if got, want := r206.Body.Bytes(), pdfBody[:9]; !bytes.Equal(got, want) {
			t.Fatalf("range body = %q, want %q", got, want)
		}
		wantRange := fmt.Sprintf("bytes 0-8/%d", len(pdfBody))
		if r206.Header().Get("Content-Range") != wantRange || r206.Header().Get("Accept-Ranges") != "bytes" {
			t.Fatalf("range headers = %v, want Content-Range=%q", r206.Header(), wantRange)
		}

		// Out-of-bounds range returns 416.
		r416 := doReq("/branches/root-r/attachments/content?ref="+url.QueryEscape("attachment:/n1/0"), "bytes=999-1000")
		if r416.Code != http.StatusRequestedRangeNotSatisfiable {
			t.Fatalf("unsatisfiable range status = %d, want 416", r416.Code)
		}

		// PDF defaults to attachment; ?inline=1 serves inline while preserving sandbox CSP & nosniff.
		pdfDefault := doReq("/branches/root-r/attachments/content?ref="+url.QueryEscape("attachment:/n1/0"), "")
		if !strings.HasPrefix(pdfDefault.Header().Get("Content-Disposition"), "attachment;") {
			t.Fatalf("default PDF Content-Disposition = %q, want attachment", pdfDefault.Header().Get("Content-Disposition"))
		}
		pdfInline := doReq("/branches/root-r/attachments/content?ref="+url.QueryEscape("attachment:/n1/0")+"&inline=1", "")
		if pdfInline.Code != http.StatusOK ||
			pdfInline.Header().Get("Content-Type") != "application/pdf" ||
			!strings.HasPrefix(pdfInline.Header().Get("Content-Disposition"), "inline") ||
			pdfInline.Header().Get("X-Content-Type-Options") != "nosniff" ||
			pdfInline.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
			t.Fatalf("inline PDF response = %d headers=%v", pdfInline.Code, pdfInline.Header())
		}

		// Active types ignore ?inline=1 and remain coerced attachment.
		htmlInline := doReq("/branches/root-r/attachments/content?ref="+url.QueryEscape("attachment:/n1/1")+"&inline=1", "")
		if htmlInline.Code != http.StatusOK ||
			htmlInline.Header().Get("Content-Type") != "application/octet-stream" ||
			!strings.HasPrefix(htmlInline.Header().Get("Content-Disposition"), "attachment;") {
			t.Fatalf("inline HTML response = %d headers=%v", htmlInline.Code, htmlInline.Header())
		}
	})
}

func TestAttachmentContentBoundedRangeSingleOpen(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, false, 0)
		largePDF := append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("0123456789abcdef"), 128)...) // 2057 bytes
		smallPDF := []byte("%PDF-1.4\n0123456789abcdef")                                           // 25 bytes
		largeKey := f.putImage("o1", "application/pdf", largePDF)
		smallKey := f.putImage("o1", "application/pdf", smallPDF)
		legacyKey := f.putImage("o1", "application/pdf", largePDF)
		noMimeKey := f.putImage("o1", "application/pdf", largePDF)

		f.openTree("o1", "tree-bnd", "root-bnd")
		f.appendEntries("root-bnd", wire.Node{ID: "n1", Role: wire.RoleUser, Parts: wire.Parts{
			wire.File{Key: largeKey, Name: "large.pdf", Mime: "application/pdf", Size: int64(len(largePDF))},
			wire.File{Key: smallKey, Name: "small.pdf", Mime: "application/pdf", Size: 4096}, // inflated wire.File.Size on 25B object
			wire.File{Key: legacyKey, Name: "legacy.pdf", Mime: "application/pdf"},           // legacy Size == 0
			wire.File{Key: noMimeKey, Name: "nomime.pdf", Mime: ""},                          // empty Mime needs sniff
		}})

		doReq := func(method, ref, rangeHeader string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, "/branches/root-bnd/attachments/content?ref="+url.QueryEscape(ref), nil)
			req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "o1"}))
			if rangeHeader != "" {
				req.Header.Set("Range", rangeHeader)
			}
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(rec, req)
			return rec
		}

		// 1. Declared Mime: Range bytes=0-8 opens storage ONCE with exact 9 bytes (no sniff needed).
		f.blobs.resetGets(largeKey)
		r08 := doReq(http.MethodGet, "attachment:/n1/0", "bytes=0-8")
		if r08.Code != http.StatusPartialContent || !bytes.Equal(r08.Body.Bytes(), largePDF[:9]) {
			t.Fatalf("bytes=0-8: status=%d len=%d, want 206 with 9 bytes", r08.Code, r08.Body.Len())
		}
		if gets := f.blobs.recordedGets(largeKey); len(gets) != 1 || gets[0].Offset != 0 || gets[0].Length != 9 {
			t.Fatalf("bytes=0-8 recorded gets = %+v, want 1 bounded get {Offset:0 Length:9}", gets)
		}

		// 2. Declared Mime: Range bytes=0-1023 opens storage ONCE with exact 1024 bytes.
		f.blobs.resetGets(largeKey)
		r1k := doReq(http.MethodGet, "attachment:/n1/0", "bytes=0-1023")
		if r1k.Code != http.StatusPartialContent || !bytes.Equal(r1k.Body.Bytes(), largePDF[:1024]) {
			t.Fatalf("bytes=0-1023: status=%d len=%d, want 206 with 1024 bytes", r1k.Code, r1k.Body.Len())
		}
		if gets := f.blobs.recordedGets(largeKey); len(gets) != 1 || gets[0].Offset != 0 || gets[0].Length != 1024 {
			t.Fatalf("bytes=0-1023 recorded gets = %+v, want 1 bounded get {Offset:0 Length:1024}", gets)
		}

		// 3. Declared Mime: Range bytes=600-699 opens storage ONCE with exact {Offset:600, Length:100}.
		f.blobs.resetGets(largeKey)
		rMid := doReq(http.MethodGet, "attachment:/n1/0", "bytes=600-699")
		if rMid.Code != http.StatusPartialContent || !bytes.Equal(rMid.Body.Bytes(), largePDF[600:700]) {
			t.Fatalf("bytes=600-699: status=%d len=%d, want 206 with 100 bytes", rMid.Code, rMid.Body.Len())
		}
		if gets := f.blobs.recordedGets(largeKey); len(gets) != 1 || gets[0].Offset != 600 || gets[0].Length != 100 {
			t.Fatalf("bytes=600-699 recorded gets = %+v, want 1 bounded get {Offset:600 Length:100}", gets)
		}

		// 4. Declared Mime: HEAD and 416 perform 0 blob Gets.
		f.blobs.resetGets(largeKey)
		rHead := doReq(http.MethodHead, "attachment:/n1/0", "")
		if rHead.Code != http.StatusOK || rHead.Body.Len() != 0 ||
			rHead.Header().Get("Content-Length") != strconv.Itoa(len(largePDF)) {
			t.Fatalf("HEAD: status=%d len=%d CL=%q", rHead.Code, rHead.Body.Len(), rHead.Header().Get("Content-Length"))
		}
		if gets := f.blobs.recordedGets(largeKey); len(gets) != 0 {
			t.Fatalf("HEAD recorded gets = %+v, want 0", gets)
		}
		r416 := doReq(http.MethodGet, "attachment:/n1/0", "bytes=9999-10000")
		if r416.Code != http.StatusRequestedRangeNotSatisfiable {
			t.Fatalf("416: status=%d, want 416", r416.Code)
		}
		if gets := f.blobs.recordedGets(largeKey); len(gets) != 0 {
			t.Fatalf("416 recorded gets = %+v, want 0", gets)
		}

		// 5. Inflated wire.File.Size (4096 on 25B object) uses authoritative m.Size (25), returning 206 with 9 bytes (never ErrInvalidRange).
		f.blobs.resetGets(smallKey)
		rSmall := doReq(http.MethodGet, "attachment:/n1/1", "bytes=0-8")
		if rSmall.Code != http.StatusPartialContent || !bytes.Equal(rSmall.Body.Bytes(), smallPDF[:9]) ||
			rSmall.Header().Get("Content-Range") != "bytes 0-8/25" {
			t.Fatalf("inflated size bytes=0-8: status=%d len=%d cr=%q", rSmall.Code, rSmall.Body.Len(), rSmall.Header().Get("Content-Range"))
		}
		if gets := f.blobs.recordedGets(smallKey); len(gets) != 1 || gets[0].Offset != 0 || gets[0].Length != 9 {
			t.Fatalf("inflated size recorded gets = %+v, want 1 bounded get {Offset:0 Length:9}", gets)
		}

		// 6. Legacy Size==0 attachment plans exact bounded spans on bytes=0-8, bytes=600-699, HEAD, and 416 (never Length:-1).
		f.blobs.resetGets(legacyKey)
		if r := doReq(http.MethodGet, "attachment:/n1/2", "bytes=0-8"); r.Code != http.StatusPartialContent || !bytes.Equal(r.Body.Bytes(), largePDF[:9]) {
			t.Fatalf("legacy bytes=0-8 = %d len=%d", r.Code, r.Body.Len())
		}
		if r := doReq(http.MethodGet, "attachment:/n1/2", "bytes=600-699"); r.Code != http.StatusPartialContent || !bytes.Equal(r.Body.Bytes(), largePDF[600:700]) {
			t.Fatalf("legacy bytes=600-699 = %d len=%d", r.Code, r.Body.Len())
		}
		if r := doReq(http.MethodHead, "attachment:/n1/2", ""); r.Code != http.StatusOK || r.Header().Get("Content-Length") != strconv.Itoa(len(largePDF)) {
			t.Fatalf("legacy HEAD = %d CL=%q", r.Code, r.Header().Get("Content-Length"))
		}
		if r := doReq(http.MethodGet, "attachment:/n1/2", "bytes=9999-10000"); r.Code != http.StatusRequestedRangeNotSatisfiable {
			t.Fatalf("legacy 416 = %d", r.Code)
		}
		if gets := f.blobs.recordedGets(legacyKey); len(gets) != 2 ||
			gets[0].Offset != 0 || gets[0].Length != 9 ||
			gets[1].Offset != 600 || gets[1].Length != 100 {
			t.Fatalf("legacy recorded gets = %+v, want [{0 9} {600 100}]", gets)
		}

		// 7. Empty Mime needs sniff: bytes=600-699 performs bounded {0, 512} sniff + {600, 100} range (never -1).
		f.blobs.resetGets(noMimeKey)
		rNoMime := doReq(http.MethodGet, "attachment:/n1/3", "bytes=600-699")
		if rNoMime.Code != http.StatusPartialContent || !bytes.Equal(rNoMime.Body.Bytes(), largePDF[600:700]) {
			t.Fatalf("empty mime bytes=600-699: status=%d len=%d", rNoMime.Code, rNoMime.Body.Len())
		}
		if gets := f.blobs.recordedGets(noMimeKey); len(gets) != 2 ||
			gets[0].Offset != 0 || gets[0].Length != 512 ||
			gets[1].Offset != 600 || gets[1].Length != 100 {
			t.Fatalf("empty mime bytes=600-699 recorded gets = %+v, want [{0 512} {600 100}]", gets)
		}
	})
}
