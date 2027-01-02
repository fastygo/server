package domain

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// MaxAncestry bounds how many prior states a record remembers.
const MaxAncestry = 64

// SyncMode selects how snapshot imports treat records that already exist locally.
type SyncMode string

const (
	// SyncCausal uses record ancestry to apply descendants, merge disjoint edits and report conflicts.
	SyncCausal SyncMode = "causal"
	// SyncMirror orders records by version only, for a replica fed by a single writer.
	SyncMirror SyncMode = "mirror"
)

type syncModeKey struct{}

// WithSyncMode sets the SyncMode of snapshot imports run with ctx.
func WithSyncMode(ctx context.Context, mode SyncMode) context.Context {
	return context.WithValue(ctx, syncModeKey{}, mode)
}

// SyncModeOf returns the SyncMode set on ctx, SyncCausal by default.
func SyncModeOf(ctx context.Context) SyncMode {
	if ctx != nil {
		if m, ok := ctx.Value(syncModeKey{}).(SyncMode); ok && m != "" {
			return m
		}
	}
	return SyncCausal
}

// RecordState identifies one version of a record by its content.
type RecordState struct {
	Version int64  `json:"version"`
	Hash    string `json:"hash"`
}

// Ancestry is the bounded history of a record.
type Ancestry struct {
	// History lists prior states the record descends from, ordered by version.
	History []RecordState `json:"history,omitempty"`
	// Fields maps each changed top-level field to the version that last changed it.
	Fields map[string]int64 `json:"fields,omitempty"`
	// Origin is the first version of the current incarnation after a delete and re-create.
	Origin int64 `json:"origin,omitempty"`
}

// State returns the identity of r's current version.
func (r Record) State() RecordState {
	return RecordState{Version: r.Version, Hash: r.ContentHash()[:16]}
}

// Clone copies a so stored and returned values never share memory.
func (a *Ancestry) Clone() *Ancestry {
	if a == nil {
		return nil
	}
	return &Ancestry{History: slices.Clone(a.History), Fields: maps.Clone(a.Fields), Origin: a.Origin}
}

// Normalize returns a bounded, ordered copy of an imported ancestry.
func (a *Ancestry) Normalize() *Ancestry {
	if a == nil {
		return nil
	}
	return &Ancestry{History: joinHistory(a.History), Fields: maps.Clone(a.Fields), Origin: a.Origin}
}

func (a *Ancestry) history() []RecordState {
	if a == nil {
		return nil
	}
	return a.History
}

func (a *Ancestry) has(s RecordState) bool { return slices.Contains(a.history(), s) }

func (a *Ancestry) field(name string) int64 {
	if a == nil {
		return 0
	}
	return a.Fields[name]
}

func (a *Ancestry) origin() int64 {
	if a == nil {
		return 0
	}
	return a.Origin
}

func joinHistory(lists ...[]RecordState) []RecordState {
	var out []RecordState
	for _, l := range lists {
		out = append(out, l...)
	}
	slices.SortFunc(out, func(x, y RecordState) int {
		if x.Version != y.Version {
			if x.Version < y.Version {
				return -1
			}
			return 1
		}
		return strings.Compare(x.Hash, y.Hash)
	})
	out = slices.Compact(out)
	if len(out) > MaxAncestry {
		out = out[len(out)-MaxAncestry:]
	}
	return out
}

func fieldHash(data map[string]any, name string) string {
	v, ok := data[name]
	if !ok {
		return ""
	}
	return Record{Data: map[string]any{"": v}}.ContentHash()
}

