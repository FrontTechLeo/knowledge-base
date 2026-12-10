package httpapi

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/pkg/config"
	"knowledge-base/services/kb-gateway/internal/authctx"
)

const (
	sessionCookieName = "kb_session"
	sessionTTL        = 7 * 24 * time.Hour
)

var allowedCLIBinaries = map[string]bool{
	"kb-sync-linux-amd64":       true,
	"kb-sync-linux-arm64":       true,
	"kb-sync-darwin-amd64":      true,
	"kb-sync-darwin-arm64":      true,
	"kb-sync-windows-amd64.exe": true,
	"kb-sync-windows-arm64.exe": true,
}

// Server exposes REST APIs, Skill bundle endpoints, CLI installer, and Streamable HTTP MCP handler.
type Server struct {
	cfg        *config.Config
	client     kbv1.KnowledgeBaseServiceClientProxy
	mcpHandler http.Handler
	rdb        *redis.Client

	memMu       sync.RWMutex
	memSessions map[string]int64
}

// NewServer constructs an HTTP API + MCP Server.
func NewServer(cfg *config.Config, client kbv1.KnowledgeBaseServiceClientProxy, mcpHandler http.Handler, rdb ...*redis.Client) *Server {
	var redisCli *redis.Client
	if len(rdb) > 0 {
		redisCli = rdb[0]
	}
	return &Server{
		cfg:         cfg,
		client:      client,
		mcpHandler:  mcpHandler,
		rdb:         redisCli,
		memSessions: make(map[string]int64),
	}
}

