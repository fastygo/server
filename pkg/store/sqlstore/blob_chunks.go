package sqlstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store"
)

// BlobChunkBytes is the size of one stored blob chunk. Streaming reads and
// writes hold at most a few chunks in memory, independent of the blob size.
const BlobChunkBytes = 1 << 20

func (s *Store) createChunkTable(ctx context.Context) error {
	blob := "BLOB"
	switch s.dialect.Name() {
	case "postgres":
		blob = "BYTEA"
	case "mariadb":
		blob = "LONGBLOB"
	}
	return s.execAll(ctx, s.extTable("fastygo_media_chunks", `digest VARCHAR(128) NOT NULL, seq {int} NOT NULL,
		data `+blob+` NOT NULL, PRIMARY KEY (digest, seq)`))
}

// spool copies r to a temporary file while hashing it and enforcing the size limit.
func (s *Store) spool(r io.Reader) (*os.File, string, int64, error) {
	f, err := os.CreateTemp("", "fastygo-blob-*")
	if err != nil {
		return nil, "", 0, err
	}
	h := sha256.New()
	var src io.Reader = io.TeeReader(r, h)
	max := s.maxBlobBytes()
	if max > 0 {
		src = io.TeeReader(io.LimitReader(r, max+1), h)
	}
	n, err := io.Copy(f, src)
	if err == nil && max > 0 && n > max {
		err = fmt.Errorf("%w: limit is %d bytes", domain.ErrBlobTooLarge, max)
	}
	if err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, "", 0, err
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return f, store.Digest(sum), n, nil
}

func (s *Store) blobExists(ctx context.Context, digest string) (bool, error) {
	var one int
	err := s.conn(ctx).QueryRowContext(ctx, s.q(`SELECT 1 FROM fastygo_media_blobs WHERE digest = ?`), digest).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// putChunked spools r and stores it as chunks.
func (s *Store) putChunked(ctx context.Context, r io.Reader) (string, int64, error) {
	f, digest, size, err := s.spool(r)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		f.Close()
		os.Remove(f.Name())
	}()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	err = s.blobTx(ctx, func(ctx context.Context) error {
		exists, err := s.blobExists(ctx, digest)
		if err != nil || exists {
			return err
		}
		ex := s.conn(ctx)
		if _, err := ex.ExecContext(ctx, s.q(s.dialect.UpsertMediaBlobSQL()), digest, []byte{}, formatTime(time.Now().UTC())); err != nil {
			return err
		}
		// Drop chunks left without a blob row, for example after the blob table was truncated.
		if _, err := ex.ExecContext(ctx, s.q(`DELETE FROM fastygo_media_chunks WHERE digest = ?`), digest); err != nil {
			return err
		}
		buf := make([]byte, BlobChunkBytes)
		for seq := 0; ; seq++ {
			n, err := io.ReadFull(f, buf)
			if n > 0 {
				if _, err := ex.ExecContext(ctx, s.q(`INSERT INTO fastygo_media_chunks (digest, seq, data) VALUES (?, ?, ?)`), digest, seq, buf[:n]); err != nil {
					return err
				}
			}
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			if err != nil {
				return err
			}
		}
	})
	if err != nil {
		return "", 0, err
	}
	return digest, size, nil
}

// blobTx runs fn atomically without taking the dataset writer lock.
func (s *Store) blobTx(ctx context.Context, fn func(context.Context) error) error {
	if inTx(ctx) {
		return fn(ctx)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) chunkCount(ctx context.Context, digest string) (int, error) {
	var n int
	err := s.conn(ctx).QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM fastygo_media_chunks WHERE digest = ?`), digest).Scan(&n)
	return n, err
}

// chunkReader streams blob chunks one at a time.
type chunkReader struct {
	s      *Store
	digest string
	next   int
	count  int
	buf    *bytes.Reader
	done   bool
}

func (c *chunkReader) Read(p []byte) (int, error) {
	for {
		if c.buf != nil && c.buf.Len() > 0 {
			return c.buf.Read(p)
		}
		if c.next >= c.count {
			return 0, io.EOF
		}
		var data []byte
		err := c.s.db.QueryRowContext(context.Background(), c.s.q(`SELECT data FROM fastygo_media_chunks WHERE digest = ? AND seq = ?`), c.digest, c.next).Scan(&data)
		if err != nil {
			return 0, err
		}
		c.next++
		c.buf = bytes.NewReader(data)
	}
}

func (c *chunkReader) Close() error { return nil }

// sliceReader streams a legacy single-column blob in slices.
type sliceReader struct {
	s      *Store
	digest string
	offset int64
	buf    *bytes.Reader
	done   bool
}

func (s *Store) substrExpr() string {
	switch s.dialect.Name() {
	case "postgres":
		return "substring(data FROM ? FOR ?)"
	default:
		return "substr(data, ?, ?)"
	}
}

func (c *sliceReader) Read(p []byte) (int, error) {
	for {
		if c.buf != nil && c.buf.Len() > 0 {
			return c.buf.Read(p)
		}
		if c.done {
			return 0, io.EOF
		}
		var data []byte
		err := c.s.db.QueryRowContext(context.Background(), c.s.q(`SELECT `+c.s.substrExpr()+` FROM fastygo_media_blobs WHERE digest = ?`), c.offset+1, BlobChunkBytes, c.digest).Scan(&data)
		if err != nil {
			return 0, err
		}
		if len(data) < BlobChunkBytes {
			c.done = true
		}
		c.offset += int64(len(data))
		c.buf = bytes.NewReader(data)
	}
}

func (c *sliceReader) Close() error { return nil }

// openBlob returns a streaming reader for digest.
func (s *Store) openBlob(ctx context.Context, digest string) (io.ReadCloser, error) {
	exists, err := s.blobExists(ctx, digest)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("%w: blob %q", domain.ErrNotFound, digest)
	}
	n, err := s.chunkCount(ctx, digest)
	if err != nil {
		return nil, err
	}
	if n > 0 {
		return &chunkReader{s: s, digest: digest, count: n}, nil
	}
	return &sliceReader{s: s, digest: digest}, nil
}

// readBlob returns the whole blob.
func (s *Store) readBlob(ctx context.Context, digest string) ([]byte, error) {
	rc, err := s.openBlob(ctx, digest)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if data == nil && err == nil {
		data = []byte{}
	}
	return data, err
}
