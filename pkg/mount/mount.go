package mount

import (
	"net/http"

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
