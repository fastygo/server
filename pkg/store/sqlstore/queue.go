package sqlstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

var _ ports.LeasedQueue = (*Store)(nil)

const jobSelect = `SELECT j.seq, j.id, j.dataset_id, j.topic, j.payload_json, j.created_at,
	COALESCE(s.attempts, 0), COALESCE(s.dead, 0), COALESCE(s.last_error, ''), COALESCE(s.idem_key, '')
	FROM fastygo_jobs j LEFT JOIN fastygo_job_state s ON s.seq = j.seq`

func scanJob(sc scanner) (int64, domain.Job, error) {
	var seq int64
	var job domain.Job
	var payload, created string
	var dead int
	err := sc.Scan(&seq, &job.ID, &job.DatasetID, &job.Topic, &payload, &created, &job.Attempts, &dead, &job.LastError, &job.IdempotencyKey)
	if payload != "" {
		job.Payload = json.RawMessage(payload)
	}
	job.CreatedAt = parseTime(created)
	job.Dead = dead != 0
	return seq, job, err
}

func idemHash(job domain.Job) any {
	if job.IdempotencyKey == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(job.DatasetID + "\x00" + job.IdempotencyKey))
	return hex.EncodeToString(sum[:])
}

func (s *Store) enqueue(ctx context.Context, job domain.Job) error {
	ex := s.conn(ctx)
	hash := idemHash(job)
	if hash != nil {
		var n int
		if err := ex.QueryRowContext(ctx, s.q("SELECT COUNT(*) FROM fastygo_job_state WHERE idem_hash = ?"), hash).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
	}
	payload := string(job.Payload)
	if payload == "" {
		payload = "null"
	}
	insert := s.q(`INSERT INTO fastygo_jobs (id, dataset_id, topic, payload_json, created_at) VALUES (?, ?, ?, ?, ?)`)
	args := []any{job.ID, job.DatasetID, job.Topic, payload, formatTime(job.CreatedAt)}
	var seq int64
	if s.dialect.Name() == "postgres" {
		if err := ex.QueryRowContext(ctx, insert+" RETURNING seq", args...).Scan(&seq); err != nil {
			return err
		}
	} else {
		res, err := ex.ExecContext(ctx, insert, args...)
		if err != nil {
			return err
		}
		if seq, err = res.LastInsertId(); err != nil {
			return err
		}
	}
	dead := 0
	if job.Dead {
		dead = 1
	}
	_, err := ex.ExecContext(ctx, s.q(`INSERT INTO fastygo_job_state (seq, attempts, available_at, lease_token, dead, last_error, idem_hash, idem_key)
		VALUES (?, ?, 0, '', ?, ?, ?, ?)`), seq, job.Attempts, dead, job.LastError, hash, job.IdempotencyKey)
	return err
}

func (s *Store) deleteJob(ctx context.Context, seq int64) error {
	ex := s.conn(ctx)
	if _, err := ex.ExecContext(ctx, s.q("DELETE FROM fastygo_job_state WHERE seq = ?"), seq); err != nil {
		return err
	}
	_, err := ex.ExecContext(ctx, s.q("DELETE FROM fastygo_jobs WHERE seq = ?"), seq)
	return err
}

