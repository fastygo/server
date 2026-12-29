package mount

import (
	"context"
	"fmt"
	"net/http"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
)

// MuxRegistrar matches net/http.ServeMux and thin Laravel Go router adapters.
type MuxRegistrar interface {
	Handle(pattern string, handler http.Handler)
}

// Mount attaches fastygo/server's standard http.Handler onto any host router (SSR starter, CMS, CRM).
func Mount(mux MuxRegistrar, svc *service.CoreService, cfg httpapi.Config) *httpapi.Handler {
	h := httpapi.NewHandler(svc, cfg)
	mux.Handle("/", h)
	return h
}

// MountModules validates and mounts modules on datasets before serving traffic.
// mounts maps a dataset ID to the module names it uses.
func MountModules(ctx context.Context, svc *service.CoreService, mounts map[string][]string) error {
	for datasetID, names := range mounts {
		for _, name := range names {
			if err := svc.MountModule(ctx, domain.OfflinePrincipal{}, datasetID, name); err != nil {
				return fmt.Errorf("mount %s on %s: %w", name, datasetID, err)
			}
		}
	}
	return nil
}
