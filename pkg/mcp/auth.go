package mcp

import (
	"errors"
	"net/http"
	"reflect"

	"github.com/fastygo/server/pkg/domain"
)

// Authenticator derives the caller from an HTTP request.
// Every httpapi.Authenticator implements it.
type Authenticator interface {
	Authenticate(*http.Request) (domain.Principal, error)
}

// WithAuthenticator authenticates every MCP request before reading its body.
// It replaces principalFn. A nil authenticator rejects every request.
func WithAuthenticator(a Authenticator) Option {
	return func(h *Handler) error {
		h.customAuth = true
		h.authenticator = a
		return nil
	}
}

type authErrorKey struct{}

type authErrorHolder struct {
	err error
}

// RecordAuthError reports an authentication error from a principal function to the MCP handler.
// Adapters that implement principal functions use it to preserve forbidden responses.
func RecordAuthError(r *http.Request, err error) {
	if holder, ok := r.Context().Value(authErrorKey{}).(*authErrorHolder); ok {
		holder.err = err
	}
}

func isNil(v any) bool {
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

func writeMCPAuthError(w http.ResponseWriter, id any, err error) {
	code := http.StatusUnauthorized
	e := &rpcError{Code: -32001, Message: "unauthorized"}
	if errors.Is(err, domain.ErrForbidden) {
		code = http.StatusForbidden
		e = &rpcError{Code: -32003, Message: "forbidden"}
	}
	w.WriteHeader(code)
	writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: id, Error: e})
}
