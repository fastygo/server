package integration

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/cms/pkg/cms"
	"github.com/fastygo/cms/pkg/presets/site"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mount"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

// startHost is the startup sequence documented in AGENTS.md.
func startHost(ctx context.Context, svc *service.CoreService, mounts map[string][]string) error {
	if err := mount.MountModules(ctx, svc, mounts); err != nil {
		return err
	}
	if err := mount.CheckMounts(ctx, svc); err != nil {
		return err
	}
	svc.RequireMounts()
	return nil
}

func TestHostStartup(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := wire(t, st)
	admin := domain.OfflinePrincipal{}
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "site", Name: "site", EntityModel: site.EntityModel()}); err != nil {
		t.Fatal(err)
	}
	if err := startHost(ctx, svc, nil); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("startup without mounts: %v", err)
	}
	if err := startHost(ctx, svc, map[string][]string{"site": {"cms"}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"live", "draft"} {
		if _, err := svc.CreateRecord(ctx, admin, "site", "pages", id, map[string]any{"slug": "/live", "locale": "en", "title": id, "status": cms.StatusDraft}); err != nil {
			t.Fatal(err)
		}
	}
	act := func(name, body string) any {
		out, err := svc.ExecuteAction(ctx, admin, "site", "cms."+name, json.RawMessage(body))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	act("publish", `{"recordId":"live"}`)
	act("slug.rename", `{"recordId":"draft","newSlug":"/draft"}`)
	if r := act("routes.resolve", `{"locale":"en","slug":"/live"}`).(cms.RouteResolution); r.StatusCode != 200 {
		t.Fatalf("live route: %+v", r)
	}
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{ID: "late", Name: "late", EntityModel: site.EntityModel()}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExecuteAction(ctx, admin, "late", "cms.routes.resolve", json.RawMessage(`{"locale":"en","slug":"/"}`)); err == nil {
		t.Fatal("unmounted dataset accepted an action")
	}
}
