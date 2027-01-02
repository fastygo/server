// Package requestbody decodes bounded HTTP request bodies for REST and MCP.
package requestbody

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/fastygo/server/pkg/domain"
)

const (
	DefaultMaxRequestBytes  int64 = 1 << 20
	DefaultMaxSnapshotBytes int64 = 256 << 20
	PayloadTooLarge               = "payload_too_large"
)

// Limit returns the default for zero and leaves other values unchanged.
func Limit(n, def int64) int64 {
	if n == 0 {
		return def
	}
	return n
}

// Validate rejects a negative limit.
func Validate(name string, n int64) error {
	if n < 0 {
		return fmt.Errorf("%w: %s must not be negative", domain.ErrValidation, name)
	}
	return nil
}

// TooLarge reports whether err contains a request body limit error.
func TooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

type invalidError struct {
	syntax *json.SyntaxError
}

func (e *invalidError) Error() string { return domain.ErrValidation.Error() }

func (e *invalidError) Unwrap() error { return domain.ErrValidation }

func (e *invalidError) As(target any) bool {
	if s, ok := target.(**json.SyntaxError); ok && e.syntax != nil {
		*s = e.syntax
		return true
	}
	return false
}

func invalid(err error) error {
	e := &invalidError{}
	errors.As(err, &e.syntax)
	return e
}

type trackedBody struct {
	io.Reader
	read    int64
	maxErr  *http.MaxBytesError
	timeout error
}

func (t *trackedBody) Read(p []byte) (int, error) {
	n, err := t.Reader.Read(p)
	t.read += int64(n)
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		t.maxErr = maxErr
	}
	if TimedOut(err) {
		t.timeout = err
	}
	return n, err
}

// Decode reads exactly one JSON value. Trailing JSON whitespace is allowed;
// any other trailing data is rejected. Unknown struct fields keep the behavior
// of encoding/json and are ignored. If optional is true, a completely empty
// body leaves v unchanged.
func Decode(w http.ResponseWriter, r *http.Request, limit int64, v any, optional bool) error {
	return DecodeWithPolicy(w, r, limit, v, optional, Policy{})
}

// DecodeWithPolicy decodes a body using the given progress-based read deadlines.
// Zero policy values select defaults.
func DecodeWithPolicy(w http.ResponseWriter, r *http.Request, limit int64, v any, optional bool, p Policy) (result error) {
	if limit <= 0 {
		return fmt.Errorf("%w: invalid request body limit", domain.ErrValidation)
	}
	body := r.Body
	if body == nil {
		body = http.NoBody
	}
	if body == http.NoBody {
		return decode(w, body, limit, v, optional)
	}
	d, startErr := newDeadlineReader(w, r, body, limit, p)
	if startErr != nil {
		w.Header().Set("Connection", "close")
		return startErr
	}
	defer func() {
		finishErr := d.finish()
		if d.fallback && TimedOut(d.checkFallback()) {
			result = timeoutError(nil)
		}
		if result != nil && !d.eof {
			// Do not drain an unread body without a deadline while writing
			// the error response.
			w.Header().Set("Connection", "close")
		}
		if result == nil && finishErr != nil {
			w.Header().Set("Connection", "close")
			result = finishErr
		}
	}()
	return decode(w, d, limit, v, optional)
}

func decode(w http.ResponseWriter, body io.ReadCloser, limit int64, v any, optional bool) error {
	t := &trackedBody{Reader: http.MaxBytesReader(w, body, limit)}
	dec := json.NewDecoder(t)
	err := dec.Decode(v)
	if t.timeout != nil {
		return t.timeout
	}
	if t.maxErr != nil {
		return t.maxErr
	}
	if err != nil {
		if optional && err == io.EOF && t.read == 0 {
			return nil
		}
		return invalid(err)
	}
	// The first Decode may return a complete value before observing a deferred
	// read error. Reading to the end checks both trailing data and the size limit.
	var extra json.RawMessage
	err = dec.Decode(&extra)
	if t.timeout != nil {
		return t.timeout
	}
	if t.maxErr != nil {
		return t.maxErr
	}
	if err == io.EOF {
		return nil
	}
	if err == nil {
		err = errors.New("trailing data after JSON value")
	}
	return invalid(err)
}