func fieldNames(records ...Record) []string {
	set := map[string]struct{}{}
	for _, r := range records {
		for k := range r.Data {
			set[k] = struct{}{}
		}
		if r.Ancestry != nil {
			for k := range r.Ancestry.Fields {
				set[k] = struct{}{}
			}
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// NextAncestry returns the ancestry of next, a local edit of prev.
func NextAncestry(prev, next Record) *Ancestry {
	a := prev.Ancestry.Clone()
	if a == nil {
		a = &Ancestry{}
	}
	if a.Fields == nil {
		a.Fields = map[string]int64{}
	}
	for _, f := range fieldNames(prev, next) {
		if fieldHash(prev.Data, f) != fieldHash(next.Data, f) {
			a.Fields[f] = next.Version
		}
	}
	a.History = joinHistory(a.History, []RecordState{prev.State()})
	return a
}

// DeletedAncestry returns the ancestry a tombstone keeps for the deleted record r.
func DeletedAncestry(r Record) *Ancestry {
	return &Ancestry{History: joinHistory(r.Ancestry.history(), []RecordState{r.State()}), Origin: r.Ancestry.origin()}
}

// RecreatedAncestry returns the ancestry of a record re-created at version after t.
func RecreatedAncestry(t Tombstone, version int64) *Ancestry {
	if t.Ancestry == nil {
		return nil
	}
	return &Ancestry{History: slices.Clone(t.Ancestry.History), Origin: version}
}

func stale(local, remote Record) error {
	return fmt.Errorf("%w: snapshot record %s/%s version %d is behind local %d", ErrVersionConflict, remote.Collection, remote.ID, remote.Version, local.Version)
}

func checkMergeDepth(local, remote Record) error {
	if err := CheckDataDepth(remote.Data); err != nil {
		return err
	}
	return CheckDataDepth(local.Data)
}

// MergeRecord decides how an incoming snapshot record combines with the local record of the same ID.
// On MergeApply the returned record is the one to store.
func MergeRecord(local, remote Record, mode SyncMode) (Record, MergeDecision, error) {
	if mode != SyncMirror {
		if err := checkMergeDepth(local, remote); err != nil {
			return Record{}, MergeConflict, err
		}
	}
	if mode == SyncMirror {
		d, err := DecideMerge(local, remote)
		return remote, d, err
	}
	ls, rs := local.State(), remote.State()
	if ls == rs {
		return local, MergeSkip, nil
	}
	if remote.Version > local.Version && remote.Ancestry.has(ls) {
		return remote, MergeApply, nil
	}
	if local.Ancestry.has(rs) {
		return local, MergeSkip, stale(local, remote)
	}
	base, ok := commonAncestor(local.Ancestry, remote.Ancestry)
	if !ok {
		if remote.Version < local.Version && !remote.Ancestry.overlaps(local.Ancestry) {
			return local, MergeSkip, stale(local, remote)
		}
		return local, MergeConflict, nil
	}
	if local.Ancestry.origin() != remote.Ancestry.origin() || base.Version < local.Ancestry.origin() {
		return local, MergeConflict, nil
	}
	merged, ok := mergeFields(local, remote, base.Version)
	if !ok {
		return local, MergeConflict, nil
	}
	return merged, MergeApply, nil
}

// overlaps reports whether a and other both track history over a shared version range.
func (a *Ancestry) overlaps(other *Ancestry) bool {
	x, y := a.history(), other.history()
	if len(x) == 0 || len(y) == 0 {
		return false
	}
	return x[len(x)-1].Version >= y[0].Version
}

func commonAncestor(a, b *Ancestry) (RecordState, bool) {
	seen := map[RecordState]bool{}
	for _, s := range a.history() {
		seen[s] = true
	}
	var best RecordState
	found := false
	for _, s := range b.history() {
		if seen[s] && (!found || s.Version > best.Version) {
			best, found = s, true
		}
	}
	return best, found
}

func mergeFields(local, remote Record, base int64) (Record, bool) {
	data := map[string]any{}
	fields := map[string]int64{}
	for _, f := range fieldNames(local, remote) {
		lf, rf := local.Ancestry.field(f), remote.Ancestry.field(f)
		from := local
		if fieldHash(local.Data, f) != fieldHash(remote.Data, f) {
			lc, rc := lf > base, rf > base
			switch {
			case lc && !rc:
			case rc && !lc:
				from = remote
			default:
				return Record{}, false
			}
		}
		if v, ok := from.Data[f]; ok {
			data[f] = v
		}
		if stamp := max(lf, rf); stamp > 0 {
			fields[f] = stamp
		}
	}
	out := successor(local, remote)
	out.Data = data
	out.Ancestry.Fields = fields
	return out, true
}

// successor builds the next version of local that also descends from remote.
func successor(local, remote Record) Record {
	out := local
	out.Version = max(local.Version, remote.Version) + 1
	out.UpdatedAt = time.Now().UTC()
	out.Ancestry = &Ancestry{
		History: joinHistory(local.Ancestry.history(), remote.Ancestry.history(), []RecordState{local.State(), remote.State()}),
		Origin:  local.Ancestry.origin(),
	}
	if local.Ancestry != nil {
		out.Ancestry.Fields = maps.Clone(local.Ancestry.Fields)
	}
	return out
}

// ResolveRecord returns the local record as the successor of a resolved conflict's remote side.
// ok is false when local already descends from remote.
func ResolveRecord(local Record, c SyncConflict) (Record, bool) {
	if c.RemoteDeleted {
		h := c.Remote.Ancestry.history()
		if len(h) == 0 || local.Ancestry.has(h[len(h)-1]) {
			return local, false
		}
		out := successor(local, c.Remote)
		out.Ancestry.History = joinHistory(local.Ancestry.history(), h, []RecordState{local.State()})
		return out, true
	}
	rs := c.Remote.State()
	if local.State() == rs || local.Ancestry.has(rs) {
		return local, false
	}
	out := successor(local, c.Remote)
	if out.Ancestry.Fields == nil {
		out.Ancestry.Fields = map[string]int64{}
	}
	for _, f := range fieldNames(local, c.Remote) {
		if fieldHash(local.Data, f) != fieldHash(c.Remote.Data, f) {
			out.Ancestry.Fields[f] = out.Version
		}
	}
	return out, true
}

// DecideDelete decides whether tombstone t removes the local record r.
func DecideDelete(r Record, t Tombstone, mode SyncMode) MergeDecision {
	if mode == SyncMirror || len(t.Ancestry.history()) == 0 {
		if t.Supersedes(r) {
			return MergeApply
		}
		return MergeSkip
	}
	if t.Ancestry.has(r.State()) {
		return MergeApply
	}
	h := t.Ancestry.History
	if r.Ancestry.has(h[len(h)-1]) {
		return MergeSkip
	}
	if _, ok := commonAncestor(r.Ancestry, t.Ancestry); ok {
		return MergeConflict
	}
	if r.Version > t.Version && !t.Ancestry.overlaps(r.Ancestry) {
		return MergeSkip
	}
	return MergeConflict
}

// NewDeleteConflict builds a conflict entry for a divergent remote deletion.
func NewDeleteConflict(local Record, t Tombstone) SyncConflict {
	c := NewSyncConflict(local, Record{ID: t.ID, DatasetID: local.DatasetID, Collection: t.Collection, Version: t.Version, Revision: t.Revision, UpdatedAt: t.DeletedAt, Ancestry: t.Ancestry})
	c.RemoteDeleted = true
	return c
}
