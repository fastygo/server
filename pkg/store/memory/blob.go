package memory

import (
	"context"
	"io"

	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
)

var _ ports.BlobStreamStore = (*Store)(nil)

// SetMaxBlobBytes sets the largest blob accepted by PutBlob and PutBlobStream.
// Zero or a negative value means no limit, which is the default.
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
func (s *Store) PutBlobStream(ctx context.Context, r io.Reader) (string, int64, error) {
	data, digest, err := store.ReadBlob(r, s.maxBlobBytes())
	if err != nil {
		return "", 0, err
	}
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[digest] = data
	return digest, int64(len(data)), nil
}

// OpenBlob opens a blob for reading.
func (s *Store) OpenBlob(ctx context.Context, digest string) (io.ReadCloser, error) {
	data, err := s.GetBlob(ctx, digest)
	if err != nil {
		return nil, err
	}
	return store.BlobReader(data), nil
}

// DeleteBlob removes a blob. Deleting a missing blob is not an error.
func (s *Store) DeleteBlob(ctx context.Context, digest string) error {
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, digest)
	return nil
}

