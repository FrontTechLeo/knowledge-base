package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"trpc.group/trpc-go/trpc-go/client"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/services/kb-gateway/internal/authctx"
)

type mockClient struct {
	kbv1.KnowledgeBaseServiceClientProxy
	upsertedPath   string
	lastPublicOnly bool
}

func (m *mockClient) GetTree(_ context.Context, req *kbv1.GetTreeRequest, _ ...client.Option) (*kbv1.GetTreeResponse, error) {
	m.lastPublicOnly = req.PublicOnly
	return &kbv1.GetTreeResponse{
		TotalDocs:   1,
		TotalSkills: 1,
		Nodes: []*kbv1.TreeNode{
			{Name: "knowledge", Path: "knowledge", NodeType: "dir"},
		},
	}, nil
}

func (m *mockClient) SearchDocuments(_ context.Context, req *kbv1.SearchDocumentsRequest, _ ...client.Option) (*kbv1.SearchDocumentsResponse, error) {
	m.lastPublicOnly = req.PublicOnly
	return &kbv1.SearchDocumentsResponse{
		Mode: "ngram",
		Hits: []*kbv1.SearchHit{
			{
				Score:   1.5,
				Snippet: "matched " + req.Query,
				Document: &kbv1.Document{
					Path:        "knowledge/guides/test.md",
					Title:       "Test Doc",
					Slug:        "kb-quickstart",
					Scope:       "personal",
					Delivery:    "local",
					Visibility:  "public",
					Description: "Quickstart skill",
				},
			},
		},
	}, nil
}

func (m *mockClient) GetDocument(_ context.Context, req *kbv1.GetDocumentRequest, _ ...client.Option) (*kbv1.GetDocumentResponse, error) {
	m.lastPublicOnly = req.PublicOnly
	return &kbv1.GetDocumentResponse{
		Document: &kbv1.Document{
			Path:       req.Path,
			Slug:       req.Slug,
			Scope:      "personal",
			Delivery:   "local",
			Visibility: "public",
			Title:      "Sample",
			ContentMd:  "# Hello MCP",
		},
	}, nil
}

func (m *mockClient) ListSkillFiles(_ context.Context, _ *kbv1.ListSkillFilesRequest, _ ...client.Option) (*kbv1.ListSkillFilesResponse, error) {
	return &kbv1.ListSkillFilesResponse{
		Files: []*kbv1.SkillFile{{RelPath: "SKILL.md"}},
	}, nil
}

func (m *mockClient) UpsertDocument(_ context.Context, req *kbv1.UpsertDocumentRequest, _ ...client.Option) (*kbv1.UpsertDocumentResponse, error) {
	m.upsertedPath = req.Path
	return &kbv1.UpsertDocumentResponse{
		CommitSha: "deadbeef1234",
		Document: &kbv1.Document{
			Path:       req.Path,
			Title:      "Upserted",
			Visibility: "private",
		},
	}, nil
}

func postMCP(t *testing.T, h http.Handler, p authctx.Principal, body map[string]any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", "codex-cli/0.149.1")
	req = req.WithContext(authctx.WithPrincipal(req.Context(), p))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("MCP HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode MCP response failed (%v): %s", err, rec.Body.String())
	}
	return out
}

func TestStreamableHTTPMCPWithRBAC(t *testing.T) {
	mc := &mockClient{}
	h := NewHandler(mc)
	anon := authctx.Principal{Via: "anonymous"}
	editor := authctx.Principal{Authenticated: true, UserID: 2, Username: "alice", Role: "editor", TokenScopes: "read_write", Via: "token"}

	// 1. initialize
	initResp := postMCP(t, h, anon, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "test-client", "version": "1.0"},
		},
	})
	if initResp["error"] != nil {
		t.Fatalf("initialize error: %v", initResp["error"])
	}

	// 2. tools/list
	listResp := postMCP(t, h, anon, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	resMap := listResp["result"].(map[string]any)
	tools := resMap["tools"].([]any)
	if len(tools) != 6 {
		t.Fatalf("expected 6 MCP tools, got %d", len(tools))
	}

	// 3. Anonymous kb_tree forces publicOnly=true
	postMCP(t, h, anon, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  map[string]any{"name": "kb_tree", "arguments": map[string]any{}},
	})
	if !mc.lastPublicOnly {
		t.Fatalf("expected anonymous kb_tree to set PublicOnly=true")
	}

	// 4. Anonymous kb_upsert is denied
	anonUpsert := postMCP(t, h, anon, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "kb_upsert",
			"arguments": map[string]any{"path": "notes/mcp-check", "content": "# Deny"},
		},
	})
	if !strings.Contains(mustJSON(anonUpsert), "permission denied") {
		t.Fatalf("expected permission denied for anonymous kb_upsert: %v", anonUpsert)
	}

	// 5. Editor token kb_upsert succeeds
	callResp := postMCP(t, h, editor, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "kb_upsert",
			"arguments": map[string]any{
				"path":    "notes/mcp-check",
				"content": "# MCP Check\n\nOK",
			},
		},
	})
	if mc.upsertedPath != "knowledge/notes/mcp-check.md" {
		t.Fatalf("expected normalized path knowledge/notes/mcp-check.md, got %q", mc.upsertedPath)
	}
	if !strings.Contains(mustJSON(callResp), "deadbeef1234") {
		t.Fatalf("expected commit sha in response: %v", callResp)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
