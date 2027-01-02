package entity_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

func requirePortableValidation(t *testing.T, err error) {
	t.Helper()
	if err != nil && !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected domain.ErrValidation, got %T: %v", err, err)
	}
}

func FuzzPortableJSON(f *testing.F) {
	valid, invalid := portableJSONCases()
	for _, s := range append(append([]string{}, valid...), invalid...) {
		f.Add([]byte(s), int64(1), float64(1))
	}
	f.Add([]byte{}, int64(0), float64(0))
	f.Add([]byte{0xff}, entity.MaxSafeInt+1, math.NaN())
	f.Add([]byte(`[null, false, -1, ["a", {"b": 2}]]`), int64(-1), math.Inf(1))

	f.Fuzz(func(t *testing.T, raw []byte, n int64, fl float64) {
		requirePortableValidation(t, entity.CheckPortable([]any{n}))
		requirePortableValidation(t, entity.CheckPortable(map[string]any{"n": fl, "s": string(raw)}))
		requirePortableValidation(t, entity.CheckPortable(json.Number(raw)))

		v, err := entity.ParsePortableJSON(raw)
		if err != nil {
			requirePortableValidation(t, err)
			if v != nil {
				t.Fatalf("value returned with error: %#v", v)
			}
			return
		}
		if !json.Valid(raw) {
			t.Fatalf("accepted invalid JSON: %q", raw)
		}
		if err := entity.CheckPortable(v); err != nil {
			t.Fatalf("parsed value is not portable: %v", err)
		}
		encoded, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		back, err := entity.ParsePortableJSON(encoded)
		if err != nil {
			t.Fatalf("re-encoded value rejected: %v (%s)", err, encoded)
		}
		if !reflect.DeepEqual(v, back) {
			t.Fatalf("round trip mismatch: %#v != %#v", v, back)
		}
		again, err := json.Marshal(back)
		if err != nil || !bytes.Equal(encoded, again) {
			t.Fatalf("encoding is not stable: %s != %s (%v)", encoded, again, err)
		}
	})
}

func TestPortableJSONNestingLimit(t *testing.T) {
	for _, objects := range []bool{false, true} {
		for _, depth := range []int{10000, 10001, 100000} {
			open, close := "[", "]"
			if objects {
				open, close = "{\"a\":", "}"
			}
			raw := []byte(strings.Repeat(open, depth) + "0" + strings.Repeat(close, depth))
			v, err := entity.ParsePortableJSON(raw)
			if depth == 10000 {
				if err != nil {
					t.Fatalf("objects=%v depth=%d: %v", objects, depth, err)
				}
				if err := entity.CheckPortable(v); err != nil {
					t.Fatalf("CheckPortable objects=%v depth=%d: %v", objects, depth, err)
				}
				continue
			}
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("ParsePortableJSON objects=%v depth=%d: got %v, want ErrValidation", objects, depth, err)
			}
			var nested any = int64(0)
			for i := 0; i < depth; i++ {
				if objects {
					nested = map[string]any{"a": nested}
				} else {
					nested = []any{nested}
				}
			}
			if err := entity.CheckPortable(nested); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("CheckPortable objects=%v depth=%d: got %v, want ErrValidation", objects, depth, err)
			}
		}
	}
	cycle := map[string]any{}
	cycle["self"] = cycle
	if err := entity.CheckPortable(cycle); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("cyclic value: got %v, want ErrValidation", err)
	}
	array := make([]any, 1)
	array[0] = array
	if err := entity.CheckPortable(array); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("cyclic array: got %v, want ErrValidation", err)
	}
}
