package migrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store"
)

// Options controls which auxiliary tables are transferred and verified alongside datasets and snapshots.
type Options struct {
	IncludeMedia       bool
	IncludeIdempotency bool
	IncludeJobs        bool
}

// DefaultOptions copies all datasets, snapshots, tombstones, and media blobs.
func DefaultOptions() Options {
	return Options{
		IncludeMedia:       true,
		IncludeIdempotency: false,
		IncludeJobs:        false,
	}
}

// Report summarizes a cross-driver migration.
type Report struct {
	Datasets        int
	Records         int
	Tombstones      int
	Blobs           int
	IdempotencyKeys int
	Jobs            int
	Conflicts       int
}

// VerifyReport summarizes a post-migration source vs destination integrity check.
type VerifyReport struct {
	Datasets        int
	Records         int
	Tombstones      int
	Blobs           int
	IdempotencyKeys int
	Jobs            int
	Conflicts       int
}

type idempotencyMigrator interface {
	ExportIdempotency(ctx context.Context, datasetID string) (map[string]string, error)
	ImportIdempotency(ctx context.Context, datasetID string, entries map[string]string) error
}

type jobLister interface {
	ListJobs(ctx context.Context) ([]domain.Job, error)
}

// CopyDataset migrates one dataset (metadata, Entity v3 schema, all records, tombstones, and unresolved sync conflicts).
func CopyDataset(ctx context.Context, src, dst ports.Store, datasetID string) (Report, error) {
	ds, err := src.GetDataset(ctx, datasetID)
	if err != nil {
		return Report{}, fmt.Errorf("read source dataset %q: %w", datasetID, err)
	}
	conflicts, err := conflictsOf(ctx, src, datasetID)
	if err != nil {
		return Report{}, err
	}
	target, canKeep := dst.(ports.ConflictStore)
	if len(conflicts) > 0 && !canKeep {
		return Report{}, fmt.Errorf("%w: dataset %q has %d unresolved sync conflicts and the target cannot store them", domain.ErrValidation, datasetID, len(conflicts))
	}
	if err := dst.SaveDataset(ctx, ds); err != nil {
		return Report{}, fmt.Errorf("write target dataset %q: %w", datasetID, err)
	}
	snap, err := src.ExportSnapshot(ctx, datasetID, 0)
	if err != nil {
		return Report{}, fmt.Errorf("export source snapshot %q: %w", datasetID, err)
	}
	if err := dst.ApplySnapshot(domain.WithPreservedRevisions(ctx), snap); err != nil {
		return Report{}, fmt.Errorf("apply target snapshot %q: %w", datasetID, err)
	}
	if len(conflicts) > 0 {
		if err := target.RecordSyncConflicts(ctx, conflicts); err != nil {
			return Report{}, fmt.Errorf("copy sync conflicts %q: %w", datasetID, err)
		}
	}
	var recCount int
	for _, rows := range snap.Collections {
		recCount += len(rows)
	}
	return Report{
		Datasets:   1,
		Records:    recCount,
		Tombstones: len(snap.Tombstones),
		Conflicts:  len(conflicts),
	}, nil
}

// CopyMedia transfers every content-addressed blob from src to dst and verifies sha256 integrity.
// Stores implementing ports.BlobStreamStore are copied as streams.
func CopyMedia(ctx context.Context, src, dst ports.MediaStore) (int, error) {
	digests, err := src.ListBlobs(ctx)
	if err != nil {
		return 0, fmt.Errorf("list source blobs: %w", err)
	}
	for _, digest := range digests {
		if err := copyBlob(ctx, src, dst, digest); err != nil {
			return 0, err
		}
	}
	return len(digests), nil
}

