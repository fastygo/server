package service

import (
	"context"
	"fmt"
	"sort"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

// MissingMount is a dataset whose schema fits a registered module that is not mounted on it.
type MissingMount struct {
	DatasetID string `json:"datasetId"`
	Module    string `json:"module"`
}

// MissingMounts lists compatible dataset and module pairs that were not mounted.
func (s *CoreService) MissingMounts(ctx context.Context) ([]MissingMount, error) {
	s.mu.RLock()
	mods := map[string]ports.DatasetModule{}
	for name, m := range s.modules {
		if dm, ok := m.(ports.DatasetModule); ok {
			mods[name] = dm
		}
	}
	s.mu.RUnlock()
	if len(mods) == 0 {
		return nil, nil
	}
	all, err := s.datasets.ListDatasets(ctx)
	if err != nil {
		return nil, err
	}
	var out []MissingMount
	for _, ds := range all {
		if len(ds.EntityModel) == 0 {
			continue
		}
		model, err := s.getModel(ctx, ds.ID)
		if err != nil {
			return nil, err
		}
		for name, dm := range mods {
			if s.IsMounted(ds.ID, name) {
				continue
			}
			if _, err := dm.Bind(model); err == nil {
				out = append(out, MissingMount{DatasetID: ds.ID, Module: name})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DatasetID != out[j].DatasetID {
			return out[i].DatasetID < out[j].DatasetID
		}
		return out[i].Module < out[j].Module
	})
	return out, nil
}

// IsMounted reports whether module is mounted on datasetID in this process.
func (s *CoreService) IsMounted(datasetID, module string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.mounts[datasetID][module]
	return ok
}

// RequireMounts makes actions of dataset modules fail on datasets where the module is not mounted.
func (s *CoreService) RequireMounts() {
	s.mu.Lock()
	s.requireMounts = true
	s.mu.Unlock()
}

func notMounted(datasetID, module string) error {
	return fmt.Errorf("%w: module %q is not mounted on dataset %q; call MountModule at startup", domain.ErrValidation, module, datasetID)
}
