package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/ports"
)

// CoreService is the single source of truth shared by HTTP REST and MCP transports.
type CoreService struct {
	datasets  ports.DatasetStore
	records   ports.RecordStore
	snapshots ports.SnapshotStore
	media     ports.MediaStore
	jobs      ports.JobQueue
	gate      entity.Gate

	mu      sync.RWMutex
	models  map[string]entity.Model // entityFingerprint -> parsed Entity v3 model
	modules map[string]ports.Module
	actions map[string]registeredAction
	mounts  map[string]map[string]ports.ModuleBinding // dataset -> module -> binding

	requireMounts bool
	syncMode      domain.SyncMode

	tenantField               string
	tenantFields              map[string]string
	disableDefaultTenantField bool
	tenantStrict              bool
}

type registeredAction struct {
	module  string
	cap     domain.Capability
	handler ports.ActionHandler
}

// NewCoreService constructs a CoreService with explicit port dependencies.
func NewCoreService(
	datasets ports.DatasetStore,
	records ports.RecordStore,
	snapshots ports.SnapshotStore,
	media ports.MediaStore,
	jobs ports.JobQueue,
) *CoreService {
	return &CoreService{
		datasets:  datasets,
		records:   records,
		snapshots: snapshots,
		media:     media,
		jobs:      jobs,
		gate:      entity.NewGate(),
		models:    make(map[string]entity.Model),
		modules:   make(map[string]ports.Module),
		actions:   make(map[string]registeredAction),
		mounts:    make(map[string]map[string]ports.ModuleBinding),
	}
}

func requireCap(p domain.Principal, cap domain.Capability) error {
	if p == nil {
		return domain.ErrUnauthorized
	}
	if !p.Has(cap) {
		return fmt.Errorf("%w: missing %s", domain.ErrForbidden, cap)
	}
	return nil
}

// RegisterModule attaches a domain pack (e.g. cms, crm) via ports.Module.
func (s *CoreService) RegisterModule(mod ports.Module) error {
	if mod == nil || strings.TrimSpace(mod.Name()) == "" {
		return fmt.Errorf("%w: invalid module", domain.ErrValidation)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.modules[mod.Name()]; exists {
		return fmt.Errorf("%w: module %q already registered", domain.ErrDuplicate, mod.Name())
	}
	caps := mod.ActionCapabilities()
	for name, handler := range mod.Actions() {
		full := mod.Name() + "." + name
		reqCap := caps[name]
		if reqCap == "" {
			reqCap = domain.CapActionsExecute
		}
		s.actions[full] = registeredAction{module: mod.Name(), cap: reqCap, handler: handler}
	}
	s.modules[mod.Name()] = mod
	return nil
}

// RegisteredModules returns sorted module names.
func (s *CoreService) RegisteredModules() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.modules))
	for name := range s.modules {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ModuleMCPTools returns all custom MCP tools registered by attached domain packs.
func (s *CoreService) ModuleMCPTools() []ports.MCPToolSpec {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ports.MCPToolSpec
	names := make([]string, 0, len(s.modules))
	for k := range s.modules {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		out = append(out, s.modules[k].MCPTools()...)
	}
	return out
}

// Jobs exposes the JobQueue port for attached modules and background workers.
func (s *CoreService) Jobs() ports.JobQueue { return s.jobs }

// WithinTx executes fn inside a store transaction when the configured store implements ports.Transactor.
// Multi-step business operations should use Atomic instead.
func (s *CoreService) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if tx := s.transactor(); tx != nil {
		return tx.WithinTx(ctx, fn)
	}
	return fn(ctx)
}

// CreateDataset creates or updates a Dataset and optionally binds an Entity v3 model.
func (s *CoreService) CreateDataset(ctx context.Context, p domain.Principal, ds domain.Dataset) (domain.Dataset, error) {
	if err := requireOn(p, ds.ID, domain.CapSchemaWrite); err != nil {
		return domain.Dataset{}, err
	}
	if len(ds.EntityModel) > 0 {
		model, fp, err := s.gate.ParseAndValidate(ds.EntityModel)
		if err != nil {
			return domain.Dataset{}, err
		}
		ds.EntityFingerprint = fp
		next, err := s.rebind(ds.ID, model)
		if err != nil {
			return domain.Dataset{}, err
		}
		s.mu.Lock()
		s.models[fp] = model
		s.mu.Unlock()
		err = s.WithinTx(scoped(ctx, ds.ID), func(ctx context.Context) error {
			if err := s.datasets.SaveDataset(ctx, ds); err != nil {
				return err
			}
			if err := s.ensureSchemaIndexes(ctx, ds.ID, model); err != nil {
				return err
			}
			return s.applyRebind(ctx, ds.ID, next)
		})
		if err != nil {
			return domain.Dataset{}, err
		}
		return s.datasets.GetDataset(ctx, ds.ID)
	}
	if err := s.datasets.SaveDataset(ctx, ds); err != nil {
		return domain.Dataset{}, err
	}
	return s.datasets.GetDataset(ctx, ds.ID)
}

