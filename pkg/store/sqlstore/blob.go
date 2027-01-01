package sqlstore

import (
	"context"
	"io"

	"github.com/fastygo/server/pkg/ports"
)

var _ ports.BlobStreamStore = (*Store)(nil)

// SetMaxBlobBytes sets the largest blob accepted by PutBlob and PutBlobStream.
// Zero or a negative value means no limit, which is the default.
// Blobs are stored in a BLOB/BYTEA/LONGBLOB column bound as one parameter, so a blob
// is buffered in memory while it is written or read.
func (s *Store) SetMaxBlobBytes(n int64) {
	s.maxBlob.Store(n)
}

func (s *Store) maxBlobBytes() int64 {
	if n := s.maxBlob.Load(); n > 0 {
		return n
	}
	return 0
}

// PutBlobStream stores the content of r and returns its sha256 digest and size.
// The content is spooled to a temporary file and stored in chunks, so memory use
// does not grow with the blob size.
func (s *Store) PutBlobStream(ctx context.Context, r io.Reader) (_ string, _ int64, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.putChunked(ctx, r)
}

// OpenBlob opens a blob for reading. Chunked blobs and blobs written before
// chunked storage are both streamed.
func (s *Store) OpenBlob(ctx context.Context, digest string) (_ io.ReadCloser, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.openBlob(ctx, digest)
}

// DeleteBlob removes a blob. Deleting a missing blob is not an error.
func (s *Store) DeleteBlob(ctx context.Context, digest string) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	var err error
	err = s.blobTx(ctx, func(ctx context.Context) error {
		if _, err := s.conn(ctx).ExecContext(ctx, s.q(`DELETE FROM fastygo_media_chunks WHERE digest = ?`), digest); err != nil {
			return err
		}
		_, err := s.conn(ctx).ExecContext(ctx, s.q(`DELETE FROM fastygo_media_blobs WHERE digest = ?`), digest)
		return err
	})
	return err
}
