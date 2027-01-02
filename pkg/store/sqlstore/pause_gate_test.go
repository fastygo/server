package sqlstore_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/factory"
	"github.com/fastygo/server/pkg/store/sqlite"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

func TestWriteGateConstructors(t *testing.T) {
	ctx := context.Background()
	g := sqlstore.NewPauseGate(0)
	resume, err := g.Pause(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()

	path := filepath.Join(t.TempDir(), "paused.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	constructors := map[string]func() error{
		"sqlstore": func() error {
			_, err := sqlstore.NewWithOptions(ctx, db, sqlite.Dialect{}, sqlstore.WithWriteGate(g))
			return err
		},
		"sqlite": func() error {
			st, err := sqlite.OpenWithOptions(ctx, path, sqlstore.WithWriteGate(g))
			if err == nil {
				st.Close()
			}
			return err
		},
		"factory": func() error {
			_, err := factory.OpenWithOptions(ctx, "sqlite://"+path, sqlstore.WithWriteGate(g))
			return err
		},
	}
	for name, open := range constructors {
		if err := open(); !errors.Is(err, sqlstore.ErrWriteGateTimeout) {
			t.Errorf("%s with paused gate: %v", name, err)
		}
	}
	var tables int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name LIKE 'fastygo_%'").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatalf("paused gate allowed initial migration: %d tables", tables)
	}
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode == "wal" {
		t.Fatal("paused gate allowed WAL initialization")
	}

	resume()
	for name, open := range constructors {
		if err := open(); err != nil {
			t.Errorf("%s after resume: %v", name, err)
		}
	}

	var typedNil *sqlstore.PauseGate
	for _, dsn := range []string{":memory:", "file:" + path, "sqlite://" + path} {
		st, err := factory.OpenWithOptions(ctx, dsn, sqlstore.WithWriteGate(typedNil), nil)
		if err != nil {
			t.Fatalf("%s: %v", dsn, err)
		}
		sqlst := st.(*sqlstore.Store)
		if err := sqlst.SaveDataset(ctx, domain.Dataset{ID: "ds", Name: "ds"}); err != nil {
			t.Fatal(err)
		}
		sqlst.Close()
	}
	if _, err := factory.OpenWithOptions(ctx, "memory://", sqlstore.WithWriteGate(g)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("memory store with gate: %v", err)
	}
	if _, err := factory.OpenWithOptions(ctx, "memory://"); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlstore.NewWithOptions(ctx, nil, sqlite.Dialect{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("nil db: %v", err)
	}
}

func TestPauseGateReentryAndCanceledPause(t *testing.T) {
	ctx := context.Background()
	var observed []time.Duration
	g := sqlstore.NewPauseGate(time.Second, sqlstore.WithPauseObserver(func(d time.Duration) { observed = append(observed, d) }))
	st, err := sqlite.OpenWithOptions(ctx, ":memory:", sqlstore.WithWriteGate(g))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var escaped context.Context
	err = st.WithinTx(ctx, func(tx context.Context) error {
		escaped = tx
		if _, err := g.Enter(tx); !errors.Is(err, sqlstore.ErrWriteGateReentry) {
			return errors.New("PauseGate did not reject reentry")
		}
		if _, err := g.Pause(tx); !errors.Is(err, sqlstore.ErrWriteGateReentry) {
			return errors.New("PauseGate allowed Pause from its own write")
		}
		c, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
		defer cancel()
		if _, err := g.Pause(c); !errors.Is(err, context.DeadlineExceeded) {
			return errors.New("Pause did not stop at its deadline")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(observed) != 1 {
		t.Fatalf("observed %d pauses, want 1", len(observed))
	}

	// A completed transaction no longer holds the gate.
	release, err := g.Enter(escaped)
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()

	resume, err := g.Pause(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := g.Pause(c); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("concurrent pause: %v", err)
	}
	resume()
	if len(observed) != 2 {
		t.Fatalf("observed %d pauses, want 2", len(observed))
	}
}
