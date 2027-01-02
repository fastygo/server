package service

import (
	"context"
	"fmt"
	"reflect"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

func requireOn(p domain.Principal, datasetID string, cap domain.Capability) error {
	if p == nil {
		return domain.ErrUnauthorized
	}
	if !domain.CanOn(p, datasetID, cap) {
		return fmt.Errorf("%w: missing %s on dataset %q", domain.ErrForbidden, cap, datasetID)
	}
	return nil
}

type actionScopeKey struct{}

// actionScope marks calls made from inside a module action.
type actionScope struct {
	module    string
	datasetID string
	internal  bool // module code sees unredacted data; the result is redacted afterwards
}

func scopeOf(ctx context.Context, datasetID string) (actionScope, bool) {
	s, ok := ctx.Value(actionScopeKey{}).(actionScope)
	return s, ok && s.datasetID == datasetID
}

func canPII(ctx context.Context, p domain.Principal, datasetID string) bool {
	if s, ok := scopeOf(ctx, datasetID); ok && s.internal {
		return true
	}
	return domain.CanOn(p, datasetID, domain.CapPIIRead)
}

func redact(col entity.Collection, rec domain.Record) domain.Record {
	if col.PII {
		rec.Data = map[string]any{}
		return rec
	}
	rec.Data = col.StripPII(rec.Data)
	return rec
}

func checkPIIWrite(ctx context.Context, p domain.Principal, datasetID string, col entity.Collection, data map[string]any) error {
	if canPII(ctx, p, datasetID) {
		return nil
	}
	if col.PII {
		return fmt.Errorf("%w: collection %q requires %s", domain.ErrForbidden, col.Name, domain.CapPIIRead)
	}
	for _, f := range col.Fields {
		if _, present := data[f.Name]; present && f.IsPII() {
			return fmt.Errorf("%w: field %q requires %s", domain.ErrForbidden, f.Name, domain.CapPIIRead)
		}
	}
	return nil
}

func visible(ctx context.Context, p domain.Principal, col entity.Collection, rec domain.Record) domain.Record {
	if canPII(ctx, p, rec.DatasetID) {
		return rec
	}
	return redact(col, rec)
}

func (s *CoreService) checkSnapshotPII(ctx context.Context, p domain.Principal, datasetID string) error {
	if domain.CanOn(p, datasetID, domain.CapPIIRead) {
		return nil
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return err
	}
	for _, col := range model.Collections {
		if col.HasPII() {
			return fmt.Errorf("%w: snapshot of dataset %q requires %s", domain.ErrForbidden, datasetID, domain.CapPIIRead)
		}
	}
	return nil
}

var recordType = reflect.TypeOf(domain.Record{})

// redactResult returns a copy of v with PII removed from every embedded record.
func redactResult(model entity.Model, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	out, err := redactValue(model, reflect.ValueOf(v), 0, 0)
	if err != nil {
		return nil, err
	}
	return out.Interface(), nil
}

func redactValue(model entity.Model, v reflect.Value, depth, steps int) (reflect.Value, error) {
	limitErr := func() (reflect.Value, error) {
		return reflect.Value{}, fmt.Errorf("%w: nesting exceeds %d", domain.ErrValidation, domain.MaxNestingDepth)
	}
	switch v.Kind() {
	case reflect.Slice, reflect.Map:
		if !v.IsNil() && !(v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8) {
			if depth >= domain.MaxNestingDepth {
				return limitErr()
			}
		}
	}
	if steps > 4*domain.MaxNestingDepth {
		return limitErr()
	}
	if v.Type() == recordType {
		rec := v.Interface().(domain.Record)
		col, ok := model.CollectionByName(rec.Collection)
		if !ok {
			rec.Data = map[string]any{}
		} else {
			rec = redact(col, rec)
		}
		if err := domain.CheckDataDepth(rec.Data); err != nil {
			return reflect.Value{}, err
		}
		return reflect.ValueOf(rec), nil
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v, nil
		}
		out := reflect.New(v.Type()).Elem()
		child, err := redactValue(model, v.Elem(), depth, steps+1)
		if err != nil {
			return reflect.Value{}, err
		}
		out.Set(child)
		return out, nil
	case reflect.Pointer:
		if v.IsNil() {
			return v, nil
		}
		out := reflect.New(v.Type().Elem())
		child, err := redactValue(model, v.Elem(), depth, steps+1)
		if err != nil {
			return reflect.Value{}, err
		}
		out.Elem().Set(child)
		return out, nil
	case reflect.Slice:
		if v.IsNil() || v.Type().Elem().Kind() == reflect.Uint8 {
			return v, nil
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			child, err := redactValue(model, v.Index(i), depth+1, steps+1)
			if err != nil {
				return reflect.Value{}, err
			}
			out.Index(i).Set(child)
		}
		return out, nil
	case reflect.Map:
		if v.IsNil() {
			return v, nil
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			child, err := redactValue(model, iter.Value(), depth+1, steps+1)
			if err != nil {
				return reflect.Value{}, err
			}
			out.SetMapIndex(iter.Key(), child)
		}
		return out, nil
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			if out.Field(i).CanSet() {
				child, err := redactValue(model, v.Field(i), depth, steps+1)
				if err != nil {
					return reflect.Value{}, err
				}
				out.Field(i).Set(child)
			}
		}
		return out, nil
	}
	return v, nil
}
