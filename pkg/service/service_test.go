package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

type stubModule struct{}

func (stubModule) Name() string { return "demo" }
func (stubModule) Actions() map[string]ports.ActionHandler {
	return map[string]ports.ActionHandler{
		"ping": func(_ context.Context, req ports.ActionRequest) (any, error) {
			return map[string]string{"pong": req.DatasetID}, nil
		},
	}
}
func (stubModule) ActionCapabilities() map[string]domain.Capability {
	return map[string]domain.Capability{"ping": domain.CapActionsExecute}
}
func (stubModule) MCPTools() []ports.MCPToolSpec {
	return []ports.MCPToolSpec{{
		Name:        "demo.ping",
		Description: "Ping dataset",
		RequiredCap: domain.CapActionsExecute,
		Action:      "demo.ping",
	}}
}

func TestServicePIIBoundaryIntakeIdempotencyAndModuleAction(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	if err := svc.RegisterModule(stubModule{}); err != nil {
		t.Fatalf("register module: %v", err)
	}

	admin := domain.OfflinePrincipal{}
	agent := domain.DefaultAgentPrincipal("agent-1")

	schema := json.RawMessage(`{
		"$schema":"urn:smarty-cab:entity:3",
		"version":3,
		"name":"hub",
		"collections":[
			{"name":"intake","fields":[
				{"name":"subject","type":"string","required":true},
				{"name":"email","type":"email","pii":true}
			]},
			{"name":"secrets","pii":true,"fields":[
				{"name":"note","type":"string","required":true}
			]}
		]
	}`)

	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{
		ID:          "hub_main",
		Name:        "Hub",
		EntityModel: schema,
	}); err != nil {
		t.Fatalf("create dataset: %v", err)
	}

	if err := svc.RegisterMutationBinding(ctx, admin, "hub_main", domain.MutationBinding{
		Name:          "web_form",
		Collection:    "intake",
		HoneypotField: "website",
	}); err != nil {
		t.Fatalf("register binding: %v", err)
	}

	intakeCaller := domain.NewTokenPrincipal("site-a", domain.CapMutationIntake)
	r1, dup1, err := svc.SubmitIntake(ctx, intakeCaller, "hub_main", "web_form", domain.IntakeEnvelope{
		SourceDatasetID: "site_a",
		IdempotencyKey:  "req-123",
		Payload:         map[string]any{"subject": "Quote", "email": "buyer@example.com"},
	})
	if err != nil || dup1 {
		t.Fatalf("first intake failed: dup=%v err=%v", dup1, err)
	}
	r2, dup2, err := svc.SubmitIntake(ctx, intakeCaller, "hub_main", "web_form", domain.IntakeEnvelope{
		SourceDatasetID: "site_a",
		IdempotencyKey:  "req-123",
		Payload:         map[string]any{"subject": "Quote", "email": "buyer@example.com"},
	})
	if err != nil || !dup2 || r1.ID != r2.ID {
		t.Fatalf("expected idempotent replay returning %s, got %s dup=%v err=%v", r1.ID, r2.ID, dup2, err)
	}

	agentRows, err := svc.ListRecords(ctx, agent, "hub_main", "intake")
	if err != nil || len(agentRows) != 1 {
		t.Fatalf("agent list intake: %v", err)
	}
	if _, leaked := agentRows[0].Data["email"]; leaked {
		t.Fatalf("PII field email leaked to default agent")
	}
	if _, err := svc.ListRecords(ctx, agent, "hub_main", "secrets"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for PII collection, got %v", err)
	}

	res, err := svc.ExecuteAction(ctx, agent, "hub_main", "demo.ping", nil)
	if err != nil {
		t.Fatalf("execute module action: %v", err)
	}
	m := res.(map[string]string)
	if m["pong"] != "hub_main" {
		t.Fatalf("unexpected module action response: %+v", m)
	}
}
