package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

func runSystemFieldSeparationSuite(t *testing.T, newStore Factory) {
	t.Run("SystemFieldSeparation", func(t *testing.T) {
		ctx := context.Background()
		st := newStore(t)
		defer st.Close()
		agg := st.(ports.RecordAggregator)
		ls := st.(ports.RecordLister)
		svc := service.NewCoreService(st, st, st, st, st)
		admin := domain.OfflinePrincipal{}

		schema := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"sep","collections":[{"name":"media","fields":[{"name":"createdAt","type":"string"},{"name":"updatedAt","type":"string"}]},{"name":"plain","fields":[{"name":"title","type":"string"}]}]}`)
		ds, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "sep", Name: "sep", EntityModel: schema})
		must(t, err)

		type seed struct{ id, dc, sc, du, su string }
		seeds := []seed{
			{"a", "2020-01-02", "2026-01-01", "2021-01-03", "2026-02-03"},
			{"b", "2020-01-01", "2026-01-03", "2021-01-01", "2026-02-01"},
			{"c", "2020-01-02", "2026-01-02", "2021-01-02", "2026-02-02"},
			{"d", "2020-01-03", "2026-01-01", "2021-01-03", "2026-02-01"},
		}
		at := func(day string) string { return day + "T00:00:00Z" }
		snap := domain.Snapshot{SchemaVersion: domain.SnapshotSchemaVersion, DatasetID: "sep", EntityFingerprint: ds.EntityFingerprint, Collections: map[string][]domain.Record{}}
		for _, s := range seeds {
			snap.Collections["media"] = append(snap.Collections["media"], domain.Record{
				ID: s.id, DatasetID: "sep", Collection: "media", Version: 1,
				Data:      map[string]any{"createdAt": at(s.dc), "updatedAt": at(s.du)},
				CreatedAt: ts(at(s.sc)), UpdatedAt: ts(at(s.su)),
			})
		}
		must(t, st.ApplySnapshot(domain.WithSyncMode(ctx, domain.SyncMirror), snap))

		count := []domain.AggregateMetric{{Alias: "cnt", Op: domain.AggCount}}
		type lister func(collection string, q domain.ListQuery) (domain.Page, error)
		type aggregator func(collection string, spec domain.AggregateSpec) (domain.AggregateResult, error)
		layers := []struct {
			name string
			list lister
			agg  aggregator
		}{
			{"store",
				func(c string, q domain.ListQuery) (domain.Page, error) { return ls.ListRecordsQuery(ctx, "sep", c, q) },
				func(c string, s domain.AggregateSpec) (domain.AggregateResult, error) {
					return agg.Aggregate(ctx, "sep", c, s)
				}},
			{"service",
				func(c string, q domain.ListQuery) (domain.Page, error) {
					return svc.ListRecordsQuery(ctx, admin, "sep", c, q)
				},
				func(c string, s domain.AggregateSpec) (domain.AggregateResult, error) {
					return svc.Aggregate(ctx, admin, "sep", c, s)
				}},
		}

		fields := []struct {
			bare, system                   string
			dataValue, systemValue         string
			dataMatch, dataRest            string
			systemMatch, systemRest        string
			dataAsc, dataDesc              string
			systemAsc, systemDesc          string
			dataGroups, dataGroupsDesc     string
			systemGroups, systemGroupsDesc string
			systemDay, combinedMatch       string
		}{
			{
				bare: "createdAt", system: domain.SystemFieldCreatedAt,
				dataValue: at("2020-01-02"), systemValue: at("2026-01-01"),
				dataMatch: "[a c]", dataRest: "[b d]", systemMatch: "[a d]", systemRest: "[b c]",
				dataAsc: "[b a c d]", dataDesc: "[d a c b]", systemAsc: "[a d c b]", systemDesc: "[b c a d]",
				dataGroups:       "[2020-01-01T00:00:00Z=1 2020-01-02T00:00:00Z=2 2020-01-03T00:00:00Z=1]",
				dataGroupsDesc:   "[2020-01-03T00:00:00Z=1 2020-01-02T00:00:00Z=2 2020-01-01T00:00:00Z=1]",
				systemGroups:     "[2026-01-01T00:00:00Z=2 2026-01-02T00:00:00Z=1 2026-01-03T00:00:00Z=1]",
				systemGroupsDesc: "[2026-01-03T00:00:00Z=1 2026-01-02T00:00:00Z=1 2026-01-01T00:00:00Z=2]",
				systemDay:        "2026-01-01T00:00:00Z", combinedMatch: "[c]",
			},
			{
				bare: "updatedAt", system: domain.SystemFieldUpdatedAt,
				dataValue: at("2021-01-03"), systemValue: at("2026-02-01"),
				dataMatch: "[a d]", dataRest: "[b c]", systemMatch: "[b d]", systemRest: "[a c]",
				dataAsc: "[b c a d]", dataDesc: "[a d c b]", systemAsc: "[b d c a]", systemDesc: "[a c b d]",
				dataGroups:       "[2021-01-01T00:00:00Z=1 2021-01-02T00:00:00Z=1 2021-01-03T00:00:00Z=2]",
				dataGroupsDesc:   "[2021-01-03T00:00:00Z=2 2021-01-02T00:00:00Z=1 2021-01-01T00:00:00Z=1]",
				systemGroups:     "[2026-02-01T00:00:00Z=2 2026-02-02T00:00:00Z=1 2026-02-03T00:00:00Z=1]",
				systemGroupsDesc: "[2026-02-03T00:00:00Z=1 2026-02-02T00:00:00Z=1 2026-02-01T00:00:00Z=2]",
				systemDay:        "2026-02-01T00:00:00Z", combinedMatch: "[a]",
			},
		}

		for _, layer := range layers {
			t.Run(layer.name, func(t *testing.T) {
				invalid := func(name string, err error) {
					t.Helper()
					if !errors.Is(err, domain.ErrValidation) {
						t.Fatalf("%s: expected ErrValidation, got %v", name, err)
					}
				}
				list := func(name string, q domain.ListQuery, want string) {
					t.Helper()
					page, err := layer.list("media", q)
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					if got := ids(page.Records); got != want {
						t.Fatalf("%s: got %s want %s", name, got, want)
					}
				}
				group := func(name string, spec domain.AggregateSpec, key, want string) {
					t.Helper()
					spec.Metrics = count
					res, err := layer.agg("media", spec)
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					if got := groupKeys(res, key); got != want {
						t.Fatalf("%s: got %s want %s (%+v)", name, got, want, res.Rows)
					}
				}
				for _, f := range fields {
					targets := []struct {
						field, value, match, rest, asc, desc, groups, groupsDesc string
					}{
						{f.bare, f.dataValue, f.dataMatch, f.dataRest, f.dataAsc, f.dataDesc, f.dataGroups, f.dataGroupsDesc},
						{f.system, f.systemValue, f.systemMatch, f.systemRest, f.systemAsc, f.systemDesc, f.systemGroups, f.systemGroupsDesc},
					}
					for _, target := range targets {
						eq := domain.FilterEq(target.field, target.value)
						cases := []struct {
							pred domain.Filter
							want string
						}{
							{eq, target.match},
							{domain.FilterNe(target.field, target.value), target.rest},
							{domain.FilterNot(eq), target.rest},
							{domain.FilterNot(domain.FilterNe(target.field, target.value)), target.match},
							{domain.FilterIn(target.field, target.value), target.match},
						}
						for _, c := range cases {
							name := fmt.Sprintf("%+v", c.pred)
							list(name, domain.ListQuery{Predicates: []domain.Filter{c.pred}}, c.want)
							pred := c.pred
							res, err := layer.agg("media", domain.AggregateSpec{Where: &pred, Metrics: count})
							if err != nil {
								t.Fatalf("aggregate %s: %v", name, err)
							}
							want := len(strings.Fields(strings.Trim(c.want, "[]")))
							if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0].Metrics["cnt"]) != fmt.Sprint(want) {
								t.Fatalf("aggregate %s: got %+v want count %d", name, res.Rows, want)
							}
						}

						group("GroupBy "+target.field, domain.AggregateSpec{GroupBy: []string{target.field}}, target.field, target.groups)
						group("Groups "+target.field, domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: target.field}}}, target.field, target.groups)
						group("aggregate order desc "+target.field, domain.AggregateSpec{
							GroupBy: []string{target.field},
							OrderBy: []domain.AggregateSort{{Field: target.field, Desc: true}},
						}, target.field, target.groupsDesc)
						group("alias "+target.field, domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: target.field, Alias: "custom"}}}, "custom", target.groups)

						list("order asc "+target.field, domain.ListQuery{OrderBy: []domain.SortField{{Field: target.field}}}, target.asc)
						list("order desc "+target.field, domain.ListQuery{OrderBy: []domain.SortField{{Field: target.field, Desc: true}}}, target.desc)
					}

					// Plain equality filters always address data.
					plain := []domain.Eq{{Field: f.bare, Value: f.dataValue}}
					list("plain "+f.bare, domain.ListQuery{Filters: plain}, f.dataMatch)
					list("plain ordered "+f.bare, domain.ListQuery{Filters: plain, OrderBy: []domain.SortField{{Field: f.bare}}}, f.dataMatch)
					list("plain system value "+f.bare, domain.ListQuery{Filters: []domain.Eq{{Field: f.bare, Value: f.systemValue}}}, "[]")
					list("combined", domain.ListQuery{
						Filters:    []domain.Eq{{Field: f.bare, Value: f.dataValue}},
						Predicates: []domain.Filter{domain.FilterNe(f.system, f.systemValue)},
						OrderBy:    []domain.SortField{{Field: f.system}},
					}, f.combinedMatch)

					// Grouping by both namespaces in one query keeps separate keys.
					res, err := layer.agg("media", domain.AggregateSpec{GroupBy: []string{f.bare, f.system}, Metrics: count})
					must(t, err)
					if len(res.Rows) != 4 {
						t.Fatalf("combined grouping %s: %+v", f.bare, res.Rows)
					}
					for _, r := range res.Rows {
						if _, ok := r.Group[f.bare]; !ok {
							t.Fatalf("missing data group key: %+v", r.Group)
						}
						if _, ok := r.Group[f.system]; !ok {
							t.Fatalf("missing system group key: %+v", r.Group)
						}
					}

					for _, bucket := range []string{domain.BucketDay, domain.BucketWeek, domain.BucketMonth} {
						_, err := layer.agg("media", domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: f.bare, Bucket: bucket}}, Metrics: count})
						invalid("bucket "+bucket+" on data "+f.bare, err)
						_, err = layer.agg("media", domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: f.system, Bucket: bucket}}, Metrics: count})
						must(t, err)
					}
					pred := domain.FilterEq(f.system, f.systemValue)
					group("bucket", domain.AggregateSpec{Where: &pred, Groups: []domain.AggregateGroup{{Field: f.system, Bucket: domain.BucketDay}}}, f.system, "["+f.systemDay+"=2]")

					// Plain equality filters never address system columns.
					prefixedPlain, plainErr := layer.list("media", domain.ListQuery{Filters: []domain.Eq{{Field: f.system, Value: f.systemValue}}})
					if layer.name == "service" {
						invalid("plain prefixed "+f.system, plainErr)
					} else if len(prefixedPlain.Records) > 0 {
						t.Fatalf("plain prefixed %s returned records through the store", f.system)
					} else if plainErr != nil {
						invalid("plain prefixed "+f.system, plainErr)
					}
					_, err = layer.list("media", domain.ListQuery{
						Filters:    []domain.Eq{{Field: f.system, Value: f.systemValue}},
						Predicates: []domain.Filter{domain.FilterEq(f.system, f.systemValue)},
					})
					invalid("plain prefixed with predicate "+f.system, err)

					// Bare names must be declared; prefixed names also work on collections without those data fields.
					_, err = layer.list("plain", domain.ListQuery{Predicates: []domain.Filter{domain.FilterNe(f.bare, "x")}})
					invalid("undeclared predicate "+f.bare, err)
					if layer.name == "service" {
						_, err = layer.list("plain", domain.ListQuery{Filters: []domain.Eq{{Field: f.bare, Value: "x"}}})
						invalid("undeclared plain filter "+f.bare, err)
					} else {
						// Direct legacy list queries on undeclared data fields do not have to reject them at the store.
						page, err := layer.list("plain", domain.ListQuery{Filters: []domain.Eq{{Field: f.bare, Value: "x"}}})
						must(t, err)
						if len(page.Records) != 0 {
							t.Fatalf("undeclared plain filter %s returned %d records", f.bare, len(page.Records))
						}
					}
					if layer.name == "service" {
						_, err = layer.list("plain", domain.ListQuery{Filters: []domain.Eq{{Field: f.bare, Value: "x"}}, OrderBy: []domain.SortField{{Field: f.system}}})
						invalid("undeclared plain filter with order "+f.bare, err)
					}
					_, err = layer.list("plain", domain.ListQuery{OrderBy: []domain.SortField{{Field: f.bare}}})
					invalid("undeclared order "+f.bare, err)
					_, err = layer.agg("plain", domain.AggregateSpec{GroupBy: []string{f.bare}, Metrics: count})
					invalid("undeclared group "+f.bare, err)
					_, err = layer.agg("plain", domain.AggregateSpec{Groups: []domain.AggregateGroup{{Field: f.bare}}, Metrics: count})
					invalid("undeclared groups "+f.bare, err)
					bareNe := domain.FilterNe(f.bare, "x")
					_, err = layer.agg("plain", domain.AggregateSpec{Where: &bareNe, Metrics: count})
					invalid("undeclared aggregate where "+f.bare, err)

					sys := domain.FilterGte(f.system, "2026-01-01T00:00:00Z")
					_, err = layer.list("plain", domain.ListQuery{Predicates: []domain.Filter{sys}, OrderBy: []domain.SortField{{Field: f.system}}})
					must(t, err)
					_, err = layer.agg("plain", domain.AggregateSpec{Where: &sys, Groups: []domain.AggregateGroup{{Field: f.system, Bucket: domain.BucketDay}}, Metrics: count})
					must(t, err)
				}

				for _, name := range []string{"$id", "$CreatedAt", "$$createdAt", "$"} {
					_, err := layer.list("media", domain.ListQuery{Predicates: []domain.Filter{domain.FilterEq(name, "x")}})
					invalid("unknown predicate "+name, err)
					_, err = layer.list("media", domain.ListQuery{OrderBy: []domain.SortField{{Field: name}}})
					invalid("unknown order "+name, err)
					_, err = layer.agg("media", domain.AggregateSpec{GroupBy: []string{name}, Metrics: count})
					invalid("unknown group "+name, err)
				}
			})
		}
	})
}