func (s *CoreService) ListDatasets(ctx context.Context, p domain.Principal) ([]domain.Dataset, error) {
	if err := requireCap(p, domain.CapSchemaRead); err != nil {
		return nil, err
	}
	all, err := s.datasets.ListDatasets(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Dataset, 0, len(all))
	for _, ds := range all {
		if domain.CanOn(p, ds.ID, domain.CapSchemaRead) {
			out = append(out, ds)
		}
	}
	return out, nil
}

func (s *CoreService) SetDatasetSchema(ctx context.Context, p domain.Principal, datasetID string, rawModel json.RawMessage) (domain.Dataset, error) {
	if err := requireOn(p, datasetID, domain.CapSchemaWrite); err != nil {
		return domain.Dataset{}, err
	}
	var result domain.Dataset
	err := s.WithinTx(scoped(ctx, datasetID), func(txCtx context.Context) error {
		ds, err := s.datasets.GetDataset(txCtx, datasetID)
		if err != nil {
			return err
		}
		model, fp, err := s.gate.ParseAndValidate(rawModel)
		if err != nil {
			return err
		}
		next, err := s.rebind(datasetID, model)
		if err != nil {
			return err
		}
		ds.EntityModel = rawModel
		ds.EntityFingerprint = fp
		if err := s.datasets.SaveDataset(txCtx, ds); err != nil {
			return err
		}
		s.mu.Lock()
		s.models[fp] = model
		s.mu.Unlock()
		if err := s.ensureSchemaIndexes(txCtx, datasetID, model); err != nil {
			return err
		}
		if err := s.applyRebind(txCtx, datasetID, next); err != nil {
			return err
		}
		result, err = s.datasets.GetDataset(txCtx, datasetID)
		return err
	})
	if err != nil {
		return domain.Dataset{}, err
	}
	return result, nil
}

func (s *CoreService) getModel(ctx context.Context, datasetID string) (entity.Model, error) {
	ds, err := s.datasets.GetDataset(ctx, datasetID)
	if err != nil {
		return entity.Model{}, err
	}
	if len(ds.EntityModel) == 0 {
		return entity.Model{}, fmt.Errorf("%w: dataset %q has no bound Entity v3 schema", domain.ErrValidation, datasetID)
	}
	if ds.EntityFingerprint != "" {
		s.mu.RLock()
		m, ok := s.models[ds.EntityFingerprint]
		s.mu.RUnlock()
		if ok {
			return m, nil
		}
	}
	m, fp, err := s.gate.ParseAndValidate(ds.EntityModel)
	if err != nil {
		return entity.Model{}, err
	}
	s.mu.Lock()
	s.models[fp] = m
	s.mu.Unlock()
	return m, nil
}

// RegisterMutationBinding declares and persists a schema-validated intake endpoint on a dataset.
func (s *CoreService) RegisterMutationBinding(ctx context.Context, p domain.Principal, datasetID string, b domain.MutationBinding) error {
	if err := requireOn(p, datasetID, domain.CapSchemaWrite); err != nil {
		return err
	}
	if err := b.Validate(); err != nil {
		return err
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return err
	}
	col, ok := model.CollectionByName(b.Collection)
	if !ok {
		return fmt.Errorf("%w: binding references unknown collection %q", domain.ErrValidation, b.Collection)
	}
	for _, f := range b.AllowedFields {
		if _, ok := col.FieldByName(f); !ok {
			return fmt.Errorf("%w: binding allows unknown field %q", domain.ErrValidation, f)
		}
	}
	return s.WithinTx(scoped(ctx, datasetID), func(txCtx context.Context) error {
		ds, err := s.datasets.GetDataset(txCtx, datasetID)
		if err != nil {
			return err
		}
		if ds.Bindings == nil {
			ds.Bindings = make(map[string]domain.MutationBinding)
		}
		ds.Bindings[b.Name] = b
		return s.datasets.SaveDataset(txCtx, ds)
	})
}

