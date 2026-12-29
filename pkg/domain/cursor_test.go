package domain

import (
	"context"
	"testing"
)

func TestImportCursor(t *testing.T) {
	snap := Snapshot{Revision: 9, Collections: map[string][]Record{"b": nil, "a": nil}}
	c := NewImportCursor(context.Background(), 2, snap)
	if c.Next(1) != 3 || c.Next(50) != 4 || c.Revision() != 4 {
		t.Fatal("local cursor")
	}
	k := NewImportCursor(WithPreservedRevisions(context.Background()), 2, snap)
	if k.Next(1) != 1 || k.Revision() != 9 {
		t.Fatal("preserved cursor")
	}
	if n := snap.CollectionNames(); n[0] != "a" || n[1] != "b" {
		t.Fatal(n)
	}
	if !(Tombstone{Version: 2, Revision: 1}).SameDeletion(Tombstone{Version: 2, Revision: 7}) || (Tombstone{Revision: 1}).SameDeletion(Tombstone{Revision: 2}) {
		t.Fatal("same deletion")
	}
}
