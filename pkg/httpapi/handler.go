package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fastygo/server/internal/requestbody"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/service"
)

// Config configures the pure net/http handler.
type Config struct {
	BasePath     string
	BearerToken  string
	BearerGrants []domain.Grant // dataset grants for BearerToken; none means no access
	Credentials  []Credential
	OfflineMode  bool
	// MaxSnapshotExports bounds concurrent full snapshot exports; zero uses 1 and a negative value disables the limit.
	MaxSnapshotExports int
	// SnapshotExportWait bounds how long a full snapshot export waits for a slot.
	// Zero uses DefaultSnapshotExportWait (5 seconds). Negative values are rejected.
	SnapshotExportWait time.Duration
	// MaxSnapshotImports bounds concurrent full and delta snapshot imports.
	// Zero uses 1. Negative values are rejected.
	MaxSnapshotImports int
	// MaxRequestBytes limits REST request bodies and the embedded MCP handler.
	// Zero uses DefaultMaxRequestBytes (1 MiB). Negative values make NewHandler
	// return an error. Limits cannot be disabled.
	MaxRequestBytes int64
	// MaxSnapshotBytes limits snapshot imports, including delta sync snapshots.
	// Zero uses DefaultMaxSnapshotBytes (256 MiB). Negative values make NewHandler
	// return an error.
	MaxSnapshotBytes int64
}

// Validate checks the configured limits. Zero values select defaults.
// A negative MaxSnapshotExports disables the export limit; all other negative
// limits are rejected with domain.ErrValidation.
func (c Config) Validate() error {
	return errors.Join(
		requestbody.Validate("MaxRequestBytes", c.MaxRequestBytes),
		requestbody.Validate("MaxSnapshotBytes", c.MaxSnapshotBytes),
		requestbody.Validate("MaxSnapshotImports", int64(c.MaxSnapshotImports)),
		validateWait(c.SnapshotExportWait),
	)
}

// Defaults for Config.MaxRequestBytes and Config.MaxSnapshotBytes.
const (
	DefaultMaxRequestBytes  int64 = requestbody.DefaultMaxRequestBytes
	DefaultMaxSnapshotBytes int64 = requestbody.DefaultMaxSnapshotBytes
)

// Handler exposes CoreService over standard net/http (zero framework coupling).
type Handler struct {
	svc        *service.CoreService
	cfg        Config
	auth       Authenticator
	mcpAuth    Authenticator
	customAuth bool
	mcp        *mcp.Handler
	mux        *http.ServeMux

	exports chan struct{}
	imports chan struct{}
	logger  *slog.Logger

	// Internal hooks for tests; set before serving requests.
	onImportReleased func()
	onExportWaiting  func()
}