func (s *CoreService) ListRecords(ctx context.Context, p domain.Principal, datasetID, collection string) ([]domain.Record, error) {
	ctx = s.tenantScope(ctx, p)
	if err := requireOn(p, datasetID, domain.CapRecordsRead); err != nil {
		return nil, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return nil, err
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return nil, err
	}
	col, ok := model.CollectionByName(collection)
	if !ok {
		return nil, fmt.Errorf("%w: unknown collection %q", domain.ErrNotFound, collection)
	}
	if col.PII && !canPII(ctx, p, datasetID) {
		return nil, fmt.Errorf("%w: collection %q requires %s", domain.ErrForbidden, collection, domain.CapPIIRead)
	}
	var rows []domain.Record
	if _, scoped := domain.TenantScopeFrom(ctx); scoped {
		if _, ok := s.records.(ports.RecordLister); ok {
			page, err := s.listQuery(ctx, datasetID, collection, domain.ListQuery{})
			if err != nil {
				return nil, err
			}
			rows = page.Records
		} else {
			// Stores without RecordLister are filtered here; drivers shipped with the server implement it.
			all, err := s.records.ListRecords(ctx, datasetID, collection)
			if err != nil {
				return nil, err
			}
			rows = make([]domain.Record, 0, len(all))
			for _, r := range all {
				if domain.InTenant(ctx, datasetID, collection, r.Data) {
					rows = append(rows, r)
				}
			}
		}
	} else {
		var err error
		if rows, err = s.records.ListRecords(ctx, datasetID, collection); err != nil {
			return nil, err
		}
	}
	if !canPII(ctx, p, datasetID) {
		for i := range rows {
			rows[i].Data = col.StripPII(rows[i].Data)
		}
	}
	return rows, nil
}

func (s *CoreService) GetRecord(ctx context.Context, p domain.Principal, datasetID, collection, id string) (domain.Record, error) {
	ctx = s.tenantScope(ctx, p)
	if err := requireOn(p, datasetID, domain.CapRecordsRead); err != nil {
		return domain.Record{}, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Record{}, err
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return domain.Record{}, err
	}
	col, ok := model.CollectionByName(collection)
	if !ok {
		return domain.Record{}, fmt.Errorf("%w: unknown collection %q", domain.ErrNotFound, collection)
	}
	if col.PII && !canPII(ctx, p, datasetID) {
		return domain.Record{}, fmt.Errorf("%w: collection %q requires %s", domain.ErrForbidden, collection, domain.CapPIIRead)
	}
	rec, err := s.records.GetRecord(ctx, datasetID, collection, id)
	if err != nil {
		return domain.Record{}, err
	}
	if !canPII(ctx, p, datasetID) {
		rec.Data = col.StripPII(rec.Data)
	}
	return rec, nil
}

func (s *CoreService) CreateRecord(ctx context.Context, p domain.Principal, datasetID, collection, id string, data map[string]any) (domain.Record, error) {
	ctx = s.tenantScope(ctx, p)
	if err := requireOn(p, datasetID, domain.CapRecordsWrite); err != nil {
		return domain.Record{}, err
	}
	if err := domain.CheckDataDepth(data); err != nil {
		return domain.Record{}, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Record{}, err
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return domain.Record{}, err
	}
	if data, err = domain.StampTenant(ctx, datasetID, collection, data); err != nil {
		return domain.Record{}, err
	}
	if data, err = s.guardCreate(ctx, datasetID, collection, data); err != nil {
		return domain.Record{}, err
	}
	if err := model.ValidateRecord(collection, data, false); err != nil {
		return domain.Record{}, err
	}
	if data, err = model.PrepareAttributes(collection, data, false); err != nil {
		return domain.Record{}, err
	}
	if err := s.ensureSchemaIndexes(ctx, datasetID, model); err != nil {
		return domain.Record{}, err
	}
	col, _ := model.CollectionByName(collection)
	if err := checkPIIWrite(ctx, p, datasetID, col, data); err != nil {
		return domain.Record{}, err
	}
	if strings.TrimSpace(id) == "" {
		id = newID("rec")
	}
	rec, err := s.records.CreateRecord(ctx, domain.Record{
		ID:         id,
		DatasetID:  datasetID,
		Collection: collection,
		Data:       data,
	})
	if err != nil {
		return domain.Record{}, err
	}
	return visible(ctx, p, col, rec), nil
}

