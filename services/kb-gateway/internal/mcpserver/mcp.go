package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/services/kb-gateway/internal/authctx"
)

type ctxKey string

const agentClientKey ctxKey = "mcp_agent_client"

// NewHandler creates a Streamable HTTP MCP handler backed by kb-service and authctx.Principal.
func NewHandler(client kbv1.KnowledgeBaseServiceClientProxy) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "knowledge-base-mcp",
		Version: "0.2.0",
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

type skillSearchInput struct {
	Query string `json:"query" jsonschema:"Search query across skill names, descriptions, and instructions (optional)"`
	Tag   string `json:"tag,omitempty" jsonschema:"Filter by skill tag (optional)"`
	Scope string `json:"scope,omitempty" jsonschema:"Filter by scope: personal or external (optional)"`
}

type skillReadInput struct {
	Slug string `json:"slug" jsonschema:"Skill slug identifier (e.g. kb-quickstart)"`
	File string `json:"file,omitempty" jsonschema:"Relative file inside the skill bundle, defaults to SKILL.md (e.g. scripts/hello.sh or references/usage.md)"`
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
	CommitMessage string `json:"commit_message,omitempty" jsonschema:"Git commit message describing the update"`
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
		Name:        "skill_read",
		Description: "Read the full SKILL.md instruction or a specific text/script/reference file for a skill by slug. Private skills require a Bearer token.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in skillReadInput) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(in.Slug) == "" {
			return errResult(fmt.Errorf("slug is required")), nil, nil
		}
		p := authctx.FromContext(ctx)
		publicOnly := !p.CanReadPrivate()

		if strings.TrimSpace(in.File) == "" || in.File == "SKILL.md" {
			resp, err := client.GetDocument(ctx, &kbv1.GetDocumentRequest{
				Slug:       in.Slug,
				PublicOnly: publicOnly,
			})
			if err != nil {
				return permissionFriendlyError(err), nil, nil
			}
			filesResp, _ := client.ListSkillFiles(ctx, &kbv1.ListSkillFilesRequest{
				Slug:       in.Slug,
				Scope:      resp.Document.Scope,
				PublicOnly: publicOnly,
			})
			var fileNames []string
			if filesResp != nil {
				for _, f := range filesResp.Files {
					fileNames = append(fileNames, f.RelPath)
				}
			}
			return jsonResult(map[string]any{
				"slug":        resp.Document.Slug,
				"scope":       resp.Document.Scope,
				"visibility":  resp.Document.Visibility,
				"delivery":    resp.Document.Delivery,
				"version_tag": resp.Document.VersionTag,
				"files":       fileNames,
				"content":     resp.Document.ContentMd,
			}), nil, nil
		}
		resp, err := client.GetSkillFile(ctx, &kbv1.GetSkillFileRequest{
			Slug:       in.Slug,
			RelPath:    in.File,
			PublicOnly: publicOnly,
		})
		if err != nil {
			return permissionFriendlyError(err), nil, nil
		}
		if resp.File.IsBinary {
			return jsonResult(map[string]any{
				"slug":         resp.File.SkillSlug,
				"rel_path":     resp.File.RelPath,
				"is_binary":    true,
				"executable":   resp.File.Executable,
				"size_bytes":   resp.File.SizeBytes,
				"content_type": resp.File.ContentType,
				"sha256":       resp.File.Sha256,
				"note":         "Binary file content omitted in MCP text response; run kb-sync to download and execute locally.",
			}), nil, nil
		}
		return jsonResult(map[string]any{
			"slug":       resp.File.SkillSlug,
			"rel_path":   resp.File.RelPath,
			"executable": resp.File.Executable,
			"content":    resp.File.Content,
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
		path := strings.TrimSpace(strings.TrimPrefix(in.Path, "/"))
		if !strings.HasPrefix(path, "knowledge/") {
			path = "knowledge/" + path
		}
		if !strings.HasSuffix(path, ".md") {
			path += ".md"
		}
		clientName, _ := ctx.Value(agentClientKey).(string)
		if clientName == "" {
			clientName = "mcp"
		}
		actor := fmt.Sprintf("mcp:%s(%s)", p.Username, clientName)
		msg := strings.TrimSpace(in.CommitMessage)
		if msg == "" {
			msg = "docs: upsert " + path + " via " + actor
		}
		resp, err := client.UpsertDocument(ctx, &kbv1.UpsertDocumentRequest{
			Path:          path,
			ContentMd:     in.Content,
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
