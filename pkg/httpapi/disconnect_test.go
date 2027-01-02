package httpapi_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/httpapi"
)

type observedBody struct {
	io.ReadCloser
	once     sync.Once
	received chan struct{}
}

func (b *observedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.once.Do(func() { close(b.received) })
	}
	return n, err
}

func TestSnapshotImportReleasedOnClientDisconnect(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		name := "content-length"
		if chunked {
			name = "chunked"
		}
		t.Run(name, func(t *testing.T) {
			f := newBodyFixture(t, httpapi.Config{})
			snapshot := exportedImport(t, f.h)

			released := make(chan struct{}, 4)
			httpapi.SetImportReleaseHook(f.h, func() { released <- struct{}{} })

			received := make(chan struct{})
			finished := make(chan struct{})
			var first atomic.Bool
			first.Store(true)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && first.CompareAndSwap(true, false) {
					defer close(finished)
					r.Body = &observedBody{ReadCloser: r.Body, received: received}
				}
				f.h.ServeHTTP(w, r)
			}))
			defer srv.Close()

			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()

			var request string
			eol := string([]byte{13, 10})
			if chunked {
				request = strings.Join([]string{"POST " + importPath + " HTTP/1.1", "Host: example.test", "Content-Type: application/json", "Transfer-Encoding: chunked", "", "1", "{"}, eol) + eol
			} else {
				request = strings.Join([]string{"POST " + importPath + " HTTP/1.1", "Host: example.test", "Content-Type: application/json", fmt.Sprintf("Content-Length: %d", len(snapshot)), "", ""}, eol) + "{"
			}
			if _, err := io.WriteString(conn, request); err != nil {
				t.Fatal(err)
			}

			// The server has read the first bytes and therefore holds the import slot.
			waitImportSignal(t, received)
			select {
			case <-released:
				t.Fatal("import slot was released before the client disconnected")
			default:
			}
			requireImportBusy(t, f.h, importPath)

			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-released:
			case <-time.After(10 * time.Second):
				t.Fatal("import slot was not released after the client disconnected")
			}
			waitImportSignal(t, finished)
			if got := httpapi.ImportSlotsInUse(f.h); got != 0 {
				t.Fatalf("import slots in use = %d, want 0", got)
			}

			resp, err := srv.Client().Post(srv.URL+importPath, "application/json", strings.NewReader(snapshot))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("new import after disconnect: %d %s", resp.StatusCode, body)
			}
		})
	}
}
