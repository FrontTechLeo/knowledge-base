package httpapi

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/pkg/config"
)

const authCookieName = "kb_session"

// Server exposes REST APIs, Skill bundle endpoints, and the Streamable HTTP MCP handler.
type Server struct {
	cfg        *config.Config
	client     kbv1.KnowledgeBaseServiceClientProxy
	mcpHandler http.Handler
}

// NewServer constructs an HTTP API + MCP Server.
func NewServer(cfg *config.Config, client kbv1.KnowledgeBaseServiceClientProxy, mcpHandler http.Handler) *Server {
	return &Server{
		cfg:        cfg,
		client:     client,
		mcpHandler: mcpHandler,
	}
}

// Handler returns the root HTTP handler with auth middleware applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Health & Auth
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.handleAuthLogout)

	// MCP Streamable HTTP endpoint (supports POST/GET/DELETE on /api/mcp)
	if s.mcpHandler != nil {
		mux.Handle("/api/mcp", s.authMiddleware(s.mcpHandler))
	}

	// Skill local distribution
	mux.Handle("GET /api/skills/manifest", s.authMiddleware(http.HandlerFunc(s.handleSkillManifest)))
	mux.Handle("GET /api/skills/bundle.tar.gz", s.authMiddleware(http.HandlerFunc(s.handleSkillBundle)))

	// Tree & Search
	mux.Handle("GET /api/v1/tree", s.authMiddleware(http.HandlerFunc(s.handleGetTree)))
	mux.Handle("GET /api/v1/search", s.authMiddleware(http.HandlerFunc(s.handleSearch)))

	// Documents
	mux.Handle("GET /api/v1/documents", s.authMiddleware(http.HandlerFunc(s.handleListDocuments)))
	mux.Handle("GET /api/v1/documents/content", s.authMiddleware(http.HandlerFunc(s.handleGetDocument)))
	mux.Handle("PUT /api/v1/documents/content", s.authMiddleware(http.HandlerFunc(s.handleUpsertDocument)))
	mux.Handle("DELETE /api/v1/documents/content", s.authMiddleware(http.HandlerFunc(s.handleDeleteDocument)))

	// Skill multi-file bundle & tags
	mux.Handle("GET /api/v1/skills/{slug}/files", s.authMiddleware(http.HandlerFunc(s.handleListSkillFiles)))
	mux.Handle("GET /api/v1/skills/{slug}/file", s.authMiddleware(http.HandlerFunc(s.handleGetSkillFile)))
	mux.Handle("PUT /api/v1/skills/{slug}/file", s.authMiddleware(http.HandlerFunc(s.handleUpsertSkillFile)))
	mux.Handle("DELETE /api/v1/skills/{slug}/file", s.authMiddleware(http.HandlerFunc(s.handleDeleteSkillFile)))
	mux.Handle("POST /api/v1/skills/{slug}/tags", s.authMiddleware(http.HandlerFunc(s.handleCreateSkillTag)))

	// Git history, diff, rollback
	mux.Handle("GET /api/v1/git/history", s.authMiddleware(http.HandlerFunc(s.handleGitHistory)))
	mux.Handle("GET /api/v1/git/diff", s.authMiddleware(http.HandlerFunc(s.handleGitDiff)))
	mux.Handle("POST /api/v1/git/rollback", s.authMiddleware(http.HandlerFunc(s.handleGitRollback)))

	// MinIO Assets (GET assets intentionally readable so <img> tags render cleanly; upload requires auth)
	mux.Handle("POST /api/v1/assets/upload", s.authMiddleware(http.HandlerFunc(s.handleUploadAsset)))
	mux.HandleFunc("GET /api/v1/assets/{key...}", s.handleGetAsset)

	// External Skill Hub
	mux.Handle("GET /api/v1/external", s.authMiddleware(http.HandlerFunc(s.handleListExternal)))
	mux.Handle("POST /api/v1/external/import", s.authMiddleware(http.HandlerFunc(s.handleImportExternal)))
	mux.Handle("POST /api/v1/external/{slug}/check", s.authMiddleware(http.HandlerFunc(s.handleCheckExternal)))
	mux.Handle("POST /api/v1/external/{slug}/sync", s.authMiddleware(http.HandlerFunc(s.handleSyncExternal)))
	mux.Handle("POST /api/v1/external/{slug}/fork", s.authMiddleware(http.HandlerFunc(s.handleForkExternal)))

	// Admin & Ops
	mux.Handle("POST /api/v1/admin/reindex", s.authMiddleware(http.HandlerFunc(s.handleReindex)))
	mux.Handle("GET /api/v1/admin/audits", s.authMiddleware(http.HandlerFunc(s.handleAudits)))
	mux.Handle("GET /api/v1/admin/status", s.authMiddleware(http.HandlerFunc(s.handleSystemStatus)))

	return mux
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.AuthMode != "token" || s.cfg.AuthToken == "" {
			next.ServeHTTP(w, r)
			return
		}
		if s.isAuthorizedRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		writeError(w, http.StatusUnauthorized, "unauthorized: valid Bearer token or session required")
	})
}

