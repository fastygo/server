package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/fastygo/server/pkg/domain"
)

// Credential binds a bearer token to a dataset-scoped principal.
type Credential struct {
	Token     string         `json:"token"`
	ID        string         `json:"id"`
	Grants    []domain.Grant `json:"grants"`
	MCPAccess bool           `json:"mcpFullAccess,omitempty"`
}

type credential struct {
	digest [32]byte
	rest   domain.Principal
	mcp    domain.Principal
}

// ParseCredentials decodes a JSON array of credentials.
func ParseCredentials(raw []byte) ([]Credential, error) {
	var creds []Credential
	if err := json.Unmarshal(raw, &creds); err != nil {
		return nil, fmt.Errorf("%w: invalid credentials JSON", domain.ErrValidation)
	}
	for _, c := range creds {
		if _, err := c.compile(); err != nil {
			return nil, err
		}
	}
	return creds, nil
}

func (c Credential) compile() (credential, error) {
	if strings.TrimSpace(c.Token) == "" {
		return credential{}, fmt.Errorf("%w: credential %q has an empty token", domain.ErrValidation, c.ID)
	}
	p, err := domain.NewScopedPrincipal(c.ID, c.Grants...)
	if err != nil {
		return credential{}, err
	}
	var agent domain.Principal = p.Restrict(domain.DefaultAgentPrincipal(c.ID))
	if c.MCPAccess {
		agent = p
	}
	return credential{digest: sha256.Sum256([]byte(c.Token)), rest: p, mcp: agent}, nil
}

func compileCredentials(cfg Config) []credential {
	all := append([]Credential(nil), cfg.Credentials...)
	if cfg.BearerToken != "" {
		all = append(all, Credential{Token: cfg.BearerToken, ID: "bearer", Grants: cfg.BearerGrants})
	}
	out := make([]credential, 0, len(all))
	for _, c := range all {
		// Invalid credentials are dropped, which fails closed.
		if cc, err := c.compile(); err == nil {
			out = append(out, cc)
		}
	}
	return out
}

func (h *Handler) lookup(r *http.Request) (credential, bool) {
	token, ok := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	if !ok || token == "" {
		return credential{}, false
	}
	sum := sha256.Sum256([]byte(token))
	for _, c := range h.creds {
		if subtle.ConstantTimeCompare(sum[:], c.digest[:]) == 1 {
			return c, true
		}
	}
	return credential{}, false
}

func (h *Handler) resolvePrincipal(r *http.Request) domain.Principal {
	if h.cfg.OfflineMode {
		return domain.OfflinePrincipal{}
	}
	if c, ok := h.lookup(r); ok {
		return c.rest
	}
	return nil
}

func (h *Handler) resolveMCPPrincipal(r *http.Request) domain.Principal {
	if h.cfg.OfflineMode {
		return domain.DefaultAgentPrincipal("mcp-agent")
	}
	if c, ok := h.lookup(r); ok {
		return c.mcp
	}
	return nil
}
