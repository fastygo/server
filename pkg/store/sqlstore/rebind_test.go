package sqlstore_test

import (
	"testing"

	"github.com/fastygo/server/pkg/store/sqlstore"
)

type pgStub struct{}

func (pgStub) Name() string                       { return "postgres" }
func (pgStub) DriverName() string                 { return "pgx" }
func (pgStub) Bind(i int) string                  { return sqlstore.DollarBind(i) }
func (pgStub) DDL() []string                      { return nil }
func (pgStub) UpsertDatasetSQL() string           { return "" }
func (pgStub) UpsertRecordSQL() string            { return "" }
func (pgStub) UpsertTombstoneSQL() string         { return "" }
func (pgStub) InsertIdempotencyIgnoreSQL() string { return "" }
func (pgStub) UpsertMediaBlobSQL() string         { return "" }
func (pgStub) IsUniqueViolation(error) bool       { return false }

func TestRebindIgnoresQuotedQuestionMarks(t *testing.T) {
	q := `SELECT id FROM fastygo_records WHERE dataset_id = ? AND data_json != '?' AND collection = ?`
	got := sqlstore.Rebind(q, pgStub{})
	want := `SELECT id FROM fastygo_records WHERE dataset_id = $1 AND data_json != '?' AND collection = $2`
	if got != want {
		t.Fatalf("Rebind mismatch:\n got: %s\nwant: %s", got, want)
	}
}