// NewHandler creates the REST and MCP transport. Without options it uses StaticTokens(cfg).
// It returns an error if cfg is invalid or the embedded MCP handler cannot be created.
func NewHandler(svc *service.CoreService, cfg Config, opts ...Option) (*Handler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.BasePath) == "" {
		cfg.BasePath = "/api/v1"
	}
	cfg.BasePath = strings.TrimRight(cfg.BasePath, "/")
	cfg.MaxRequestBytes = requestbody.Limit(cfg.MaxRequestBytes, DefaultMaxRequestBytes)
	cfg.MaxSnapshotBytes = requestbody.Limit(cfg.MaxSnapshotBytes, DefaultMaxSnapshotBytes)
	static := StaticTokens(cfg)
	h := &Handler{
		svc:     svc,
		cfg:     cfg,
		auth:    static,
		mcpAuth: static.MCP(),
		mux:     http.NewServeMux(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	h.exports = exportSlots(cfg.MaxSnapshotExports)
	h.imports = exportSlots(cfg.MaxSnapshotImports)
	var err error
	if h.customAuth {
		h.mcp, err = mcp.NewHandler(svc, nil, mcp.WithAuthenticator(h.mcpAuth), mcp.WithLogger(h.logger), mcp.WithConfig(mcp.Config{MaxRequestBytes: cfg.MaxRequestBytes}))
	} else {
		h.mcp, err = mcp.NewHandler(svc, PrincipalFunc(h.mcpAuth), mcp.WithLogger(h.logger), mcp.WithConfig(mcp.Config{MaxRequestBytes: cfg.MaxRequestBytes}))
	}
	if err != nil {
		return nil, err
	}
	h.registerRoutes()
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

func (h *Handler) registerRoutes() {
	bp := h.cfg.BasePath
	h.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	h.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	h.mux.Handle("POST /mcp", h.mcp)

	h.mux.HandleFunc("GET "+bp+"/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"server":   "fastygo/server",
			"version":  "0.1.0",
			"basePath": bp,
			"entity":   "urn:smarty-cab:entity:3",
			"modules":  h.svc.RegisteredModules(),
			"mcp":      "/mcp",
		})
	})

	h.protected("GET "+bp+"/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		doc, err := h.svc.BuildOpenAPI(r.Context(), h.resolvePrincipal(r), bp)
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(doc))
	})

	h.protected("GET "+bp+"/datasets", func(w http.ResponseWriter, r *http.Request) {
		ds, err := h.svc.ListDatasets(r.Context(), h.resolvePrincipal(r))
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"datasets": ds})
	})

	h.protected("POST "+bp+"/datasets", func(w http.ResponseWriter, r *http.Request) {
		var ds domain.Dataset
		if err := decodeJSON(w, r, h.cfg.MaxRequestBytes, &ds); err != nil {
			h.writeErr(w, r, err)
			return
		}
		out, err := h.svc.CreateDataset(r.Context(), h.resolvePrincipal(r), ds)
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, out)
	})

	h.protected("PUT "+bp+"/datasets/{dataset}/schema", func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		if err := decodeJSON(w, r, h.cfg.MaxRequestBytes, &raw); err != nil {
			h.writeErr(w, r, err)
			return
		}
		out, err := h.svc.SetDatasetSchema(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), raw)
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})

	h.protected("GET "+bp+"/datasets/{dataset}/collections/{collection}/records", func(w http.ResponseWriter, r *http.Request) {
		params := r.URL.Query()
		if len(params) > 0 {
			q := domain.Query{Cursor: params.Get("cursor")}
			if raw := params.Get("limit"); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil {
					h.writeErr(w, r, domain.ErrValidation)
					return
				}
				q.Limit = n
			}
			for k, v := range params {
				if field, ok := strings.CutPrefix(k, "filter."); ok {
					if q.Filter == nil {
						q.Filter = map[string]string{}
					}
					q.Filter[field] = v[0]
				}
			}
			lq := domain.ListQuery{Cursor: q.Cursor, Limit: q.Limit}
			if lq.Limit == 0 {
				lq.Limit = domain.DefaultPageSize
			}
			for _, f := range q.FilterFields() {
				lq.Filters = append(lq.Filters, domain.Eq{Field: f, Value: q.Filter[f]})
			}
			page, err := h.svc.ListRecordsQuery(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("collection"), lq)
			if err != nil {
				h.writeErr(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, page)
			return
		}
		rows, err := h.svc.ListRecords(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("collection"))
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"records": rows})
	})

	h.protected("POST "+bp+"/datasets/{dataset}/collections/{collection}/records", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID   string         `json:"id"`
			Data map[string]any `json:"data"`
		}
		if err := decodeJSON(w, r, h.cfg.MaxRequestBytes, &body); err != nil {
			h.writeErr(w, r, err)
			return
		}
		out, err := h.svc.CreateRecord(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("collection"), body.ID, body.Data)
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, out)
	})

	h.protected("GET "+bp+"/datasets/{dataset}/collections/{collection}/records/{id}", func(w http.ResponseWriter, r *http.Request) {
		out, err := h.svc.GetRecord(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("collection"), r.PathValue("id"))
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})

	h.protected("PATCH "+bp+"/datasets/{dataset}/collections/{collection}/records/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Version int64          `json:"version"`
			Data    map[string]any `json:"data"`
		}
		if err := decodeJSON(w, r, h.cfg.MaxRequestBytes, &body); err != nil {
			h.writeErr(w, r, err)
			return
		}
		out, err := h.svc.PatchRecord(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("collection"), r.PathValue("id"), body.Data, body.Version)
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})

	h.protected("DELETE "+bp+"/datasets/{dataset}/collections/{collection}/records/{id}", func(w http.ResponseWriter, r *http.Request) {
		tb, err := h.svc.DeleteRecord(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("collection"), r.PathValue("id"))
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, tb)
	})

	h.protected("POST "+bp+"/datasets/{dataset}/indexes", func(w http.ResponseWriter, r *http.Request) {
		var spec domain.IndexSpec
		if err := decodeJSON(w, r, h.cfg.MaxRequestBytes, &spec); err != nil {
			h.writeErr(w, r, err)
			return
		}
		if err := h.svc.EnsureIndex(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), spec); err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, spec)
	})

	h.protected("GET "+bp+"/datasets/{dataset}/jobs/dead", func(w http.ResponseWriter, r *http.Request) {
		jobs, err := h.svc.DeadJobs(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"))
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
	})

	h.protected("POST "+bp+"/datasets/{dataset}/jobs/dead/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		if err := h.svc.RetryDeadJob(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("id")); err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "requeued"})
	})

	h.protected("POST "+bp+"/datasets/{dataset}/actions/{action}", func(w http.ResponseWriter, r *http.Request) {
		var input json.RawMessage
		if err := requestbody.Decode(w, r, h.cfg.MaxRequestBytes, &input, true); err != nil {
			h.writeErr(w, r, err)
			return
		}
		out, err := h.svc.ExecuteAction(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("action"), input)
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})

	h.protected("POST "+bp+"/datasets/{dataset}/mutations/{binding}", func(w http.ResponseWriter, r *http.Request) {
		var env domain.IntakeEnvelope
		if err := decodeJSON(w, r, h.cfg.MaxRequestBytes, &env); err != nil {
			h.writeErr(w, r, err)
			return
		}
		rec, duplicate, err := h.svc.SubmitIntake(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("binding"), env)
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		code := http.StatusCreated
		if duplicate {
			code = http.StatusOK
		}
		writeJSON(w, code, map[string]any{"record": rec, "duplicate": duplicate})
	})

	h.protected("GET "+bp+"/datasets/{dataset}/snapshot", func(w http.ResponseWriter, r *http.Request) {
		var since int64
		if raw := r.URL.Query().Get("since"); raw != "" {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v < 0 {
				h.writeErr(w, r, domain.ErrValidation)
				return
			}
			since = v
		}
		if since == 0 {
			release, err := h.waitExport(r.Context())
			if errors.Is(err, errSnapshotExportBusy) {
				w.Header().Set("Retry-After", "1")
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": ErrorCodeSnapshotExportBusy})
				return
			}
			if err != nil {
				h.writeErr(w, r, err)
				return
			}
			defer release()
		}
		snap, err := h.svc.ExportSnapshot(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), since)
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, snap)
	})

	h.protected("GET "+bp+"/datasets/{dataset}/conflicts", func(w http.ResponseWriter, r *http.Request) {
		list, err := h.svc.SyncConflicts(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"))
		if err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"conflicts": list})
	})

	h.protected("DELETE "+bp+"/datasets/{dataset}/conflicts/{collection}/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := h.svc.ResolveSyncConflict(r.Context(), h.resolvePrincipal(r), r.PathValue("dataset"), r.PathValue("collection"), r.PathValue("id")); err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "resolved"})
	})

	h.protected("POST "+bp+"/datasets/{dataset}/snapshot", func(w http.ResponseWriter, r *http.Request) {
		release, ok := h.acquireImport()
		if !ok {
			w.Header().Set("Retry-After", "1")
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": ErrorCodeSnapshotImportBusy})
			return
		}
		defer release()
		var snap domain.Snapshot
		if err := decodeJSON(w, r, h.cfg.MaxSnapshotBytes, &snap); err != nil {
			h.writeErr(w, r, err)
			return
		}
		if snap.DatasetID != r.PathValue("dataset") {
			h.writeErr(w, r, domain.ErrValidation)
			return
		}
		if err := h.svc.ApplySnapshot(r.Context(), h.resolvePrincipal(r), snap); err != nil {
			h.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "applied"})
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	return requestbody.Decode(w, r, limit, v, false)
}