// Handler returns the root HTTP handler with principal resolution and RBAC enforced per route.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Health & Auth
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.Handle("GET /api/v1/auth/me", s.withPrincipal(http.HandlerFunc(s.handleAuthMe)))
	mux.Handle("GET /api/v1/auth/status", s.withPrincipal(http.HandlerFunc(s.handleAuthMe)))
	mux.HandleFunc("POST /api/v1/auth/login", s.handleAuthLogin)
	mux.Handle("POST /api/v1/auth/logout", s.withPrincipal(http.HandlerFunc(s.handleAuthLogout)))
	mux.Handle("POST /api/v1/auth/password", s.withPrincipal(s.requireAuth(http.HandlerFunc(s.handleChangePassword))))

	// Personal Access Tokens
	mux.Handle("GET /api/v1/tokens", s.withPrincipal(s.requireAuth(http.HandlerFunc(s.handleListTokens))))
	mux.Handle("POST /api/v1/tokens", s.withPrincipal(s.requireAuth(http.HandlerFunc(s.handleCreateToken))))
	mux.Handle("DELETE /api/v1/tokens/{id}", s.withPrincipal(s.requireAuth(http.HandlerFunc(s.handleRevokeToken))))

	// Self-hosted kb-sync CLI distribution (public)
	mux.HandleFunc("GET /api/cli/install.sh", s.handleCLIInstallScript)
	mux.HandleFunc("GET /api/cli/install.ps1", s.handleCLIInstallPS1)
	mux.HandleFunc("GET /api/cli/{binary}", s.handleCLIDownload)

	// MCP Streamable HTTP endpoint (resolves Bearer token -> publicOnly or full access)
	if s.mcpHandler != nil {
		mux.Handle("/api/mcp", s.withPrincipal(s.mcpHandler))
	}

	// Skill local distribution (public-aware: anonymous gets public skills only)
	mux.Handle("GET /api/skills/manifest", s.withPrincipal(http.HandlerFunc(s.handleSkillManifest)))
	mux.Handle("GET /api/skills/bundle.tar.gz", s.withPrincipal(http.HandlerFunc(s.handleSkillBundle)))

	// Tree & Search (public-aware)
	mux.Handle("GET /api/v1/tree", s.withPrincipal(http.HandlerFunc(s.handleGetTree)))
	mux.Handle("GET /api/v1/search", s.withPrincipal(http.HandlerFunc(s.handleSearch)))

	// Documents (public-aware reads; editor/admin writes)
	mux.Handle("GET /api/v1/documents", s.withPrincipal(http.HandlerFunc(s.handleListDocuments)))
	mux.Handle("GET /api/v1/documents/content", s.withPrincipal(http.HandlerFunc(s.handleGetDocument)))
	mux.Handle("PUT /api/v1/documents/content", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleUpsertDocument))))
	mux.Handle("DELETE /api/v1/documents/content", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleDeleteDocument))))
	mux.Handle("PATCH /api/v1/documents/visibility", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleSetVisibility))))

	// Skill multi-file bundle, binary upload/download & tags
	mux.Handle("GET /api/v1/skills/{slug}/files", s.withPrincipal(http.HandlerFunc(s.handleListSkillFiles)))
	mux.Handle("GET /api/v1/skills/{slug}/file", s.withPrincipal(http.HandlerFunc(s.handleGetSkillFile)))
	mux.Handle("GET /api/v1/skills/{slug}/download", s.withPrincipal(http.HandlerFunc(s.handleDownloadSkillFile)))
	mux.Handle("PUT /api/v1/skills/{slug}/file", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleUpsertSkillFile))))
	mux.Handle("POST /api/v1/skills/{slug}/upload", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleUploadSkillFile))))
	mux.Handle("DELETE /api/v1/skills/{slug}/file", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleDeleteSkillFile))))
	mux.Handle("POST /api/v1/skills/{slug}/tags", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleCreateSkillTag))))

	// Git history, diff, rollback
	mux.Handle("GET /api/v1/git/history", s.withPrincipal(http.HandlerFunc(s.handleGitHistory)))
	mux.Handle("GET /api/v1/git/diff", s.withPrincipal(http.HandlerFunc(s.handleGitDiff)))
	mux.Handle("POST /api/v1/git/rollback", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleGitRollback))))

	// MinIO Assets
	mux.Handle("POST /api/v1/assets/upload", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleUploadAsset))))
	mux.HandleFunc("GET /api/v1/assets/{key...}", s.handleGetAsset)

	// External Skill Hub (authenticated reads; editor/admin writes)
	mux.Handle("GET /api/v1/external", s.withPrincipal(s.requireAuth(http.HandlerFunc(s.handleListExternal))))
	mux.Handle("POST /api/v1/external/import", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleImportExternal))))
	mux.Handle("POST /api/v1/external/{slug}/check", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleCheckExternal))))
	mux.Handle("POST /api/v1/external/{slug}/sync", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleSyncExternal))))
	mux.Handle("POST /api/v1/external/{slug}/fork", s.withPrincipal(s.requireEditor(http.HandlerFunc(s.handleForkExternal))))

	// Admin & Ops
	mux.Handle("GET /api/v1/admin/users", s.withPrincipal(s.requireAdmin(http.HandlerFunc(s.handleListUsers))))
	mux.Handle("POST /api/v1/admin/users", s.withPrincipal(s.requireAdmin(http.HandlerFunc(s.handleCreateUser))))
	mux.Handle("PUT /api/v1/admin/users/{id}", s.withPrincipal(s.requireAdmin(http.HandlerFunc(s.handleUpdateUser))))
	mux.Handle("POST /api/v1/admin/reindex", s.withPrincipal(s.requireAdmin(http.HandlerFunc(s.handleReindex))))
	mux.Handle("GET /api/v1/admin/audits", s.withPrincipal(s.requireAuth(http.HandlerFunc(s.handleAudits))))
	mux.Handle("GET /api/v1/admin/status", s.withPrincipal(http.HandlerFunc(s.handleSystemStatus)))

	return mux
}

func (s *Server) withPrincipal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := s.resolvePrincipal(r)
		next.ServeHTTP(w, r.WithContext(authctx.WithPrincipal(r.Context(), p)))
	})
}

