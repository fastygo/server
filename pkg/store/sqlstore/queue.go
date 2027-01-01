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

func (s *Store) Claim(ctx context.Context, opts ports.ClaimOptions) (_ domain.Job, _ bool, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	var out domain.Job
	found := false
	err := s.queueTx(ctx, func(ctx context.Context) error {
		ex := s.conn(ctx)
		if err := s.adoptJobs(ctx); err != nil {
			return err
		}
		now := opts.Now.UnixNano()
		if opts.MaxAttempts > 0 {
			if err := s.expireJobs(ctx, now, opts.MaxAttempts); err != nil {
				return err
			}
		}
		where := "s.dead = 0 AND s.available_at <= ?"
		args := []any{now}
		if opts.MaxAttempts > 0 {
			where += " AND s.attempts < ?"
			args = append(args, opts.MaxAttempts)
		}
		if len(opts.Topics) > 0 {
			where += " AND EXISTS (SELECT 1 FROM fastygo_jobs j WHERE j.seq = s.seq AND j.topic IN (?" + strings.Repeat(", ?", len(opts.Topics)-1) + "))"
			for _, t := range opts.Topics {
				args = append(args, t)
			}
		}
		seq, ok, err := s.lockNextJob(ctx, where, args...)
		if err != nil || !ok {
			return err
		}
		_, job, err := scanJob(ex.QueryRowContext(ctx, s.q(jobSelect+" WHERE j.seq = ?"), seq))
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
	err := s.conn(ctx).QueryRowContext(ctx, s.q("SELECT seq, attempts FROM fastygo_job_state WHERE lease_token = ?"+s.forUpdate()), job.LeaseToken).Scan(&seq, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, fmt.Errorf("%w: lease for job %q was lost", domain.ErrVersionConflict, job.ID)
	}
	return seq, attempts, err
}

func (s *Store) Ack(ctx context.Context, job domain.Job) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.queueTx(ctx, func(ctx context.Context) error {
		seq, _, err := s.leased(ctx, job)
		if err != nil {
			return err
		}
		return s.deleteJob(ctx, seq)
	})
}

func (s *Store) Retry(ctx context.Context, job domain.Job, opts ports.RetryOptions) (_ bool, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	dead := false
	err := s.queueTx(ctx, func(ctx context.Context) error {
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

func (s *Store) DeadLetters(ctx context.Context) (_ []domain.Job, contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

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

func (s *Store) Requeue(ctx context.Context, datasetID, id string) (contextResultErr error) {
	defer func(original context.Context) { contextResultErr = preserveContextError(original, contextResultErr) }(ctx)

	return s.queueTx(ctx, func(ctx context.Context) error {
		ex := s.conn(ctx)
		var seq int64
		err := ex.QueryRowContext(ctx, s.q(`SELECT s.seq FROM fastygo_job_state s
			WHERE s.dead = 1 AND EXISTS (SELECT 1 FROM fastygo_jobs j WHERE j.seq = s.seq AND j.dataset_id = ? AND j.id = ?)
			ORDER BY s.seq LIMIT 1`+s.forUpdate()), datasetID, id).Scan(&seq)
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