func (s *CoreService) PatchRecord(ctx context.Context, p domain.Principal, datasetID, collection, id string, patch map[string]any, expectedVersion int64) (domain.Record, error) {
	ctx = s.tenantScope(ctx, p)
	if err := requireOn(p, datasetID, domain.CapRecordsWrite); err != nil {
		return domain.Record{}, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Record{}, err
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return domain.Record{}, err
	}
	if err := model.ValidateRecord(collection, patch, true); err != nil {
		return domain.Record{}, err
	}
	col, _ := model.CollectionByName(collection)
	if err := checkPIIWrite(ctx, p, datasetID, col, patch); err != nil {
		return domain.Record{}, err
	}
	if err := domain.CheckTenantPatch(ctx, datasetID, collection, patch); err != nil {
		return domain.Record{}, err
	}
	existing, err := s.records.GetRecord(ctx, datasetID, collection, id)
	if err != nil {
		return domain.Record{}, err
	}
	if err := s.guardPatch(ctx, existing, patch); err != nil {
		return domain.Record{}, err
	}
	merged := make(map[string]any, len(existing.Data)+len(patch))
	for k, v := range existing.Data {
		merged[k] = v
	}
	for k, v := range patch {
		merged[k] = v
	}
	existing.Data = merged
	if err := model.CheckAttributeCompleteness(collection, existing.Data); err != nil {
		return domain.Record{}, err
	}
	if err := s.ensureSchemaIndexes(ctx, datasetID, model); err != nil {
		return domain.Record{}, err
	}
	rec, err := s.records.UpdateRecord(ctx, existing, expectedVersion)
	if err != nil {
		return domain.Record{}, err
	}
	return visible(ctx, p, col, rec), nil
}

func (s *CoreService) DeleteRecord(ctx context.Context, p domain.Principal, datasetID, collection, id string) (domain.Tombstone, error) {
	ctx = s.tenantScope(ctx, p)
	if err := requireOn(p, datasetID, domain.CapRecordsWrite); err != nil {
		return domain.Tombstone{}, err
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
		return domain.Tombstone{}, err
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return domain.Tombstone{}, err
	}
	col, ok := model.CollectionByName(collection)
	if !ok {
		return domain.Tombstone{}, fmt.Errorf("%w: unknown collection %q", domain.ErrNotFound, collection)
	}
	if err := checkPIIWrite(ctx, p, datasetID, col, nil); err != nil {
		return domain.Tombstone{}, err
	}
	if err := s.guardDelete(ctx, datasetID, collection); err != nil {
		return domain.Tombstone{}, err
	}
	return s.records.DeleteRecord(ctx, datasetID, collection, id)
}

