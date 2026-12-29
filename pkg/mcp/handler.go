package mcp

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/fastygo/server/pkg/domain"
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

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Handler serves JSON-RPC 2.0 MCP over standard net/http backed by CoreService.
type Handler struct {
	svc       *service.CoreService
	principal func(r *http.Request) domain.Principal
}

func NewHandler(svc *service.CoreService, principalFn func(r *http.Request) domain.Principal) *Handler {
	if principalFn == nil {
		principalFn = func(_ *http.Request) domain.Principal {
			return domain.DefaultAgentPrincipal("mcp-default")
		}
	}
	return &Handler{svc: svc, principal: principalFn}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
		return
	}
	p := h.principal(r)
	if p == nil {
		w.WriteHeader(http.StatusUnauthorized)
		writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32001, Message: "unauthorized"}})
		return
	}
	res, rpcErr := h.dispatch(r.Context(), p, req)
	writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res, Error: rpcErr})
}

func (h *Handler) dispatch(ctx context.Context, p domain.Principal, req rpcRequest) (any, *rpcError) {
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
			tool("records.list", "List records in a dataset collection (PII-safe)", map[string]any{"datasetId": str, "collection": str}, "datasetId", "collection"),
			tool("records.query", "Query a filtered page of records (PII-safe)", map[string]any{"datasetId": str, "collection": str,
				"filter": obj, "limit": map[string]string{"type": "integer"}, "cursor": str}, "datasetId", "collection"),
			tool("records.create", "Create a validated Entity v3 record", map[string]any{"datasetId": str, "collection": str, "id": str, "data": obj}, "datasetId", "collection", "data"),
		}
		for _, mt := range h.svc.ModuleMCPTools() {
			tools = append(tools, tool(mt.Name, mt.Description, map[string]any{"datasetId": str, "input": obj}, "datasetId"))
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
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		return map[string]any{"datasets": ds}, nil

	case "records.list":
		var in struct {
			DatasetID  string `json:"datasetId"`
			Collection string `json:"collection"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid arguments"}
		}
		rows, err := h.svc.ListRecords(ctx, p, in.DatasetID, in.Collection)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		return map[string]any{"records": rows}, nil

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
			return nil, &rpcError{Code: -32000, Message: err.Error()}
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
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		return map[string]any{"record": rec}, nil

	default:
		var in struct {
			DatasetID string          `json:"datasetId"`
			Input     json.RawMessage `json:"input"`
		}
		_ = json.Unmarshal(args, &in)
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
		out, err := h.svc.ExecuteAction(ctx, p, in.DatasetID, action, in.Input)
		if err != nil {
			return nil, &rpcError{Code: -32000, Message: err.Error()}
		}
		return out, nil
	}
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
