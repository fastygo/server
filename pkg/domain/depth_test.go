package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func depthFilter(kind string, depth int) Filter {
	f := FilterEq("owner", "u1")
	for i := 0; i < depth; i++ {
		switch kind {
		case OpAnd:
			f = FilterAnd(f)
		case OpOr:
			f = FilterOr(f)
		case OpNot:
			f = FilterNot(f)
		default:
			switch i % 3 {
			case 0:
				f = FilterAnd(f)
			case 1:
				f = FilterOr(f)
			default:
				f = FilterNot(f)
			}
		}
	}
	return f
}

func depthFilterJSON(kind string, depth int) string {
	var open, close []string
	for i := 0; i < depth; i++ {
		op := kind
		if kind == "mixed" {
			op = []string{OpAnd, OpOr, OpNot}[i%3]
		}
		if op == OpNot {
			open = append(open, "{\"op\":\"not\",\"child\":")
			close = append(close, "}")
		} else {
			open = append(open, "{\"op\":\""+op+"\",\"children\":[")
			close = append(close, "]}")
		}
	}
	var b strings.Builder
	for _, s := range open {
		b.WriteString(s)
	}
	b.WriteString("{\"op\":\"contains\",\"field\":\"owner\",\"value\":\"\"}")
	for i := len(close) - 1; i >= 0; i-- {
		b.WriteString(close[i])
	}
	return b.String()
}

func TestFilterDepthLimit(t *testing.T) {
	for _, kind := range []string{OpAnd, OpOr, OpNot, "mixed"} {
		for _, depth := range []int{MaxFilterDepth - 1, MaxFilterDepth, MaxFilterDepth + 1, 2000} {
			t.Run(fmt.Sprintf("%s/%d", kind, depth), func(t *testing.T) {
				f := depthFilter(kind, depth)
				raw := []byte(depthFilterJSON(kind, depth))
				var direct Filter
				directErr := json.Unmarshal(raw, &direct)
				_, listErr := DecodeListQuery([]byte("{\"filters\":[" + string(raw) + "]}"))
				_, marshalErr := json.Marshal(f)
				var agg AggregateSpec
				aggErr := json.Unmarshal([]byte("{\"where\":"+string(raw)+",\"metrics\":[{\"alias\":\"cnt\",\"op\":\"count\"}]}"), &agg)
				spec := AggregateSpec{Where: &f, Metrics: []AggregateMetric{{Alias: "cnt", Op: AggCount}}}
				errs := map[string]error{
					"validate": f.Validate(), "direct decode": directErr, "list decode": listErr,
					"marshal": marshalErr, "aggregate decode": aggErr, "aggregate validate": spec.Validate(),
					"list validate": (ListQuery{Predicates: []Filter{f}}).ValidateFilters(),
				}
				for name, err := range errs {
					if depth <= MaxFilterDepth {
						if err != nil {
							t.Errorf("%s: %v", name, err)
						}
					} else if !errors.Is(err, ErrValidation) {
						t.Errorf("%s: got %v, want ErrValidation", name, err)
					}
				}
				data := map[string]any{"owner": "u1"}
				if depth <= MaxFilterDepth {
					if got := f.Fields(); !reflect.DeepEqual(got, []string{"owner"}) {
						t.Errorf("fields: %v", got)
					}
					if got := spec.ReferencedFields(); !reflect.DeepEqual(got, []string{"owner"}) {
						t.Errorf("aggregate fields: %v", got)
					}
				} else {
					if f.Matches(data) {
						t.Error("too-deep filter matched")
					}
					if got := f.Fields(); len(got) != 0 {
						t.Errorf("too-deep filter fields: %v", got)
					}
					if got := spec.ReferencedFields(); len(got) != 0 {
						t.Errorf("too-deep aggregate fields: %v", got)
					}
				}
			})
		}
	}

	cycle := &Filter{Op: OpNot}
	cycle.Child = cycle
	if !cycle.matchesInvalidForTest() {
		t.Fatal("cyclic filter was not rejected")
	}
}

