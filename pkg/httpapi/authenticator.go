package httpapi

import (
	"context"
	"errors"
	"net/http"
	"reflect"

	"github.com/fastygo/server/internal/requesterr"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
)

// Authenticator derives the caller from an HTTP request.
// Return domain.ErrUnauthenticated when no credentials are present,
// domain.ErrInvalidCredentials when credentials are invalid, and
// domain.ErrForbidden when an authenticated caller is not allowed to proceed.
// The principal may be wrapped with domain.WithTenant.
type Authenticator interface {
	Authenticate(*http.Request) (domain.Principal, error)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(*http.Request) (domain.Principal, error)

// Authenticate calls f. A nil function rejects the request.
func (f AuthenticatorFunc) Authenticate(r *http.Request) (domain.Principal, error) {
	if f == nil {
		return nil, domain.ErrUnauthenticated
	}
	return f(r)
}

// Option configures an HTTP handler.
type Option func(*Handler)

// WithAuthenticator replaces the default static-token authentication for REST and /mcp.
// There is no fallback to static tokens or offline mode. A nil authenticator rejects every protected request.
func WithAuthenticator(a Authenticator) Option {
	return func(h *Handler) {
		h.customAuth = true
		h.auth = a
		h.mcpAuth = a
		if s, ok := a.(*StaticTokenAuth); ok && s != nil {
			h.mcpAuth = s.MCP()
		}
	}
}

type authenticatedKey struct{}

type authenticatedPrincipal struct {
	handler   *Handler
	principal domain.Principal
}

func nilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	}
	return false
}

// checkAuth normalizes authenticator failures and discards their details.
func checkAuth(a Authenticator, r *http.Request) (domain.Principal, error) {
	if nilValue(a) {
		return nil, domain.ErrUnauthorized
	}
	p, err := a.Authenticate(r)
	if err != nil {
		if errors.Is(err, domain.ErrForbidden) {
			return nil, domain.ErrForbidden
		}
		if errors.Is(err, domain.ErrUnauthorized) {
			return nil, domain.ErrUnauthorized
		}
		switch requesterr.Classify(nil, err) {
		case requesterr.ClientClosed:
			return nil, context.Canceled
		case http.StatusGatewayTimeout:
			return nil, context.DeadlineExceeded
		}
		return nil, domain.ErrUnauthorized
	}
	if nilValue(p) {
		return nil, domain.ErrUnauthorized
	}
	return p, nil
}

// PrincipalFunc builds the principal function used by mcp.NewHandler.
// It returns nil when authentication fails. When used with mcp.NewHandler,
// a forbidden result is still answered with HTTP 403.
func PrincipalFunc(a Authenticator) func(r *http.Request) domain.Principal {
	return func(r *http.Request) domain.Principal {
		p, err := checkAuth(a, r)
		if err != nil {
			mcp.RecordAuthError(r, err)
			return nil
		}
		return p
	}
}

func (h *Handler) protected(pattern string, fn http.HandlerFunc) {
	h.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := r.Context().Err(); err != nil {
			h.writeErr(w, r, err)
			return
		}
		if h.customAuth {
			p, err := checkAuth(h.auth, r)
			if err != nil {
				h.writeErr(w, r, err)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), authenticatedKey{}, authenticatedPrincipal{handler: h, principal: p}))
		}
		fn(w, r)
	})
}
