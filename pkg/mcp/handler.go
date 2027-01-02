package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/fastygo/server/internal/limits"
	"github.com/fastygo/server/internal/requesterr"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/requestbody"
	"github.com/fastygo/server/pkg/service"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

// JSON-RPC error codes for interrupted MCP requests and oversized request bodies.
const (
	CodeRequestCanceled    = -32008
	CodePayloadTooLarge    = -32013
	CodeDeadlineExceeded   = -32054
	CodeRequestBodyTimeout = -32048
	CodeWritePaused        = -32053
)

// DefaultMaxRequestBytes is the default MCP request body limit (1 MiB).
const DefaultMaxRequestBytes int64 = requestbody.DefaultMaxBytes

// Config configures MCP request limits.
type Config struct {
	// MaxRequestBytes limits the request body. Zero uses DefaultMaxRequestBytes
	// (1 MiB). Negative values make the constructor return an error.
	// The limit cannot be disabled.
	MaxRequestBytes int64
	// RequestBodyIdleTimeout is the maximum time without receiving body bytes.
	// Zero uses 10 seconds. Negative values are rejected.
	RequestBodyIdleTimeout time.Duration
	// RequestBodyWindow is the fixed window for checking minimum body throughput.
	// Zero uses 20 seconds. Negative values are rejected.
	RequestBodyWindow time.Duration
	// RequestBodyMinBytes is the minimum number of body bytes required in each
	// complete window. Zero uses 128 KiB. Negative values are rejected.
	RequestBodyMinBytes int64
}

// Validate checks the configured limits. A zero value selects the default.
func (c Config) Validate() error {
	return errors.Join(
		limits.Validate("MaxRequestBytes", c.MaxRequestBytes),
		limits.Validate("RequestBodyIdleTimeout", int64(c.RequestBodyIdleTimeout)),
		limits.Validate("RequestBodyWindow", int64(c.RequestBodyWindow)),
		limits.Validate("RequestBodyMinBytes", c.RequestBodyMinBytes),
	)
}

// WithConfig applies cfg to the MCP handler.
func WithConfig(cfg Config) Option {
	return func(h *Handler) error {
		if err := cfg.Validate(); err != nil {
			return err
		}
		h.maxRequestBytes = limits.Limit(cfg.MaxRequestBytes, DefaultMaxRequestBytes)
		h.bodyPolicy = requestbody.Options{IdleTimeout: cfg.RequestBodyIdleTimeout, Window: cfg.RequestBodyWindow, MinBytes: cfg.RequestBodyMinBytes}
		return nil
	}
}

type rpcError struct {
	Code    int               `json:"code"`
	Message string            `json:"message"`
	Data    map[string]string `json:"data,omitempty"`
	cause   error
}

// toolError maps a service error to a JSON-RPC error.
func toolError(err error) *rpcError {
	e := &rpcError{Code: -32000, Message: err.Error(), cause: err}
	if errors.Is(err, domain.ErrWritePaused) && requesterr.Classify(nil, err) == http.StatusServiceUnavailable {
		e.Code = CodeWritePaused
		e.Message = requesterr.WritePaused
		e.Data = map[string]string{"reason": requesterr.WritePaused}
		return e
	}
	if errors.Is(err, domain.ErrTenantUnconfigured) {
		e.Data = map[string]string{"reason": "tenant_unconfigured"}
	}
	return e
}

// Handler serves JSON-RPC 2.0 MCP over standard net/http backed by CoreService.
type Handler struct {
	svc       *service.CoreService
	principal func(r *http.Request) domain.Principal

	customAuth    bool
	authenticator Authenticator

	providers       []ToolProvider
	provided        map[string]providedTool
	err             error
	logger          *slog.Logger
	maxRequestBytes int64
	bodyPolicy      requestbody.Options
	snapshots       *SnapshotSlots
	basePath        string
}

// WithBasePath sets the REST base path reported by the capabilities and
// openapi.get tools. Empty uses /api/v1.
func WithBasePath(basePath string) Option {
	return func(h *Handler) error {
		h.basePath = basePath
		return nil
	}
}

