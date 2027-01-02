package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/fastygo/server/pkg/domain"
)

// parityTools lists the built-in tools that mirror REST operations beyond the
// original datasets.list, records.list, records.query, and records.create.
var parityTools = []string{
	"datasets.create", "datasets.set_schema",
	"records.get", "records.patch", "records.delete",
	"indexes.ensure",
	"snapshots.export", "snapshots.apply",
	"sync.conflicts", "sync.resolve",
	"jobs.dead", "jobs.retry",
	"intake.submit", "actions.execute",
	"capabilities", "openapi.get",
}

func invalidArgs() *rpcError {
	return &rpcError{Code: -32602, Message: "invalid arguments"}
}

func decodeArgs(args json.RawMessage, v any) *rpcError {
	if len(args) == 0 {
		return nil
	}
	if err := json.Unmarshal(args, v); err != nil {
		return invalidArgs()
	}
	return nil
}

func validationError(msg string) *rpcError {
	err := fmt.Errorf("%w: %s", domain.ErrValidation, msg)
	return toolError(err)
}

type recordRef struct {
	DatasetID  string `json:"datasetId"`
	Collection string `json:"collection"`
	ID         string `json:"id"`
}

// callParityTool runs a built-in parity tool. It reports false when name is not one.
func (h *Handler) callParityTool(ctx context.Context, p domain.Principal, name string, args json.RawMessage) (any, *rpcError, bool) {
	switch name {
	case "datasets.create":
		var ds domain.Dataset
		if e := decodeArgs(args, &ds); e != nil {
			return nil, e, true
		}
		out, err := h.svc.CreateDataset(ctx, p, ds)
		if err != nil {
			return nil, toolError(err), true
		}
		return out, nil, true

	case "datasets.set_schema":
		var in struct {
			DatasetID string          `json:"datasetId"`
			Schema    json.RawMessage `json:"schema"`
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		if len(in.Schema) == 0 {
			return nil, validationError("schema is required"), true
		}
		out, err := h.svc.SetDatasetSchema(ctx, p, in.DatasetID, in.Schema)
		if err != nil {
			return nil, toolError(err), true
		}
		return out, nil, true

	case "records.get":
		var in recordRef
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		out, err := h.svc.GetRecord(ctx, p, in.DatasetID, in.Collection, in.ID)
		if err != nil {
			return nil, toolError(err), true
		}
		return out, nil, true

	case "records.patch":
		var in struct {
			recordRef
			Version int64          `json:"version"`
			Data    map[string]any `json:"data"`
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		out, err := h.svc.PatchRecord(ctx, p, in.DatasetID, in.Collection, in.ID, in.Data, in.Version)
		if err != nil {
			return nil, toolError(err), true
		}
		return out, nil, true

	case "records.delete":
		var in recordRef
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		out, err := h.svc.DeleteRecord(ctx, p, in.DatasetID, in.Collection, in.ID)
		if err != nil {
			return nil, toolError(err), true
		}
		return out, nil, true

	case "indexes.ensure":
		var in struct {
			DatasetID string `json:"datasetId"`
			domain.IndexSpec
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		if err := h.svc.EnsureIndex(ctx, p, in.DatasetID, in.IndexSpec); err != nil {
			return nil, toolError(err), true
		}
		return in.IndexSpec, nil, true

	case "snapshots.export":
		var in struct {
			DatasetID string          `json:"datasetId"`
			Since     json.RawMessage `json:"since"`
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		var since int64
		if len(in.Since) > 0 && string(in.Since) != "null" {
			raw := string(in.Since)
			if len(raw) >= 2 && raw[0] == '"' {
				var s string
				if err := json.Unmarshal(in.Since, &s); err != nil {
					return nil, validationError("since must be a non-negative integer"), true
				}
				raw = s
			}
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v < 0 {
				return nil, validationError("since must be a non-negative integer"), true
			}
			since = v
		}
		if since == 0 {
			release, err := h.snapshots.waitExport(ctx)
			if errors.Is(err, errSnapshotExportBusy) {
				return nil, busyError(err, ReasonSnapshotExportBusy), true
			}
			if err != nil {
				return nil, toolError(err), true
			}
			defer release()
		}
		snap, err := h.svc.ExportSnapshot(ctx, p, in.DatasetID, since)
		if err != nil {
			return nil, toolError(err), true
		}
		return snap, nil, true

	case "snapshots.apply":
		release, ok := h.snapshots.acquireImport()
		if !ok {
			return nil, busyError(errSnapshotImportBusy, ReasonSnapshotImportBusy), true
		}
		defer release()
		var in struct {
			DatasetID string          `json:"datasetId"`
			Snapshot  json.RawMessage `json:"snapshot"`
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		if int64(len(in.Snapshot)) > h.snapshots.maxSize {
			return nil, &rpcError{Code: CodePayloadTooLarge, Message: ReasonPayloadTooLarge, Data: map[string]string{"reason": ReasonPayloadTooLarge}}, true
		}
		var snap domain.Snapshot
		if len(in.Snapshot) == 0 || json.Unmarshal(in.Snapshot, &snap) != nil {
			return nil, validationError("snapshot must be a snapshot object"), true
		}
		if in.DatasetID != "" && snap.DatasetID != in.DatasetID {
			return nil, toolError(domain.ErrValidation), true
		}
		if err := h.svc.ApplySnapshot(ctx, p, snap); err != nil {
			return nil, toolError(err), true
		}
		return map[string]string{"status": "applied"}, nil, true

	case "sync.conflicts":
		var in struct {
			DatasetID string `json:"datasetId"`
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		list, err := h.svc.SyncConflicts(ctx, p, in.DatasetID)
		if err != nil {
			return nil, toolError(err), true
		}
		if list == nil {
			list = []domain.SyncConflict{}
		}
		return map[string]any{"conflicts": list}, nil, true

	case "sync.resolve":
		var in recordRef
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		if err := h.svc.ResolveSyncConflict(ctx, p, in.DatasetID, in.Collection, in.ID); err != nil {
			return nil, toolError(err), true
		}
		return map[string]string{"status": "resolved"}, nil, true

	case "jobs.dead":
		var in struct {
			DatasetID string `json:"datasetId"`
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		jobs, err := h.svc.DeadJobs(ctx, p, in.DatasetID)
		if err != nil {
			return nil, toolError(err), true
		}
		if jobs == nil {
			jobs = []domain.Job{}
		}
		return map[string]any{"jobs": jobs}, nil, true

	case "jobs.retry":
		var in struct {
			DatasetID string `json:"datasetId"`
			ID        string `json:"id"`
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		if err := h.svc.RetryDeadJob(ctx, p, in.DatasetID, in.ID); err != nil {
			return nil, toolError(err), true
		}
		return map[string]string{"status": "requeued"}, nil, true

	case "intake.submit":
		var in struct {
			DatasetID string `json:"datasetId"`
			Binding   string `json:"binding"`
			domain.IntakeEnvelope
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		rec, duplicate, err := h.svc.SubmitIntake(ctx, p, in.DatasetID, in.Binding, in.IntakeEnvelope)
		if err != nil {
			return nil, toolError(err), true
		}
		return map[string]any{"record": rec, "duplicate": duplicate}, nil, true

	case "actions.execute":
		var in struct {
			DatasetID string          `json:"datasetId"`
			Action    string          `json:"action"`
			Input     json.RawMessage `json:"input"`
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		out, err := h.svc.ExecuteAction(ctx, p, in.DatasetID, in.Action, in.Input)
		if err != nil {
			return nil, toolError(err), true
		}
		return out, nil, true

	case "capabilities":
		return map[string]any{
			"server":   "fastygo/server",
			"version":  "0.1.0",
			"basePath": h.basePath,
			"entity":   "urn:smarty-cab:entity:3",
			"modules":  h.svc.RegisteredModules(),
			"mcp":      "/mcp",
		}, nil, true

	case "openapi.get":
		var in struct {
			BasePath string `json:"basePath"`
		}
		if e := decodeArgs(args, &in); e != nil {
			return nil, e, true
		}
		bp := in.BasePath
		if bp == "" {
			bp = h.basePath
		}
		doc, err := h.svc.BuildOpenAPI(ctx, p, bp)
		if err != nil {
			return nil, toolError(err), true
		}
		return map[string]string{"openapi": doc}, nil, true
	}
	return nil, nil, false
}

// ReasonPayloadTooLarge is the stable reason for oversized payloads.
const ReasonPayloadTooLarge = "payload_too_large"

func parityToolList(tool func(name, desc string, props map[string]any, required ...string) map[string]any) []map[string]any {
	str := map[string]string{"type": "string"}
	obj := map[string]string{"type": "object"}
	integer := map[string]string{"type": "integer"}
	ref := func(extra map[string]any) map[string]any {
		props := map[string]any{"datasetId": str, "collection": str, "id": str}
		for k, v := range extra {
			props[k] = v
		}
		return props
	}
	return []map[string]any{
		tool("datasets.create", "Create a dataset with an Entity v3 model", map[string]any{"id": str, "name": str, "entityModel": obj}, "id", "name"),
		tool("datasets.set_schema", "Replace the Entity v3 schema of a dataset", map[string]any{"datasetId": str, "schema": obj}, "datasetId", "schema"),
		tool("records.get", "Read one record (PII-safe)", ref(nil), "datasetId", "collection", "id"),
		tool("records.patch", "Patch one record if its version matches", ref(map[string]any{"version": integer, "data": obj}), "datasetId", "collection", "id", "version", "data"),
		tool("records.delete", "Delete one record and return its tombstone", ref(nil), "datasetId", "collection", "id"),
		tool("indexes.ensure", "Declare a record index on a dataset", map[string]any{"datasetId": str, "name": str, "collection": str,
			"fields": map[string]any{"type": "array", "items": str}, "normalize": obj, "unique": map[string]string{"type": "boolean"}, "where": obj}, "datasetId", "name", "collection", "fields"),
		tool("snapshots.export", "Export a dataset snapshot, optionally changed since a revision", map[string]any{"datasetId": str, "since": integer}, "datasetId"),
		tool("snapshots.apply", "Apply a snapshot to a dataset; limited by the MCP request body limit and MaxSnapshotBytes", map[string]any{"datasetId": str, "snapshot": obj}, "snapshot"),
		tool("sync.conflicts", "List unresolved sync conflicts of a dataset", map[string]any{"datasetId": str}, "datasetId"),
		tool("sync.resolve", "Resolve a sync conflict", ref(nil), "datasetId", "collection", "id"),
		tool("jobs.dead", "List dead-lettered jobs of a dataset", map[string]any{"datasetId": str}, "datasetId"),
		tool("jobs.retry", "Return a dead-lettered job to the queue", map[string]any{"datasetId": str, "id": str}, "datasetId", "id"),
		tool("intake.submit", "Submit an intake envelope to a mutation binding", map[string]any{"datasetId": str, "binding": str, "sourceDatasetId": str,
			"sourceCollection": str, "idempotencyKey": str, "payload": obj}, "datasetId", "binding", "sourceDatasetId", "payload"),
		tool("actions.execute", "Run a module action on a dataset", map[string]any{"datasetId": str, "action": str, "input": obj}, "datasetId", "action"),
		tool("capabilities", "Server capabilities and registered modules", map[string]any{}),
		tool("openapi.get", "OpenAPI 3.1 document of the REST API as YAML", map[string]any{"basePath": str}),
	}
}
