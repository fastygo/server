package domain

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
)

func fuzzValidation(t *testing.T, err error) {
	t.Helper()
	if err != nil && !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation, got %T: %v", err, err)
	}
}

func fuzzJSON(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Filter and AggregateSpec use encoding/json, whose syntax and type errors are typed.
func fuzzDecodeJSON[T any](raw []byte) (T, error) {
	var v T
	err := json.Unmarshal(raw, &v)
	if err != nil {
		return v, err
	}
	return v, nil
}

func fuzzJSONValidation(t *testing.T, err error) {
	t.Helper()
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &typ) {
		return
	}
	fuzzValidation(t, err)
}

func addFuzzBytes(f *testing.F, seeds ...string) {
	for _, s := range seeds {
		f.Add([]byte(s))
	}
}

func FuzzDecodeListQuery(f *testing.F) {
	tree := ListQuery{
		Filters: []Eq{{Field: "stage", Value: "open"}},
		Predicates: []Filter{
			FilterOr(FilterEq("owner", "u1"), FilterNot(FilterIsNull("assignee"))),
		},
		OrderBy: []SortField{{Field: "amount", Desc: true}},
		Offset:  5,
		Limit:   20,
	}
	f.Add(fuzzJSON(f, tree))
	addFuzzBytes(f,
		`{"filters":[{"field":"kind","value":"x"},{"op":"eq","field":"status","value":"open"},{"op":"contains","field":"title","value":"Shirt"},{"op":"in","field":"status","values":["open",1]},{"op":"hasAny","field":"tags","values":["sale"]},{"op":"range","field":"price","from":10,"to":20}],"limit":2,"cursor":"abc"}`,
		`{"filters":[{"op":"nope","field":"title"}]}`,
		`{"filters":[{"op":"in","field":"status"}]}`,
		`{"limit":2,"cursor":"Mg"}`,
		`{"limit":-1}`,
		`{"filters":[{"field":"zz","value":"1"}]}`,
		`{}`, `null`, `[]`, `{`, "",
	)
	f.Fuzz(func(t *testing.T, raw []byte) {
		lq, err := DecodeListQuery(raw)
		if err != nil {
			fuzzValidation(t, err)
			return
		}
		_, _, qerr := lq.Query()
		fuzzValidation(t, qerr)
		verr := lq.ValidateFilters()
		fuzzValidation(t, verr)
		// Decoding and validation are separate steps; only valid queries must round-trip.
		if verr != nil {
			return
		}

		encoded, err := json.Marshal(lq)
		if err != nil {
			t.Fatalf("decoded query cannot be encoded: %v", err)
		}
		back, err := DecodeListQuery(encoded)
		if err != nil {
			t.Fatalf("re-encoded query rejected: %v (%s)", err, encoded)
		}
		again, err := json.Marshal(back)
		if err != nil || !bytes.Equal(encoded, again) {
			t.Fatalf("round trip mismatch: %s != %s (%v)", encoded, again, err)
		}
	})
}

func FuzzFilter(f *testing.F) {
	from, to := "10", "20"
	seeds := []Filter{
		FilterAnd(
			FilterOr(FilterEq("owner", "u1"), FilterIn("group", "g1", "g2")),
			FilterNot(FilterIsNull("amount")),
			FilterGte("amount", "10"),
			FilterLt("amount", "100"),
			FilterNe("status", "deleted"),
		),
		FilterAnd(),
		FilterOr(),
		{Op: OpNot},
		{Op: OpAnd, Field: "x", Children: []Filter{FilterEq("a", "1")}},
		{Op: OpLt, Field: "a", Value: ""},
		{Op: "bogus", Field: "a"},
		FilterEq("bad field!", "1"),
		FilterRange("price", &from, &to),
		FilterRange("price", nil, nil),
		FilterContains("title", "shirt"),
		FilterHasAny("tags", "sale"),
		FilterGte(SystemFieldCreatedAt, "2026-12-28T00:00:00Z"),
		{Field: "kind", Value: "x"},
	}
	for _, s := range seeds {
		f.Add(fuzzJSON(f, s))
	}
	addFuzzBytes(f, "", "null", "[]", "{", `{"op":"in","field":"status","values":["open",1]}`, `{"field":1}`)
	f.Fuzz(func(t *testing.T, raw []byte) {
		filter, err := fuzzDecodeJSON[Filter](raw)
		if err != nil {
			fuzzJSONValidation(t, err)
		} else {
			if err := filter.Validate(); err != nil {
				fuzzValidation(t, err)
			} else {
				_ = filter.Fields()
				_ = filter.Matches(map[string]any{"owner": "u1", "amount": 50.0, "status": "open"})
				_ = filter.Matches(nil)
			}
			encoded, err := json.Marshal(filter)
			if err != nil {
				t.Fatalf("decoded filter cannot be encoded: %v", err)
			}
			back, err := fuzzDecodeJSON[Filter](encoded)
			if err != nil {
				t.Fatalf("re-encoded filter rejected: %v (%s)", err, encoded)
			}
			again := fuzzJSON(t, back)
			if !bytes.Equal(encoded, again) {
				t.Fatalf("round trip mismatch: %s != %s (%v)", encoded, again, err)
			}
		}

		item, _, err := decodeFilterItem(raw)
		if err != nil {
			fuzzValidation(t, err)
			return
		}
		fuzzValidation(t, item.Validate())
	})
}

