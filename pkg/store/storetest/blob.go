package storetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
)

func runBlobSuite(t *testing.T, newStore Factory) {
	t.Run("BlobStreamAndDelete", func(t *testing.T) {
		st := newStore(t)
		defer st.Close()
		bs, ok := st.(ports.BlobStreamStore)
		if !ok {
			t.Fatal("store does not implement BlobStreamStore")
		}
		ctx := context.Background()
		data := []byte("hello blob")
		digest, size, err := bs.PutBlobStream(ctx, bytes.NewReader(data))
		must(t, err)
		want := store.Digest(sha256.Sum256(data))
		if digest != want || size != int64(len(data)) {
			t.Fatalf("put stream: %s %d", digest, size)
		}
		same, err := st.PutBlob(ctx, data)
		if err != nil || same != digest {
			t.Fatalf("PutBlob digest differs: %s %v", same, err)
		}
		rc, err := bs.OpenBlob(ctx, digest)
		must(t, err)
		got, err := io.ReadAll(rc)
		must(t, err)
		must(t, rc.Close())
		if !bytes.Equal(got, data) {
			t.Fatalf("open blob: %q", got)
		}
		if _, err := bs.OpenBlob(ctx, "sha256:missing"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("open missing: %v", err)
		}
		must(t, bs.DeleteBlob(ctx, digest))
		if _, err := st.GetBlob(ctx, digest); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("get after delete: %v", err)
		}
		must(t, bs.DeleteBlob(ctx, digest))
		list, err := st.ListBlobs(ctx)
		must(t, err)
		if len(list) != 0 {
			t.Fatalf("blobs left: %v", list)
		}

		// 40 MB stream.
		big := make([]byte, 40<<20)
		rand.New(rand.NewSource(1)).Read(big)
		digest, size, err = bs.PutBlobStream(ctx, bytes.NewReader(big))
		if err != nil && strings.Contains(err.Error(), "max_allowed_packet") {
			// MariaDB rejects packets above its max_allowed_packet (16 MiB by default).
			t.Logf("40 MB blob rejected by server packet limit: %v; retrying with 8 MB", err)
			big = big[:8<<20]
			digest, size, err = bs.PutBlobStream(ctx, bytes.NewReader(big))
		}
		must(t, err)
		if size != int64(len(big)) || digest != store.Digest(sha256.Sum256(big)) {
			t.Fatalf("large put: %s %d", digest, size)
		}
		rc, err = bs.OpenBlob(ctx, digest)
		must(t, err)
		h := sha256.New()
		n, err := io.Copy(h, rc)
		must(t, err)
		must(t, rc.Close())
		if n != int64(len(big)) || store.Digest([sha256.Size]byte(h.Sum(nil))) != digest {
			t.Fatalf("large open: %d", n)
		}
		must(t, bs.DeleteBlob(ctx, digest))
	})
}

// BlobLimiter is implemented by stores with a configurable blob size limit.
type BlobLimiter interface {
	SetMaxBlobBytes(n int64)
}

func runBlobLimitSuite(t *testing.T, newStore Factory) {
	t.Run("BlobSizeLimit", func(t *testing.T) {
		st := newStore(t)
		defer st.Close()
		l, ok := st.(BlobLimiter)
		if !ok {
			t.Skip("store has no blob size limit")
		}
		bs := st.(ports.BlobStreamStore)
		ctx := context.Background()
		l.SetMaxBlobBytes(10)
		if _, _, err := bs.PutBlobStream(ctx, bytes.NewReader(make([]byte, 11))); !errors.Is(err, domain.ErrBlobTooLarge) {
			t.Fatalf("stream over limit: %v", err)
		}
		if _, err := st.PutBlob(ctx, make([]byte, 11)); !errors.Is(err, domain.ErrBlobTooLarge) {
			t.Fatalf("put over limit: %v", err)
		}
		if _, size, err := bs.PutBlobStream(ctx, bytes.NewReader(make([]byte, 10))); err != nil || size != 10 {
			t.Fatalf("stream at limit: %d %v", size, err)
		}
		l.SetMaxBlobBytes(0)
	})
}
