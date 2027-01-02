package requestbody

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"sync"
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

var unsupportedOnce sync.Once

type connKey struct{}

// ConnContext records the connection for the fallback used when a
// ResponseWriter does not support read deadlines. Use it as http.Server.ConnContext.
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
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
	rc         *http.ResponseController
	p          Policy
	idleEnd    time.Time
	windowEnd  time.Time
	count      int64
	last       time.Time
	err        error
	eof        bool
	fallback   bool
	conn       net.Conn
	overallEnd time.Time

	mu       sync.Mutex
	timer    *time.Timer
	finished bool
	expired  bool
	closed   chan struct{}
}

func fallbackDuration(size int64, p Policy) time.Duration {
	d := max(p.IdleTimeout, p.Window)
	if size <= 0 {
		return d
	}
	windows := size / p.MinBytes
	if size%p.MinBytes != 0 {
		windows++
	}
	remaining := time.Duration(math.MaxInt64) - d
	if windows > int64(remaining/p.Window) {
		return time.Duration(math.MaxInt64)
	}
	return d + time.Duration(windows)*p.Window
}

func newDeadlineReader(w http.ResponseWriter, r *http.Request, body io.ReadCloser, limit int64, p Policy) (*deadlineReader, error) {
	now := time.Now()
	d := &deadlineReader{
		ReadCloser: body,
		rc:         http.NewResponseController(w),
		p:          p.defaults(),
	}
	d.idleEnd = now.Add(d.p.IdleTimeout)
	d.windowEnd = now.Add(d.p.Window)
	d.last = d.nextDeadline()
	err := d.rc.SetReadDeadline(d.last)
	if err == nil {
		return d, nil
	}
	if !errors.Is(err, http.ErrNotSupported) {
		return nil, fmt.Errorf("set request body read deadline: %w", err)
	}
	d.fallback = true
	unsupportedOnce.Do(func() {
		logger := d.p.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.WarnContext(r.Context(), "fastygo: ResponseWriter does not support read deadlines; using an overall request body deadline")
	})
	size := limit
	if r.ContentLength >= 0 && r.ContentLength <= limit {
		size = r.ContentLength
	}
	overall := fallbackDuration(size, d.p)
	d.overallEnd = now.Add(overall)
	if r.ProtoMajor == 1 {
		d.conn, _ = r.Context().Value(connKey{}).(net.Conn)
	}
	d.timer = time.AfterFunc(overall, d.expire)
	return d, nil
}

func (d *deadlineReader) expire() {
	d.mu.Lock()
	if d.finished {
		d.mu.Unlock()
		return
	}
	d.expired = true
	done := make(chan struct{})
	d.closed = done
	d.mu.Unlock()
	defer close(done)

	// The standalone server records its connections. Expiring the read side
	// interrupts an HTTP/1 read while leaving the connection writable.
	if d.conn != nil {
		if err := d.conn.SetReadDeadline(time.Unix(1, 0)); err == nil {
			return
		}
	}
	// HTTP/2 interrupts a blocked read here. HTTP/1 waits for the active read.
	_ = d.ReadCloser.Close()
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

func (d *deadlineReader) checkFallback() error {
	if !d.fallback {
		return nil
	}
	d.mu.Lock()
	expired := d.expired
	d.mu.Unlock()
	if expired {
		return d.fail(timeoutError(nil))
	}
	return nil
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
	if err := d.checkFallback(); err != nil {
		return 0, err
	}
	now := time.Now()
	if err := d.advance(now); err != nil {
		return 0, err
	}
	if !d.fallback {
		deadline := d.nextDeadline()
		if !deadline.Equal(d.last) {
			if err := d.rc.SetReadDeadline(deadline); err != nil {
				if isTimeout(err) {
					return 0, d.fail(timeoutError(err))
				}
				return 0, d.fail(fmt.Errorf("set request body read deadline: %w", err))
			}
			d.last = deadline
		}
	}

	n, err := d.ReadCloser.Read(p)
	now = time.Now()
	if ferr := d.checkFallback(); ferr != nil {
		return 0, ferr
	}
	if err != nil && err != io.EOF && isTimeout(err) {
		return 0, d.fail(timeoutError(err))
	}
	if d.fallback && (!now.Before(d.overallEnd) || !now.Before(d.idleEnd)) {
		return 0, d.fail(timeoutError(nil))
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
	d.mu.Lock()
	if d.finished {
		d.mu.Unlock()
		return nil
	}
	d.finished = true
	closed := d.closed
	if d.timer != nil {
		d.timer.Stop()
	}
	d.mu.Unlock()

	if !d.fallback {
		if err := d.rc.SetReadDeadline(time.Time{}); err != nil {
			return fmt.Errorf("clear request body read deadline: %w", err)
		}
		return nil
	}
	if closed != nil {
		// A concurrent close of an HTTP/1 body can block while the original
		// read is still active, but this function runs only after reading stops.
		// Do not wait indefinitely if closing now drains unread data.
		select {
		case <-closed:
		default:
			if d.conn != nil || d.eof {
				<-closed
			}
		}
	}
	if d.conn != nil && closed != nil {
		if err := d.conn.SetReadDeadline(time.Time{}); err != nil {
			return fmt.Errorf("clear request body read deadline: %w", err)
		}
	}
	return nil
}
