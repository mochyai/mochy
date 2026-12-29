package httpapi_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/identity/httpapi"
	"github.com/mochyai/mochy/internal/identity/httpmw"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

const issuer = "https://idp.example"

// provider authenticates "Bearer <subject>" as that subject of issuer,
// reporting the login's email.
type provider struct{}

func (provider) ID() string           { return "fake" }
func (provider) Routes() http.Handler { return nil }
func (provider) Authenticate(_ context.Context, r *http.Request) (identity.External, error) {
	sub, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || sub == "" {
		return identity.External{}, identity.ErrRejected
	}
	return identity.External{Issuer: issuer, Subject: sub,
		Profile: identity.ProfileClaims{DisplayName: "ignored", Email: sub + "@example.com", EmailVerified: true}}, nil
}

type accounts struct {
	mu   sync.Mutex
	rows map[domain.SubjectRef]domain.Account
	ver  map[domain.SubjectRef]uint64
	// racing saves lose to a concurrent write: each moves the stored
	// version on before it compares.
	racing int
	// byOwnerErr fails every read by owner, and unknownErr every read of a
	// subject without an account, as a store that is down does; signed-in
	// subjects still resolve.
	byOwnerErr, unknownErr error
}

func (a *accounts) GetBySubject(_ context.Context, ref domain.SubjectRef) (domain.Account, uint64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	acc, ok := a.rows[ref]
	if !ok {
		return domain.Account{}, 0, cmp.Or(a.unknownErr, app.ErrNotFound)
	}
	return acc, a.ver[ref], nil
}

func (a *accounts) GetByOwner(_ context.Context, owner kernel.OwnerID) (domain.Account, uint64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.byOwnerErr != nil {
		return domain.Account{}, 0, a.byOwnerErr
	}
	for ref, acc := range a.rows {
		if acc.Owner() == owner {
			return acc, a.ver[ref], nil
		}
	}
	return domain.Account{}, 0, app.ErrNotFound
}

func (a *accounts) Create(_ context.Context, acc domain.Account, _ domain.AccountRegistered) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.rows[acc.Ref()]; ok {
		return domain.ErrSubjectConflict
	}
	a.rows[acc.Ref()], a.ver[acc.Ref()] = acc, 1
	return nil
}

func (a *accounts) Save(ctx context.Context, acc domain.Account, ver uint64, ev domain.ProfileChanged) error {
	return a.SaveTimeZone(ctx, acc, ver, ev, nil)
}

func (a *accounts) SaveTimeZone(ctx context.Context, acc domain.Account, ver uint64, _ domain.ProfileChanged, hook func(context.Context, store.Tx) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.racing > 0 {
		a.racing--
		a.ver[acc.Ref()]++
	}
	if a.ver[acc.Ref()] != ver {
		return app.ErrVersionConflict
	}
	if hook != nil {
		if err := hook(ctx, nil); err != nil {
			return err
		}
	}
	a.rows[acc.Ref()], a.ver[acc.Ref()] = acc, ver+1
	return nil
}

type file struct {
	ct   string
	data []byte
}

type files struct {
	mu   sync.Mutex
	n    int
	objs map[domain.FileKey]file
}

func (f *files) Put(_ context.Context, owner kernel.OwnerID, ct string, data []byte) (domain.FileKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	k := domain.FileKey(fmt.Sprintf("%s%s-%d", domain.AvatarPrefix, owner, f.n))
	f.objs[k] = file{ct, data}
	return k, nil
}

func (f *files) Open(_ context.Context, _ kernel.OwnerID, key domain.FileKey) (io.ReadCloser, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objs[key]
	if !ok {
		return nil, "", app.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(o.data)), o.ct, nil
}

func (f *files) Delete(_ context.Context, _ kernel.OwnerID, key domain.FileKey) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objs, key)
	return nil
}

type noFeed struct{}

func (noFeed) Subscribe(context.Context, ...string) <-chan store.Hint { return make(chan store.Hint) }

type noSessions struct{}

func (noSessions) Create(context.Context, [32]byte, domain.Session) error { return nil }
func (noSessions) Get(context.Context, [32]byte) (domain.Session, error) {
	return domain.Session{}, app.ErrNotFound
}
func (noSessions) GetByIDPrefix(context.Context, [16]byte) (domain.Session, error) {
	return domain.Session{}, app.ErrNotFound
}
func (noSessions) Renew(context.Context, [32]byte, time.Time) error { return nil }
func (noSessions) Delete(context.Context, [32]byte) error           { return nil }
func (noSessions) Live(context.Context, []string, time.Time) (map[string]bool, error) {
	return map[string]bool{}, nil
}

// env serves the account routes behind the real middleware, as host does
// (prefix already stripped). "boss" is the admin.
func env(t *testing.T) (http.Handler, *accounts) {
	t.Helper()
	mw, profiles, accts := services(t)
	_, h := httpapi.New(profiles).AccountRoutes()
	return mw(h), accts
}