// SubmitIntake processes Mode B cross-dataset MutationBinding / IntakeEnvelope submissions idempotently.
func (s *CoreService) SubmitIntake(ctx context.Context, p domain.Principal, datasetID, bindingName string, env domain.IntakeEnvelope) (domain.Record, bool, error) {
	ctx = s.tenantScope(ctx, p)
	if err := requireOn(p, datasetID, domain.CapMutationIntake); err != nil {
		return domain.Record{}, false, err
	}
	if err := env.Validate(); err != nil {
		return domain.Record{}, false, err
	}
	ds, err := s.datasets.GetDataset(ctx, datasetID)
	if err != nil {
		return domain.Record{}, false, err
	}
	b, ok := ds.Bindings[bindingName]
	if !ok {
		return domain.Record{}, false, fmt.Errorf("%w: mutation binding %q not found", domain.ErrNotFound, bindingName)
	}
	if err := domain.CheckTenantCollection(ctx, datasetID, b.Collection); err != nil {
		return domain.Record{}, false, err
	}
	if b.HoneypotField != "" {
		if hp, present := env.Payload[b.HoneypotField]; present && strings.TrimSpace(fmt.Sprint(hp)) != "" {
			return domain.Record{}, false, fmt.Errorf("%w: honeypot rejected", domain.ErrValidation)
		}
		delete(env.Payload, b.HoneypotField)
	}
	if len(b.AllowedFields) > 0 {
		allowed := make(map[string]bool, len(b.AllowedFields))
		for _, f := range b.AllowedFields {
			allowed[f] = true
		}
		for k := range env.Payload {
			if !allowed[k] {
				return domain.Record{}, false, fmt.Errorf("%w: field %q is not allowed by binding %q", domain.ErrValidation, k, bindingName)
			}
		}
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return domain.Record{}, false, err
	}
	if env.Payload, err = domain.StampTenant(ctx, datasetID, b.Collection, env.Payload); err != nil {
		return domain.Record{}, false, err
	}
	if env.Payload, err = s.guardCreate(ctx, datasetID, b.Collection, env.Payload); err != nil {
		return domain.Record{}, false, err
	}
	if err := model.ValidateRecord(b.Collection, env.Payload, false); err != nil {
		return domain.Record{}, false, err
	}
	if env.Payload, err = model.PrepareAttributes(b.Collection, env.Payload, false); err != nil {
		return domain.Record{}, false, err
	}
	if err := s.ensureSchemaIndexes(ctx, datasetID, model); err != nil {
		return domain.Record{}, false, err
	}
	var out domain.Record
	var duplicate bool
	transactional := s.transactor() != nil
	err = s.WithinTx(scoped(ctx, datasetID), func(txCtx context.Context) error {
		newRecID := newID("in")
		resumed := false
		if strings.TrimSpace(env.IdempotencyKey) != "" {
			existingID, exists, err := s.records.RecordIdempotency(txCtx, datasetID, bindingName+":"+env.IdempotencyKey, newRecID)
			if err != nil {
				return err
			}
			if exists {
				rec, err := s.records.GetRecord(txCtx, datasetID, b.Collection, existingID)
				if err == nil {
					out = rec
					duplicate = true
					return nil
				}
				// Without a transaction a failed create leaves the key reserved; finish that write.
				if transactional || !errors.Is(err, domain.ErrNotFound) {
					return err
				}
				newRecID, resumed = existingID, true
			}
		}
		rec, err := s.records.CreateRecord(txCtx, domain.Record{
			ID:         newRecID,
			DatasetID:  datasetID,
			Collection: b.Collection,
			Data:       env.Payload,
		})
		if resumed && errors.Is(err, domain.ErrDuplicate) {
			rec, err = s.records.GetRecord(txCtx, datasetID, b.Collection, newRecID)
			duplicate = true
		}
		if err != nil {
			return err
		}
		out = rec
		return nil
	})
	if err != nil {
		return domain.Record{}, false, err
	}
	col, _ := model.CollectionByName(b.Collection)
	return visible(ctx, p, col, out), duplicate, nil
}

// ExecuteAction dispatches a registered Module non-CRUD action with capability enforcement.
func (s *CoreService) ExecuteAction(ctx context.Context, p domain.Principal, datasetID, fullAction string, input json.RawMessage) (any, error) {
	ctx = s.tenantScope(ctx, p)
	s.mu.RLock()
	act, ok := s.actions[fullAction]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown action %q", domain.ErrNotFound, fullAction)
	}
	if err := requireOn(p, datasetID, act.cap); err != nil {
		return nil, err
	}
	if err := s.checkAction(ctx, datasetID, act.module); err != nil {
		return nil, err
	}
	// Mutating actions work on complete records so business rules stay correct;
	// their results are redacted for callers without pii.read.
	internal := act.cap == domain.CapRecordsWrite && !domain.CanOn(p, datasetID, domain.CapPIIRead)
	actCtx := context.WithValue(scoped(ctx, datasetID), actionScopeKey{}, actionScope{module: act.module, datasetID: datasetID, internal: internal})
	out, err := act.handler(actCtx, ports.ActionRequest{
		DatasetID: datasetID,
		Action:    fullAction,
		Principal: p,
		Input:     input,
	})
	if err != nil || !internal {
		return out, err
	}
	model, err := s.getModel(ctx, datasetID)
	if err != nil {
		return nil, err
	}
	return redactResult(model, out)
}

func (s *CoreService) ExportSnapshot(ctx context.Context, p domain.Principal, datasetID string, sinceRevision int64) (domain.Snapshot, error) {
	if err := requireOn(p, datasetID, domain.CapSnapshotRead); err != nil {
		return domain.Snapshot{}, err
	}
	if err := s.checkSnapshotPII(ctx, p, datasetID); err != nil {
		return domain.Snapshot{}, err
	}
	return s.snapshots.ExportSnapshot(s.tenantScope(ctx, p), datasetID, sinceRevision)
}

