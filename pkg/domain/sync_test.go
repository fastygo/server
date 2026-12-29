package domain

import (
	"errors"
	"testing"
)

func TestSyncOrdering(t *testing.T) {
	legacy := Tombstone{Revision: 5}
	r := Record{Version: 2, Revision: 4}
	if !legacy.Supersedes(r) || legacy.Supersedes(Record{Revision: 6}) || legacy.NextVersion() != 6 {
		t.Fatal("legacy tombstone ordering")
	}
	if !legacy.NewerThan(Tombstone{Revision: 4}) || legacy.NewerThan(Tombstone{Revision: 9, Version: 1}) {
		t.Fatal("legacy tombstone comparison")
	}
	tb := Tombstone{Revision: 1, Version: 2}
	if !tb.Supersedes(r) || tb.NextVersion() != 3 || !tb.NewerThan(Tombstone{Version: 1, Revision: 9}) {
		t.Fatal("versioned tombstone ordering")
	}
	if (Record{}).ContentHash() != (Record{Data: map[string]any{}}).ContentHash() {
		t.Fatal("nil and empty data differ")
	}
	if (Record{Data: map[string]any{"f": func() {}}}).ContentHash() == "" {
		t.Fatal("empty hash")
	}
	var e error = &SyncConflictError{}
	if !errors.Is(e, ErrVersionConflict) || e.Error() != ErrVersionConflict.Error() {
		t.Fatal(e)
	}
}