// NewHandler creates an MCP handler. Options are applied in order.
// It returns an error if an option, the configuration, or the registered tools are invalid.
func NewHandler(svc *service.CoreService, principalFn func(r *http.Request) domain.Principal, opts ...Option) (*Handler, error) {
	if principalFn == nil {
		principalFn = func(_ *http.Request) domain.Principal {
			return domain.DefaultAgentPrincipal("mcp-default")
		}
	}
	h := &Handler{svc: svc, principal: principalFn, maxRequestBytes: DefaultMaxRequestBytes, basePath: "/api/v1"}
	for _, opt := range opts {
		if err := opt(h); err != nil {
			return nil, err
		}
	}
	if err := h.registerTools(); err != nil {
		return nil, err
	}
	if h.snapshots == nil {
		h.snapshots = NewSnapshotSlots(0, 0, 0, 0)
	}
	if h.basePath == "" {
		h.basePath = "/api/v1"
	}
	return h, nil
}

// WithLogger sets the logger for MCP errors. A nil logger uses slog.Default().
func WithLogger(logger *slog.Logger) Option {
	return func(h *Handler) error {
		h.logger = logger
		return nil
	}
}

// NewHandlerWithTools is equivalent to NewHandler.
//
// Deprecated: use NewHandler, which also returns construction errors.
func NewHandlerWithTools(svc *service.CoreService, principalFn func(r *http.Request) domain.Principal, opts ...Option) (*Handler, error) {
	return NewHandler(svc, principalFn, opts...)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if errors.Is(r.Context().Err(), context.Canceled) {
		h.writeContextError(w, r, nil, r.Context().Err())
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.err != nil {
		requesterr.Log(r.Context(), h.logger, "mcp", http.StatusInternalServerError, h.err)
		w.WriteHeader(http.StatusInternalServerError)
		writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32603, Message: h.err.Error()}})
		return
	}
	var p domain.Principal
	if h.customAuth {
		var err error
		if isNil(h.authenticator) {
			err = domain.ErrUnauthorized
		} else {
			p, err = h.authenticator.Authenticate(r)
		}
		if err == nil && isNil(p) {
			err = domain.ErrUnauthorized
		}
		if err != nil {
			h.writeAuthError(w, r, nil, err)
			return
		}
	}
	var req rpcRequest
	if err := h.decodeJSON(w, r, h.maxRequestBytes, &req); err != nil {
		if errors.Is(err, requesterr.ErrBodyDeadlineUnsupported) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusInternalServerError)
			writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{
				Code:    -32603,
				Message: requesterr.BodyDeadlineUnsupported,
				Data:    map[string]string{"reason": requesterr.BodyDeadlineUnsupported},
				cause:   err,
			}})
			return
		}
		if errors.Is(err, requesterr.ErrRequestBodyTimeout) {
			requesterr.Log(r.Context(), h.logger, "mcp", http.StatusRequestTimeout, err)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusRequestTimeout)
			writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{
				Code:    CodeRequestBodyTimeout,
				Message: requesterr.RequestBodyTimeout,
				Data:    map[string]string{"reason": requesterr.RequestBodyTimeout},
				cause:   err,
			}})
			return
		}
		if ctxErr := r.Context().Err(); ctxErr != nil {
			h.writeContextError(w, r, nil, ctxErr)
			return
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{
				Code:    CodePayloadTooLarge,
				Message: requesterr.PayloadTooLarge,
				Data:    map[string]string{"reason": requesterr.PayloadTooLarge},
				cause:   err,
			}})
			return
		}
		var syntax *json.SyntaxError
		// Go 1.26 and Go 1.27 report the encoding/json nesting limit differently.
		if errors.As(err, &syntax) && (syntax.Error() == "exceeded max depth" ||
			syntax.Error() == "invalid character '[' exceeded max depth" ||
			syntax.Error() == "invalid character '{' exceeded max depth") {
			derr := fmt.Errorf("%w: nesting exceeds %d", domain.ErrValidation, domain.MaxNestingDepth)
			writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32602, Message: derr.Error(), cause: derr}})
			return
		}
		writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
		return
	}
	if !h.customAuth {
		holder := &authErrorHolder{}
		r = r.WithContext(context.WithValue(r.Context(), authErrorKey{}, holder))
		p = h.principal(r)
		if holder.err != nil {
			h.writeAuthError(w, r, req.ID, holder.err)
			return
		}
	}
	if p == nil {
		if errors.Is(r.Context().Err(), context.Canceled) {
			h.writeContextError(w, r, req.ID, r.Context().Err())
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32001, Message: "unauthorized"}})
		return
	}
	if err := r.Context().Err(); err != nil {
		h.writeContextError(w, r, req.ID, err)
		return
	}
	res, rpcErr := h.dispatch(r.Context(), p, req)
	if rpcErr != nil {
		if errors.Is(r.Context().Err(), context.Canceled) {
			h.writeContextError(w, r, req.ID, r.Context().Err())
			return
		}
		if rpcErr.cause != nil {
			code := requesterr.Classify(r.Context(), rpcErr.cause)
			if requesterr.Context(code) {
				h.writeContextError(w, r, req.ID, rpcErr.cause)
				return
			}
			if code == http.StatusServiceUnavailable && errors.Is(rpcErr.cause, domain.ErrWritePaused) {
				w.Header().Set("Retry-After", "1")
			}
			if errors.Is(rpcErr.cause, errSnapshotImportBusy) || errors.Is(rpcErr.cause, errSnapshotExportBusy) {
				w.Header().Set("Retry-After", "1")
			}
			requesterr.Log(r.Context(), h.logger, "mcp", code, rpcErr.cause)
		}
	}
	writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res, Error: rpcErr})
}

