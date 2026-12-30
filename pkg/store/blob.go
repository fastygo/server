package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"

	"github.com/fastygo/server/pkg/domain"
)

// Digest returns the content-addressed digest of sum.
func Digest(sum [sha256.Size]byte) string {
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ReadBlob reads r fully while hashing it. A positive maxBytes rejects larger bodies
// with domain.ErrBlobTooLarge without reading the rest.
func ReadBlob(r io.Reader, maxBytes int64) (data []byte, digest string, err error) {
	h := sha256.New()
	src := io.TeeReader(r, h)
	if maxBytes > 0 {
		src = io.TeeReader(io.LimitReader(r, maxBytes+1), h)
	}
	data, err = io.ReadAll(src)
	if err != nil {
		return nil, "", err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("%w: limit is %d bytes", domain.ErrBlobTooLarge, maxBytes)
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return data, Digest(sum), nil
}

// BlobReader returns a reader over data.
func BlobReader(data []byte) io.ReadCloser {
	return io.NopCloser(bytes.NewReader(data))
}
