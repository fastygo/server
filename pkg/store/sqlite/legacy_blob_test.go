package sqlite_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"path/filepath"
	"testing"

	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
	"github.com/fastygo/server/pkg/store/sqlite"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

// TestLegacyBlobStreaming reads a blob stored in the single data column by an
// earlier version through the streaming reader.
func TestLegacyBlobStreaming(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	data := bytes.Repeat([]byte("legacy-media-"), 200000) // about 2.6 MB, several chunks
	digest := store.Digest(sha256.Sum256(data))
	if _, err := st.DB().Exec(`INSERT INTO fastygo_media_blobs (digest, data, created_at) VALUES (?, ?, '2026-01-01T00:00:00Z')`, digest, data); err != nil {
		t.Fatal(err)
	}
	bs := ports.BlobStreamStore(st)
	rc, err := bs.OpenBlob(ctx, digest)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rc)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("legacy open: %d bytes, %v", len(got), err)
	}
	_ = rc.Close()
	all, err := st.GetBlob(ctx, digest)
	if err != nil || !bytes.Equal(all, data) {
		t.Fatalf("legacy get: %d bytes, %v", len(all), err)
	}
	// Writing the same content again is a no-op that keeps the legacy row readable.
	if d, n, err := bs.PutBlobStream(ctx, bytes.NewReader(data)); err != nil || d != digest || n != int64(len(data)) {
		t.Fatalf("rewrite legacy: %s %d %v", d, n, err)
	}
	if err := bs.DeleteBlob(ctx, digest); err != nil {
		t.Fatal(err)
	}
	var _ *sqlstore.Store = st
}