func FuzzCursor(f *testing.F) {
	for _, id := range []string{"a", "2", "3", "1", "01ARZ3NDEKTSV4RRFFQ69G5FAV"} {
		c := Query{Limit: 1}.Paginate([]Record{{ID: id}, {ID: "next"}}).NextCursor
		f.Add(id, c)
	}
	f.Add("", "")
	f.Add("", "!!")
	f.Add("a", "ZDE")
	f.Add("abc", "abc")
	f.Add("a", "==")
	f.Fuzz(func(t *testing.T, id string, cursor string) {
		page := Query{Limit: 1}.Paginate([]Record{{ID: id}, {ID: "next"}})
		got, err := Query{Cursor: page.NextCursor}.After()
		if err != nil || got != id {
			t.Fatalf("cursor round trip: id %q, cursor %q, decoded %q, err %v", id, page.NextCursor, got, err)
		}

		q := Query{Cursor: cursor}
		decoded, err := q.After()
		_, nerr := q.Normalize()
		fuzzValidation(t, err)
		fuzzValidation(t, nerr)
		if err != nil {
			if nerr == nil {
				t.Fatalf("Normalize accepted invalid cursor %q", cursor)
			}
			return
		}
		if cursor == "" {
			if decoded != "" {
				t.Fatalf("empty cursor decoded to %q", decoded)
			}
			return
		}
		if decoded == "" {
			t.Fatalf("non-empty cursor %q decoded to empty ID", cursor)
		}
		reencoded := Query{Limit: 1}.Paginate([]Record{{ID: decoded}, {ID: "next"}}).NextCursor
		if reencoded != base64.RawURLEncoding.EncodeToString([]byte(decoded)) {
			t.Fatalf("unexpected cursor encoding %q", reencoded)
		}
		again, err := Query{Cursor: reencoded}.After()
		if err != nil || again != decoded {
			t.Fatalf("decoded cursor is not stable: %q != %q (%v)", decoded, again, err)
		}
	})
}

func FuzzAggregateSpec(f *testing.F) {
	valid := AggregateSpec{
		GroupBy: []string{"stage"},
		Metrics: []AggregateMetric{
			{Alias: "cnt", Op: AggCount},
			{Alias: "sum_amt", Op: AggSum, Field: "amount"},
		},
		OrderBy: []AggregateSort{{Field: "sum_amt", Desc: true}},
		Limit:   50,
	}
	f.Add(fuzzJSON(f, valid), "", 0)
	f.Add(fuzzJSON(f, AggregateSpec{}), "", -1)
	pii := FilterAnd(FilterEq("stage", "won"), FilterEq("contact_email", "a@example.com"))
	f.Add(fuzzJSON(f, AggregateSpec{Where: &pii, Metrics: []AggregateMetric{{Alias: "cnt", Op: AggCount}}}), "day", 1000)
	for _, bucket := range []string{BucketDay, BucketWeek, BucketMonth} {
		spec := AggregateSpec{
			Groups:  []AggregateGroup{{Field: SystemFieldCreatedAt, Bucket: bucket, Alias: "period"}},
			Metrics: []AggregateMetric{{Alias: "cnt", Op: AggCount}},
			OrderBy: []AggregateSort{{Field: "period"}},
		}
		f.Add(fuzzJSON(f, spec), bucket, 10)
	}
	add := func(s string) { f.Add([]byte(s), "", 1) }
	add("")
	add("null")
	add("{")
	add(`{"metrics":[{"alias":"cnt","op":"count"}],"limit":10001}`)
	add(`{"groups":[{"field":"createdAt","bucket":"day"}],"metrics":[{"alias":"cnt","op":"count"}]}`)
	add(`{"metrics":[{"alias":"x","op":"sum"}]}`)

	f.Fuzz(func(t *testing.T, raw []byte, field string, limit int) {
		direct := AggregateSpec{
			GroupBy: []string{field},
			Metrics: []AggregateMetric{{Alias: "cnt", Op: AggCount, Field: field}},
			Limit:   limit,
		}
		fuzzValidation(t, direct.Validate())

		spec, err := fuzzDecodeJSON[AggregateSpec](raw)
		if err != nil {
			fuzzJSONValidation(t, err)
			return
		}
		verr := spec.Validate()
		fuzzValidation(t, verr)
		_ = spec.EffectiveGroups()
		_ = spec.ReferencedFields()
		if n := spec.NormalizedLimit(); n <= 0 {
			t.Fatalf("normalized limit %d", n)
		}
		encoded, err := json.Marshal(spec)
		if err != nil {
			t.Fatalf("decoded aggregate cannot be encoded: %v", err)
		}
		back, err := fuzzDecodeJSON[AggregateSpec](encoded)
		if err != nil {
			t.Fatalf("re-encoded aggregate rejected: %v (%s)", err, encoded)
		}
		again := fuzzJSON(t, back)
		if !bytes.Equal(encoded, again) {
			t.Fatalf("round trip mismatch: %s != %s", encoded, again)
		}
		if (back.Validate() == nil) != (verr == nil) {
			t.Fatalf("round trip changed validation: %s", encoded)
		}
	})
}
