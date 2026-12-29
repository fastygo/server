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
func redactResult(model entity.Model, v any) any {
	if v == nil {
		return nil
	}
	return redactValue(model, reflect.ValueOf(v)).Interface()
}

func redactValue(model entity.Model, v reflect.Value) reflect.Value {
	if v.Type() == recordType {
		rec := v.Interface().(domain.Record)
		col, ok := model.CollectionByName(rec.Collection)
		if !ok {
			rec.Data = map[string]any{}
		} else {
			rec = redact(col, rec)
		}
		return reflect.ValueOf(rec)
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(redactValue(model, v.Elem()))
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(redactValue(model, v.Elem()))
		return out
	case reflect.Slice:
		if v.IsNil() || v.Type().Elem().Kind() == reflect.Uint8 {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(redactValue(model, v.Index(i)))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), redactValue(model, iter.Value()))
		}
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			if out.Field(i).CanSet() {
				out.Field(i).Set(redactValue(model, v.Field(i)))
			}
		}
		return out
	}
	return v
}