func (h *Handler) dispatch(ctx context.Context, p domain.Principal, req rpcRequest) (any, *rpcError) {
	if err := domain.CheckJSONDepth(req.Params); err != nil {
		return nil, &rpcError{Code: -32602, Message: err.Error(), cause: err}
	}
	if err := domain.CheckDataDepth(req.ID); err != nil {
		return nil, &rpcError{Code: -32602, Message: err.Error(), cause: err}
	}
	switch req.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2024-11-05",
			"serverInfo":      map[string]string{"name": "fastygo-server", "version": "0.1.0"},
			"capabilities":    map[string]any{"tools": map[string]any{}},
		}, nil

	case "tools/list":
		str := map[string]string{"type": "string"}
		obj := map[string]string{"type": "object"}
		tool := func(name, desc string, props map[string]any, required ...string) map[string]any {
			schema := map[string]any{"type": "object", "properties": props}
			if len(required) > 0 {
				schema["required"] = required
			}
			return map[string]any{"name": name, "description": desc, "inputSchema": schema}
		}
		tools := []map[string]any{
			tool("datasets.list", "List datasets", map[string]any{}),
			tool("records.list", "List records in a dataset collection (PII-safe)", map[string]any{"datasetId": str, "collection": str,
				"filters": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"field": str, "value": str}, "required": []string{"field", "value"}}},
				"limit":   map[string]string{"type": "integer"}, "cursor": str}, "datasetId", "collection"),
			tool("records.query", "Query a filtered page of records (PII-safe)", map[string]any{"datasetId": str, "collection": str,
				"filter": obj, "limit": map[string]string{"type": "integer"}, "cursor": str}, "datasetId", "collection"),
			tool("records.create", "Create a validated Entity v3 record", map[string]any{"datasetId": str, "collection": str, "id": str, "data": obj}, "datasetId", "collection", "data"),
		}
		tools = append(tools, parityToolList(tool)...)
		for _, mt := range h.svc.ModuleMCPTools() {
			tools = append(tools, tool(mt.Name, mt.Description, map[string]any{"datasetId": str, "input": obj}, "datasetId"))
		}
		names := make([]string, 0, len(h.provided))
		for name := range h.provided {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			d := h.provided[name].desc
			tools = append(tools, map[string]any{"name": d.Name, "description": d.Description, "inputSchema": d.InputSchema})
		}
		return map[string]any{"tools": tools}, nil

	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &call); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params"}
		}
		return h.callTool(ctx, p, call.Name, call.Arguments)

	default:
		return nil, &rpcError{Code: -32601, Message: "method not found"}
	}
}

