package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

const aggSchema = `{
	"$schema": "urn:smarty-cab:entity:3",
	"version": 3,
	"name": "crm",
	"collections": [
		{
			"name": "deals",
			"fields": [
				{"name": "tenant_id", "type": "string", "required": true},
				{"name": "owner_id", "type": "string"},
				{"name": "assignee_id", "type": "string"},
				{"name": "group_id", "type": "string"},
				{"name": "stage", "type": "string"},
				{"name": "amount", "type": "integer"},
				{"name": "score", "type": "number"},
				{"name": "rate", "type": "decimal"},
				{"name": "won", "type": "boolean"},
				{"name": "closed_on", "type": "date"},
				{"name": "tags", "type": "json"},
				{"name": "meta", "type": "json"}
			]
		}
	]
}`

func aggTenantCtx(id string) context.Context {
	return domain.WithTenantScope(context.Background(), domain.TenantScope{
		ID:    id,
		Field: "tenant_id",
	})
}

func approxEq(a, b float64) bool {
	return math.Abs(a-b) < 1e-6
}

func runAggregateSuite(t *testing.T, newStore Factory) {
	t.Run("AggregateAndTopN", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()
		agg := st.(ports.RecordAggregator)
		ls := st.(ports.RecordLister)

		must(t, st.SaveDataset(ctx, domain.Dataset{
			ID:          "crm",
			Name:        "CRM",
			EntityModel: json.RawMessage(aggSchema),
		}))

		// Seed two tenants including overlapping public record IDs ("d1", "d2").
		tACtx := aggTenantCtx("tA")
		tBCtx := aggTenantCtx("tB")

		seedA := []domain.Record{
			{ID: "d1", Data: map[string]any{"tenant_id": "tA", "owner_id": "u1", "assignee_id": "u2", "group_id": "g1", "stage": "open", "amount": 100, "score": 1.5, "rate": "9.50", "won": false, "closed_on": "2026-01-10", "tags": []any{"vip", "urgent"}}},
			{ID: "d2", Data: map[string]any{"tenant_id": "tA", "owner_id": "u1", "assignee_id": nil, "group_id": "g1", "stage": "won", "amount": 250, "score": 2.5, "rate": "10.00", "won": true, "closed_on": "2026-01-20", "tags": []any{"vip"}}},
			{ID: "d3", Data: map[string]any{"tenant_id": "tA", "owner_id": "u2", "assignee_id": "u1", "group_id": "g2", "stage": "won", "amount": 150, "score": 3.0, "rate": "12.50", "won": true, "closed_on": "2026-02-01", "tags": []any{"smb"}}},
			{ID: "d4", Data: map[string]any{"tenant_id": "tA", "owner_id": "u3", "assignee_id": "u3", "group_id": "g2", "stage": "lost", "amount": nil, "score": nil, "rate": nil, "won": false, "closed_on": nil}},
			{ID: "d5", Data: map[string]any{"tenant_id": "tA", "owner_id": "u2", "assignee_id": "u2", "group_id": nil, "stage": nil, "amount": 50, "score": 4.0, "rate": "2.00", "won": nil, "closed_on": "2026-01-15"}},
		}
		for _, r := range seedA {
			r.DatasetID = "crm"
			r.Collection = "deals"
			_, err := st.CreateRecord(tACtx, r)
			must(t, err)
		}

		seedB := []domain.Record{
			{ID: "d1", Data: map[string]any{"tenant_id": "tB", "owner_id": "u1", "assignee_id": "u2", "group_id": "g1", "stage": "won", "amount": 9999, "score": 99.0, "rate": "999.00", "won": true, "closed_on": "2026-03-01"}},
			{ID: "d2", Data: map[string]any{"tenant_id": "tB", "owner_id": "u1", "assignee_id": "u1", "group_id": "g1", "stage": "open", "amount": 5000, "score": 50.0, "rate": "500.00", "won": false, "closed_on": "2026-03-02"}},
		}
		for _, r := range seedB {
			r.DatasetID = "crm"
			r.Collection = "deals"
			_, err := st.CreateRecord(tBCtx, r)
			must(t, err)
		}

		// 1. Ungrouped aggregate with tenant isolation: tA never sees tB (9999, 5000).
		res, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Metrics: []domain.AggregateMetric{
				{Alias: "total", Op: domain.AggCount},
				{Alias: "with_amount", Op: domain.AggCount, Field: "amount"},
				{Alias: "sum_amount", Op: domain.AggSum, Field: "amount"},
				{Alias: "avg_amount", Op: domain.AggAvg, Field: "amount"},
				{Alias: "min_amount", Op: domain.AggMin, Field: "amount"},
				{Alias: "max_amount", Op: domain.AggMax, Field: "amount"},
				{Alias: "sum_rate", Op: domain.AggSum, Field: "rate"},
				{Alias: "min_won", Op: domain.AggMin, Field: "won"},
				{Alias: "max_won", Op: domain.AggMax, Field: "won"},
				{Alias: "min_date", Op: domain.AggMin, Field: "closed_on"},
				{Alias: "max_date", Op: domain.AggMax, Field: "closed_on"},
			},
		})
		must(t, err)
		if len(res.Rows) != 1 {
			t.Fatalf("expected 1 ungrouped row, got %d", len(res.Rows))
		}
		m := res.Rows[0].Metrics
		if m["total"] != int64(5) || m["with_amount"] != int64(4) {
			t.Fatalf("counts mismatch: %+v", m)
		}
		if !approxEq(m["sum_amount"].(float64), 550) || !approxEq(m["avg_amount"].(float64), 137.5) {
			t.Fatalf("sum/avg mismatch: %+v", m)
		}
		if !approxEq(m["min_amount"].(float64), 50) || !approxEq(m["max_amount"].(float64), 250) {
			t.Fatalf("min/max amount mismatch: %+v", m)
		}
		if !approxEq(m["sum_rate"].(float64), 34.0) {
			t.Fatalf("decimal sum mismatch: %+v", m["sum_rate"])
		}
		if m["min_won"] != false || m["max_won"] != true {
			t.Fatalf("boolean min/max mismatch: min=%v max=%v", m["min_won"], m["max_won"])
		}
		if m["min_date"] != "2026-01-10" || m["max_date"] != "2026-02-01" {
			t.Fatalf("date min/max mismatch: min=%v max=%v", m["min_date"], m["max_date"])
		}

		// 2. Empty set semantics (ungrouped returns 1 row with count=0 and nil for sum/avg/min/max).
		nonePred := domain.FilterEq("stage", "nonexistent")
		emptyRes, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Where: &nonePred,
			Metrics: []domain.AggregateMetric{
				{Alias: "cnt", Op: domain.AggCount},
				{Alias: "s", Op: domain.AggSum, Field: "amount"},
				{Alias: "a", Op: domain.AggAvg, Field: "amount"},
				{Alias: "mn", Op: domain.AggMin, Field: "amount"},
				{Alias: "mx", Op: domain.AggMax, Field: "amount"},
			},
		})
		must(t, err)
		if len(emptyRes.Rows) != 1 || emptyRes.Rows[0].Metrics["cnt"] != int64(0) ||
			emptyRes.Rows[0].Metrics["s"] != nil || emptyRes.Rows[0].Metrics["a"] != nil ||
			emptyRes.Rows[0].Metrics["mn"] != nil || emptyRes.Rows[0].Metrics["mx"] != nil {
			t.Fatalf("unexpected empty ungrouped result: %+v", emptyRes.Rows)
		}

		// Grouped empty set returns 0 rows.
		emptyGrp, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Where:   &nonePred,
			GroupBy: []string{"stage"},
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
		})
		must(t, err)
		if len(emptyGrp.Rows) != 0 {
			t.Fatalf("expected 0 grouped rows on empty set, got %d", len(emptyGrp.Rows))
		}

		// 3. Complex boolean predicate tree (restricted role: owner==u1 OR assignee==u1 OR (group==g2 AND NOT stage==lost)).
		// Also exercises NOT over NULLs: d5 has stage=nil, group=nil, owner=u2, assignee=u2 -> should NOT match.
		policyPred := domain.FilterOr(
			domain.FilterEq("owner_id", "u1"),
			domain.FilterEq("assignee_id", "u1"),
			domain.FilterAnd(
				domain.FilterEq("group_id", "g2"),
				domain.FilterNot(domain.FilterEq("stage", "lost")),
			),
		)
		polRes, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Where: &policyPred,
			Metrics: []domain.AggregateMetric{
				{Alias: "cnt", Op: domain.AggCount},
				{Alias: "sum", Op: domain.AggSum, Field: "amount"},
			},
		})
		must(t, err)
		// Matches d1 (owner u1, 100), d2 (owner u1, 250), d3 (assignee u1, 150) => count=3, sum=500.
		if polRes.Rows[0].Metrics["cnt"] != int64(3) || !approxEq(polRes.Rows[0].Metrics["sum"].(float64), 500) {
			t.Fatalf("policy predicate aggregate mismatch: %+v", polRes.Rows[0].Metrics)
		}

		// NOT over NULLs: NOT(stage == "won") must include d1(open), d4(lost), AND d5(stage=nil) => 3 rows.
		notWon := domain.FilterNot(domain.FilterEq("stage", "won"))
		notRes, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Where:   &notWon,
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
		})
		must(t, err)
		if notRes.Rows[0].Metrics["cnt"] != int64(3) {
			t.Fatalf("NOT over NULLs expected 3, got %v", notRes.Rows[0].Metrics["cnt"])
		}

		// Ne excludes NULLs (d1=open, d4=lost => 2 rows; d5=nil excluded).
		neWon := domain.FilterNe("stage", "won")
		neRes, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Where:   &neWon,
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
		})
		must(t, err)
		if neRes.Rows[0].Metrics["cnt"] != int64(2) {
			t.Fatalf("Ne expected 2, got %v", neRes.Rows[0].Metrics["cnt"])
		}

		// IsNull + numeric comparisons (lt/lte/gt/gte) including decimal string comparison ("9.50" < "10.00").
		isNullAssignee := domain.FilterIsNull("assignee_id")
		nullRes, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Where:   &isNullAssignee,
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
		})
		must(t, err)
		if nullRes.Rows[0].Metrics["cnt"] != int64(1) {
			t.Fatalf("isNull expected 1, got %v", nullRes.Rows[0].Metrics["cnt"])
		}

		decPred := domain.FilterAnd(domain.FilterGt("rate", "9"), domain.FilterLte("rate", "10"))
		decRes, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Where:   &decPred,
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
		})
		must(t, err)
		// Matches d1 (9.50) and d2 (10.00) => 2.
		if decRes.Rows[0].Metrics["cnt"] != int64(2) {
			t.Fatalf("decimal numeric compare expected 2, got %v", decRes.Rows[0].Metrics["cnt"])
		}

		// 4. Grouped aggregate with OrderBy metric DESC, group limit, and NULL group key.
		grpRes, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			GroupBy: []string{"stage"},
			Metrics: []domain.AggregateMetric{
				{Alias: "cnt", Op: domain.AggCount},
				{Alias: "sum_amt", Op: domain.AggSum, Field: "amount"},
			},
			OrderBy: []domain.AggregateSort{{Field: "sum_amt", Desc: true}},
		})
		must(t, err)
		// Expected order (NULL sum_amt last):
		// 1. won: cnt=2, sum=400
		// 2. open: cnt=1, sum=100
		// 3. nil: cnt=1, sum=50
		// 4. lost: cnt=1, sum=nil
		if len(grpRes.Rows) != 4 {
			t.Fatalf("expected 4 stage groups, got %d: %+v", len(grpRes.Rows), grpRes.Rows)
		}
		if grpRes.Rows[0].Group["stage"] != "won" || !approxEq(grpRes.Rows[0].Metrics["sum_amt"].(float64), 400) ||
			grpRes.Rows[1].Group["stage"] != "open" || !approxEq(grpRes.Rows[1].Metrics["sum_amt"].(float64), 100) ||
			grpRes.Rows[2].Group["stage"] != nil || !approxEq(grpRes.Rows[2].Metrics["sum_amt"].(float64), 50) ||
			grpRes.Rows[3].Group["stage"] != "lost" || grpRes.Rows[3].Metrics["sum_amt"] != nil {
			t.Fatalf("unexpected grouped order/values: %+v", grpRes.Rows)
		}

		// Group limit = 2 returns only top 2 groups.
		limRes, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			GroupBy: []string{"stage"},
			Metrics: []domain.AggregateMetric{{Alias: "sum_amt", Op: domain.AggSum, Field: "amount"}},
			OrderBy: []domain.AggregateSort{{Field: "sum_amt", Desc: true}},
			Limit:   2,
		})
		must(t, err)
		if len(limRes.Rows) != 2 || limRes.Rows[0].Group["stage"] != "won" || limRes.Rows[1].Group["stage"] != "open" {
			t.Fatalf("group limit=2 mismatch: %+v", limRes.Rows)
		}

		// Group by boolean field.
		boolGrp, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			GroupBy: []string{"won"},
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
		})
		must(t, err)
		// Default order ASC, NULLs last: false (2), true (2), nil (1).
		if len(boolGrp.Rows) != 3 ||
			boolGrp.Rows[0].Group["won"] != false || boolGrp.Rows[0].Metrics["cnt"] != int64(2) ||
			boolGrp.Rows[1].Group["won"] != true || boolGrp.Rows[1].Metrics["cnt"] != int64(2) ||
			boolGrp.Rows[2].Group["won"] != nil || boolGrp.Rows[2].Metrics["cnt"] != int64(1) {
			t.Fatalf("boolean groupBy mismatch: %+v", boolGrp.Rows)
		}

		// 5. Top-N ListRecordsQuery: predicate + multi-field OrderBy (ASC/DESC, NULLs last, stable tie-break by id) + Limit/Offset.
		topN, err := ls.ListRecordsQuery(tACtx, "crm", "deals", domain.ListQuery{
			OrderBy: []domain.SortField{
				{Field: "won", Desc: true},
				{Field: "amount", Desc: true},
			},
			Limit: 3,
		})
		must(t, err)
		// won=true: d2 (250), d3 (150); won=false: d1 (100), d4 (nil); won=nil: d5 (50).
		if got := ids(topN.Records); got != "[d2 d3 d1]" {
			t.Fatalf("topN order mismatch: got %s want [d2 d3 d1]", got)
		}

		// Offset pagination with OrderBy.
		topNOff, err := ls.ListRecordsQuery(tACtx, "crm", "deals", domain.ListQuery{
			OrderBy: []domain.SortField{
				{Field: "won", Desc: true},
				{Field: "amount", Desc: true},
			},
			Offset: 2,
			Limit:  3,
		})
		must(t, err)
		if got := ids(topNOff.Records); got != "[d1 d4 d5]" {
			t.Fatalf("topN offset mismatch: got %s want [d1 d4 d5]", got)
		}

		// Top-N with boolean predicate tree and tenant isolation.
		topNPol, err := ls.ListRecordsQuery(tACtx, "crm", "deals", domain.ListQuery{
			Predicates: []domain.Filter{policyPred},
			OrderBy:    []domain.SortField{{Field: "amount", Desc: false}},
			Limit:      2,
		})
		must(t, err)
		if got := ids(topNPol.Records); got != "[d1 d3]" {
			t.Fatalf("topN policy mismatch: got %s want [d1 d3]", got)
		}

		// 6. Strict tenant mode returns ErrTenantUnconfigured.
		strictCtx := domain.WithTenantScope(ctx, domain.TenantScope{ID: "tA", DisableDefaultField: true, Strict: true})
		if _, err := agg.Aggregate(strictCtx, "crm", "deals", domain.AggregateSpec{
			Metrics: []domain.AggregateMetric{{Alias: "c", Op: domain.AggCount}},
		}); !errors.Is(err, domain.ErrTenantUnconfigured) {
			t.Fatalf("strict mode aggregate expected ErrTenantUnconfigured, got %v", err)
		}

		// 7. Invalid specs rejected with ErrValidation.
		invalidSpecs := []domain.AggregateSpec{
			{}, // empty metrics
			{Metrics: []domain.AggregateMetric{{Alias: "s", Op: domain.AggSum, Field: "stage"}}},                                  // sum on string
			{Metrics: []domain.AggregateMetric{{Alias: "a", Op: domain.AggAvg, Field: "won"}}},                                    // avg on boolean
			{Metrics: []domain.AggregateMetric{{Alias: "c", Op: domain.AggCount, Field: "no_such"}}},                              // unknown field
			{GroupBy: []string{"meta"}, Metrics: []domain.AggregateMetric{{Alias: "c", Op: domain.AggCount}}},                     // groupBy json
			{Metrics: []domain.AggregateMetric{{Alias: "c", Op: domain.AggCount}}, OrderBy: []domain.AggregateSort{{Field: "c"}}}, // orderBy without groupBy
			{GroupBy: []string{"stage"}, Metrics: []domain.AggregateMetric{{Alias: "c", Op: domain.AggCount}}, OrderBy: []domain.AggregateSort{{Field: "unknown"}}},
			{GroupBy: []string{"stage"}, Metrics: []domain.AggregateMetric{{Alias: "c", Op: domain.AggCount}}, Limit: domain.MaxAggregateGroupLimit + 1},
		}
		for i, sp := range invalidSpecs {
			if _, err := agg.Aggregate(tACtx, "crm", "deals", sp); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("invalidSpec[%d]: expected ErrValidation, got %v", i, err)
			}
		}
		// Cursor + OrderBy rejected with ErrValidation.
		if _, err := ls.ListRecordsQuery(tACtx, "crm", "deals", domain.ListQuery{
			Cursor:  "ZDE",
			OrderBy: []domain.SortField{{Field: "amount", Desc: true}},
		}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("cursor+orderBy expected ErrValidation, got %v", err)
		}
		// OrderBy on json field rejected with ErrValidation.
		if _, err := ls.ListRecordsQuery(tACtx, "crm", "deals", domain.ListQuery{
			OrderBy: []domain.SortField{{Field: "meta"}},
		}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("orderBy json expected ErrValidation, got %v", err)
		}

		// 8. GroupBy integer, number, decimal fields and OrderBy group field DESC.
		intGrp, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			GroupBy: []string{"amount"},
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
			OrderBy: []domain.AggregateSort{{Field: "amount", Desc: true}},
		})
		must(t, err)
		// Amounts in tA: 250, 150, 100, 50, nil (NULLs last).
		if len(intGrp.Rows) != 5 || intGrp.Rows[0].Group["amount"] != int64(250) || intGrp.Rows[4].Group["amount"] != nil {
			t.Fatalf("int groupBy mismatch: %+v", intGrp.Rows)
		}

		numGrp, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			GroupBy: []string{"score"},
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
		})
		must(t, err)
		if len(numGrp.Rows) != 5 || !approxEq(numGrp.Rows[0].Group["score"].(float64), 1.5) || numGrp.Rows[4].Group["score"] != nil {
			t.Fatalf("number groupBy mismatch: %+v", numGrp.Rows)
		}

		// 9. Text/date comparisons (lt, lte, gt, gte) and decimal lt/gte.
		dateCmp := domain.FilterAnd(domain.FilterGte("closed_on", "2026-01-15"), domain.FilterLt("closed_on", "2026-02-01"))
		dateRes, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Where:   &dateCmp,
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
		})
		must(t, err)
		// d5 (2026-01-15) and d2 (2026-01-20) => 2.
		if dateRes.Rows[0].Metrics["cnt"] != int64(2) {
			t.Fatalf("date compare expected 2, got %v", dateRes.Rows[0].Metrics["cnt"])
		}

		decLtGte := domain.FilterAnd(domain.FilterGte("rate", "2.00"), domain.FilterLt("rate", "10.00"))
		decRes2, err := agg.Aggregate(tACtx, "crm", "deals", domain.AggregateSpec{
			Where:   &decLtGte,
			Metrics: []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}},
		})
		must(t, err)
		// d5 (2.00) and d1 (9.50) => 2.
		if decRes2.Rows[0].Metrics["cnt"] != int64(2) {
			t.Fatalf("decimal gte/lt expected 2, got %v", decRes2.Rows[0].Metrics["cnt"])
		}

		// 10. OrderBy string field + Offset without Limit + Offset past end.
		strTop, err := ls.ListRecordsQuery(tACtx, "crm", "deals", domain.ListQuery{
			OrderBy: []domain.SortField{{Field: "stage", Desc: false}},
			Offset:  1,
		})
		must(t, err)
		// stages ASC (NULLs last): d4(lost), d1(open), d2(won), d3(won), d5(nil) => offset 1 gives [d1 d2 d3 d5].
		if got := ids(strTop.Records); got != "[d1 d2 d3 d5]" {
			t.Fatalf("string orderBy + offset without limit: got %s want [d1 d2 d3 d5]", got)
		}
		pastEnd, err := ls.ListRecordsQuery(tACtx, "crm", "deals", domain.ListQuery{
			OrderBy: []domain.SortField{{Field: "stage", Desc: false}},
			Offset:  100,
			Limit:   10,
		})
		must(t, err)
		if len(pastEnd.Records) != 0 {
			t.Fatalf("offset past end expected 0 rows, got %d", len(pastEnd.Records))
		}

		// 11. Schemaless dataset: Aggregate + TopN + comparison predicates still work cleanly.
		must(t, st.SaveDataset(ctx, domain.Dataset{ID: "raw", Name: "Raw"}))
		for _, r := range []domain.Record{
			{ID: "r1", DatasetID: "raw", Collection: "events", Data: map[string]any{"kind": "click", "val": 10.0, "flag": true}},
			{ID: "r2", DatasetID: "raw", Collection: "events", Data: map[string]any{"kind": "click", "val": 30.0, "flag": false}},
			{ID: "r3", DatasetID: "raw", Collection: "events", Data: map[string]any{"kind": "view", "val": 5.0}},
		} {
			_, err := st.CreateRecord(ctx, r)
			must(t, err)
		}
		rawPred := domain.FilterGt("val", "6")
		rawAgg, err := agg.Aggregate(ctx, "raw", "events", domain.AggregateSpec{
			Where:   &rawPred,
			GroupBy: []string{"kind"},
			Metrics: []domain.AggregateMetric{
				{Alias: "cnt", Op: domain.AggCount},
				{Alias: "mn", Op: domain.AggMin, Field: "kind"},
				{Alias: "mx", Op: domain.AggMax, Field: "kind"},
			},
		})
		must(t, err)
		if len(rawAgg.Rows) != 1 || rawAgg.Rows[0].Group["kind"] != "click" || rawAgg.Rows[0].Metrics["cnt"] != int64(2) {
			t.Fatalf("schemaless aggregate mismatch: %+v", rawAgg.Rows)
		}
		rawTop, err := ls.ListRecordsQuery(ctx, "raw", "events", domain.ListQuery{
			OrderBy: []domain.SortField{{Field: "val", Desc: true}},
			Limit:   2,
		})
		must(t, err)
		if got := ids(rawTop.Records); got != "[r2 r1]" {
			t.Fatalf("schemaless topN mismatch: got %s want [r2 r1]", got)
		}
	})
}