func (s *Server) isAuthorizedRequest(r *http.Request) bool {
	if s.cfg.AuthMode != "token" || s.cfg.AuthToken == "" {
		return true
	}
	expected := []byte(s.cfg.AuthToken)
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		tok := strings.TrimSpace(authHdr[7:])
		if subtle.ConstantTimeCompare([]byte(tok), expected) == 1 {
			return true
		}
	}
	if cookie, err := r.Cookie(authCookieName); err == nil {
		if subtle.ConstantTimeCompare([]byte(cookie.Value), expected) == 1 {
			return true
		}
	}
	return false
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

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"auth_mode":     s.cfg.AuthMode,
		"authenticated": s.isAuthorizedRequest(r),
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.AuthMode != "token" || s.cfg.AuthToken == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "auth_mode": s.cfg.AuthMode})
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(body.Token)), []byte(s.cfg.AuthToken)) != 1 {
		writeError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    s.cfg.AuthToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400 * 30,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, _ *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetTree(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	depth, _ := strconv.Atoi(q.Get("depth"))
	resp, err := s.client.GetTree(r.Context(), &kbv1.GetTreeRequest{
		Path:  q.Get("path"),
		Depth: int32(depth),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	topK, _ := strconv.Atoi(q.Get("top_k"))
	resp, err := s.client.SearchDocuments(r.Context(), &kbv1.SearchDocumentsRequest{
		Query:  q.Get("q"),
		Kind:   q.Get("kind"),
		Scope:  q.Get("scope"),
		Tag:    q.Get("tag"),
		Domain: q.Get("domain"),
		TopK:   int32(topK),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	resp, err := s.client.ListDocuments(r.Context(), &kbv1.ListDocumentsRequest{
		Kind:   q.Get("kind"),
		Scope:  q.Get("scope"),
		Tag:    q.Get("tag"),
		Prefix: q.Get("prefix"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetDocument(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	resp, err := s.client.GetDocument(r.Context(), &kbv1.GetDocumentRequest{
		Path:    q.Get("path"),
		Slug:    q.Get("slug"),
		Section: q.Get("section"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpsertDocument(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path          string `json:"path"`
		ContentMD     string `json:"content_md"`
		CommitMessage string `json:"commit_message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	resp, err := s.client.UpsertDocument(r.Context(), &kbv1.UpsertDocumentRequest{
		Path:          body.Path,
		ContentMd:     body.ContentMD,
		CommitMessage: body.CommitMessage,
		Actor:         "web",
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeleteDocument(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	msg := r.URL.Query().Get("commit_message")
	resp, err := s.client.DeleteDocument(r.Context(), &kbv1.DeleteDocumentRequest{
		Path:          path,
		CommitMessage: msg,
		Actor:         "web",
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListSkillFiles(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	scope := r.URL.Query().Get("scope")
	resp, err := s.client.ListSkillFiles(r.Context(), &kbv1.ListSkillFilesRequest{
		Slug:  slug,
		Scope: scope,
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetSkillFile(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	q := r.URL.Query()
	resp, err := s.client.GetSkillFile(r.Context(), &kbv1.GetSkillFileRequest{
		Slug:    slug,
		Scope:   q.Get("scope"),
		RelPath: q.Get("rel_path"),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpsertSkillFile(w http.ResponseWriter, r *http.Request) {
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
		Actor:         "web",
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeleteSkillFile(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	q := r.URL.Query()
	resp, err := s.client.DeleteSkillFile(r.Context(), &kbv1.DeleteSkillFileRequest{
		Slug:          slug,
		Scope:         q.Get("scope"),
		RelPath:       q.Get("rel_path"),
		CommitMessage: q.Get("commit_message"),
		Actor:         "web",
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateSkillTag(w http.ResponseWriter, r *http.Request) {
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
		Actor:   "web",
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGitHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	resp, err := s.client.ListGitHistory(r.Context(), &kbv1.ListGitHistoryRequest{
		Path:  q.Get("path"),
		Limit: int32(limit),
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGitDiff(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	resp, err := s.client.GetGitDiff(r.Context(), &kbv1.GetGitDiffRequest{
		Path:    q.Get("path"),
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
		Actor:     "web",
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUploadAsset(w http.ResponseWriter, r *http.Request) {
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
		Actor:       "web",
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
		RepoUrl: body.RepoURL,
		Branch:  body.Branch,
		Subdir:  body.Subdir,
		Slug:    body.Slug,
		Actor:   "web",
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
	slug := r.PathValue("slug")
	resp, err := s.client.SyncExternalSkill(r.Context(), &kbv1.SyncExternalSkillRequest{Slug: slug, Actor: "web"})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleForkExternal(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	var body struct {
		TargetSlug string `json:"target_slug"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	resp, err := s.client.ForkExternalSkill(r.Context(), &kbv1.ForkExternalSkillRequest{
		Slug:       slug,
		TargetSlug: body.TargetSlug,
		Actor:      "web",
	})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleReindex(w http.ResponseWriter, r *http.Request) {
	resp, err := s.client.ReindexAll(r.Context(), &kbv1.ReindexAllRequest{Actor: "web"})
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
	resp, err := s.client.GetSkillBundle(r.Context(), &kbv1.GetSkillBundleRequest{IncludeContent: false})
	if err != nil {
		writeTRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSkillBundle(w http.ResponseWriter, r *http.Request) {
	resp, err := s.client.GetSkillBundle(r.Context(), &kbv1.GetSkillBundleRequest{IncludeContent: true})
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
	case strings.Contains(msg, "404") || strings.Contains(strings.ToLower(msg), "not found"):
		status = http.StatusNotFound
	case strings.Contains(msg, "400") || strings.Contains(strings.ToLower(msg), "invalid") || strings.Contains(strings.ToLower(msg), "required"):
		status = http.StatusBadRequest
	case strings.Contains(msg, "502"):
		status = http.StatusBadGateway
	case strings.Contains(msg, "503"):
		status = http.StatusServiceUnavailable
	}
	writeError(w, status, msg)
}
