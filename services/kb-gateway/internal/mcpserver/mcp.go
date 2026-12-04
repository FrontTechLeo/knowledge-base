package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/services/kb-gateway/internal/authctx"
)

type ctxKey string

const (
	agentClientKey      ctxKey = "mcp_agent_client"
	maxMCPInlineBinary         = 2 * 1024 * 1024 // 2MB base64 limit over MCP JSON responses
)

var validSlugRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// NewHandler creates a Streamable HTTP MCP handler backed by kb-service and authctx.Principal.
func NewHandler(client kbv1.KnowledgeBaseServiceClientProxy) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "knowledge-base-mcp",
		Version: "0.3.0",
	}, nil)

	registerTools(server, client)

	mcpHandler := mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), agentClientKey, detectAgentClient(r))
		mcpHandler.ServeHTTP(w, r.WithContext(ctx))
	})
}

func detectAgentClient(r *http.Request) string {
	if explicit := strings.TrimSpace(r.Header.Get("X-Agent-Client")); explicit != "" {
		return explicit
	}
	ua := strings.ToLower(r.UserAgent())
	switch {
	case strings.Contains(ua, "codex"):
		return "codex"
	case strings.Contains(ua, "antigravity") || strings.Contains(ua, "agy"):
		return "antigravity"
	case strings.Contains(ua, "dsh") || strings.Contains(ua, "deepseek"):
		return "dsh"
	default:
		return "mcp"
	}
}

func mcpActor(ctx context.Context, p authctx.Principal) string {
	clientName, _ := ctx.Value(agentClientKey).(string)
	if clientName == "" {
		clientName = "mcp"
	}
	return fmt.Sprintf("mcp:%s(%s)", p.Username, clientName)
}