func (s *CoreService) ApplySnapshot(ctx context.Context, p domain.Principal, snap domain.Snapshot) error {
	ctx = s.tenantScope(ctx, p)
	if err := requireOn(p, snap.DatasetID, domain.CapSnapshotWrite); err != nil {
		return err
	}
	if err := s.checkSnapshotPII(ctx, p, snap.DatasetID); err != nil {
		return err
	}
	if err := snap.Validate(); err != nil {
		return err
	}
	s.mu.RLock()
	mode := s.syncMode
	s.mu.RUnlock()
	if mode != "" {
		ctx = domain.WithSyncMode(ctx, mode)
	}
	err := s.WithinTx(scoped(ctx, snap.DatasetID), func(ctx context.Context) error {
		if err := s.validateSnapshotRecords(ctx, snap); err != nil {
			return err
		}
		return s.snapshots.ApplySnapshot(ctx, snap)
	})
	return s.keepConflicts(ctx, err)
}

// BuildOpenAPI generates a deterministic OpenAPI 3.1 YAML document from active datasets and modules.
func (s *CoreService) BuildOpenAPI(ctx context.Context, p domain.Principal, basePath string) (string, error) {
	datasets, err := s.ListDatasets(ctx, p)
	if err != nil {
		return "", err
	}
	s.mu.RLock()
	actions := make([]string, 0, len(s.actions))
	for name := range s.actions {
		actions = append(actions, name)
	}
	s.mu.RUnlock()
	sort.Strings(actions)

	var b strings.Builder
	b.WriteString("openapi: 3.1.0\n")
	b.WriteString("info:\n  title: fastygo/server\n  version: 0.1.0\n")
	b.WriteString("paths:\n")
	route := func(path string, ops ...string) {
		b.WriteString("  " + path + ":\n")
		for i := 0; i+1 < len(ops); i += 2 {
			b.WriteString(fmt.Sprintf("    %s:\n      summary: %s\n", ops[i], ops[i+1]))
		}
	}
	route("/healthz", "get", "Liveness probe")
	route("/readyz", "get", "Readiness probe")
	route("/mcp", "post", "MCP JSON-RPC endpoint")
	route(basePath+"/capabilities", "get", "Server capabilities and registered modules")
	route(basePath+"/datasets", "get", "List datasets", "post", "Create a dataset")
	for _, ds := range datasets {
		dp := basePath + "/datasets/" + ds.ID
		route(dp+"/schema", "put", "Replace the Entity v3 schema of "+ds.ID)
		route(dp+"/indexes", "post", "Declare a record index on "+ds.ID)
		route(dp+"/snapshot", "get", "Export snapshot for "+ds.ID, "post", "Apply snapshot to "+ds.ID)
		route(dp+"/conflicts", "get", "List sync conflicts of "+ds.ID)
		route(dp+"/conflicts/{collection}/{id}", "delete", "Resolve a sync conflict of "+ds.ID)
		route(dp+"/jobs/dead", "get", "List dead jobs of "+ds.ID)
		route(dp+"/jobs/dead/{id}/retry", "post", "Retry a dead job of "+ds.ID)
		if m, err := s.getModel(ctx, ds.ID); err == nil {
			cols := append([]entity.Collection(nil), m.Collections...)
			sort.Slice(cols, func(i, j int) bool { return cols[i].Name < cols[j].Name })
			for _, col := range cols {
				cp := dp + "/collections/" + col.Name + "/records"
				route(cp, "get", "List "+col.Name+" records", "post", "Create a "+col.Name+" record")
				route(cp+"/{id}", "get", "Read a "+col.Name+" record", "patch", "Update a "+col.Name+" record", "delete", "Delete a "+col.Name+" record")
			}
		}
		bindings := make([]string, 0, len(ds.Bindings))
		for name := range ds.Bindings {
			bindings = append(bindings, name)
		}
		sort.Strings(bindings)
		for _, name := range bindings {
			route(dp+"/mutations/"+name, "post", "Submit intake "+name)
		}
		for _, name := range actions {
			route(dp+"/actions/"+name, "post", "Run action "+name)
		}
	}
	return b.String(), nil
}

func newID(prefix string) string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return prefix + "_" + hex.EncodeToString(raw[:])
}
