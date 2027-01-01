package postgres_test

import (
	"context"
	"crypto/sha256"
	"io"
	"runtime"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/store"
	"github.com/fastygo/server/pkg/store/postgres"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

const memoryBlobBytes = 64 << 20

type generatedBlob struct {
	remaining int
	offset    int
	pattern   []byte
}

func newGeneratedBlob() *generatedBlob {
	pattern := make([]byte, 64<<10)
	state := uint32(1)
	for i := range pattern {
		state = state*1664525 + 1013904223
		pattern[i] = byte(state >> 24)
	}
	return &generatedBlob{remaining: memoryBlobBytes, pattern: pattern}
}

func (g *generatedBlob) Read(p []byte) (int, error) {
	if g.remaining == 0 {
		return 0, io.EOF
	}
	if len(p) > g.remaining {
		p = p[:g.remaining]
	}
	n := copy(p, g.pattern[g.offset:])
	g.remaining -= n
	g.offset = (g.offset + n) % len(g.pattern)
	return n, nil
}

// heapPeak samples the Go heap while fn runs. It reports HeapAlloc above the
// baseline after a full GC, excluding the PostgreSQL server process.
func heapPeak(fn func()) (baseline, peak, delta uint64) {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	baseline, peak = ms.HeapAlloc, ms.HeapAlloc
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				peak = max(peak, m.HeapAlloc)
			}
		}
	}()
	func() {
		defer func() {
			close(stop)
			<-done
		}()
		fn()
	}()
	runtime.ReadMemStats(&ms)
	peak = max(peak, ms.HeapAlloc)
	return baseline, peak, peak - baseline
}

// TestPostgresBlobStreamingMemory writes and reads a generated 64 MiB blob
// without holding the whole value in the Go process.
func TestPostgresBlobStreamingMemory(t *testing.T) {
	dsn := isolatedPostgres(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	st, err := postgres.Open(ctx, dsn)
	must(err)
	defer st.Close()

	h := sha256.New()
	_, err = io.Copy(h, newGeneratedBlob())
	must(err)
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	wantDigest := store.Digest(sum)

	report := func(name string, fn func()) {
		t.Helper()
		baseline, peak, delta := heapPeak(fn)
		const mib = 1 << 20
		t.Logf("%s: heap baseline %.2f MiB, peak %.2f MiB, increase %.2f MiB", name,
			float64(baseline)/mib, float64(peak)/mib, float64(delta)/mib)
		if delta >= 32<<20 {
			t.Fatalf("%s used %.2f MiB of additional heap for a 64 MiB blob", name, float64(delta)/mib)
		}
	}

	var digest string
	report("chunked write", func() {
		d, n, err := st.PutBlobStream(ctx, newGeneratedBlob())
		must(err)
		digest = d
		if n != memoryBlobBytes || d != wantDigest {
			t.Fatalf("written blob: %s, %d bytes", d, n)
		}
	})
	var chunks int
	must(st.DB().QueryRow(`SELECT count(*) FROM fastygo_media_chunks WHERE digest = $1`, digest).Scan(&chunks))
	if chunks != memoryBlobBytes/sqlstore.BlobChunkBytes {
		t.Fatalf("stored %d chunks", chunks)
	}

	read := func() {
		rc, err := st.OpenBlob(ctx, digest)
		must(err)
		h := sha256.New()
		n, err := io.CopyBuffer(h, struct{ io.Reader }{rc}, make([]byte, 32<<10))
		must(err)
		must(rc.Close())
		var got [sha256.Size]byte
		copy(got[:], h.Sum(nil))
		if n != memoryBlobBytes || store.Digest(got) != wantDigest {
			t.Fatalf("read blob: %s, %d bytes", store.Digest(got), n)
		}
	}
	report("chunked read", read)

	// Assemble a blob in the pre-upgrade single-column format inside PostgreSQL,
	// so preparing it does not load it into the Go process.
	tx, err := st.DB().BeginTx(ctx, nil)
	must(err)
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE fastygo_media_blobs SET data = (SELECT string_agg(data, ''::bytea ORDER BY seq) FROM fastygo_media_chunks WHERE digest = $1) WHERE digest = $1`, digest)
	must(err)
	_, err = tx.Exec(`DELETE FROM fastygo_media_chunks WHERE digest = $1`, digest)
	must(err)
	must(tx.Commit())
	report("legacy read", read)
	must(st.DeleteBlob(ctx, digest))
}