func validateSlug(raw string) (string, error) {
	slug := strings.TrimSpace(raw)
	if slug == "" {
		return "", fmt.Errorf("slug is required")
	}
	if strings.ContainsAny(slug, `/\`) || strings.Contains(slug, "..") || !validSlugRe.MatchString(slug) {
		return "", fmt.Errorf("invalid skill slug %q: use alphanumeric, dot, underscore, or hyphen (1-64 chars)", slug)
	}
	return slug, nil
}

func normalizeVisibility(raw string, required bool) (string, error) {
	vis := strings.ToLower(strings.TrimSpace(raw))
	if vis == "" {
		if required {
			return "", fmt.Errorf("visibility is required: must be 'public' or 'private'")
		}
		return "", nil
	}
	if vis != "public" && vis != "private" {
		return "", fmt.Errorf("invalid visibility %q: must be 'public' or 'private'", raw)
	}
	return vis, nil
}

func resolveSkillScope(ctx context.Context, client kbv1.KnowledgeBaseServiceClientProxy, slug, explicitScope string, publicOnly bool) (string, error) {
	scope := strings.ToLower(strings.TrimSpace(explicitScope))
	if scope != "" {
		if scope != "personal" && scope != "external" {
			return "", fmt.Errorf("invalid scope %q: must be 'personal' or 'external'", explicitScope)
		}
		return scope, nil
	}
	resp, err := client.GetDocument(ctx, &kbv1.GetDocumentRequest{
		Slug:       slug,
		PublicOnly: publicOnly,
	})
	if err == nil && resp != nil && resp.Document != nil && resp.Document.Scope != "" {
		return resp.Document.Scope, nil
	}
	if err != nil && (strings.Contains(err.Error(), "403") || strings.Contains(strings.ToLower(err.Error()), "forbidden")) {
		return "", err
	}
	return "personal", nil
}

func compactSkillFile(f *kbv1.SkillFile) map[string]any {
	return map[string]any{
		"rel_path":     f.RelPath,
		"file_type":    f.FileType,
		"size_bytes":   f.SizeBytes,
		"executable":   f.Executable,
		"is_binary":    f.IsBinary,
		"content_type": f.ContentType,
		"storage_mode": f.StorageMode,
		"sha256":       f.Sha256,
		"updated_at":   f.UpdatedAt,
	}
}

func buildUpsertSkillFileRequest(
	slug, scope, relPath, content, contentBase64 string,
	executable, isBinary bool,
	contentType, commitMsg, actor string,
	ownerID int64,
	ownerName string,
) (*kbv1.UpsertSkillFileRequest, error) {
	rel := strings.TrimSpace(strings.TrimPrefix(relPath, "/"))
	if rel == "" {
		return nil, fmt.Errorf("rel_path is required")
	}
	req := &kbv1.UpsertSkillFileRequest{
		Slug:        slug,
		Scope:       scope,
		RelPath:     rel,
		Executable:  executable,
		IsBinary:    isBinary,
		ContentType: strings.TrimSpace(contentType),
		Actor:       actor,
		OwnerId:     ownerID,
		OwnerName:   ownerName,
	}
	if b64 := strings.TrimSpace(contentBase64); b64 != "" {
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, fmt.Errorf("invalid content_base64 for %s: %w", rel, err)
		}
		req.RawContent = raw
		req.IsBinary = true
	} else {
		req.Content = content
	}
	msg := strings.TrimSpace(commitMsg)
	if msg == "" {
		msg = fmt.Sprintf("feat(skill): upsert %s/%s via %s", slug, rel, actor)
	}
	req.CommitMessage = msg
	return req, nil
}

type skillSearchInput struct {
	Query string `json:"query" jsonschema:"Search query across skill names, descriptions, and instructions (optional)"`
	Tag   string `json:"tag,omitempty" jsonschema:"Filter by skill tag (optional)"`
	Scope string `json:"scope,omitempty" jsonschema:"Filter by scope: personal or external (optional)"`
}

type skillListFilesInput struct {
	Slug  string `json:"slug" jsonschema:"Skill slug identifier (e.g. kb-quickstart)"`
	Scope string `json:"scope,omitempty" jsonschema:"Optional skill scope: personal or external (auto-detected if omitted)"`
}

type skillReadInput struct {
	Slug          string `json:"slug" jsonschema:"Skill slug identifier (e.g. kb-quickstart)"`
	File          string `json:"file,omitempty" jsonschema:"Relative file inside the skill bundle, defaults to SKILL.md (e.g. scripts/hello.sh or references/usage.md)"`
	Scope         string `json:"scope,omitempty" jsonschema:"Optional skill scope: personal or external (auto-detected if omitted)"`
	IncludeBase64 bool   `json:"include_base64,omitempty" jsonschema:"When true and reading a binary file <= 2MB, include base64-encoded content_base64 in the response"`
}

type skillBundleFileInput struct {
	RelPath       string `json:"rel_path" jsonschema:"Relative path inside the skill bundle (e.g. scripts/run.sh or references/guide.md)"`
	Content       string `json:"content,omitempty" jsonschema:"UTF-8 text file content (used when content_base64 is omitted)"`
	ContentBase64 string `json:"content_base64,omitempty" jsonschema:"Base64-encoded binary payload (used instead of content for binaries)"`
	Executable    bool   `json:"executable,omitempty" jsonschema:"Whether to set executable permission (+x)"`
	IsBinary      bool   `json:"is_binary,omitempty" jsonschema:"Explicitly mark file as binary"`
	ContentType   string `json:"content_type,omitempty" jsonschema:"Optional MIME content type"`
}

type skillUpsertInput struct {
	Slug          string                 `json:"slug" jsonschema:"Skill slug identifier (e.g. my-workflow-skill)"`
	Content       string                 `json:"content" jsonschema:"Full SKILL.md Markdown content (recommended with YAML frontmatter name/description/delivery/visibility/tags)"`
	Scope         string                 `json:"scope,omitempty" jsonschema:"Skill scope: personal (default) or external"`
	Visibility    string                 `json:"visibility,omitempty" jsonschema:"Optional visibility override: public or private"`
	Files         []skillBundleFileInput `json:"files,omitempty" jsonschema:"Optional accompanying skill files (scripts/, references/, bin/, etc.) to upsert together"`
	CommitMessage string                 `json:"commit_message,omitempty" jsonschema:"Git commit message describing the skill update"`
}

type skillUpsertFileInput struct {
	Slug          string `json:"slug" jsonschema:"Skill slug identifier"`
	RelPath       string `json:"rel_path" jsonschema:"Relative file path inside the skill bundle (e.g. scripts/helper.sh or bin/tool)"`
	Content       string `json:"content,omitempty" jsonschema:"UTF-8 text content (used when content_base64 is omitted)"`
	ContentBase64 string `json:"content_base64,omitempty" jsonschema:"Base64-encoded binary payload for binary/executable assets"`
	Scope         string `json:"scope,omitempty" jsonschema:"Skill scope: personal or external (auto-detected, defaults to personal)"`
	Executable    bool   `json:"executable,omitempty" jsonschema:"Set +x executable mode (auto-enabled for .sh and ELF executables)"`
	IsBinary      bool   `json:"is_binary,omitempty" jsonschema:"Mark file as binary"`
	ContentType   string `json:"content_type,omitempty" jsonschema:"Optional MIME content type"`
	CommitMessage string `json:"commit_message,omitempty" jsonschema:"Git commit message"`
}

type skillDeleteFileInput struct {
	Slug          string `json:"slug" jsonschema:"Skill slug identifier"`
	RelPath       string `json:"rel_path" jsonschema:"Relative file path to remove inside the skill bundle (cannot be SKILL.md; use skill_delete instead)"`
	Scope         string `json:"scope,omitempty" jsonschema:"Skill scope: personal or external (auto-detected if omitted)"`
	CommitMessage string `json:"commit_message,omitempty" jsonschema:"Git commit message"`
}

type skillDeleteInput struct {
	Slug          string `json:"slug" jsonschema:"Skill slug identifier to delete completely (including SKILL.md and all bundle files)"`
	Scope         string `json:"scope,omitempty" jsonschema:"Skill scope: personal or external (auto-detected if omitted)"`
	CommitMessage string `json:"commit_message,omitempty" jsonschema:"Git commit message"`
}

type skillTagInput struct {
	Slug    string `json:"slug" jsonschema:"Skill slug identifier"`
	Version string `json:"version" jsonschema:"Semantic version tag (e.g. v1.0.0)"`
	Scope   string `json:"scope,omitempty" jsonschema:"Skill scope: personal or external (auto-detected if omitted)"`
	Message string `json:"message,omitempty" jsonschema:"Optional Git tag annotation message"`
}

type kbTreeInput struct {
	Path  string `json:"path,omitempty" jsonschema:"Optional path prefix filter (e.g. knowledge/ or skills/)"`
	Depth int    `json:"depth,omitempty" jsonschema:"Optional maximum tree depth (0 for full tree)"`
}

type kbSearchInput struct {
	Query  string `json:"query" jsonschema:"Keyword or phrase to search across knowledge base documents (Chinese and English supported)"`
	TopK   int    `json:"top_k,omitempty" jsonschema:"Maximum number of results to return (default 10)"`
	Domain string `json:"domain,omitempty" jsonschema:"Optional knowledge domain subfolder filter (e.g. guides)"`
}

type kbReadInput struct {
	Path    string `json:"path" jsonschema:"Repository path of the knowledge document (e.g. knowledge/getting-started/welcome.md)"`
	Section string `json:"section,omitempty" jsonschema:"Optional Markdown heading title to read only that section"`
}

type kbUpsertInput struct {
	Path          string `json:"path" jsonschema:"Target knowledge path (must end with .md under knowledge/, e.g. knowledge/notes/my-note.md)"`
	Content       string `json:"content" jsonschema:"Full Markdown content (optionally with YAML frontmatter title/tags/summary/visibility)"`
	Visibility    string `json:"visibility,omitempty" jsonschema:"Optional visibility override: public or private"`
	CommitMessage string `json:"commit_message,omitempty" jsonschema:"Git commit message describing the update"`
}

type kbDeleteInput struct {
	Path          string `json:"path" jsonschema:"Target knowledge document path to delete (must be a .md file under knowledge/, e.g. knowledge/notes/old.md)"`
	CommitMessage string `json:"commit_message,omitempty" jsonschema:"Git commit message describing the deletion"`
}

type kbSetVisibilityInput struct {
	Path       string `json:"path,omitempty" jsonschema:"Repository path of the document or SKILL.md (e.g. knowledge/notes/doc.md)"`
	Slug       string `json:"slug,omitempty" jsonschema:"Skill slug identifier (alternative to path when changing a skill's visibility)"`
	Scope      string `json:"scope,omitempty" jsonschema:"Optional skill scope (personal or external) when targeting by slug"`
	Visibility string `json:"visibility" jsonschema:"Target visibility: public or private"`
}

func registerTools(server *mcp.Server, client kbv1.KnowledgeBaseServiceClientProxy) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "skill_search",
		Description: "Discover available agent skills with compact metadata (name, scope, visibility, delivery mode, version tag, and trigger description). Anonymous callers see public skills only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillSearchInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		publicOnly := !p.CanReadPrivate()
		var items []map[string]any
		if strings.TrimSpace(in.Query) == "" {
			resp, err := client.ListDocuments(ctx, &kbv1.ListDocumentsRequest{
				Kind:       "skill",
				Scope:      in.Scope,
				Tag:        in.Tag,
				PublicOnly: publicOnly,
			})
			if err != nil {
				return errResult(err), nil, nil
			}
			for _, d := range resp.Documents {
				items = append(items, compactSkill(d))
			}
		} else {
			resp, err := client.SearchDocuments(ctx, &kbv1.SearchDocumentsRequest{
				Query:      in.Query,
				Kind:       "skill",
				Scope:      in.Scope,
				Tag:        in.Tag,
				TopK:       15,
				PublicOnly: publicOnly,
			})
			if err != nil {
				return errResult(err), nil, nil
			}
			for _, h := range resp.Hits {
				items = append(items, compactSkill(h.Document))
			}
		}
		return jsonResult(map[string]any{
			"public_only": publicOnly,
			"count":       len(items),
			"skills":      items,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "skill_list_files",
		Description: "List all files (SKILL.md, scripts/, references/, bin/) and metadata inside a skill bundle. Private skills require a Bearer token.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillListFilesInput) (*mcp.CallToolResult, any, error) {
		slug, err := validateSlug(in.Slug)
		if err != nil {
			return errResult(err), nil, nil
		}
		p := authctx.FromContext(ctx)
		publicOnly := !p.CanReadPrivate()
		scope, err := resolveSkillScope(ctx, client, slug, in.Scope, publicOnly)
		if err != nil {
			return permissionFriendlyError(err), nil, nil
		}
		resp, err := client.ListSkillFiles(ctx, &kbv1.ListSkillFilesRequest{
			Slug:       slug,
			Scope:      scope,
			PublicOnly: publicOnly,
		})
		if err != nil {
			return permissionFriendlyError(err), nil, nil
		}
		files := make([]map[string]any, 0, len(resp.Files))
		for _, f := range resp.Files {
			files = append(files, compactSkillFile(f))
		}
		out := map[string]any{
			"slug":  slug,
			"scope": scope,
			"count": len(files),
			"files": files,
		}
		if resp.SkillDoc != nil {
			out["visibility"] = resp.SkillDoc.Visibility
			out["delivery"] = resp.SkillDoc.Delivery
			out["version_tag"] = resp.SkillDoc.VersionTag
			out["lint_warnings"] = resp.SkillDoc.LintWarnings
		}
		return jsonResult(out), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "skill_read",
		Description: "Read the full SKILL.md instruction or a specific text/script/reference/binary file inside a skill by slug. Private skills require a Bearer token.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillReadInput) (*mcp.CallToolResult, any, error) {
		slug, err := validateSlug(in.Slug)
		if err != nil {
			return errResult(err), nil, nil
		}
		p := authctx.FromContext(ctx)
		publicOnly := !p.CanReadPrivate()
		scope, err := resolveSkillScope(ctx, client, slug, in.Scope, publicOnly)
		if err != nil {
			return permissionFriendlyError(err), nil, nil
		}

		if strings.TrimSpace(in.File) == "" || in.File == "SKILL.md" {
			docReq := &kbv1.GetDocumentRequest{
				Slug:       slug,
				PublicOnly: publicOnly,
			}
			if strings.TrimSpace(in.Scope) != "" {
				docReq.Path = fmt.Sprintf("skills/%s/%s/SKILL.md", scope, slug)
				docReq.Slug = ""
			}
			resp, err := client.GetDocument(ctx, docReq)
			if err != nil {
				return permissionFriendlyError(err), nil, nil
			}
			filesResp, _ := client.ListSkillFiles(ctx, &kbv1.ListSkillFilesRequest{
				Slug:       slug,
				Scope:      resp.Document.Scope,
				PublicOnly: publicOnly,
			})
			var fileNames []string
			var fileMetas []map[string]any
			if filesResp != nil {
				for _, f := range filesResp.Files {
					fileNames = append(fileNames, f.RelPath)
					fileMetas = append(fileMetas, compactSkillFile(f))
				}
			}
			return jsonResult(map[string]any{
				"slug":          resp.Document.Slug,
				"scope":         resp.Document.Scope,
				"visibility":    resp.Document.Visibility,
				"delivery":      resp.Document.Delivery,
				"version_tag":   resp.Document.VersionTag,
				"lint_warnings": resp.Document.LintWarnings,
				"files":         fileNames,
				"file_details":  fileMetas,
				"content":       resp.Document.ContentMd,
			}), nil, nil
		}
		resp, err := client.GetSkillFile(ctx, &kbv1.GetSkillFileRequest{
			Slug:       slug,
			Scope:      scope,
			RelPath:    in.File,
			PublicOnly: publicOnly,
		})
		if err != nil {
			return permissionFriendlyError(err), nil, nil
		}
		if resp.File.IsBinary {
			out := map[string]any{
				"slug":         resp.File.SkillSlug,
				"scope":        resp.File.Scope,
				"rel_path":     resp.File.RelPath,
				"is_binary":    true,
				"executable":   resp.File.Executable,
				"size_bytes":   resp.File.SizeBytes,
				"content_type": resp.File.ContentType,
				"storage_mode": resp.File.StorageMode,
				"sha256":       resp.File.Sha256,
			}
			if in.IncludeBase64 && len(resp.File.RawContent) <= maxMCPInlineBinary {
				out["content_base64"] = base64.StdEncoding.EncodeToString(resp.File.RawContent)
			} else {
				out["note"] = "Binary file content omitted in MCP text response; pass include_base64=true (<=2MB) or run kb-sync to download and execute locally."
			}
			return jsonResult(out), nil, nil
		}
		return jsonResult(map[string]any{
			"slug":       resp.File.SkillSlug,
			"scope":      resp.File.Scope,
			"rel_path":   resp.File.RelPath,
			"executable": resp.File.Executable,
			"content":    resp.File.Content,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "skill_upsert",
		Description: "Create or update an agent skill (SKILL.md plus optional scripts/references/binary files) and commit to Git. Requires an authenticated editor/admin Bearer token with read_write scope.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillUpsertInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		if !p.CanWrite() {
			return errResult(fmt.Errorf("permission denied: skill_upsert requires an authenticated editor/admin Bearer token with read_write scope")), nil, nil
		}
		slug, err := validateSlug(in.Slug)
		if err != nil {
			return errResult(err), nil, nil
		}
		scope, err := resolveSkillScope(ctx, client, slug, in.Scope, false)
		if err != nil {
			return errResult(err), nil, nil
		}
		vis, err := normalizeVisibility(in.Visibility, false)
		if err != nil {
			return errResult(err), nil, nil
		}
		actor := mcpActor(ctx, p)
		skillPath := fmt.Sprintf("skills/%s/%s/SKILL.md", scope, slug)
		msg := strings.TrimSpace(in.CommitMessage)
		if msg == "" {
			msg = fmt.Sprintf("feat(skill): upsert %s via %s", slug, actor)
		}
		resp, err := client.UpsertDocument(ctx, &kbv1.UpsertDocumentRequest{
			Path:          skillPath,
			ContentMd:     in.Content,
			Visibility:    vis,
			CommitMessage: msg,
			Actor:         actor,
			OwnerId:       p.UserID,
			OwnerName:     p.Username,
		})
		if err != nil {
			return errResult(err), nil, nil
		}

		commitSHA := resp.CommitSha
		warnings := resp.Document.LintWarnings
		writtenFiles := make([]string, 0, len(in.Files))
		for _, f := range in.Files {
			relTrim := strings.TrimSpace(strings.TrimPrefix(f.RelPath, "/"))
			if relTrim == "SKILL.md" {
				continue
			}
			fileReq, errBuild := buildUpsertSkillFileRequest(
				slug, scope, f.RelPath, f.Content, f.ContentBase64,
				f.Executable, f.IsBinary, f.ContentType, msg, actor,
				p.UserID, p.Username,
			)
			if errBuild != nil {
				return errResult(errBuild), nil, nil
			}
			fResp, errUp := client.UpsertSkillFile(ctx, fileReq)
			if errUp != nil {
				return errResult(fmt.Errorf("SKILL.md saved (%s), but failed on file %s: %w", commitSHA, relTrim, errUp)), nil, nil
			}
			commitSHA = fResp.CommitSha
			if len(fResp.LintWarnings) > 0 {
				warnings = fResp.LintWarnings
			}
			writtenFiles = append(writtenFiles, fResp.File.RelPath)
		}

		return jsonResult(map[string]any{
			"ok":            true,
			"slug":          slug,
			"scope":         scope,
			"path":          resp.Document.Path,
			"visibility":    resp.Document.Visibility,
			"delivery":      resp.Document.Delivery,
			"commit_sha":    commitSHA,
			"lint_warnings": warnings,
			"written_files": writtenFiles,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "skill_upsert_file",
		Description: "Create or update an auxiliary text, script, reference, or binary file (via content or content_base64) inside an existing skill bundle. Requires read_write editor/admin Bearer token.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillUpsertFileInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		if !p.CanWrite() {
			return errResult(fmt.Errorf("permission denied: skill_upsert_file requires an authenticated editor/admin Bearer token with read_write scope")), nil, nil
		}
		slug, err := validateSlug(in.Slug)
		if err != nil {
			return errResult(err), nil, nil
		}
		scope, err := resolveSkillScope(ctx, client, slug, in.Scope, false)
		if err != nil {
			return errResult(err), nil, nil
		}
		actor := mcpActor(ctx, p)
		fileReq, err := buildUpsertSkillFileRequest(
			slug, scope, in.RelPath, in.Content, in.ContentBase64,
			in.Executable, in.IsBinary, in.ContentType, in.CommitMessage, actor,
			p.UserID, p.Username,
		)
		if err != nil {
			return errResult(err), nil, nil
		}
		resp, err := client.UpsertSkillFile(ctx, fileReq)
		if err != nil {
			return errResult(err), nil, nil
		}
		return jsonResult(map[string]any{
			"ok":            true,
			"slug":          resp.File.SkillSlug,
			"scope":         resp.File.Scope,
			"rel_path":      resp.File.RelPath,
			"size_bytes":    resp.File.SizeBytes,
			"sha256":        resp.File.Sha256,
			"executable":    resp.File.Executable,
			"is_binary":     resp.File.IsBinary,
			"storage_mode":  resp.File.StorageMode,
			"lint_warnings": resp.LintWarnings,
			"commit_sha":    resp.CommitSha,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "skill_delete_file",
		Description: "Delete an auxiliary file inside a skill bundle (cannot delete SKILL.md; use skill_delete instead). Requires read_write editor/admin Bearer token.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillDeleteFileInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		if !p.CanWrite() {
			return errResult(fmt.Errorf("permission denied: skill_delete_file requires an authenticated editor/admin Bearer token with read_write scope")), nil, nil
		}
		slug, err := validateSlug(in.Slug)
		if err != nil {
			return errResult(err), nil, nil
		}
		rel := strings.TrimSpace(strings.TrimPrefix(in.RelPath, "/"))
		if rel == "" {
			return errResult(fmt.Errorf("rel_path is required")), nil, nil
		}
		if rel == "SKILL.md" {
			return errResult(fmt.Errorf("cannot delete SKILL.md with skill_delete_file; use skill_delete to remove the entire skill")), nil, nil
		}
		scope, err := resolveSkillScope(ctx, client, slug, in.Scope, false)
		if err != nil {
			return errResult(err), nil, nil
		}
		actor := mcpActor(ctx, p)
		msg := strings.TrimSpace(in.CommitMessage)
		if msg == "" {
			msg = fmt.Sprintf("chore(skill): delete %s/%s via %s", slug, rel, actor)
		}
		resp, err := client.DeleteSkillFile(ctx, &kbv1.DeleteSkillFileRequest{
			Slug:          slug,
			Scope:         scope,
			RelPath:       rel,
			CommitMessage: msg,
			Actor:         actor,
		})
		if err != nil {
			return errResult(err), nil, nil
		}
		return jsonResult(map[string]any{
			"ok":         true,
			"deleted":    resp.Deleted,
			"slug":       slug,
			"scope":      scope,
			"rel_path":   rel,
			"commit_sha": resp.CommitSha,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "skill_delete",
		Description: "Delete an entire skill bundle (SKILL.md and all accompanying files) from Git and index. Requires read_write editor/admin Bearer token.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillDeleteInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		if !p.CanWrite() {
			return errResult(fmt.Errorf("permission denied: skill_delete requires an authenticated editor/admin Bearer token with read_write scope")), nil, nil
		}
		slug, err := validateSlug(in.Slug)
		if err != nil {
			return errResult(err), nil, nil
		}
		scope, err := resolveSkillScope(ctx, client, slug, in.Scope, false)
		if err != nil {
			return errResult(err), nil, nil
		}
		actor := mcpActor(ctx, p)
		skillPath := fmt.Sprintf("skills/%s/%s/SKILL.md", scope, slug)
		msg := strings.TrimSpace(in.CommitMessage)
		if msg == "" {
			msg = fmt.Sprintf("chore(skill): delete %s via %s", slug, actor)
		}
		resp, err := client.DeleteDocument(ctx, &kbv1.DeleteDocumentRequest{
			Path:          skillPath,
			CommitMessage: msg,
			Actor:         actor,
		})
		if err != nil {
			return errResult(err), nil, nil
		}
		return jsonResult(map[string]any{
			"ok":         true,
			"deleted":    resp.Deleted,
			"slug":       slug,
			"scope":      scope,
			"path":       skillPath,
			"commit_sha": resp.CommitSha,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "skill_tag",
		Description: "Create a Git release version tag (e.g. v1.0.0) on a skill. Requires read_write editor/admin Bearer token.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillTagInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		if !p.CanWrite() {
			return errResult(fmt.Errorf("permission denied: skill_tag requires an authenticated editor/admin Bearer token with read_write scope")), nil, nil
		}
		slug, err := validateSlug(in.Slug)
		if err != nil {
			return errResult(err), nil, nil
		}
		version := strings.TrimSpace(in.Version)
		if version == "" {
			return errResult(fmt.Errorf("version is required (e.g. v1.0.0)")), nil, nil
		}
		scope, err := resolveSkillScope(ctx, client, slug, in.Scope, false)
		if err != nil {
			return errResult(err), nil, nil
		}
		actor := mcpActor(ctx, p)
		msg := strings.TrimSpace(in.Message)
		if msg == "" {
			msg = fmt.Sprintf("release %s %s via %s", slug, version, actor)
		}
		resp, err := client.CreateSkillTag(ctx, &kbv1.CreateSkillTagRequest{
			Slug:    slug,
			Scope:   scope,
			Version: version,
			Message: msg,
			Actor:   actor,
		})
		if err != nil {
			return errResult(err), nil, nil
		}
		return jsonResult(map[string]any{
			"ok":         true,
			"slug":       slug,
			"scope":      scope,
			"tag_name":   resp.TagName,
			"commit_sha": resp.CommitSha,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "kb_tree",
		Description: "List the hierarchical directory tree and one-line summaries of knowledge base documents and skills. Anonymous callers see public items only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in kbTreeInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		resp, err := client.GetTree(ctx, &kbv1.GetTreeRequest{
			Path:       in.Path,
			Depth:      int32(in.Depth),
			PublicOnly: !p.CanReadPrivate(),
		})
		if err != nil {
			return errResult(err), nil, nil
		}
		return jsonResult(resp), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "kb_search",
		Description: "Search knowledge base documents using MySQL ngram full-text and fallback matching. Anonymous callers search public documents only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in kbSearchInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		topK := in.TopK
		if topK <= 0 {
			topK = 10
		}
		resp, err := client.SearchDocuments(ctx, &kbv1.SearchDocumentsRequest{
			Query:      in.Query,
			Kind:       "kb",
			Domain:     in.Domain,
			TopK:       int32(topK),
			PublicOnly: !p.CanReadPrivate(),
		})
		if err != nil {
			return errResult(err), nil, nil
		}
		var hits []map[string]any
		for _, h := range resp.Hits {
			hits = append(hits, map[string]any{
				"path":       h.Document.Path,
				"title":      h.Document.Title,
				"visibility": h.Document.Visibility,
				"tags":       h.Document.Tags,
				"summary":    h.Document.Summary,
				"score":      h.Score,
				"snippet":    h.Snippet,
				"updated_at": h.Document.UpdatedAt,
			})
		}
		return jsonResult(map[string]any{
			"mode":        resp.Mode,
			"public_only": !p.CanReadPrivate(),
			"count":       len(hits),
			"hits":        hits,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "kb_read",
		Description: "Read the full Markdown content (or a specific heading section) of a knowledge base document by path. Private docs require a Bearer token.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in kbReadInput) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(in.Path) == "" {
			return errResult(fmt.Errorf("path is required")), nil, nil
		}
		p := authctx.FromContext(ctx)
		resp, err := client.GetDocument(ctx, &kbv1.GetDocumentRequest{
			Path:       in.Path,
			Section:    in.Section,
			PublicOnly: !p.CanReadPrivate(),
		})
		if err != nil {
			return permissionFriendlyError(err), nil, nil
		}
		return jsonResult(map[string]any{
			"path":       resp.Document.Path,
			"title":      resp.Document.Title,
			"visibility": resp.Document.Visibility,
			"tags":       resp.Document.Tags,
			"git_sha":    resp.Document.GitSha,
			"updated_at": resp.Document.UpdatedAt,
			"content":    resp.Document.ContentMd,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "kb_upsert",
		Description: "Create or update a knowledge base Markdown document under knowledge/<domain>/<name>.md. Requires an authenticated editor/admin Bearer token with read_write scope.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in kbUpsertInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		if !p.CanWrite() {
			return errResult(fmt.Errorf("permission denied: kb_upsert requires an authenticated editor/admin Bearer token with read_write scope")), nil, nil
		}
		vis, err := normalizeVisibility(in.Visibility, false)
		if err != nil {
			return errResult(err), nil, nil
		}
		path := strings.TrimSpace(strings.TrimPrefix(in.Path, "/"))
		if path == "" {
			return errResult(fmt.Errorf("path is required")), nil, nil
		}
		if strings.HasPrefix(path, "skills/") {
			return errResult(fmt.Errorf("skills paths must be updated via skill_upsert instead of kb_upsert")), nil, nil
		}
		if !strings.HasPrefix(path, "knowledge/") {
			path = "knowledge/" + path
		}
		if !strings.HasSuffix(path, ".md") {
			path += ".md"
		}
		actor := mcpActor(ctx, p)
		msg := strings.TrimSpace(in.CommitMessage)
		if msg == "" {
			msg = "docs: upsert " + path + " via " + actor
		}
		resp, err := client.UpsertDocument(ctx, &kbv1.UpsertDocumentRequest{
			Path:          path,
			ContentMd:     in.Content,
			Visibility:    vis,
			CommitMessage: msg,
			Actor:         actor,
			OwnerId:       p.UserID,
			OwnerName:     p.Username,
		})
		if err != nil {
			return errResult(err), nil, nil
		}
		return jsonResult(map[string]any{
			"ok":         true,
			"path":       resp.Document.Path,
			"title":      resp.Document.Title,
			"visibility": resp.Document.Visibility,
			"commit_sha": resp.CommitSha,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "kb_delete",
		Description: "Delete a knowledge base Markdown document under knowledge/<domain>/<name>.md. Requires an authenticated editor/admin Bearer token with read_write scope.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in kbDeleteInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		if !p.CanWrite() {
			return errResult(fmt.Errorf("permission denied: kb_delete requires an authenticated editor/admin Bearer token with read_write scope")), nil, nil
		}
		path := strings.TrimSpace(strings.TrimPrefix(in.Path, "/"))
		if path == "" {
			return errResult(fmt.Errorf("path is required")), nil, nil
		}
		if strings.HasPrefix(path, "skills/") {
			return errResult(fmt.Errorf("use skill_delete to delete skills")), nil, nil
		}
		if !strings.HasPrefix(path, "knowledge/") {
			path = "knowledge/" + path
		}
		if !strings.HasSuffix(path, ".md") || path == "knowledge/.md" || strings.HasSuffix(path, "/.md") {
			return errResult(fmt.Errorf("path must point to a .md document under knowledge/ (e.g. knowledge/notes/doc.md)")), nil, nil
		}
		actor := mcpActor(ctx, p)
		msg := strings.TrimSpace(in.CommitMessage)
		if msg == "" {
			msg = "docs: delete " + path + " via " + actor
		}
		resp, err := client.DeleteDocument(ctx, &kbv1.DeleteDocumentRequest{
			Path:          path,
			CommitMessage: msg,
			Actor:         actor,
		})
		if err != nil {
			return errResult(err), nil, nil
		}
		return jsonResult(map[string]any{
			"ok":         true,
			"deleted":    resp.Deleted,
			"path":       path,
			"commit_sha": resp.CommitSha,
		}), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "kb_set_visibility",
		Description: "Change visibility (public or private) of a knowledge document (by path) or skill (by slug or path). Requires read_write editor/admin Bearer token.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in kbSetVisibilityInput) (*mcp.CallToolResult, any, error) {
		p := authctx.FromContext(ctx)
		if !p.CanWrite() {
			return errResult(fmt.Errorf("permission denied: kb_set_visibility requires an authenticated editor/admin Bearer token with read_write scope")), nil, nil
		}
		vis, err := normalizeVisibility(in.Visibility, true)
		if err != nil {
			return errResult(err), nil, nil
		}
		targetPath := strings.TrimSpace(strings.TrimPrefix(in.Path, "/"))
		if targetPath == "" {
			if strings.TrimSpace(in.Slug) == "" {
				return errResult(fmt.Errorf("either path or slug is required")), nil, nil
			}
			slug, errSlug := validateSlug(in.Slug)
			if errSlug != nil {
				return errResult(errSlug), nil, nil
			}
			scope, errScope := resolveSkillScope(ctx, client, slug, in.Scope, false)
			if errScope != nil {
				return errResult(errScope), nil, nil
			}
			targetPath = fmt.Sprintf("skills/%s/%s/SKILL.md", scope, slug)
		}
		actor := mcpActor(ctx, p)
		resp, err := client.SetDocumentVisibility(ctx, &kbv1.SetDocumentVisibilityRequest{
			Path:        targetPath,
			Visibility:  vis,
			Actor:       actor,
			ActorUserId: p.UserID,
			ActorRole:   p.Role,
		})
		if err != nil {
			return errResult(err), nil, nil
		}
		return jsonResult(map[string]any{
			"ok":         true,
			"path":       resp.Document.Path,
			"kind":       resp.Document.Kind,
			"slug":       resp.Document.Slug,
			"visibility": resp.Document.Visibility,
			"commit_sha": resp.CommitSha,
		}), nil, nil
	})
}

func compactSkill(d *kbv1.Document) map[string]any {
	return map[string]any{
		"slug":        d.Slug,
		"scope":       d.Scope,
		"visibility":  d.Visibility,
		"delivery":    d.Delivery,
		"version_tag": d.VersionTag,
		"tags":        d.Tags,
		"description": d.Description,
		"path":        d.Path,
	}
}

func permissionFriendlyError(err error) *mcp.CallToolResult {
	msg := err.Error()
	if strings.Contains(msg, "403") || strings.Contains(strings.ToLower(msg), "forbidden") {
		return errResult(fmt.Errorf("permission denied: this resource is private. Please configure Authorization: Bearer <kb_pat_...> to access private team resources"))
	}
	return errResult(err)
}

func jsonResult(v any) *mcp.CallToolResult {
	b, _ := json.MarshalIndent(v, "", "  ")
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(b)},
		},
	}
}

func errResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			&mcp.TextContent{Text: err.Error()},
		},
	}
}
