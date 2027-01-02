// Package requestbody provides bounded HTTP request body reading and JSON
// decoding with progress-based read deadlines.
package requestbody

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/fastygo/server/internal/limits"
	"github.com/fastygo/server/pkg/domain"
)

// Defaults used when the corresponding Options field is zero.
const (
	DefaultMaxBytes    int64 = 1 << 20
	DefaultIdleTimeout       = 10 * time.Second
	DefaultWindow            = 20 * time.Second
	DefaultMinBytes    int64 = 128 << 10
)

// Options controls the size and progress deadlines of a request body.
// Zero values select defaults. Limits cannot be disabled.
type Options struct {
	// MaxBytes is the maximum body size. Zero uses DefaultMaxBytes.
	MaxBytes int64
	// IdleTimeout is the maximum time without receiving body bytes.
	// Zero uses DefaultIdleTimeout.
	IdleTimeout time.Duration
	// Window is the fixed window used to check minimum throughput.
	// Zero uses DefaultWindow.
	Window time.Duration
	// MinBytes is the minimum number of bytes required in each complete window.
	// Zero uses DefaultMinBytes.
	MinBytes int64
	// AllowEmpty makes DecodeJSON accept a completely empty body and leave the
	// destination unchanged. Reader ignores this field.
	AllowEmpty bool
	// Logger receives configuration errors. Nil uses slog.Default().
	Logger *slog.Logger
}

// Validate rejects negative limits with domain.ErrValidation.
func (o Options) Validate() error {
	return errors.Join(
		limits.Validate("MaxBytes", o.MaxBytes),
		limits.Validate("IdleTimeout", int64(o.IdleTimeout)),
		limits.Validate("Window", int64(o.Window)),
		limits.Validate("MinBytes", o.MinBytes),
	)
}

func (o Options) defaults() Options {
	o.MaxBytes = limits.Limit(o.MaxBytes, DefaultMaxBytes)
	if o.IdleTimeout == 0 {
		o.IdleTimeout = DefaultIdleTimeout
	}
	if o.Window == 0 {
		o.Window = DefaultWindow
	}
	o.MinBytes = limits.Limit(o.MinBytes, DefaultMinBytes)
	return o
}

// CheckDeadlineSupport reports whether w, or a writer reached through Unwrap,
// supports read deadlines. It does not change the connection's deadline.
// The returned error wraps http.ErrNotSupported when deadlines are unavailable.
func CheckDeadlineSupport(w http.ResponseWriter) error {
	for w != nil {
		switch t := w.(type) {
		case interface{ SetReadDeadline(time.Time) error }:
			return nil
		case interface{ Unwrap() http.ResponseWriter }:
			w = t.Unwrap()
		default:
			return wrapUnsupported(http.ErrNotSupported)
		}
	}
	return wrapUnsupported(http.ErrNotSupported)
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

type bodyReader struct {
	io.Reader
	w        http.ResponseWriter
	deadline *deadlineReader
	read     int64
	maxErr   *http.MaxBytesError
	timeout  error
	closed   bool
	closeErr error
}

func (t *bodyReader) Read(p []byte) (int, error) {
	if t.closed {
		return 0, http.ErrBodyReadAfterClose
	}
	n, err := t.Reader.Read(p)
	t.read += int64(n)
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		t.maxErr = maxErr
	}
	if timedOut(err) {
		t.timeout = err
	}
	return n, err
}

// Close ends deadline enforcement without closing or draining the underlying
// request body, which remains the responsibility of the HTTP server.
func (t *bodyReader) Close() error {
	if t.closed {
		return t.closeErr
	}
	t.closed = true
	if t.deadline == nil {
		return nil
	}
	t.closeErr = t.deadline.finish()
	if !t.deadline.eof || t.closeErr != nil {
		// Do not drain an unread body without a deadline while writing a response.
		t.w.Header().Set("Connection", "close")
	}
	return t.closeErr
}

func newReader(w http.ResponseWriter, r *http.Request, opts Options) (*bodyReader, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	opts = opts.defaults()
	body := r.Body
	if body == nil {
		body = http.NoBody
	}
	var d *deadlineReader
	if body != http.NoBody {
		var err error
		d, err = newDeadlineReader(w, r, body, opts)
		if err != nil {
			w.Header().Set("Connection", "close")
			return nil, err
		}
		body = d
	}
	return &bodyReader{Reader: http.MaxBytesReader(w, body, opts.MaxBytes), w: w, deadline: d}, nil
}

// Reader returns a reader for the request body that enforces the byte limit and
// progress deadlines. Use it for streaming uploads, or assign it to r.Body before
// calling r.ParseMultipartForm. The caller must close it when finished.
// Pass returned errors to httpapi.WriteError or httpapi.ClassifyError.
func Reader(w http.ResponseWriter, r *http.Request, opts Options) (io.ReadCloser, error) {
	body, err := newReader(w, r, opts)
	if err != nil {
		return nil, err
	}
	return body, nil
}

// DecodeJSON reads exactly one JSON value. Trailing JSON whitespace is allowed;
// any other trailing data is rejected. Unknown struct fields keep the behavior
// of encoding/json and are ignored.
// Pass returned errors to httpapi.WriteError or httpapi.ClassifyError.
func DecodeJSON(w http.ResponseWriter, r *http.Request, opts Options, v any) (result error) {
	t, err := newReader(w, r, opts)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := t.Close()
		if result == nil && closeErr != nil {
			result = closeErr
		}
	}()
	return decode(t, v, opts.AllowEmpty)
}

func decode(t *bodyReader, v any, optional bool) error {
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