func (s *Server) resolvePrincipal(r *http.Request) authctx.Principal {
	// Legacy static token mode compatibility (for unit tests or static token overrides)
	if s.cfg.AuthMode == "token" && s.cfg.AuthToken != "" {
		authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
			tok := strings.TrimSpace(authHdr[7:])
			if subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.AuthToken)) == 1 {
				return authctx.Principal{
					Authenticated: true,
					UserID:        1,
					Username:      "static-token",
					DisplayName:   "Static Token",
					Role:          "admin",
					TokenScopes:   "read_write",
					Via:           "token",
				}
			}
		}
	}

	// 1. Check Bearer PAT token
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		rawTok := strings.TrimSpace(authHdr[7:])
		if rawTok != "" {
			resp, err := s.client.ValidateAPIToken(r.Context(), &kbv1.ValidateAPITokenRequest{RawToken: rawTok})
			if err == nil && resp.User != nil && resp.User.Status == "active" {
				return authctx.Principal{
					Authenticated: true,
					UserID:        resp.User.Id,
					Username:      resp.User.Username,
					DisplayName:   resp.User.DisplayName,
					Role:          resp.User.Role,
					TokenScopes:   resp.Scopes,
					Via:           "token",
				}
			}
			// Explicit invalid Bearer token returns anonymous (or write routes reject);
			// let's avoid accidentally elevating invalid token.
			return authctx.Principal{Via: "anonymous"}
		}
	}

	// 2. Check Web session cookie
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		if userID, ok := s.getSessionUserID(r.Context(), cookie.Value); ok {
			resp, err := s.client.GetUserByID(r.Context(), &kbv1.GetUserByIDRequest{Id: userID})
			if err == nil && resp.User != nil && resp.User.Status == "active" {
				return authctx.Principal{
					Authenticated: true,
					UserID:        resp.User.Id,
					Username:      resp.User.Username,
					DisplayName:   resp.User.DisplayName,
					Role:          resp.User.Role,
					TokenScopes:   "read_write",
					Via:           "session",
				}
			}
		}
	}

	return authctx.Principal{Via: "anonymous"}
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := authctx.FromContext(r.Context())
		if !p.Authenticated {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireEditor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := authctx.FromContext(r.Context())
		if !p.Authenticated {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if !p.CanWrite() {
			writeError(w, http.StatusForbidden, "insufficient permissions: editor or admin role (with read_write scope) required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := authctx.FromContext(r.Context())
		if !p.Authenticated {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if !p.IsAdmin() {
			writeError(w, http.StatusForbidden, "admin role required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) saveSession(ctx context.Context, userID int64) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	sid := hex.EncodeToString(b)
	if s.rdb != nil {
		if err := s.rdb.Set(ctx, "kb:sess:"+sid, strconv.FormatInt(userID, 10), sessionTTL).Err(); err == nil {
			return sid, nil
		}
	}
	s.memMu.Lock()
	s.memSessions[sid] = userID
	s.memMu.Unlock()
	return sid, nil
}

func (s *Server) getSessionUserID(ctx context.Context, sid string) (int64, bool) {
	if s.rdb != nil {
		if val, err := s.rdb.Get(ctx, "kb:sess:"+sid).Result(); err == nil {
			if id, errConv := strconv.ParseInt(val, 10, 64); errConv == nil && id > 0 {
				return id, true
			}
		}
	}
	s.memMu.RLock()
	id, ok := s.memSessions[sid]
	s.memMu.RUnlock()
	return id, ok && id > 0
}

func (s *Server) deleteSession(ctx context.Context, sid string) {
	if s.rdb != nil {
		_ = s.rdb.Del(ctx, "kb:sess:"+sid).Err()
	}
	s.memMu.Lock()
	delete(s.memSessions, sid)
	s.memMu.Unlock()
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	resp, err := s.client.Health(r.Context(), &kbv1.HealthRequest{})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok":      false,
			"service": "kb-gateway",
			"error":   err.Error(),
		})
		return
	}
	status := http.StatusOK
	if !resp.Ok {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{
		"ok":         resp.Ok,
		"service":    "kb-gateway",
		"version":    s.cfg.Version,
		"backend":    resp.Service,
		"components": resp.Components,
	})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	if !p.Authenticated {
		writeJSON(w, http.StatusOK, map[string]any{
			"auth_mode":     s.cfg.AuthMode,
			"authenticated": false,
			"user":          nil,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"auth_mode":     s.cfg.AuthMode,
		"authenticated": true,
		"user": map[string]any{
			"id":           p.UserID,
			"username":     p.Username,
			"display_name": p.DisplayName,
			"role":         p.Role,
		},
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	resp, err := s.client.AuthenticateUser(r.Context(), &kbv1.AuthenticateUserRequest{
		Username: body.Username,
		Password: body.Password,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	sid, err := s.saveSession(r.Context(), resp.User.Id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sid,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"user": resp.User,
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		s.deleteSession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	var body struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	resp, err := s.client.ChangeOwnPassword(r.Context(), &kbv1.ChangeOwnPasswordRequest{
		UserId:      p.UserID,
		OldPassword: body.OldPassword,
		NewPassword: body.NewPassword,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	resp, err := s.client.ListAPITokens(r.Context(), &kbv1.ListAPITokensRequest{UserId: p.UserID})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	var body struct {
		Name        string `json:"name"`
		Scopes      string `json:"scopes"`
		ExpiresDays int32  `json:"expires_days"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		body.Name = "agent-token"
	}
	resp, err := s.client.CreateAPIToken(r.Context(), &kbv1.CreateAPITokenRequest{
		UserId:      p.UserID,
		Name:        body.Name,
		Scopes:      body.Scopes,
		ExpiresDays: body.ExpiresDays,
		Actor:       p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid token id")
		return
	}
	resp, err := s.client.RevokeAPIToken(r.Context(), &kbv1.RevokeAPITokenRequest{
		Id:     id,
		UserId: p.UserID,
		Actor:  p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	resp, err := s.client.ListUsers(r.Context(), &kbv1.ListUsersRequest{})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	var body struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		Role        string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	resp, err := s.client.CreateUser(r.Context(), &kbv1.CreateUserRequest{
		Username:    body.Username,
		DisplayName: body.DisplayName,
		Password:    body.Password,
		Role:        body.Role,
		Actor:       p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var body struct {
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Status      string `json:"status"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	resp, err := s.client.UpdateUser(r.Context(), &kbv1.UpdateUserRequest{
		Id:          id,
		DisplayName: body.DisplayName,
		Role:        body.Role,
		Status:      body.Status,
		NewPassword: body.NewPassword,
		Actor:       p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetTree(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	q := r.URL.Query()
	depth, _ := strconv.Atoi(q.Get("depth"))
	resp, err := s.client.GetTree(r.Context(), &kbv1.GetTreeRequest{
		Path:       q.Get("path"),
		Depth:      int32(depth),
		PublicOnly: !p.CanReadPrivate(),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	q := r.URL.Query()
	topK, _ := strconv.Atoi(q.Get("top_k"))
	resp, err := s.client.SearchDocuments(r.Context(), &kbv1.SearchDocumentsRequest{
		Query:      q.Get("q"),
		Kind:       q.Get("kind"),
		Scope:      q.Get("scope"),
		Tag:        q.Get("tag"),
		Domain:     q.Get("domain"),
		TopK:       int32(topK),
		PublicOnly: !p.CanReadPrivate(),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	q := r.URL.Query()
	resp, err := s.client.ListDocuments(r.Context(), &kbv1.ListDocumentsRequest{
		Kind:       q.Get("kind"),
		Scope:      q.Get("scope"),
		Tag:        q.Get("tag"),
		Prefix:     q.Get("prefix"),
		PublicOnly: !p.CanReadPrivate(),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetDocument(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	q := r.URL.Query()
	resp, err := s.client.GetDocument(r.Context(), &kbv1.GetDocumentRequest{
		Path:       q.Get("path"),
		Slug:       q.Get("slug"),
		Section:    q.Get("section"),
		PublicOnly: !p.CanReadPrivate(),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpsertDocument(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	var body struct {
		Path          string `json:"path"`
		ContentMD     string `json:"content_md"`
		CommitMessage string `json:"commit_message"`
		Visibility    string `json:"visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	resp, err := s.client.UpsertDocument(r.Context(), &kbv1.UpsertDocumentRequest{
		Path:          body.Path,
		ContentMd:     body.ContentMD,
		CommitMessage: body.CommitMessage,
		Actor:         p.ActorLabel("web"),
		Visibility:    body.Visibility,
		OwnerId:       p.UserID,
		OwnerName:     p.Username,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSetVisibility(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	var body struct {
		Path       string `json:"path"`
		Visibility string `json:"visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	resp, err := s.client.SetDocumentVisibility(r.Context(), &kbv1.SetDocumentVisibilityRequest{
		Path:        body.Path,
		Visibility:  body.Visibility,
		Actor:       p.ActorLabel("web"),
		ActorUserId: p.UserID,
		ActorRole:   p.Role,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeleteDocument(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	path := r.URL.Query().Get("path")
	msg := r.URL.Query().Get("commit_message")
	resp, err := s.client.DeleteDocument(r.Context(), &kbv1.DeleteDocumentRequest{
		Path:          path,
		CommitMessage: msg,
		Actor:         p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListSkillFiles(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	slug := r.PathValue("slug")
	scope := r.URL.Query().Get("scope")
	resp, err := s.client.ListSkillFiles(r.Context(), &kbv1.ListSkillFilesRequest{
		Slug:       slug,
		Scope:      scope,
		PublicOnly: !p.CanReadPrivate(),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetSkillFile(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	slug := r.PathValue("slug")
	q := r.URL.Query()
	resp, err := s.client.GetSkillFile(r.Context(), &kbv1.GetSkillFileRequest{
		Slug:       slug,
		Scope:      q.Get("scope"),
		RelPath:    q.Get("rel_path"),
		PublicOnly: !p.CanReadPrivate(),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	// Do not inline massive binary payloads inside JSON response; UI uses /download endpoint
	if resp.File != nil && resp.File.IsBinary {
		resp.File.RawContent = nil
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDownloadSkillFile(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	slug := r.PathValue("slug")
	q := r.URL.Query()
	relPath := q.Get("rel_path")
	resp, err := s.client.GetSkillFile(r.Context(), &kbv1.GetSkillFileRequest{
		Slug:       slug,
		Scope:      q.Get("scope"),
		RelPath:    relPath,
		PublicOnly: !p.CanReadPrivate(),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	f := resp.File
	payload := f.RawContent
	if len(payload) == 0 && f.Content != "" {
		payload = []byte(f.Content)
	}
	ct := f.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	if strings.Contains(ct, "svg") {
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.Header().Set("X-Content-Type-Options", "nosniff")
	}
	if !strings.HasPrefix(ct, "image/") && q.Get("inline") != "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(f.RelPath)))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func (s *Server) handleUpsertSkillFile(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	slug := r.PathValue("slug")
	var body struct {
		Scope         string `json:"scope"`
		RelPath       string `json:"rel_path"`
		Content       string `json:"content"`
		Executable    bool   `json:"executable"`
		CommitMessage string `json:"commit_message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	resp, err := s.client.UpsertSkillFile(r.Context(), &kbv1.UpsertSkillFileRequest{
		Slug:          slug,
		Scope:         body.Scope,
		RelPath:       body.RelPath,
		Content:       body.Content,
		Executable:    body.Executable,
		CommitMessage: body.CommitMessage,
		Actor:         p.ActorLabel("web"),
		OwnerId:       p.UserID,
		OwnerName:     p.Username,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUploadSkillFile(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	slug := r.PathValue("slug")
	r.Body = http.MaxBytesReader(w, r.Body, 50<<20)
	if err := r.ParseMultipartForm(50 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "file exceeds 50MB limit or invalid multipart payload")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing multipart field 'file'")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read uploaded file")
		return
	}

	relPath := strings.TrimSpace(r.FormValue("rel_path"))
	if relPath == "" {
		relPath = "bin/" + filepath.Base(header.Filename)
	}
	scope := strings.TrimSpace(r.FormValue("scope"))
	if scope == "" {
		scope = "personal"
	}
	execFlag := strings.EqualFold(r.FormValue("executable"), "true") || r.FormValue("executable") == "1"
	ct := header.Header.Get("Content-Type")
	if ct == "" {
		ct = http.DetectContentType(data)
	}

	resp, err := s.client.UpsertSkillFile(r.Context(), &kbv1.UpsertSkillFileRequest{
		Slug:          slug,
		Scope:         scope,
		RelPath:       relPath,
		RawContent:    data,
		IsBinary:      true,
		ContentType:   ct,
		Executable:    execFlag,
		CommitMessage: fmt.Sprintf("feat(skill): upload %s/%s (%d bytes)", slug, relPath, len(data)),
		Actor:         p.ActorLabel("web"),
		OwnerId:       p.UserID,
		OwnerName:     p.Username,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	if resp.File != nil {
		resp.File.RawContent = nil
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeleteSkillFile(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	slug := r.PathValue("slug")
	q := r.URL.Query()
	resp, err := s.client.DeleteSkillFile(r.Context(), &kbv1.DeleteSkillFileRequest{
		Slug:          slug,
		Scope:         q.Get("scope"),
		RelPath:       q.Get("rel_path"),
		CommitMessage: q.Get("commit_message"),
		Actor:         p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateSkillTag(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	slug := r.PathValue("slug")
	var body struct {
		Scope   string `json:"scope"`
		Version string `json:"version"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	resp, err := s.client.CreateSkillTag(r.Context(), &kbv1.CreateSkillTagRequest{
		Slug:    slug,
		Scope:   body.Scope,
		Version: body.Version,
		Message: body.Message,
		Actor:   p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGitHistory(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	q := r.URL.Query()
	path := q.Get("path")
	if !p.CanReadPrivate() {
		if path == "" {
			writeError(w, http.StatusForbidden, "authentication required for full repository git history")
			return
		}
		if _, err := s.client.GetDocument(r.Context(), &kbv1.GetDocumentRequest{Path: path, PublicOnly: true}); err != nil {
			writeTRPCError(w, err)
			return
		}
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	resp, err := s.client.ListGitHistory(r.Context(), &kbv1.ListGitHistoryRequest{
		Path:  path,
		Limit: int32(limit),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGitDiff(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	q := r.URL.Query()
	path := q.Get("path")
	if !p.CanReadPrivate() {
		if _, err := s.client.GetDocument(r.Context(), &kbv1.GetDocumentRequest{Path: path, PublicOnly: true}); err != nil {
			writeTRPCError(w, err)
			return
		}
	}
	resp, err := s.client.GetGitDiff(r.Context(), &kbv1.GetGitDiffRequest{
		Path:    path,
		FromSha: q.Get("from_sha"),
		ToSha:   q.Get("to_sha"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGitRollback(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	var body struct {
		Path      string `json:"path"`
		TargetSHA string `json:"target_sha"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	resp, err := s.client.RollbackDocument(r.Context(), &kbv1.RollbackDocumentRequest{
		Path:      body.Path,
		TargetSha: body.TargetSHA,
		Actor:     p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUploadAsset(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, 20<<20)
	if err := r.ParseMultipartForm(20 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "file too large or invalid multipart payload")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing multipart field 'file'")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "read upload failed")
		return
	}
	ct := header.Header.Get("Content-Type")
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	resp, err := s.client.UploadAsset(r.Context(), &kbv1.UploadAssetRequest{
		Filename:    header.Filename,
		ContentType: ct,
		Data:        data,
		Actor:       p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetAsset(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	resp, err := s.client.GetAsset(r.Context(), &kbv1.GetAssetRequest{Key: key})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	ct := resp.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if strings.Contains(strings.ToLower(ct), "svg") {
		w.Header().Set("Content-Security-Policy", "sandbox")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp.Data)
}

func (s *Server) handleListExternal(w http.ResponseWriter, r *http.Request) {
	resp, err := s.client.ListExternalSources(r.Context(), &kbv1.ListExternalSourcesRequest{})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleImportExternal(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	var body struct {
		RepoURL string `json:"repo_url"`
		Branch  string `json:"branch"`
		Subdir  string `json:"subdir"`
		Slug    string `json:"slug"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	resp, err := s.client.ImportExternalSkill(r.Context(), &kbv1.ImportExternalSkillRequest{
		RepoUrl:   body.RepoURL,
		Branch:    body.Branch,
		Subdir:    body.Subdir,
		Slug:      body.Slug,
		Actor:     p.ActorLabel("web"),
		OwnerId:   p.UserID,
		OwnerName: p.Username,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCheckExternal(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	resp, err := s.client.CheckExternalUpdate(r.Context(), &kbv1.CheckExternalUpdateRequest{Slug: slug})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSyncExternal(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	slug := r.PathValue("slug")
	resp, err := s.client.SyncExternalSkill(r.Context(), &kbv1.SyncExternalSkillRequest{
		Slug:  slug,
		Actor: p.ActorLabel("web"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleForkExternal(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	slug := r.PathValue("slug")
	var body struct {
		TargetSlug string `json:"target_slug"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	resp, err := s.client.ForkExternalSkill(r.Context(), &kbv1.ForkExternalSkillRequest{
		Slug:       slug,
		TargetSlug: body.TargetSlug,
		Actor:      p.ActorLabel("web"),
		OwnerId:    p.UserID,
		OwnerName:  p.Username,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleReindex(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	resp, err := s.client.ReindexAll(r.Context(), &kbv1.ReindexAllRequest{Actor: p.ActorLabel("web")})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAudits(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	resp, err := s.client.ListAuditLogs(r.Context(), &kbv1.ListAuditLogsRequest{Limit: int32(limit)})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSystemStatus(w http.ResponseWriter, r *http.Request) {
	resp, err := s.client.GetSystemStatus(r.Context(), &kbv1.GetSystemStatusRequest{})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSkillManifest(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	publicOnly := !p.CanReadPrivate()
	resp, err := s.client.GetSkillBundle(r.Context(), &kbv1.GetSkillBundleRequest{
		IncludeContent: false,
		PublicOnly:     publicOnly,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	if publicOnly {
		w.Header().Set("X-KB-Identity", "anonymous (public skills only)")
	} else {
		w.Header().Set("X-KB-Identity", fmt.Sprintf("%s (%s, public + private)", p.Username, p.Role))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSkillBundle(w http.ResponseWriter, r *http.Request) {
	p := authctx.FromContext(r.Context())
	publicOnly := !p.CanReadPrivate()
	resp, err := s.client.GetSkillBundle(r.Context(), &kbv1.GetSkillBundleRequest{
		IncludeContent: true,
		PublicOnly:     publicOnly,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}

	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	now := time.Now()

	for _, skill := range resp.Skills {
		for _, f := range skill.Files {
			mode := int64(0o644)
			if f.Executable {
				mode = 0o755
			}
			entryName := filepath.ToSlash(filepath.Join(skill.Slug, f.RelPath))
			hdr := &tar.Header{
				Name:    entryName,
				Mode:    mode,
				Size:    int64(len(f.Content)),
				ModTime: now,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			if _, err := tw.Write(f.Content); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	}
	_ = tw.Close()
	_ = gzw.Close()

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="skills-bundle.tar.gz"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleCLIInstallScript(w http.ResponseWriter, r *http.Request) {
	baseURL := sanitizeBaseURL(r)
	script := fmt.Sprintf(`#!/usr/bin/env sh
set -eu

BASE_URL="%s"
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)

case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "Unsupported CPU architecture: $ARCH" >&2; exit 1 ;;
esac

EXT=""
case "$OS" in
  linux|darwin) ;;
  mingw*|msys*|cygwin*) OS="windows"; EXT=".exe" ;;
  *) echo "Unsupported OS: $OS (on Windows PowerShell, use: irm ${BASE_URL}/api/cli/install.ps1 | iex)" >&2; exit 1 ;;
esac

BIN_NAME="kb-sync-${OS}-${ARCH}${EXT}"
INSTALL_DIR="${HOME}/.local/bin"
mkdir -p "$INSTALL_DIR"
TARGET="${INSTALL_DIR}/kb-sync${EXT}"

echo "Downloading ${BASE_URL}/api/cli/${BIN_NAME} ..."
curl -fsSL "${BASE_URL}/api/cli/${BIN_NAME}" -o "${TARGET}"
chmod +x "${TARGET}" 2>/dev/null || true

echo ""
echo "Installed kb-sync to ${TARGET}"
case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ;;
  *) echo "Tip: add ~/.local/bin to PATH -> export PATH=\"\$HOME/.local/bin:\$PATH\"" ;;
esac
echo ""
echo "Quick usage:"
echo "  Public skills only:  kb-sync --url ${BASE_URL}"
echo "  Public + Private:    kb-sync --url ${BASE_URL} --token <kb_pat_...>"
`, baseURL)

	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script))
}

func (s *Server) handleCLIInstallPS1(w http.ResponseWriter, r *http.Request) {
	baseURL := sanitizeBaseURL(r)
	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'

$BaseUrl = "%s"
$Arch = ""
try {
  $osArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
  if ($osArch -eq "X64") { $Arch = "amd64" }
  elseif ($osArch -eq "Arm64") { $Arch = "arm64" }
} catch {}

if (-not $Arch) {
  $proc = "$($env:PROCESSOR_ARCHITECTURE)".ToUpperInvariant()
  if ($proc -eq "AMD64" -or $proc -eq "X86_64") { $Arch = "amd64" }
  elseif ($proc -eq "ARM64") { $Arch = "arm64" }
  else { throw "Unsupported Windows CPU architecture: $proc" }
}

$BinName = "kb-sync-windows-$Arch.exe"
$InstallDir = Join-Path $HOME ".local\bin"
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$Target = Join-Path $InstallDir "kb-sync.exe"

Write-Host "Downloading $BaseUrl/api/cli/$BinName ..."
Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/api/cli/$BinName" -OutFile $Target

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
$pathParts = @()
if ($userPath) { $pathParts = $userPath -split ';' | Where-Object { $_ -ne '' } }
if ($pathParts -notcontains $InstallDir) {
  $newUserPath = (@($userPath, $InstallDir) | Where-Object { $_ -and $_.Trim() -ne '' }) -join ';'
  [Environment]::SetEnvironmentVariable("Path", $newUserPath, "User")
  Write-Host "Added $InstallDir to User PATH."
}
if (($env:Path -split ';') -notcontains $InstallDir) {
  $env:Path = "$InstallDir;$env:Path"
}

Write-Host ""
Write-Host "Installed kb-sync to $Target"
Write-Host ""
Write-Host "Quick usage (PowerShell):"
Write-Host "  Public skills only:  kb-sync --url $BaseUrl"
Write-Host "  Public + Private:    kb-sync --url $BaseUrl --token <kb_pat_...>"
Write-Host ('  Or set env var:      $env:KB_AUTH_TOKEN = "kb_pat_..."; kb-sync --url ' + $BaseUrl)
`, baseURL)

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script))
}

func (s *Server) handleCLIDownload(w http.ResponseWriter, r *http.Request) {
	bin := filepath.Base(r.PathValue("binary"))
	if !allowedCLIBinaries[bin] {
		writeError(w, http.StatusNotFound, "unknown CLI binary")
		return
	}
	full := filepath.Join(s.cfg.CLIBinDir, bin)
	if _, err := os.Stat(full); err != nil {
		writeError(w, http.StatusNotFound, "CLI binary not built on server")
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, bin))
	http.ServeFile(w, r, full)
}

func sanitizeBaseURL(r *http.Request) string {
	scheme := "http"
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto == "https" || proto == "http" {
		scheme = proto
	} else if r.TLS != nil {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	// Strip unsafe chars
	var clean strings.Builder
	for _, ch := range host {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == ':' || ch == '-' {
			clean.WriteRune(ch)
		}
	}
	if clean.Len() == 0 {
		return "http://192.168.137.240:3800"
	}
	return scheme + "://" + clean.String()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func writeTRPCError(w http.ResponseWriter, err error) {
	msg := err.Error()
	status := http.StatusInternalServerError
	switch {
	case strings.Contains(msg, "401") || strings.Contains(strings.ToLower(msg), "invalid username") || strings.Contains(strings.ToLower(msg), "incorrect"):
		status = http.StatusUnauthorized
	case strings.Contains(msg, "403") || strings.Contains(strings.ToLower(msg), "forbidden") || strings.Contains(strings.ToLower(msg), "disabled") || strings.Contains(strings.ToLower(msg), "only the creator"):
		status = http.StatusForbidden
	case strings.Contains(msg, "404") || strings.Contains(strings.ToLower(msg), "not found"):
		status = http.StatusNotFound
	case strings.Contains(msg, "400") || strings.Contains(strings.ToLower(msg), "invalid") || strings.Contains(strings.ToLower(msg), "required") || strings.Contains(strings.ToLower(msg), "at least"):
		status = http.StatusBadRequest
	case strings.Contains(msg, "502"):
		status = http.StatusBadGateway
	case strings.Contains(msg, "503"):
		status = http.StatusServiceUnavailable
	}
	writeError(w, status, msg)
}