func copyBlob(ctx context.Context, src, dst ports.MediaStore, digest string) error {
	ss, srcStreams := src.(ports.BlobStreamStore)
	ds, dstStreams := dst.(ports.BlobStreamStore)
	if !srcStreams || !dstStreams {
		data, err := src.GetBlob(ctx, digest)
		if err != nil {
			return fmt.Errorf("read source blob %s: %w", digest, err)
		}
		if got := computeDigest(data); got != digest {
			return fmt.Errorf("%w: source blob %s digest mismatch (computed %s)", domain.ErrValidation, digest, got)
		}
		written, err := dst.PutBlob(ctx, data)
		if err != nil {
			return fmt.Errorf("write target blob %s: %w", digest, err)
		}
		if written != digest {
			return fmt.Errorf("%w: target blob digest mismatch: want %s got %s", domain.ErrValidation, digest, written)
		}
		return nil
	}
	rc, err := ss.OpenBlob(ctx, digest)
	if err != nil {
		return fmt.Errorf("read source blob %s: %w", digest, err)
	}
	defer rc.Close()
	h := sha256.New()
	written, _, err := ds.PutBlobStream(ctx, io.TeeReader(rc, h))
	if err != nil {
		return fmt.Errorf("write target blob %s: %w", digest, err)
	}
	if got := store.Digest([sha256.Size]byte(h.Sum(nil))); got != digest {
		return fmt.Errorf("%w: source blob %s digest mismatch (computed %s)", domain.ErrValidation, digest, got)
	}
	if written != digest {
		return fmt.Errorf("%w: target blob digest mismatch: want %s got %s", domain.ErrValidation, digest, written)
	}
	return nil
}

// CopyAll migrates every dataset and media blob using DefaultOptions.
func CopyAll(ctx context.Context, src, dst ports.Store) (Report, error) {
	return CopyAllWithOptions(ctx, src, dst, DefaultOptions())
}

// CopyAllWithOptions migrates datasets, snapshots, media blobs, and optional idempotency keys / pending jobs.
func CopyAllWithOptions(ctx context.Context, src, dst ports.Store, opts Options) (Report, error) {
	datasets, err := src.ListDatasets(ctx)
	if err != nil {
		return Report{}, err
	}
	var total Report
	srcIdem, srcHasIdem := src.(idempotencyMigrator)
	dstIdem, dstHasIdem := dst.(idempotencyMigrator)

	for _, ds := range datasets {
		rep, err := CopyDataset(ctx, src, dst, ds.ID)
		if err != nil {
			return total, err
		}
		total.Datasets += rep.Datasets
		total.Records += rep.Records
		total.Tombstones += rep.Tombstones
		total.Conflicts += rep.Conflicts

		if opts.IncludeIdempotency && srcHasIdem && dstHasIdem {
			entries, err := srcIdem.ExportIdempotency(ctx, ds.ID)
			if err != nil {
				return total, err
			}
			if err := dstIdem.ImportIdempotency(ctx, ds.ID, entries); err != nil {
				return total, err
			}
			total.IdempotencyKeys += len(entries)
		}
	}

	if opts.IncludeMedia {
		n, err := CopyMedia(ctx, src, dst)
		if err != nil {
			return total, err
		}
		total.Blobs = n
	}

	if opts.IncludeJobs {
		if jl, ok := src.(jobLister); ok {
			jobs, err := jl.ListJobs(ctx)
			if err != nil {
				return total, err
			}
			for _, job := range jobs {
				if err := dst.Enqueue(ctx, job); err != nil {
					return total, err
				}
				total.Jobs++
			}
		}
	}

	return total, nil
}

