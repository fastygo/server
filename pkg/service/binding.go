package service

import (
	"context"
	"fmt"
	"reflect"
	"sort"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/ports"
)

type ownedGuard struct {
	module string
	guard  ports.WriteGuard
}

// MountModule validates a registered module against a dataset schema,
// creates its indexes, and activates its write guards.
func (s *CoreService) MountModule(ctx context.Context, p domain.Principal, datasetID, module string) error {
	if err := requireOn(p, datasetID, domain.CapSchemaWrite); err != nil {
		return err
	}
	s.mu.RLock()
	mod, ok := s.modules[module]
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: module %q", domain.ErrNotFound, module)
	}
	dm, ok := mod.(ports.DatasetModule)
	if !ok {
		return fmt.Errorf("%w: module %q cannot be mounted on a dataset", domain.ErrValidation, module)
	}
	var binding ports.ModuleBinding
	err := s.WithinTx(scoped(ctx, datasetID), func(ctx context.Context) error {
		model, err := s.getModel(ctx, datasetID)
		if err != nil {
			return err
		}
		if binding, err = dm.Bind(model); err != nil {
			return err
		}
		for _, spec := range binding.Indexes {
			if err := s.ensureIndex(ctx, datasetID, spec); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.setBinding(datasetID, module, binding)
	return nil
}

func (s *CoreService) setBinding(datasetID, module string, b ports.ModuleBinding) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mounts[datasetID] == nil {
		s.mounts[datasetID] = map[string]ports.ModuleBinding{}
	}
	s.mounts[datasetID][module] = b
}

// rebind validates mounted modules against a replacement schema.
func (s *CoreService) rebind(datasetID string, model entity.Model) (map[string]ports.ModuleBinding, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	next := map[string]ports.ModuleBinding{}
	for name := range s.mounts[datasetID] {
		b, err := s.modules[name].(ports.DatasetModule).Bind(model)
		if err != nil {
			return nil, err
		}
		next[name] = b
	}
	return next, nil
}

func (s *CoreService) applyRebind(ctx context.Context, datasetID string, next map[string]ports.ModuleBinding) error {
	for _, b := range next {
		for _, spec := range b.Indexes {
			if err := s.ensureIndex(ctx, datasetID, spec); err != nil {
				return err
			}
		}
	}
	for name, b := range next {
		s.setBinding(datasetID, name, b)
	}
	return nil
}

func (s *CoreService) guards(ctx context.Context, datasetID, collection string) []ownedGuard {
	scope, inAction := scopeOf(ctx, datasetID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ownedGuard
	for name, b := range s.mounts[datasetID] {
		if inAction && scope.module == name {
			continue
		}
		for _, g := range b.Guards {
			if g.Collection == collection {
				out = append(out, ownedGuard{name, g})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].module < out[j].module })
	return out
}

func managedErr(module, what string) error {
	return fmt.Errorf("%w: %s is managed by module %q", domain.ErrForbidden, what, module)
}

func (s *CoreService) guardCreate(ctx context.Context, datasetID, collection string, data map[string]any) (map[string]any, error) {
	gs := s.guards(ctx, datasetID, collection)
	if len(gs) == 0 {
		return data, nil
	}
	out := make(map[string]any, len(data)+1)
	for k, v := range data {
		out[k] = v
	}
	for _, g := range gs {
		if g.guard.Managed {
			return nil, managedErr(g.module, "collection "+collection)
		}
		for field, fg := range g.guard.Fields {
			if len(fg.LockedWhen) > 0 {
				continue
			}
			v, present := out[field]
			if !present || v == nil {
				if len(fg.Initial) > 0 {
					out[field] = fg.Initial[0]
				}
				continue
			}
			str, _ := domain.IndexValue(v)
			allowed := false
			for _, init := range fg.Initial {
				allowed = allowed || init == str
			}
			if !allowed {
				return nil, managedErr(g.module, "field "+collection+"."+field)
			}
		}
	}
	return out, nil
}

func (s *CoreService) guardPatch(ctx context.Context, existing domain.Record, patch map[string]any) error {
	for _, g := range s.guards(ctx, existing.DatasetID, existing.Collection) {
		if g.guard.Managed {
			return managedErr(g.module, "collection "+existing.Collection)
		}
		for field, fg := range g.guard.Fields {
			v, present := patch[field]
			if !present || reflect.DeepEqual(v, existing.Data[field]) {
				continue
			}
			locked := true
			for k, want := range fg.LockedWhen {
				if got, _ := domain.IndexValue(existing.Data[k]); got != want {
					locked = false
				}
			}
			if locked {
				return managedErr(g.module, "field "+existing.Collection+"."+field)
			}
		}
	}
	return nil
}

func (s *CoreService) guardDelete(ctx context.Context, datasetID, collection string) error {
	for _, g := range s.guards(ctx, datasetID, collection) {
		if g.guard.Managed {
			return managedErr(g.module, "collection "+collection)
		}
	}
	return nil
}

// checkAction rejects actions of a mounted module on an incompatible schema.
func (s *CoreService) checkAction(ctx context.Context, datasetID, module string) error {
	s.mu.RLock()
	_, mounted := s.mounts[datasetID][module]
	dm, ok := s.modules[module].(ports.DatasetModule)
	required := s.requireMounts
	s.mu.RUnlock()
	if mounted || !ok {
		return nil
	}
	if required {
		return notMounted(datasetID, module)
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return err
	}
	_, err = dm.Bind(model)
	return err
}
