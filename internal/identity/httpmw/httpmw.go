// Package httpmw is the only authentication entry host mounts: Middleware
// for REST and StreamMiddleware for SSE and WS. Both read the credential
// the same way (identity.Authenticator); a browser's same-origin SSE and
// WS carry its session cookie like any other request. Authentication
// fails closed.
package httpmw

import (
	"context"
	"errors"
	"net/http"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/obs"
)

// retryAfter is the Retry-After seconds of an undetermined authentication.
const retryAfter = "5"

// fail answers a failed authentication: 401 for identity.ErrRejected and
// 503 with Retry-After for anything else, since an unclassified error must
// not be read as a verdict on the credential. Error text never reaches the
// client, so no credential leaks through it.
func fail(w http.ResponseWriter, err error) {
	if !errors.Is(err, identity.ErrRejected) {
		w.Header().Set("Retry-After", retryAfter)
		httpkit.WriteError(w, http.StatusServiceUnavailable, "unavailable", "authentication unavailable")
		return
	}
	httpkit.WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired token")
}

// authenticate runs the provider and Resolve; the returned ctx carries the
// Principal and the External.
func authenticate(p identity.Provider, s *app.Service, r *http.Request) (context.Context, identity.External, error) {
	ext, err := p.Authenticate(r.Context(), r)
	if err != nil {
		return nil, identity.External{}, err
	}
	pr, err := s.Resolve(r.Context(), ext)
	if err != nil {
		return nil, identity.External{}, err
	}
	ctx := obs.WithOwner(r.Context(), string(pr.Owner))
	return identity.WithExternal(identity.WithPrincipal(ctx, pr), ext), ext, nil
}

// Middleware authenticates REST requests.
func Middleware(p identity.Provider, s *app.Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, _, err := authenticate(p, s, r)
			if err != nil {
				fail(w, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// StreamMiddleware authenticates SSE and WS handshakes as Middleware does.
// The connection's ctx is cancelled when its session expires or is revoked
// (logout, or its row deleted). After registering the session watcher, a
// session-backed credential is re-verified once so a revocation in the window
// between Authenticate and WatchSession cannot be missed.
func StreamMiddleware(p identity.Provider, s *app.Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, ext, err := authenticate(p, s, r)
			if err != nil {
				fail(w, err)
				return
			}
			if ext.SessionID == "" && ext.Expires.IsZero() {
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			ctx, cancel := context.WithCancelCause(ctx)
			defer cancel(nil)
			done := s.WatchSession(ctx, ext.SessionID, ext.Expires)
			if ext.SessionID != "" {
				if _, err := p.Authenticate(r.Context(), r); err != nil {
					fail(w, err)
					return
				}
			}
			go func() {
				<-done
				cancel(identity.ErrStreamDeadline)
			}()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