// Verify compares src and dst fail-closed across datasets, Entity v3 fingerprints, bindings, records,
// tombstones, sync conflicts, and the optional tables selected by opts.
// It does not compare index definitions, dataset names, entity model bodies, or timestamps.
func Verify(ctx context.Context, src, dst ports.Store, opts Options) (VerifyReport, error) {
	srcDS, err := src.ListDatasets(ctx)
	if err != nil {
		return VerifyReport{}, err
	}
	dstDS, err := dst.ListDatasets(ctx)
	if err != nil {
		return VerifyReport{}, err
	}
	if len(srcDS) != len(dstDS) {
		return VerifyReport{}, fmt.Errorf("%w: dataset count mismatch (src=%d dst=%d)", domain.ErrValidation, len(srcDS), len(dstDS))
	}

	var rep VerifyReport
	srcIdem, srcHasIdem := src.(idempotencyMigrator)
	dstIdem, dstHasIdem := dst.(idempotencyMigrator)

	for _, ds := range srcDS {
		other, err := dst.GetDataset(ctx, ds.ID)
		if err != nil {
			return rep, fmt.Errorf("missing target dataset %q: %w", ds.ID, err)
		}
		if ds.EntityFingerprint != other.EntityFingerprint {
			return rep, fmt.Errorf("%w: dataset %q fingerprint mismatch (%s vs %s)", domain.ErrFingerprintMismatch, ds.ID, ds.EntityFingerprint, other.EntityFingerprint)
		}

		if err := verifyBindings(ds, other); err != nil {
			return rep, err
		}

		sSnap, err := src.ExportSnapshot(ctx, ds.ID, 0)
		if err != nil {
			return rep, err
		}
		dSnap, err := dst.ExportSnapshot(ctx, ds.ID, 0)
		if err != nil {
			return rep, err
		}
		if len(sSnap.Collections) != len(dSnap.Collections) {
			return rep, fmt.Errorf("%w: dataset %q collection count mismatch", domain.ErrValidation, ds.ID)
		}
		for col, sRows := range sSnap.Collections {
			dRows := dSnap.Collections[col]
			if len(sRows) != len(dRows) {
				return rep, fmt.Errorf("%w: dataset %q collection %q record count mismatch (%d vs %d)", domain.ErrValidation, ds.ID, col, len(sRows), len(dRows))
			}
			for i := range sRows {
				if sRows[i].ID != dRows[i].ID || sRows[i].Version != dRows[i].Version || sRows[i].Revision != dRows[i].Revision {
					return rep, fmt.Errorf("%w: dataset %q record %q metadata mismatch", domain.ErrValidation, ds.ID, sRows[i].ID)
				}
				if !sameJSON(sRows[i].Ancestry, dRows[i].Ancestry) {
					return rep, fmt.Errorf("%w: dataset %q record %q ancestry mismatch", domain.ErrValidation, ds.ID, sRows[i].ID)
				}
				sData, errS := json.Marshal(sRows[i].Data)
				dData, errD := json.Marshal(dRows[i].Data)
				if errS != nil || errD != nil || !bytes.Equal(sData, dData) {
					return rep, fmt.Errorf("%w: dataset %q collection %q record %q data mismatch", domain.ErrValidation, ds.ID, col, sRows[i].ID)
				}
			}
			rep.Records += len(sRows)
		}
		if len(sSnap.Tombstones) != len(dSnap.Tombstones) {
			return rep, fmt.Errorf("%w: dataset %q tombstone count mismatch (%d vs %d)", domain.ErrValidation, ds.ID, len(sSnap.Tombstones), len(dSnap.Tombstones))
		}
		for i := range sSnap.Tombstones {
			st, dt := sSnap.Tombstones[i], dSnap.Tombstones[i]
			if st.Collection != dt.Collection || st.ID != dt.ID || st.Revision != dt.Revision || st.Version != dt.Version || !sameJSON(st.Ancestry, dt.Ancestry) {
				return rep, fmt.Errorf("%w: dataset %q tombstone mismatch at %s/%s", domain.ErrValidation, ds.ID, st.Collection, st.ID)
			}
		}
		rep.Tombstones += len(sSnap.Tombstones)
		n, err := verifyConflicts(ctx, src, dst, ds.ID)
		if err != nil {
			return rep, err
		}
		rep.Conflicts += n
		rep.Datasets++

		if opts.IncludeIdempotency && srcHasIdem && dstHasIdem {
			sMap, err := srcIdem.ExportIdempotency(ctx, ds.ID)
			if err != nil {
				return rep, err
			}
			dMap, err := dstIdem.ExportIdempotency(ctx, ds.ID)
			if err != nil {
				return rep, err
			}
			if len(sMap) != len(dMap) {
				return rep, fmt.Errorf("%w: dataset %q idempotency count mismatch (%d vs %d)", domain.ErrValidation, ds.ID, len(sMap), len(dMap))
			}
			for k, v := range sMap {
				if dMap[k] != v {
					return rep, fmt.Errorf("%w: dataset %q idempotency key %q mismatch", domain.ErrValidation, ds.ID, k)
				}
			}
			rep.IdempotencyKeys += len(sMap)
		}
	}

	if opts.IncludeMedia {
		sBlobs, err := src.ListBlobs(ctx)
		if err != nil {
			return rep, err
		}
		dBlobs, err := dst.ListBlobs(ctx)
		if err != nil {
			return rep, err
		}
		if len(sBlobs) != len(dBlobs) {
			return rep, fmt.Errorf("%w: blob count mismatch (%d vs %d)", domain.ErrValidation, len(sBlobs), len(dBlobs))
		}
		for i, digest := range sBlobs {
			if dBlobs[i] != digest {
				return rep, fmt.Errorf("%w: blob digest mismatch (%s vs %s)", domain.ErrValidation, digest, dBlobs[i])
			}
			got, err := blobDigest(ctx, dst, digest)
			if err != nil {
				return rep, err
			}
			if got != digest {
				return rep, fmt.Errorf("%w: corrupted target blob %s", domain.ErrValidation, digest)
			}
		}
		rep.Blobs = len(sBlobs)
	}

	if opts.IncludeJobs {
		if src.Len() != dst.Len() {
			return rep, fmt.Errorf("%w: job queue length mismatch (%d vs %d)", domain.ErrValidation, src.Len(), dst.Len())
		}
		if err := verifyJobs(ctx, src, dst); err != nil {
			return rep, err
		}
		rep.Jobs = src.Len()
	}

	return rep, nil
}

