package domain

import (
	"context"
	"errors"
	"testing"
)

func edit(prev Record, field string, value any) Record {
	next := prev
	next.Version++
	next.Data = map[string]any{}
	for k, v := range prev.Data {
		next.Data[k] = v
	}
	if value == nil {
		delete(next.Data, field)
	} else {
		next.Data[field] = value
	}
	next.Ancestry = NextAncestry(prev, next)
	return next
}

func TestMergeRecord(t *testing.T) {
	base := Record{ID: "r", Collection: "c", Version: 1, Data: map[string]any{"a": "1", "b": "1"}}
	local := edit(base, "a", "2")
	remote := edit(base, "b", nil)

	merged, d, err := MergeRecord(local, remote, SyncCausal)
	if err != nil || d != MergeApply || merged.Data["a"] != "2" || merged.Version != 3 {
		t.Fatalf("merge: %+v %v %v", merged, d, err)
	}
	if _, ok := merged.Data["b"]; ok {
		t.Fatal("removed field came back")
	}
	again, _, _ := MergeRecord(remote, local, SyncCausal)
	if again.State() != merged.State() {
		t.Fatal("merge is not symmetric")
	}
	if _, d, _ := MergeRecord(local, local, SyncCausal); d != MergeSkip {
		t.Fatal("replay")
	}
	if _, _, err := MergeRecord(merged, remote, SyncCausal); !errors.Is(err, ErrVersionConflict) {
		t.Fatal("ancestor not stale")
	}
	legacy := Record{ID: "r", Collection: "c", Version: 1, Data: map[string]any{"a": "x"}}
	if _, _, err := MergeRecord(local, legacy, SyncCausal); !errors.Is(err, ErrVersionConflict) {
		t.Fatal("legacy older record not stale")
	}
	other := edit(legacy, "a", "y")
	other = edit(other, "a", "z")
	if _, d, _ := MergeRecord(other, local, SyncCausal); d != MergeConflict {
		t.Fatal("unrelated lower branch should conflict")
	}
	reborn := edit(base, "b", "9")
	reborn.Ancestry.Origin = 2
	if _, d, _ := MergeRecord(local, reborn, SyncCausal); d != MergeConflict {
		t.Fatal("different incarnations merged")
	}
	if got, d, _ := MergeRecord(local, other, SyncMirror); d != MergeApply || got.Version != other.Version {
		t.Fatal("mirror")
	}
}

func TestAncestryHelpers(t *testing.T) {
	if SyncModeOf(context.Background()) != SyncCausal || SyncModeOf(WithSyncMode(context.Background(), SyncMirror)) != SyncMirror {
		t.Fatal("mode")
	}
	r := Record{ID: "r", Collection: "c", Version: 1, Data: map[string]any{"a": 0}}
	for i := 1; i <= MaxAncestry+5; i++ {
		r = edit(r, "a", i)
	}
	if n := len(r.Ancestry.History); n != MaxAncestry {
		t.Fatalf("history %d", n)
	}
	var none *Ancestry
	if none.Normalize() != nil || none.Clone() != nil || none.field("a") != 0 || none.origin() != 0 {
		t.Fatal("nil ancestry")
	}
	if RecreatedAncestry(Tombstone{}, 2) != nil {
		t.Fatal("legacy tombstone")
	}
	if len(r.Ancestry.Normalize().History) != MaxAncestry {
		t.Fatal("normalize")
	}
}

func TestDecideDeleteAndResolve(t *testing.T) {
	base := Record{ID: "r", DatasetID: "d", Collection: "c", Version: 1, Data: map[string]any{"a": "1"}}
	local := edit(base, "a", "2")
	remote := edit(base, "a", "3")
	tb := Tombstone{ID: "r", Collection: "c", Version: remote.Version, Revision: 1, Ancestry: DeletedAncestry(remote)}
	if DecideDelete(base, tb, SyncCausal) != MergeApply || DecideDelete(local, tb, SyncCausal) != MergeConflict {
		t.Fatal("delete decisions")
	}
	if DecideDelete(local, tb, SyncMirror) != MergeApply || DecideDelete(edit(local, "a", "4"), Tombstone{Version: 1}, SyncCausal) != MergeSkip {
		t.Fatal("legacy delete decisions")
	}
	c := NewDeleteConflict(local, tb)
	res, ok := ResolveRecord(local, c)
	if !ok || DecideDelete(res, tb, SyncCausal) != MergeSkip {
		t.Fatal("resolved delete")
	}
	if _, ok := ResolveRecord(res, c); ok {
		t.Fatal("resolved twice")
	}
	rc := NewSyncConflict(base, remote)
	res, ok = ResolveRecord(base, rc)
	if !ok || res.Version != 3 || res.Ancestry.Fields["a"] != 3 {
		t.Fatalf("resolve: %+v", res)
	}
	if _, ok := ResolveRecord(res, rc); ok {
		t.Fatal("resolved twice")
	}
	foreign := Record{ID: "r", Collection: "c", Version: 1, Data: map[string]any{"z": 1}}
	ft := Tombstone{ID: "r", Collection: "c", Version: 1, Revision: 1, Ancestry: DeletedAncestry(foreign)}
	if DecideDelete(foreign, Tombstone{Version: 1, Ancestry: DeletedAncestry(base)}, SyncCausal) != MergeConflict {
		t.Fatal("unrelated delete")
	}
	plain := Record{ID: "r", Collection: "c", Version: 5, Data: map[string]any{"a": 1}}
	if DecideDelete(plain, ft, SyncCausal) != MergeSkip {
		t.Fatal("old unrelated delete")
	}
}