// services are the identity use cases on fake accounts with "boss" and
// "u2", and the real middleware in front of a handler.
func services(t *testing.T) (func(http.Handler) http.Handler, *app.Profiles, *accounts) {
	t.Helper()
	accts := &accounts{rows: map[domain.SubjectRef]domain.Account{}, ver: map[domain.SubjectRef]uint64{}}
	for _, sub := range []string{"boss", "u2"} {
		ref := domain.SubjectRef{Issuer: issuer, Subject: sub}
		acc, ev, err := domain.Register(ref, kernel.OwnerID("own-"+sub), "Name "+sub)
		if err != nil {
			t.Fatal(err)
		}
		accts.Create(context.Background(), acc, ev)
	}
	svc := app.NewService(app.Config{Accounts: accts, Sessions: noSessions{}, Feed: noFeed{}, Clock: logicalclock.New(time.Unix(0, 0)),
		Admins: []domain.SubjectRef{{Issuer: issuer, Subject: "boss"}}})
	profiles := app.NewProfiles(accts, &files{objs: map[domain.FileKey]file{}}, slog.Default())
	return httpmw.Middleware(provider{}, svc), profiles, accts
}

func do(h http.Handler, method, path, sub string, body io.Reader, ct string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, body)
	if sub != "" {
		r.Header.Set("Authorization", "Bearer "+sub)
	}
	if ct != "" {
		r.Header.Set("Content-Type", ct)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func uploadAt(t *testing.T, h http.Handler, path, sub string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	fw, err := mw.CreateFormFile("file", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(data)
	mw.Close()
	return do(h, http.MethodPost, path, sub, &b, mw.FormDataContentType())
}

func upload(t *testing.T, h http.Handler, sub string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	return uploadAt(t, h, "/user/avatar", sub, data)
}

// TestUserinfo: the old body; the name is the deployment's (not what the
// IdP says now), the email the login's, is_admin the allowlist's.
func TestUserinfo(t *testing.T) {
	h, _ := env(t)
	if w := do(h, http.MethodGet, "/auth/userinfo", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out = %d; want 401", w.Code)
	}
	for sub, admin := range map[string]bool{"boss": true, "u2": false} {
		w := do(h, http.MethodGet, "/auth/userinfo", sub, nil, "")
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", sub, w.Code, w.Body)
		}
		want := map[string]any{"sub": sub, "email": sub + "@example.com", "email_verified": true, "name": "Name " + sub,
			"preferred_username": "", "picture": "", "is_admin": admin}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: userinfo %v; want %v", sub, got, want)
		}
	}
}

var png = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

// TestAvatar: upload, read by sub and delete, on the deployment's own files;
// the read answers the stored type with nosniff. Another signed-in user reads
// it; unknown or malformed ids, and no avatar, are 404.
func TestAvatar(t *testing.T) {
	h, _ := env(t)
	if w := do(h, http.MethodGet, "/user/u2/avatar", "u2", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("no avatar yet = %d", w.Code)
	}
	if w := upload(t, h, "u2", png); w.Code != http.StatusOK || w.Body.String() != "{}\n" {
		t.Fatalf("upload = %d %s", w.Code, w.Body)
	}
	for _, reader := range []string{"u2", "boss"} {
		w := do(h, http.MethodGet, "/user/u2/avatar", reader, nil, "")
		if w.Code != http.StatusOK || w.Body.String() != string(png) || w.Header().Get("Content-Type") != "image/png" ||
			w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "private, max-age=3600" {
			t.Fatalf("%s reads u2's avatar: %d %q %v", reader, w.Code, w.Body, w.Header())
		}
	}
	for _, path := range []string{"/user/nobody/avatar", "/user/u.2/avatar"} {
		if w := do(h, http.MethodGet, path, "u2", nil, ""); w.Code != http.StatusNotFound {
			t.Fatalf("%s = %d; want 404", path, w.Code)
		}
	}
	if w := do(h, http.MethodGet, "/user/u2/avatar", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed-out read = %d; want 401", w.Code)
	}
	if w := do(h, http.MethodDelete, "/user/avatar", "u2", nil, ""); w.Code != http.StatusOK {
		t.Fatalf("delete = %d", w.Code)
	}
	if w := do(h, http.MethodGet, "/user/u2/avatar", "u2", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("after delete = %d; want 404", w.Code)
	}
}

// TestAvatarUploadRefused: a page that is not an image (sniffed, whatever
// the part says), one over 5 MB, or no file is 400 and stores nothing.
func TestAvatarUploadRefused(t *testing.T) {
	h, _ := env(t)
	for name, data := range map[string][]byte{"html": []byte("<html><script>x</script>"),
		"svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), "too large": append(append([]byte{}, png...), make([]byte, 5<<20)...)} {
		if w := upload(t, h, "u2", data); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s; want 400", name, w.Code, w.Body)
		}
	}
	if w := do(h, http.MethodPost, "/user/avatar", "u2", strings.NewReader("x"), "text/plain"); w.Code != http.StatusBadRequest {
		t.Fatalf("no multipart file = %d; want 400", w.Code)
	}
	if w := do(h, http.MethodGet, "/user/u2/avatar", "u2", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("a refused upload stored an avatar: %d", w.Code)
	}
}

// TestAccountRoutesPatterns confirms AccountRoutes exposes /auth/userinfo and /user/.
func TestAccountRoutesPatterns(t *testing.T) {
	accts := &accounts{rows: map[domain.SubjectRef]domain.Account{}, ver: map[domain.SubjectRef]uint64{}}
	profiles := app.NewProfiles(accts, &files{objs: map[domain.FileKey]file{}}, slog.Default())
	patterns, _ := httpapi.New(profiles).AccountRoutes()
	want := []string{"/auth/userinfo", "/user/"}
	if fmt.Sprint(patterns) != fmt.Sprint(want) {
		t.Fatalf("patterns = %v; want %v", patterns, want)
	}
}
