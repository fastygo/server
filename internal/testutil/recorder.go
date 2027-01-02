package testutil

import (
	"net/http"
	"time"
)

type deadlineWriter struct {
	http.ResponseWriter
}

func (deadlineWriter) SetReadDeadline(time.Time) error { return nil }

func (w deadlineWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// WithDeadlines adds no-op read deadlines to an in-memory test ResponseWriter,
// such as httptest.ResponseRecorder.
func WithDeadlines(w http.ResponseWriter) http.ResponseWriter {
	return deadlineWriter{ResponseWriter: w}
}