func verifyBindings(src, dst domain.Dataset) error {
	if len(src.Bindings) != len(dst.Bindings) {
		return fmt.Errorf("%w: dataset %q binding count mismatch (%d vs %d)", domain.ErrValidation, src.ID, len(src.Bindings), len(dst.Bindings))
	}
	for name, b := range src.Bindings {
		o, ok := dst.Bindings[name]
		if !ok || b.Name != o.Name || b.Collection != o.Collection || b.HoneypotField != o.HoneypotField || !slices.Equal(b.AllowedFields, o.AllowedFields) {
			return fmt.Errorf("%w: dataset %q binding %q mismatch", domain.ErrValidation, src.ID, name)
		}
	}
	return nil
}

func verifyJobs(ctx context.Context, src, dst ports.Store) error {
	sl, okS := src.(jobLister)
	dl, okD := dst.(jobLister)
	if !okS || !okD {
		return fmt.Errorf("%w: store cannot list jobs for verification", domain.ErrValidation)
	}
	sJobs, err := sl.ListJobs(ctx)
	if err != nil {
		return err
	}
	dJobs, err := dl.ListJobs(ctx)
	if err != nil {
		return err
	}
	if len(sJobs) != len(dJobs) {
		return fmt.Errorf("%w: job queue length mismatch (%d vs %d)", domain.ErrValidation, len(sJobs), len(dJobs))
	}
	for i := range sJobs {
		if !bytes.Equal(jobDigest(sJobs[i]), jobDigest(dJobs[i])) {
			return fmt.Errorf("%w: job %d mismatch (src %q, dst %q)", domain.ErrValidation, i, sJobs[i].ID, dJobs[i].ID)
		}
	}
	return nil
}

// jobDigest canonicalizes a job so drivers that reformat JSON or fill CreatedAt still match.
func jobDigest(j domain.Job) []byte {
	var payload any
	if len(j.Payload) > 0 {
		if err := json.Unmarshal(j.Payload, &payload); err != nil {
			payload = string(j.Payload)
		}
	}
	j.Payload, _ = json.Marshal(payload)
	j.CreatedAt = time.Time{}
	out, _ := json.Marshal(j)
	return out
}

func computeDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// blobDigest computes the digest of a stored blob, streaming it when the store can.
func blobDigest(ctx context.Context, st ports.MediaStore, digest string) (string, error) {
	if bs, ok := st.(ports.BlobStreamStore); ok {
		rc, err := bs.OpenBlob(ctx, digest)
		if err != nil {
			return "", err
		}
		defer rc.Close()
		h := sha256.New()
		if _, err := io.Copy(h, rc); err != nil {
			return "", err
		}
		return store.Digest([sha256.Size]byte(h.Sum(nil))), nil
	}
	data, err := st.GetBlob(ctx, digest)
	if err != nil {
		return "", err
	}
	return computeDigest(data), nil
}
