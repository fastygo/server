package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/fastygo/server/pkg/domain"
)

// ToolDescriptor describes one tool contributed by a ToolProvider.
type ToolDescriptor struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema,omitempty"`
	// RequiredCaps are checked by the handler before Call. Every capability is required.
	// An empty list requires domain.CapActionsExecute. Capabilities such as pii.read
	// are never implied: declare them explicitly when the tool returns PII.
	RequiredCaps []domain.Capability `json:"-"`
}

// ToolProvider contributes MCP tools beyond the built-in ones.
type ToolProvider interface {
	Tools() []ToolDescriptor
	Call(ctx context.Context, p domain.Principal, name string, args json.RawMessage) (any, error)
}

// Option configures a Handler.
type Option func(*Handler) error

// WithTools adds the tools of provider to tools/list and routes tools/call to it.
// A tool name that collides with a built-in, module, or other provider tool makes construction fail.
func WithTools(provider ToolProvider) Option {
	return func(h *Handler) error {
		if provider == nil {
			return fmt.Errorf("%w: nil MCP tool provider", domain.ErrValidation)
		}
		h.providers = append(h.providers, provider)
		return nil
	}
}

var builtinTools = map[string]bool{
	"datasets.list": true, "records.list": true, "records.query": true, "records.create": true,
}

func init() {
	for _, name := range parityTools {
		builtinTools[name] = true
	}
}

// registerTools indexes provider tools and rejects collisions.
func (h *Handler) registerTools() error {
	h.provided = make(map[string]providedTool)
	for _, prov := range h.providers {
		for _, d := range prov.Tools() {
			if strings.TrimSpace(d.Name) == "" {
				return fmt.Errorf("%w: MCP tool name is required", domain.ErrValidation)
			}
			if builtinTools[d.Name] {
				return fmt.Errorf("%w: MCP tool %q collides with a built-in tool", domain.ErrDuplicate, d.Name)
			}
			for _, mt := range h.svc.ModuleMCPTools() {
				if mt.Name == d.Name {
					return fmt.Errorf("%w: MCP tool %q collides with a module tool", domain.ErrDuplicate, d.Name)
				}
			}
			if _, dup := h.provided[d.Name]; dup {
				return fmt.Errorf("%w: MCP tool %q is provided twice", domain.ErrDuplicate, d.Name)
			}
			if len(d.RequiredCaps) == 0 {
				d.RequiredCaps = []domain.Capability{domain.CapActionsExecute}
			}
			if d.InputSchema == nil {
				d.InputSchema = map[string]any{"type": "object"}
			}
			h.provided[d.Name] = providedTool{desc: d, provider: prov}
		}
	}
	return nil
}

type providedTool struct {
	desc     ToolDescriptor
	provider ToolProvider
}

// Err reports a construction error, such as a tool name collision.
func (h *Handler) Err() error { return h.err }

func (h *Handler) callProvided(ctx context.Context, p domain.Principal, t providedTool, args json.RawMessage) (any, *rpcError) {
	for _, c := range t.desc.RequiredCaps {
		if !p.Has(c) {
			return nil, &rpcError{Code: -32000, Message: fmt.Sprintf("%s: missing %s", domain.ErrForbidden, c)}
		}
	}
	out, err := t.provider.Call(ctx, p, t.desc.Name, args)
	if err != nil {
		return nil, toolError(err)
	}
	return out, nil
}
