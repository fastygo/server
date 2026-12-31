# ADR-0026: Authentication Port

- **Status:** Accepted
- **Date:** 2027-01-01
- **Repository:** `fastygo/server`

## Context

`fastygo/server` authenticated REST and MCP requests with static bearer tokens configured in `httpapi.Config`. The external package `fastygo/auth`, built on `go.laravel.com`, needs to provide its own authentication to embedded servers. The dependency direction is `fastygo/auth` to `fastygo/server` only. The server must not import `go.laravel.com` or `fastygo/auth`.

## Decision

- `pkg/httpapi` defines `Authenticator`: `Authenticate(*http.Request) (domain.Principal, error)`. `AuthenticatorFunc` adapts a function to this interface. Implementations must be safe for concurrent use.
- `httpapi.WithAuthenticator(a)` is a functional option of `httpapi.NewHandler(svc, cfg, opts...)`. `mount.Mount(mux, svc, cfg, opts...)` forwards the same options. Options apply in order; the last authenticator wins.
- `httpapi.StaticTokens(cfg)` returns `*httpapi.StaticTokenAuth`, the default implementation using `Config.Credentials`, `Config.BearerToken` and `Config.BearerGrants`. Its `MCP()` method returns the MCP variant, which keeps the existing restriction of MCP principals unless `mcpFullAccess` is set. Offline mode remains part of this default. The standalone binary supplies no option and keeps its responses.
- A custom authenticator replaces the default for both REST and `/mcp`, including when `Config.OfflineMode` is true. There is no fallback to static tokens. A nil authenticator rejects every protected request. If the supplied authenticator is itself `*httpapi.StaticTokenAuth`, `/mcp` uses its restricted `MCP()` variant.
- `httpapi.PrincipalFunc(a)` builds the principal function accepted by `mcp.NewHandler`. The MCP handler receives authentication errors from this function through the request context and preserves 403 responses. `mcp.NewHandler(svc, nil, mcp.WithAuthenticator(a))` is an equivalent standalone option; `mcp.Authenticator` has the same method set because `pkg/mcp` cannot import `pkg/httpapi`.
- A custom authenticator runs once per request to a protected route, before the request body is read. `/healthz`, `/readyz` and `/api/v1/capabilities` remain public. Default static authentication keeps its previous order, in which some routes decode the body before resolving the principal.

### Errors

| Condition | Error | HTTP |
| --- | --- | --- |
| No credentials | `domain.ErrUnauthenticated` | 401 |
| Invalid credentials | `domain.ErrInvalidCredentials` | 401 |
| Authenticated but forbidden | `domain.ErrForbidden` | 403 |

Wrapped errors are recognized with `errors.Is`. `ErrUnauthenticated` and `ErrInvalidCredentials` both wrap the existing `domain.ErrUnauthorized`. Any other authenticator error, or a nil principal without an error, fails closed as 401. Whenever the authenticator returns an error, any accompanying principal is ignored.

The transport never returns the authenticator's error text. Every 401 caused by authentication has the same response, for missing and invalid credentials alike: REST `{"error":"server: unauthorized"}` and MCP JSON-RPC `-32001` with message `unauthorized`. A 403 caused by the authenticator is REST `{"error":"server: forbidden capability"}` and MCP JSON-RPC `-32003` with message `forbidden`. The MCP handler configured directly with an authenticator rejects unauthenticated requests before parsing, so its error response has a null JSON-RPC id.

### Tenants and capabilities

The authenticator may return `domain.WithTenant(p, tenantID)`. The server passes the principal unchanged to `CoreService`, so tenant isolation, strict tenant mode, capabilities and PII rules apply as before.

### fastygo/auth

The guard in `fastygo/auth` will implement `httpapi.Authenticator`. Its API keys will contain 256 bits of randomness, be looked up by a prefix, and be verified with `subtle.ConstantTimeCompare`. An API key receives `pii.read` only when that capability is granted explicitly. These API key rules are implemented in `fastygo/auth`, not in `fastygo/server`. The guard is also responsible for applying any additional restrictions it wants for MCP callers.

## Consequences

- Embedded hosts can plug in external authentication without adding dependencies to the server.
- The static-token behavior of the standalone binary is unchanged. The standalone binary has no flag for selecting another authenticator.
- MCP callers authenticated by a general custom authenticator receive exactly the principal it returns; the server does not additionally restrict that principal for MCP.
