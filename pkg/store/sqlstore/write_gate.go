package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"

	"github.com/fastygo/server/internal/storeinit"
	"github.com/fastygo/server/pkg/domain"
)

// WriteGate controls admission of writes before the store opens a transaction
// or executes a write statement. Enter must respect ctx. On success, the store
// calls release after the transaction commits or rolls back, or after the
// standalone write finishes.
//
// The bounded wait is the responsibility of the implementation.
type WriteGate interface {
	Enter(ctx context.Context) (release func(), err error)
}

var (
	// ErrWriteGate is returned when a write gate rejects a write. It maps to HTTP 503.
	ErrWriteGate = domain.ErrWritePaused
	// ErrWriteGateTimeout is returned by PauseGate when a write waits longer than its limit.
	ErrWriteGateTimeout = fmt.Errorf("%w: write gate wait timed out", domain.ErrWritePaused)
	// ErrWriteGateReentry is returned when a write attempts to enter a gate it already holds.
	ErrWriteGateReentry = errors.New("sqlstore: write gate reentry")
)

// WriteGateError is a typed error returned when WriteGate.Enter fails.
type WriteGateError struct {
	Err error
}

func (e *WriteGateError) Error() string { return "sqlstore: write gate: " + e.Err.Error() }

// Unwrap returns the gate sentinel and the original cause.
func (e *WriteGateError) Unwrap() []error { return []error{ErrWriteGate, e.Err} }

// Option configures a Store created by NewWithOptions or a driver constructor
// that accepts options.
type Option func(*options)

type options struct {
	writeGate WriteGate
}

// WithWriteGate sets the gate shared by all writes of the store, including
// initial migrations. A nil gate keeps the store's default behavior.
func WithWriteGate(gate WriteGate) Option {
	return func(o *options) {
		if isNilGate(gate) {
			gate = nil
		}
		o.writeGate = gate
	}
}

func isNilGate(gate WriteGate) bool {
	if gate == nil {
		return true
	}
	v := reflect.ValueOf(gate)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

// NewWithOptions is like New and applies opts before running the initial migrations.
func NewWithOptions(ctx context.Context, db *sql.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if db == nil || dialect == nil {
		return nil, fmt.Errorf("%w: db and dialect are required", domain.ErrValidation)
	}
	var o options
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	if o.writeGate == nil {
		if prelude := storeinit.Prelude(ctx); prelude != nil {
			if err := prelude(ctx); err != nil {
				return nil, err
			}
		}
		return New(ctx, db, dialect)
	}
	s := &Store{db: db, dialect: dialect, writeGate: o.writeGate}
	if err := s.Migrate(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

type writeLeaseKey struct{}

type writeLease struct {
	store  *Store
	gate   WriteGate
	active atomic.Bool
}

func activeLease(ctx context.Context) *writeLease {
	if ctx == nil {
		return nil
	}
	l, _ := ctx.Value(writeLeaseKey{}).(*writeLease)
	if l != nil && l.active.Load() {
		return l
	}
	return nil
}

// withWrite is the only place where the store enters its write gate.
// fn must finish all transactions, including rollback, before it returns.
func (s *Store) withWrite(ctx context.Context, fn func(context.Context) error) (err error) {
	if l := activeLease(ctx); l != nil && l.store == s {
		return &WriteGateError{Err: ErrWriteGateReentry}
	}
	release, err := s.writeGate.Enter(ctx)
	if err != nil {
		return preserveContextError(ctx, &WriteGateError{Err: err})
	}
	l := &writeLease{store: s, gate: s.writeGate}
	l.active.Store(true)
	defer func() {
		l.active.Store(false)
		if release != nil {
			release()
		}
	}()
	return fn(context.WithValue(ctx, writeLeaseKey{}, l))
}

// writeTx is the single entry point for starting a write transaction.
func (s *Store) writeTx(ctx context.Context, opts *sql.TxOptions, fn func(context.Context, *sql.Tx) error) error {
	if s.writeGate == nil {
		return s.runWriteTx(ctx, opts, fn)
	}
	return s.withWrite(ctx, func(ctx context.Context) error {
		return s.runWriteTx(ctx, opts, fn)
	})
}

func (s *Store) runWriteTx(ctx context.Context, opts *sql.TxOptions, fn func(context.Context, *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(ctx, tx)
}

// writeExec runs a standalone write, or joins the current transaction.
func (s *Store) writeExec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if s.writeGate == nil || inTx(ctx) {
		return s.conn(ctx).ExecContext(ctx, query, args...)
	}
	var res sql.Result
	err := s.withWrite(ctx, func(ctx context.Context) error {
		var err error
		res, err = s.db.ExecContext(ctx, query, args...)
		return err
	})
	return res, err
}

// migrationExec executes one migration statement. Migrate holds the gate for
// the entire migration, so this helper does not enter it again.
func (s *Store) migrationExec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if s.writeGate != nil && !inTx(ctx) {
		if l := activeLease(ctx); l == nil || l.store != s {
			return nil, &WriteGateError{Err: errors.New("migration statement outside write gate")}
		}
	}
	return s.db.ExecContext(ctx, query, args...)
}

// migrationTx starts a transaction under the gate already held by Migrate.
func (s *Store) migrationTx(ctx context.Context, fn func(context.Context) error) (err error) {
	if s.writeGate == nil {
		return s.WithinTx(ctx, fn)
	}
	defer func(original context.Context) { err = preserveContextError(original, err) }(ctx)
	if inTx(ctx) {
		return fn(ctx)
	}
	if l := activeLease(ctx); l == nil || l.store != s {
		return &WriteGateError{Err: errors.New("migration transaction outside write gate")}
	}
	return s.runWriteTx(ctx, nil, func(ctx context.Context, tx *sql.Tx) error {
		return s.withinTx(ctx, tx, fn)
	})
}

type readOnlyTxKey struct{}

// guardedConnection rejects writes that do not hold this store's write gate.
type guardedConnection struct {
	sqlExecer
	store   *Store
	allowed bool
	lease   *writeLease
}

func (c guardedConnection) check() error {
	if !c.allowed || c.lease == nil || !c.lease.active.Load() {
		return &WriteGateError{Err: errors.New("write attempted outside write gate")}
	}
	return nil
}

func (c guardedConnection) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	return c.sqlExecer.ExecContext(ctx, query, args...)
}