func (s *Store) Claim(ctx context.Context, opts ports.ClaimOptions) (domain.Job, bool, error) {
	var out domain.Job
	found := false
	err := s.WithinTx(ctx, func(ctx context.Context) error {
		ex := s.conn(ctx)
		// Adopt jobs written before lease state existed.
		if _, err := ex.ExecContext(ctx, `INSERT INTO fastygo_job_state (seq, attempts, available_at, lease_token, dead, last_error, idem_hash, idem_key)
			SELECT j.seq, 0, 0, '', 0, '', NULL, '' FROM fastygo_jobs j
			WHERE NOT EXISTS (SELECT 1 FROM fastygo_job_state s WHERE s.seq = j.seq)`); err != nil {
			return err
		}
		now := opts.Now.UnixNano()
		if opts.MaxAttempts > 0 {
			if _, err := ex.ExecContext(ctx, s.q(`UPDATE fastygo_job_state SET dead = 1, lease_token = '', last_error = 'lease expired'
				WHERE dead = 0 AND available_at <= ? AND attempts >= ?`), now, opts.MaxAttempts); err != nil {
				return err
			}
		}
		query := jobSelect + " WHERE s.dead = 0 AND s.available_at <= ?"
		args := []any{now}
		if len(opts.Topics) > 0 {
			query += " AND j.topic IN (?" + strings.Repeat(", ?", len(opts.Topics)-1) + ")"
			for _, t := range opts.Topics {
				args = append(args, t)
			}
		}
		seq, job, err := scanJob(ex.QueryRowContext(ctx, s.q(query+" ORDER BY j.seq ASC LIMIT 1"), args...))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var raw [16]byte
		_, _ = rand.Read(raw[:])
		job.LeaseToken = hex.EncodeToString(raw[:])
		job.Attempts++
		if _, err := ex.ExecContext(ctx, s.q("UPDATE fastygo_job_state SET attempts = ?, available_at = ?, lease_token = ? WHERE seq = ?"),
			job.Attempts, opts.Now.Add(opts.Lease).UnixNano(), job.LeaseToken, seq); err != nil {
			return err
		}
		out, found = job, true
		return nil
	})
	return out, found, err
}

func (s *Store) leased(ctx context.Context, job domain.Job) (int64, int, error) {
	var seq int64
	var attempts int
	if job.LeaseToken == "" {
		return 0, 0, fmt.Errorf("%w: job %q is not leased", domain.ErrVersionConflict, job.ID)
	}
	err := s.conn(ctx).QueryRowContext(ctx, s.q("SELECT seq, attempts FROM fastygo_job_state WHERE lease_token = ?"), job.LeaseToken).Scan(&seq, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, fmt.Errorf("%w: lease for job %q was lost", domain.ErrVersionConflict, job.ID)
	}
	return seq, attempts, err
}

func (s *Store) Ack(ctx context.Context, job domain.Job) error {
	return s.WithinTx(ctx, func(ctx context.Context) error {
		seq, _, err := s.leased(ctx, job)
		if err != nil {
			return err
		}
		return s.deleteJob(ctx, seq)
	})
}

func (s *Store) Retry(ctx context.Context, job domain.Job, opts ports.RetryOptions) (bool, error) {
	dead := false
	err := s.WithinTx(ctx, func(ctx context.Context) error {
		seq, attempts, err := s.leased(ctx, job)
		if err != nil {
			return err
		}
		flag := 0
		if opts.MaxAttempts > 0 && attempts >= opts.MaxAttempts {
			dead, flag = true, 1
		}
		_, err = s.conn(ctx).ExecContext(ctx, s.q("UPDATE fastygo_job_state SET available_at = ?, lease_token = '', dead = ?, last_error = ? WHERE seq = ?"),
			opts.Now.Add(opts.Delay).UnixNano(), flag, opts.Error, seq)
		return err
	})
	return dead, err
}

func (s *Store) DeadLetters(ctx context.Context) ([]domain.Job, error) {
	return s.listJobs(ctx, jobSelect+" WHERE s.dead = 1 ORDER BY j.seq ASC")
}

func (s *Store) listJobs(ctx context.Context, query string) ([]domain.Job, error) {
	rows, err := s.conn(ctx).QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Job, 0)
	for rows.Next() {
		_, job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

func (s *Store) Requeue(ctx context.Context, datasetID, id string) error {
	return s.WithinTx(ctx, func(ctx context.Context) error {
		ex := s.conn(ctx)
		var seq int64
		err := ex.QueryRowContext(ctx, s.q(`SELECT j.seq FROM fastygo_jobs j JOIN fastygo_job_state s ON s.seq = j.seq
			WHERE j.dataset_id = ? AND j.id = ? AND s.dead = 1 ORDER BY j.seq LIMIT 1`), datasetID, id).Scan(&seq)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: dead job %q", domain.ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		_, err = ex.ExecContext(ctx, s.q("UPDATE fastygo_job_state SET dead = 0, attempts = 0, available_at = 0, lease_token = '' WHERE seq = ?"), seq)
		return err
	})
}
