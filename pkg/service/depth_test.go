package service

import (
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

func TestRedactResultDepthLimit(t *testing.T) {
	build := func(depth int) any {
		var v any = "leaf"
		for i := 0; i < depth; i++ {
			if i%2 == 0 {
				v = []any{v}
			} else {
				v = map[string]any{"a": v}
			}
		}
		return v
	}
	model := entity.Model{Collections: []entity.Collection{{Name: "items"}}}
	if _, err := redactResult(model, build(domain.MaxNestingDepth)); err != nil {
		t.Fatal(err)
	}
	cycle := map[string]any{}
	cycle["self"] = cycle
	type pointer struct{ Next *pointer }
	p := &pointer{}
	p.Next = p
	for name, v := range map[string]any{
		"deep":    build(domain.MaxNestingDepth + 1),
		"cycle":   cycle,
		"pointer": p,
		"record":  []domain.Record{{Collection: "items", Data: cycle}},
	} {
		out, err := redactResult(model, v)
		if !errors.Is(err, domain.ErrValidation) || out != nil {
			t.Errorf("%s: output returned=%v, err=%v", name, out != nil, err)
		}
	}
}
