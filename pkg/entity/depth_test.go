package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/fastygo/server/pkg/domain"
)

func entityNested(depth int, objects bool) (any, map[string]any) {
	var v any = json.Number("1")
	schema := map[string]any{"type": "integer"}
	for i := 0; i < depth; i++ {
		if objects {
			v = map[string]any{"a": v}
			schema = map[string]any{"type": "object", "properties": map[string]any{"a": schema}}
		} else {
			v = []any{v}
			schema = map[string]any{"type": "array", "items": schema}
		}
	}
	return v, schema
}

func TestEntityDataDepthLimits(t *testing.T) {
	for _, objects := range []bool{false, true} {
		for _, depth := range []int{domain.MaxNestingDepth, domain.MaxNestingDepth + 1} {
			t.Run(fmt.Sprintf("objects=%v/%d", objects, depth), func(t *testing.T) {
				v, schema := entityNested(depth, objects)
				_, copyErr := deepCopyPortable(v)
				_, eqErr := portableEqual(v, v, 0)
				_, canonErr := canonicalJSON(v)
				for name, err := range map[string]error{
					"copy": copyErr, "equal": eqErr, "canonical": canonErr,
					"subschema": validateJSONSubschema(schema, v),
					"enum":      validateJSONSubschema(map[string]any{"enum": []any{v}}, v),
				} {
					if depth <= domain.MaxNestingDepth {
						if err != nil {
							t.Errorf("%s: %v", name, err)
						}
					} else if !errors.Is(err, domain.ErrValidation) {
						t.Errorf("%s: got %v, want ErrValidation", name, err)
					}
				}

				model := Model{Collections: []Collection{{Name: "items", Fields: []Field{{Name: "v", Type: "json"}}}}}
				// The containing record adds one level.
				legacyErr := model.ValidateRecord("items", map[string]any{"v": v}, false)
				if !errors.Is(legacyErr, domain.ErrValidation) {
					t.Errorf("legacy record: got %v, want ErrValidation", legacyErr)
				}

				defaults := Model{Collections: []Collection{{Name: "items", Fields: []Field{{Name: "v", Type: "json", HasDefault: true, Default: v}}}}}
				_, defaultErr := defaults.ValidateRecordMode("items", map[string]any{}, ModeCreate)
				if depth > domain.MaxNestingDepth && !errors.Is(defaultErr, domain.ErrValidation) {
					t.Errorf("default: got %v, want ErrValidation", defaultErr)
				}
			})
		}
	}

	cycle := []any{nil}
	cycle[0] = cycle
	legacy := Model{Collections: []Collection{{Name: "items", Fields: []Field{{Name: "v", Type: "json", HasDefault: true, Default: cycle}}}}}
	for _, data := range []map[string]any{{}, {"v": cycle}} {
		if err := legacy.ValidateRecord("items", data, false); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("legacy cyclic data: %v", err)
		}
	}
	if err := legacy.ValidateRecord("items", map[string]any{"v": []any{1.5, "x"}}, false); err != nil {
		t.Errorf("legacy shallow data: %v", err)
	}

	f := domain.FilterEq("v", "1")
	col := Collection{Name: "items", Fields: []Field{{Name: "v", Type: "string"}}}
	for i := 0; i < domain.MaxFilterDepth; i++ {
		f = domain.FilterNot(f)
	}
	if err := col.validateFilterNode(f); err != nil {
		t.Fatal(err)
	}
	f = domain.FilterNot(f)
	if err := col.validateFilterNode(f); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("schema filter: %v", err)
	}
}
