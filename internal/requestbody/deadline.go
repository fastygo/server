package requestbody

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/fastygo/server/internal/requesterr"
)

const (
	DefaultIdleTimeout       = 10 * time.Second
	DefaultWindow            = 20 * time.Second
	DefaultMinBytes    int64 = 128 << 10

	DefaultImportIdleTimeout       = 30 * time.Second
	DefaultImportWindow            = 40 * time.Second
	DefaultImportMinBytes    int64 = 256 << 10

	BodyTimeout = requesterr.RequestBodyTimeout
)

// Policy controls progress-based deadlines while reading a request body.
type Policy struct {
	IdleTimeout time.Duration
	Window      time.Duration
	MinBytes    int64
	Import      bool
	Logger      *slog.Logger
}

func (p Policy) defaults() Policy {
	idle, window, minBytes := DefaultIdleTimeout, DefaultWindow, DefaultMinBytes
	if p.Import {
		idle, window, minBytes = DefaultImportIdleTimeout, DefaultImportWindow, DefaultImportMinBytes
	}
	if p.IdleTimeout == 0 {
		p.IdleTimeout = idle
	}
	if p.Window == 0 {
		p.Window = window
	}
	if p.MinBytes == 0 {
		p.MinBytes = minBytes
	}
	return p
}

func wrapUnsupported(err error) error {
	if errors.Is(err, http.ErrNotSupported) {
		return fmt.Errorf("%w: %w", requesterr.ErrBodyDeadlineUnsupported, http.ErrNotSupported)
	}
	return fmt.Errorf("set request body read deadline: %w", err)
}

func Unsupported(err error) bool {
	return errors.Is(err, requesterr.ErrBodyDeadlineUnsupported)
}

const BodyDeadlineUnsupported = requesterr.BodyDeadlineUnsupported

func logUnsupported(r *http.Request, p Policy, err error) {
	logger := p.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.ErrorContext(r.Context(), "fastygo: ResponseWriter does not support request body read deadlines; add Unwrap to ResponseWriter wrappers", "error", err)
}

func TimedOut(err error) bool { return errors.Is(err, requesterr.ErrRequestBodyTimeout) }

func timeoutError(cause error) error {
	if cause == nil {
		return requesterr.ErrRequestBodyTimeout
	}
	return &bodyTimeout{cause: cause}
}

type bodyTimeout struct{ cause error }

func (e *bodyTimeout) Error() string   { return requesterr.ErrRequestBodyTimeout.Error() }
func (e *bodyTimeout) Unwrap() []error { return []error{requesterr.ErrRequestBodyTimeout, e.cause} }

func isTimeout(err error) bool {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

type deadlineReader struct {
	io.ReadCloser
	rc        *http.ResponseController
	p         Policy
	r         *http.Request
	idleEnd   time.Time
	windowEnd time.Time
	count     int64
	last      time.Time
	err       error
	eof       bool
	finished  bool
}

func unsupported(r *http.Request, p Policy, err error) error {
	wrapped := wrapUnsupported(err)
	if Unsupported(wrapped) {
		logUnsupported(r, p, wrapped)
	}
	return wrapped
}

func newDeadlineReader(w http.ResponseWriter, r *http.Request, body io.ReadCloser, limit int64, p Policy) (*deadlineReader, error) {
	now := time.Now()
	d := &deadlineReader{
		ReadCloser: body,
		rc:         http.NewResponseController(w),
		p:          p.defaults(),
		r:          r,
	}
	d.idleEnd = now.Add(d.p.IdleTimeout)
	d.windowEnd = now.Add(d.p.Window)
	d.last = d.nextDeadline()
	if err := d.rc.SetReadDeadline(d.last); err != nil {
		return nil, unsupported(r, p, err)
	}
	return d, nil
}

func (d *deadlineReader) nextDeadline() time.Time {
	window := d.windowEnd
	if d.count >= d.p.MinBytes {
		// The current window is satisfied. The following window must also
		// receive data before it ends.
		window = window.Add(d.p.Window)
	}
	if d.idleEnd.Before(window) {
		return d.idleEnd
	}
	return window
}

func (d *deadlineReader) fail(err error) error {
	if d.err == nil {
		d.err = err
	}
	return d.err
}

func (d *deadlineReader) advance(now time.Time) error {
	for !now.Before(d.windowEnd) {
		if d.count < d.p.MinBytes {
			return d.fail(timeoutError(nil))
		}
		d.windowEnd = d.windowEnd.Add(d.p.Window)
		d.count = 0
	}
	return nil
}

func (d *deadlineReader) Read(p []byte) (int, error) {
	if d.err != nil {
		return 0, d.err
	}
	if len(p) == 0 {
		return 0, nil
	}
	now := time.Now()
	if err := d.advance(now); err != nil {
		return 0, err
	}
	deadline := d.nextDeadline()
	if !deadline.Equal(d.last) {
		if err := d.rc.SetReadDeadline(deadline); err != nil {
			if isTimeout(err) {
				return 0, d.fail(timeoutError(err))
			}
			return 0, d.fail(unsupported(d.r, d.p, err))
		}
		d.last = deadline
	}

	n, err := d.ReadCloser.Read(p)
	now = time.Now()
	if err != nil && err != io.EOF && isTimeout(err) {
		return 0, d.fail(timeoutError(err))
	}
	d.count += int64(n)
	if aerr := d.advance(now); aerr != nil {
		return 0, aerr
	}
	if n > 0 {
		d.idleEnd = now.Add(d.p.IdleTimeout)
	}
	if err == io.EOF {
		d.eof = true
		if cerr := d.finish(); cerr != nil {
			return n, d.fail(cerr)
		}
	}
	return n, err
}

// finish stops deadline enforcement. It is idempotent.
func (d *deadlineReader) finish() error {
	if d.finished {
		return nil
	}
	d.finished = true
	if err := d.rc.SetReadDeadline(time.Time{}); err != nil {
		return fmt.Errorf("clear request body read deadline: %w", err)
	}
	return nil
}
