// Package integration runs fastygo/cms and fastygo/crm together on one fastygo/server.
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fastygo/cms/pkg/cms"
	"github.com/fastygo/cms/pkg/presets/site"
	"github.com/fastygo/crm/pkg/crm"
	"github.com/fastygo/crm/pkg/presets/sales"
	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/mount"
	"github.com/fastygo/server/pkg/outbox"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/factory"
)

func wire(t *testing.T, st ports.Store) *service.CoreService {
	t.Helper()
	svc := service.NewCoreService(st, st, st, st, st)
	c, err := cms.NewModule(svc, site.Profile())
	if err != nil {
		t.Fatal(err)
	}
	r, err := crm.NewModule(svc, sales.Profile())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []ports.Module{c, r} {
		if err := svc.RegisterModule(m); err != nil {
			t.Fatal(err)
		}
	}
	return svc
}

func TestCMSAndCRMOnOneServer(t *testing.T) {
	ctx := context.Background()
	dsn := "sqlite://" + filepath.Join(t.TempDir(), "it.db")
	st, err := factory.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := wire(t, st)
	admin := domain.OfflinePrincipal{}
	for id, model := range map[string]json.RawMessage{"site": site.EntityModel(), "sales": sales.EntityModel()} {
		if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: id, Name: id, EntityModel: model}); err != nil {
			t.Fatal(err)
		}
	}
	mounts := map[string][]string{"site": {"cms"}, "sales": {"crm"}}
	if err := mount.CheckMounts(ctx, svc); err == nil {
		t.Fatal("unmounted modules were not reported")
	}
	if err := mount.MountModules(ctx, svc, mounts); err != nil {
		t.Fatal(err)
	}
	if err := mount.CheckMounts(ctx, svc); err != nil {
		t.Fatal(err)
	}
	svc.RequireMounts()
	if err := mount.MountModules(ctx, svc, map[string][]string{"site": {"crm"}}); err == nil {
		t.Fatal("crm mounted on an incompatible schema")
	}

	mux := http.NewServeMux()
	testutil.Must(mount.Mount(mux, svc, httpapi.Config{Credentials: []httpapi.Credential{
		{Token: "editor", ID: "editor", Grants: []domain.Grant{{Dataset: "site", Role: domain.RoleWrite}}},
		{Token: "seller", ID: "seller", Grants: []domain.Grant{{Dataset: "sales", Role: domain.RoleWrite}}},
	}}))
	call := func(token, method, path, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/datasets/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(testutil.WithDeadlines(rec), req)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.Bytes()
	}

	call("editor", "POST", "site/collections/pages/records", `{"id":"home","data":{"slug":"/home","locale":"en","title":"Home"}}`, 201)
	call("editor", "POST", "site/actions/cms.publish", `{"recordId":"home"}`, 200)
	var route cms.RouteResolution
	if err := json.Unmarshal(call("editor", "POST", "site/actions/cms.routes.resolve", `{"locale":"en","slug":"/home"}`, 200), &route); err != nil || route.StatusCode != 200 {
		t.Fatalf("route: %+v %v", route, err)
	}
	call("editor", "GET", "sales/collections/deals/records", "", 403)

	call("seller", "POST", "sales/collections/intake/records", `{"id":"lead","data":{"sourceDatasetId":"site","subject":"Lead","status":"new"}}`, 201)
	var promoted struct {
		Record domain.Record `json:"record"`
	}
	if err := json.Unmarshal(call("seller", "POST", "sales/actions/crm.intake.promote", `{"intakeId":"lead"}`, 200), &promoted); err != nil || promoted.Record.ID == "" {
		t.Fatalf("promote: %+v %v", promoted, err)
	}
	call("seller", "POST", "sales/actions/crm.stage.transition", `{"recordId":"`+promoted.Record.ID+`","toStage":"qualified"}`, 200)
	call("seller", "POST", "site/actions/cms.unpublish", `{"recordId":"home"}`, 403)

	d, err := outbox.NewDispatcher(svc.Jobs(), outbox.Config{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, topic := range []string{"cms.content.published", "crm.intake.promoted"} {
		d.Handle(topic, func(_ context.Context, j domain.Job) error {
			seen[j.Topic] = j.DatasetID
			return nil
		})
	}
	if n, err := d.Drain(ctx); err != nil || n != 2 || seen["cms.content.published"] != "site" || seen["crm.intake.promoted"] != "sales" {
		t.Fatalf("outbox: %d %v %v", n, seen, err)
	}

	// A second process on the same database keeps indexes and guards after mounting.
	other, err := factory.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	again := wire(t, other)
	if err := mount.MountModules(ctx, again, mounts); err != nil {
		t.Fatal(err)
	}
	deal, err := again.GetRecord(ctx, admin, "sales", "deals", promoted.Record.ID)
	if err != nil || deal.Data["stage"] != "qualified" {
		t.Fatalf("deal: %+v %v", deal, err)
	}
	if _, err := again.PatchRecord(ctx, admin, "sales", "deals", deal.ID, map[string]any{"stage": "won"}, deal.Version); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("guard after restart: %v", err)
	}
	if !again.HasIndex(ctx, "site", "pages", "cms_published_slug") {
		t.Fatal("cms index missing")
	}
}
