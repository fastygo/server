package migrate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func conflictsOf(ctx context.Context, st ports.Store, datasetID string) ([]domain.SyncConflict, error) {
	cs, ok := st.(ports.ConflictStore)
	if !ok {
		return nil, nil
	}
	list, err := cs.ListSyncConflicts(ctx, datasetID)
	if err != nil {
		return nil, fmt.Errorf("list sync conflicts %q: %w", datasetID, err)
	}
	return list, nil
}

func verifyConflicts(ctx context.Context, src, dst ports.Store, datasetID string) (int, error) {
	s, err := conflictsOf(ctx, src, datasetID)
	if err != nil {
		return 0, err
	}
	d, err := conflictsOf(ctx, dst, datasetID)
	if err != nil {
		return 0, err
	}
	if len(s) != len(d) {
		return 0, fmt.Errorf("%w: dataset %q sync conflict count mismatch (%d vs %d)", domain.ErrValidation, datasetID, len(s), len(d))
	}
	order := func(a, b domain.SyncConflict) int {
		return strings.Compare(a.Collection+"/"+a.ID, b.Collection+"/"+b.ID)
	}
	slices.SortFunc(s, order)
	slices.SortFunc(d, order)
	for i := range s {
		if !sameJSON(s[i], d[i]) {
			return 0, fmt.Errorf("%w: dataset %q sync conflict %s/%s mismatch", domain.ErrValidation, datasetID, s[i].Collection, s[i].ID)
		}
	}
	return len(s), nil
}

// sameJSON compares two values after normalizing their JSON encoding.
func sameJSON(a, b any) bool {
	norm := func(v any) []byte {
		raw, _ := json.Marshal(v)
		var out any
		_ = json.Unmarshal(raw, &out)
		raw, _ = json.Marshal(out)
		return raw
	}
	return bytes.Equal(norm(a), norm(b))
}
