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

// StaticTokenAuth is the default bearer-token authenticator.
type StaticTokenAuth struct {
	creds   []credential
	offline bool
	mcp     bool
}

// StaticTokens builds the default authenticator from cfg.Credentials and cfg.BearerToken.
// Invalid configured credentials are dropped. If cfg.OfflineMode is true, every request
// receives the existing offline principal.
func StaticTokens(cfg Config) *StaticTokenAuth {
	return &StaticTokenAuth{creds: compileCredentials(cfg), offline: cfg.OfflineMode}
}

// MCP returns the authenticator for /mcp. It applies the existing MCP restrictions:
// credentials without mcpFullAccess are restricted to the default agent capabilities.
func (s *StaticTokenAuth) MCP() Authenticator {
	c := *s
	c.mcp = true
	return &c
}

// Authenticate verifies an Authorization: Bearer token.
func (s *StaticTokenAuth) Authenticate(r *http.Request) (domain.Principal, error) {
	if s == nil {
		return nil, domain.ErrUnauthenticated
	}
	if s.offline {
		if s.mcp {
			return domain.DefaultAgentPrincipal("mcp-agent"), nil
		}
		return domain.OfflinePrincipal{}, nil
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return nil, domain.ErrUnauthenticated
	}
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok {
		return nil, domain.ErrInvalidCredentials
	}
	if token == "" {
		return nil, domain.ErrUnauthenticated
	}
	sum := sha256.Sum256([]byte(token))
	for _, c := range s.creds {
		if subtle.ConstantTimeCompare(sum[:], c.digest[:]) == 1 {
			if s.mcp {
				return c.mcp, nil
			}
			return c.rest, nil
		}
	}
	return nil, domain.ErrInvalidCredentials
}

func (h *Handler) resolvePrincipal(r *http.Request) domain.Principal {
	if h.customAuth {
		if v, ok := r.Context().Value(authenticatedKey{}).(authenticatedPrincipal); ok && v.handler == h {
			return v.principal
		}
	}
	p, err := checkAuth(h.auth, r)
	if err != nil {
		return nil
	}
	return p
}
