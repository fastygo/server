package sqlstore

import (
	"context"
	"database/sql"
	"errors"
)

func (s *Store) rowLocks() bool {
	n := s.dialect.Name()
	return n == "postgres" || n == "mariadb"
}

// queueTx runs a job queue operation without the dataset writer lock.
// Row-locking databases rely on locks taken on individual job state rows.
func (s *Store) queueTx(ctx context.Context, fn func(context.Context) error) error {
	if inTx(ctx) {
		return fn(ctx)
	}
	var opts *sql.TxOptions
	if s.rowLocks() {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !s.rowLocks() {
		if err := s.lockWriters(ctx, tx, nil); err != nil {
			return err
		}
	}
	if err := fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) forUpdate() string {
	if s.rowLocks() {
		return " FOR UPDATE"
	}
	return ""
}

// lockNextJob locks the oldest matching job state row that no other consumer holds.
func (s *Store) lockNextJob(ctx context.Context, where string, args ...any) (int64, bool, error) {
	query := "SELECT s.seq FROM fastygo_job_state s WHERE " + where + " ORDER BY s.seq ASC LIMIT 1"
	if s.rowLocks() {
		query += " FOR UPDATE SKIP LOCKED"
	}
	var seq int64
	err := s.conn(ctx).QueryRowContext(ctx, s.q(query), args...).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return seq, err == nil, err
}

// adoptJobs creates lease state for jobs written before lease state existed.
func (s *Store) adoptJobs(ctx context.Context) error {
	ex := s.conn(ctx)
	var seq int64
	err := ex.QueryRowContext(ctx, `SELECT j.seq FROM fastygo_jobs j WHERE NOT EXISTS (SELECT 1 FROM fastygo_job_state s WHERE s.seq = j.seq) LIMIT 1`).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	insert, suffix := "INSERT INTO", " ON CONFLICT (seq) DO NOTHING"
	if s.dialect.Name() == "mariadb" {
		insert, suffix = "INSERT IGNORE INTO", ""
	}
	_, err = ex.ExecContext(ctx, insert+` fastygo_job_state (seq, attempts, available_at, lease_token, dead, last_error, idem_hash, idem_key)
		SELECT j.seq, 0, 0, '', 0, '', NULL, '' FROM fastygo_jobs j
		WHERE NOT EXISTS (SELECT 1 FROM fastygo_job_state s WHERE s.seq = j.seq)`+suffix)
	return err
}

// expireJobs dead-letters jobs whose leases expired after their last attempt.
func (s *Store) expireJobs(ctx context.Context, now int64, maxAttempts int) error {
	for {
		seq, ok, err := s.lockNextJob(ctx, "s.dead = 0 AND s.available_at <= ? AND s.attempts >= ?", now, maxAttempts)
		if err != nil || !ok {
			return err
		}
		if _, err := s.conn(ctx).ExecContext(ctx, s.q(`UPDATE fastygo_job_state SET dead = 1, lease_token = '', last_error = 'lease expired' WHERE seq = ?`), seq); err != nil {
			return err
		}
	}
}