func (h *Handler) callTool(ctx context.Context, p domain.Principal, name string, args json.RawMessage) (any, *rpcError) {
	switch name {
	case "datasets.list":
		ds, err := h.svc.ListDatasets(ctx, p)
		if err != nil {
			return nil, toolError(err)
		}
		return map[string]any{"datasets": ds}, nil

	case "records.list":
		var in struct {
			DatasetID  string `json:"datasetId"`
			Collection string `json:"collection"`
		}
		var lq domain.ListQuery
		if len(args) > 0 {
			if err := json.Unmarshal(args, &in); err != nil {
				return nil, &rpcError{Code: -32602, Message: "invalid arguments"}
			}
			var err error
			lq, err = domain.DecodeListQuery(args)
			if err != nil {
				return nil, &rpcError{Code: -32602, Message: "invalid arguments"}
			}
		}
		inList := lq
		if len(inList.Filters) == 0 && len(inList.Predicates) == 0 && inList.Cursor == "" && inList.Limit == 0 {
			rows, err := h.svc.ListRecords(ctx, p, in.DatasetID, in.Collection)
			if err != nil {
				return nil, toolError(err)
			}
			return map[string]any{"records": rows}, nil
		}
		page, err := h.svc.ListRecordsQuery(ctx, p, in.DatasetID, in.Collection, inList)
		if err != nil {
			return nil, toolError(err)
		}
		if page.Records == nil {
			page.Records = []domain.Record{}
		}
		return page, nil

	case "records.query":
		var in struct {
			DatasetID  string `json:"datasetId"`
			Collection string `json:"collection"`
			domain.Query
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid arguments"}
		}
		page, err := h.svc.QueryRecords(ctx, p, in.DatasetID, in.Collection, in.Query)
		if err != nil {
			return nil, toolError(err)
		}
		return page, nil

	case "records.create":
		var in struct {
			DatasetID  string         `json:"datasetId"`
			Collection string         `json:"collection"`
			ID         string         `json:"id"`
			Data       map[string]any `json:"data"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid arguments"}
		}
		rec, err := h.svc.CreateRecord(ctx, p, in.DatasetID, in.Collection, in.ID, in.Data)
		if err != nil {
			return nil, toolError(err)
		}
		return map[string]any{"record": rec}, nil

	default:
		if out, e, ok := h.callParityTool(ctx, p, name, args); ok {
			return out, e
		}
		if t, ok := h.provided[name]; ok {
			return h.callProvided(ctx, p, t, args)
		}
		var in struct {
			DatasetID string          `json:"datasetId"`
			Input     json.RawMessage `json:"input"`
		}
		var argErr error
		if len(args) > 0 {
			argErr = json.Unmarshal(args, &in)
		}
		action := ""
		for _, mt := range h.svc.ModuleMCPTools() {
			if mt.Name == name {
				action = mt.Action
				if action == "" {
					action = mt.Name
				}
				if mt.RequiredCap != "" && !domain.CanOn(p, in.DatasetID, mt.RequiredCap) {
					return nil, &rpcError{Code: -32000, Message: domain.ErrForbidden.Error()}
				}
				break
			}
		}
		if action == "" {
			return nil, &rpcError{Code: -32602, Message: "unknown tool"}
		}
		if argErr != nil {
			derr := fmt.Errorf("%w: invalid arguments", domain.ErrValidation)
			return nil, &rpcError{Code: -32602, Message: derr.Error(), cause: derr}
		}
		out, err := h.svc.ExecuteAction(ctx, p, in.DatasetID, action, in.Input)
		if err != nil {
			return nil, toolError(err)
		}
		return out, nil
	}
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (h *Handler) writeContextError(w http.ResponseWriter, r *http.Request, id any, err error) {
	code := requesterr.Classify(r.Context(), err)
	requesterr.Log(r.Context(), h.logger, "mcp", code, err)
	if code == requesterr.ClientClosed {
		if !errors.Is(r.Context().Err(), context.Canceled) {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(code)
		// An inner operation may cancel while the client is still connected.
		if !errors.Is(r.Context().Err(), context.Canceled) {
			writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{
				Code:    CodeRequestCanceled,
				Message: "request canceled",
				Data:    map[string]string{"reason": "request_canceled"},
			}})
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{
		Code:    CodeDeadlineExceeded,
		Message: "request deadline exceeded",
		Data:    map[string]string{"reason": requesterr.GatewayTimeout},
	}})
}

func (h *Handler) writeAuthError(w http.ResponseWriter, r *http.Request, id any, err error) {
	if errors.Is(r.Context().Err(), context.Canceled) {
		h.writeContextError(w, r, id, r.Context().Err())
		return
	}
	if requesterr.Context(requesterr.Classify(nil, err)) {
		h.writeContextError(w, r, id, err)
		return
	}
	writeMCPAuthError(w, id, err)
}

func (h *Handler) decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	policy := h.bodyPolicy
	policy.Logger = h.logger
	policy.MaxBytes = limit
	return requestbody.DecodeJSON(w, r, policy, v)
}