func (f Filter) matchesInvalidForTest() bool {
	_, err := json.Marshal(f)
	return errors.Is(f.Validate(), ErrValidation) && errors.Is(err, ErrValidation) && !f.Matches(nil) && len(f.Fields()) == 0
}

func TestFilterJSONCompatibility(t *testing.T) {
	f := Filter{Op: OpNe, Field: "owner", Value: "u1"}
	if err := json.Unmarshal([]byte("null"), &f); err != nil {
		t.Fatal(err)
	}
	if f.Field != "owner" {
		t.Fatalf("null changed filter: %+v", f)
	}
	if err := json.Unmarshal([]byte("{\"value\":\"u2\"}"), &f); err != nil {
		t.Fatal(err)
	}
	if f.Op != OpNe || f.Field != "owner" || f.Value != "u2" {
		t.Fatalf("merge: %+v", f)
	}
	var syntax *json.SyntaxError
	if err := json.Unmarshal([]byte("{"), &f); !errors.As(err, &syntax) {
		t.Fatalf("syntax error: %v", err)
	}
	var typ *json.UnmarshalTypeError
	if err := json.Unmarshal([]byte("{\"field\":1}"), &f); !errors.As(err, &typ) {
		t.Fatalf("type error: %v", err)
	}
}

func nestedData(depth int) any {
	var v any = int64(1)
	for i := 0; i < depth; i++ {
		if i%2 == 0 {
			v = []any{v}
		} else {
			v = map[string]any{"a": v}
		}
	}
	return v
}

func TestRecordDataDepthLimit(t *testing.T) {
	cycle := map[string]any{}
	cycle["self"] = cycle
	cases := []struct {
		name string
		data map[string]any
		bad  bool
	}{
		{"at limit", map[string]any{"v": nestedData(MaxNestingDepth - 1)}, false},
		{"above limit", map[string]any{"v": nestedData(MaxNestingDepth)}, true},
		{"cycle", cycle, true},
		{"legacy types", map[string]any{"a": []string{"x"}, "b": 1.5, "c": map[string]int{"x": 1}}, false},
	}
	type node struct{ Next *node }
	n := &node{}
	n.Next = n
	cases = append(cases, struct {
		name string
		data map[string]any
		bad  bool
	}{"typed cycle", map[string]any{"v": n}, true})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Record{ID: "1", DatasetID: "a", Collection: "items", Version: 1, Data: tc.data}
			snap := Snapshot{SchemaVersion: SnapshotSchemaVersion, DatasetID: "a", EntityFingerprint: "3:0123456789", Collections: map[string][]Record{"items": {r}}}
			errs := []error{CheckDataDepth(tc.data), r.Validate(), snap.Validate(), (IntakeEnvelope{SourceDatasetID: "a", Payload: tc.data}).Validate()}
			local := Record{Data: map[string]any{"v": "local"}, Version: 1}
			_, _, err := MergeRecord(local, r, SyncCausal)
			errs = append(errs, err)
			_, err = DecideMerge(local, r)
			errs = append(errs, err)
			for i, err := range errs {
				if tc.bad != errors.Is(err, ErrValidation) || (!tc.bad && err != nil) {
					t.Errorf("check %d: got %v, want validation error=%v", i, err, tc.bad)
				}
			}
			if h := r.ContentHash(); h == "" {
				t.Error("empty content hash")
			}
		})
	}
}

func TestCursorAndJSONDepth(t *testing.T) {
	for _, depth := range []int{MaxNestingDepth, MaxNestingDepth + 1} {
		raw := []byte(strings.Repeat("[", depth) + "0" + strings.Repeat("]", depth))
		err := CheckJSONDepth(raw)
		if (depth > MaxNestingDepth) != errors.Is(err, ErrValidation) {
			t.Errorf("depth %d: %v", depth, err)
		}
	}
	raw := []byte("[\"[\\\"{{{\"]")
	if err := CheckJSONDepth(raw); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("[", 1000)
	cursor := Query{Limit: 1}.Paginate([]Record{{ID: id}, {ID: "next"}}).NextCursor
	got, err := (Query{Cursor: cursor}).After()
	if err != nil || got != id {
		t.Fatalf("cursor is an opaque identifier: len=%d err=%v", len(got), err)
	}
}
