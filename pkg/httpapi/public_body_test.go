package httpapi_test

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/requestbody"
)

func TestPublicBodyOptions(t *testing.T) {
	for _, opts := range []requestbody.Options{
		{MaxBytes: -1},
		{IdleTimeout: -1},
		{Window: -1},
		{MinBytes: -1},
	} {
		if err := opts.Validate(); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("Validate(%+v) = %v", opts, err)
		}
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
		if _, err := requestbody.Reader(testutil.WithDeadlines(httptest.NewRecorder()), r, opts); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("Reader invalid options: %v", err)
		}
	}
	if err := (requestbody.Options{}).Validate(); err != nil {
		t.Fatal(err)
	}
	for _, valid := range []bool{false, true} {
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if valid {
				w = unwrapResponseWriter{w}
			} else {
				w = opaqueDeadlineWriter{w}
			}
			err := requestbody.CheckDeadlineSupport(w)
			if valid && err != nil {
				t.Errorf("supported writer: %v", err)
			}
			if !valid && !errors.Is(err, http.ErrNotSupported) {
				t.Errorf("unsupported writer: %v", err)
			}
		})
		srv := httptest.NewServer(h)
		resp, err := srv.Client().Get(srv.URL)
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		resp.Body.Close()
		srv.Close()
	}
}

func TestPublicBodyErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"ok", "{}", http.StatusOK},
		{"invalid", "{", http.StatusBadRequest},
		{"large", strings.Repeat(" ", 100) + "{}", http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			var v map[string]any
			err := requestbody.DecodeJSON(testutil.WithDeadlines(rec), req, requestbody.Options{MaxBytes: 32}, &v)
			if err == nil {
				if tc.want != http.StatusOK {
					t.Fatal("unexpected success")
				}
				return
			}
			httpapi.WriteError(rec, req, err)
			if rec.Code != tc.want {
				t.Fatalf("status = %d %s, want %d", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}

func TestPublicReaderMultipartAndRaw(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := requestbody.Reader(w, r, requestbody.Options{
			MaxBytes:    1024,
			IdleTimeout: 200 * time.Millisecond,
			Window:      time.Second,
			MinBytes:    1,
		})
		if err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
		defer body.Close()
		r.Body = body
		if r.URL.Path == "/multipart" {
			err = r.ParseMultipartForm(256)
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
		} else {
			_, err = io.Copy(io.Discard, body)
		}
		if err != nil {
			httpapi.WriteError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	multipartBody := func(size int) (*bytes.Buffer, string) {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		part, err := mw.CreateFormFile("file", "upload.bin")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(bytes.Repeat([]byte("x"), size)); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		return &b, mw.FormDataContentType()
	}
	post := func(path string, body io.Reader, contentType string) int {
		t.Helper()
		resp, err := srv.Client().Post(srv.URL+path, contentType, body)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	for _, size := range []int{10, 2048} {
		want := http.StatusNoContent
		if size > 1024 {
			want = http.StatusRequestEntityTooLarge
		}
		b, ct := multipartBody(size)
		if got := post("/multipart", b, ct); got != want {
			t.Errorf("multipart %d bytes: status %d, want %d", size, got, want)
		}
		if got := post("/raw", bytes.NewReader(bytes.Repeat([]byte{1}, size)), "application/octet-stream"); got != want {
			t.Errorf("raw %d bytes: status %d, want %d", size, got, want)
		}
	}

	pr, pw := io.Pipe()
	defer pw.Close()
	go func() { _, _ = pw.Write([]byte{1}) }()
	if got := post("/raw", pr, "application/octet-stream"); got != http.StatusRequestTimeout {
		t.Errorf("stalled raw upload: status %d, want 408", got)
	}

	logger := slog.New(slog.DiscardHandler)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("data"))
	if _, err := requestbody.Reader(httptest.NewRecorder(), req, requestbody.Options{Logger: logger}); !errors.Is(err, http.ErrNotSupported) {
		t.Errorf("unsupported reader: %v", err)
	}
}
