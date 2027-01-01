package postgres_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"os"
	"testing"

	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
	"github.com/fastygo/server/pkg/store/postgres"
)

// TestLegacyBlobStreaming reads a blob stored in the single data column by an
// earlier version through the streaming reader.
func TestLegacyBlobStreaming(t *testing.T) {
	dsn := os.Getenv("FASTYGO_TEST_POSTGRES_DSN")
	if dsn == "" || os.Getenv("FASTYGO_TEST_ALLOW_TRUNCATE") != "1" {
		t.Skip("live database is not configured")
	}
	ctx := context.Background()
	st, err := postgres.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	data := bytes.Repeat([]byte("legacy-media-"), 200000)
	digest := store.Digest(sha256.Sum256(data))
	if _, err := st.DB().Exec(`DELETE FROM fastygo_media_chunks WHERE digest = $1`, digest); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO fastygo_media_blobs (digest, data, created_at) VALUES ($1, $2, '2026-01-01T00:00:00Z')
		ON CONFLICT (digest) DO UPDATE SET data = EXCLUDED.data`, digest, data); err != nil {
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
	if err := bs.DeleteBlob(ctx, digest); err != nil {
		t.Fatal(err)
	}
	if _, err := bs.OpenBlob(ctx, digest); err == nil {
		t.Fatal("deleted blob still opens")
	}
}
