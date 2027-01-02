package mount_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/mount"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

type pack struct{ name string }

func (p pack) Name() string                                   { return p.name }
func (pack) Actions() map[string]ports.ActionHandler          { return nil }
func (pack) ActionCapabilities() map[string]domain.Capability { return nil }
func (pack) MCPTools() []ports.MCPToolSpec                    { return nil }
func (pack) Bind(entity.Model) (ports.ModuleBinding, error)   { return ports.ModuleBinding{}, nil }

func TestCheckMounts(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	_ = svc.RegisterModule(pack{"one"})
	_ = svc.RegisterModule(pack{"two"})
	model := json.RawMessage(`{"$schema":"urn:smarty-cab:entity:3","version":3,"name":"m","collections":[{"name":"c","fields":[{"name":"f","type":"string"}]}]}`)
	if _, err := svc.CreateDataset(ctx, domain.OfflinePrincipal{}, domain.Dataset{ID: "a", Name: "a", EntityModel: model}); err != nil {
		t.Fatal(err)
	}
	err := mount.CheckMounts(ctx, svc)
	if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "one on a, two on a") {
		t.Fatalf("expected missing mounts: %v", err)
	}
	testutil.Must(mount.Mount(http.NewServeMux(), svc, httpapi.Config{OfflineMode: true}))
	if err := mount.MountModules(ctx, svc, map[string][]string{"a": {"one", "two"}}); err != nil {
		t.Fatal(err)
	}
	if err := mount.CheckMounts(ctx, svc); err != nil {
		t.Fatal(err)
	}
}
