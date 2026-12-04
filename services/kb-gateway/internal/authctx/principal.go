package authctx

import "context"

type ctxKey string

const principalKey ctxKey = "kb_principal"

// Principal describes the authenticated (or anonymous) caller identity.
type Principal struct {
	Authenticated bool   `json:"authenticated"`
	UserID        int64  `json:"user_id"`
	Username      string `json:"username"`
	DisplayName   string `json:"display_name"`
	Role          string `json:"role"`         // admin | editor | viewer | ""
	TokenScopes   string `json:"token_scopes"` // read | read_write | ""
	Via           string `json:"via"`          // session | token | anonymous
}

// CanReadPrivate returns true for any active authenticated account.
func (p Principal) CanReadPrivate() bool {
	return p.Authenticated
}

// CanWrite returns true when caller is admin/editor and (if using token) holds read_write scope.
func (p Principal) CanWrite() bool {
	if !p.Authenticated {
		return false
	}
	if p.Role != "admin" && p.Role != "editor" {
		return false
	}
	if p.Via == "token" && p.TokenScopes != "read_write" {
		return false
	}
	return true
}

// IsAdmin returns true for active administrators (sessions or read_write admin tokens).
func (p Principal) IsAdmin() bool {
	if !p.Authenticated || p.Role != "admin" {
		return false
	}
	if p.Via == "token" && p.TokenScopes != "read_write" {
		return false
	}
	return true
}

// ActorLabel returns a clean audit actor string.
func (p Principal) ActorLabel(prefix string) string {
	if !p.Authenticated {
		return prefix + ":anonymous"
	}
	if prefix == "" {
		return p.Username
	}
	return prefix + ":" + p.Username
}

// WithPrincipal attaches Principal to ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey, p)
}

// FromContext extracts Principal from ctx (defaults to anonymous).
func FromContext(ctx context.Context) Principal {
	if p, ok := ctx.Value(principalKey).(Principal); ok {
		return p
	}
	return Principal{Via: "anonymous"}
}
