package domain

// Capability represents an explicit authorization scope.
type Capability string

const (
	CapSchemaRead     Capability = "schema.read"
	CapSchemaWrite    Capability = "schema.write"
	CapRecordsRead    Capability = "records.read"
	CapRecordsWrite   Capability = "records.write"
	CapSnapshotRead   Capability = "snapshot.read"
	CapSnapshotWrite  Capability = "snapshot.write"
	CapMutationIntake Capability = "mutation.intake"
	CapActionsExecute Capability = "actions.execute"
	CapPIIRead        Capability = "pii.read"
)

// Principal represents the caller identity and its granted capabilities.
type Principal interface {
	ID() string
	Has(cap Capability) bool
}

// OfflinePrincipal grants every capability in single-user local/offline mode.
type OfflinePrincipal struct{}

func (OfflinePrincipal) ID() string          { return "offline-local" }
func (OfflinePrincipal) Has(Capability) bool { return true }

// TokenPrincipal enforces explicit least-privilege capabilities.
type TokenPrincipal struct {
	id   string
	caps map[Capability]bool
}

// NewTokenPrincipal constructs an immutable TokenPrincipal.
func NewTokenPrincipal(id string, caps ...Capability) TokenPrincipal {
	m := make(map[Capability]bool, len(caps))
	for _, c := range caps {
		m[c] = true
	}
	return TokenPrincipal{id: id, caps: m}
}

func (p TokenPrincipal) ID() string { return p.id }

func (p TokenPrincipal) Has(cap Capability) bool {
	return p.caps[cap]
}

// DefaultAgentPrincipal returns the standard PII-safe MCP agent principal.
func DefaultAgentPrincipal(id string) TokenPrincipal {
	return NewTokenPrincipal(
		id,
		CapSchemaRead,
		CapRecordsRead,
		CapRecordsWrite,
		CapActionsExecute,
	)
}
