package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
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
	upsertedPath     string
	upsertedVis      string
	deletedPath      string
	lastPublicOnly   bool
	lastSkillFileReq *kbv1.UpsertSkillFileRequest
	lastDeletedFile  *kbv1.DeleteSkillFileRequest
	lastTagReq       *kbv1.CreateSkillTagRequest
	lastVisReq       *kbv1.SetDocumentVisibilityRequest
	skillFiles       []*kbv1.SkillFile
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
	scope := "personal"
	if strings.Contains(req.Path, "/external/") {
		scope = "external"
	}
	return &kbv1.GetDocumentResponse{
		Document: &kbv1.Document{
			Path:       req.Path,
			Slug:       req.Slug,
			Scope:      scope,
			Delivery:   "local",
			Visibility: "public",
			VersionTag: "v1.0.0",
			Title:      "Sample",
			ContentMd:  "# Hello MCP",
		},
	}, nil
}

func (m *mockClient) ListSkillFiles(_ context.Context, req *kbv1.ListSkillFilesRequest, _ ...client.Option) (*kbv1.ListSkillFilesResponse, error) {
	m.lastPublicOnly = req.PublicOnly
	files := m.skillFiles
	if len(files) == 0 {
		files = []*kbv1.SkillFile{
			{SkillSlug: req.Slug, Scope: "personal", RelPath: "SKILL.md", FileType: "markdown", SizeBytes: 120, StorageMode: "git"},
		}
	}
	return &kbv1.ListSkillFilesResponse{
		Files: files,
		SkillDoc: &kbv1.Document{
			Slug:       req.Slug,
			Scope:      "personal",
			Visibility: "private",
			Delivery:   "local",
			VersionTag: "v1.0.0",
		},
	}, nil
}

func (m *mockClient) GetSkillFile(_ context.Context, req *kbv1.GetSkillFileRequest, _ ...client.Option) (*kbv1.GetSkillFileResponse, error) {
	m.lastPublicOnly = req.PublicOnly
	if strings.HasPrefix(req.RelPath, "bin/") {
		raw := []byte{0x7f, 'E', 'L', 'F', 1, 2, 3}
		return &kbv1.GetSkillFileResponse{
			File: &kbv1.SkillFile{
				SkillSlug:   req.Slug,
				Scope:       req.Scope,
				RelPath:     req.RelPath,
				FileType:    "binary",
				IsBinary:    true,
				Executable:  true,
				SizeBytes:   int64(len(raw)),
				ContentType: "application/octet-stream",
				StorageMode: "git",
				Sha256:      "abcd",
				RawContent:  raw,
			},
		}, nil
	}
	return &kbv1.GetSkillFileResponse{
		File: &kbv1.SkillFile{
			SkillSlug:  req.Slug,
			Scope:      req.Scope,
			RelPath:    req.RelPath,
			Executable: true,
			Content:    "#!/usr/bin/env bash\necho ok\n",
		},
	}, nil
}

func (m *mockClient) UpsertDocument(_ context.Context, req *kbv1.UpsertDocumentRequest, _ ...client.Option) (*kbv1.UpsertDocumentResponse, error) {
	m.upsertedPath = req.Path
	m.upsertedVis = req.Visibility
	vis := req.Visibility
	if vis == "" {
		vis = "private"
	}
	kind := "kb"
	slug := ""
	delivery := ""
	if strings.HasPrefix(req.Path, "skills/") {
		kind = "skill"
		delivery = "local"
		parts := strings.Split(req.Path, "/")
		if len(parts) >= 3 {
			slug = parts[2]
		}
	}
	return &kbv1.UpsertDocumentResponse{
		CommitSha: "deadbeef1234",
		Document: &kbv1.Document{
			Path:       req.Path,
			Kind:       kind,
			Slug:       slug,
			Delivery:   delivery,
			Title:      "Upserted",
			Visibility: vis,
		},
	}, nil
}

func (m *mockClient) DeleteDocument(_ context.Context, req *kbv1.DeleteDocumentRequest, _ ...client.Option) (*kbv1.DeleteDocumentResponse, error) {
	m.deletedPath = req.Path
	return &kbv1.DeleteDocumentResponse{
		Deleted:   true,
		CommitSha: "del123456789",
	}, nil
}

func (m *mockClient) SetDocumentVisibility(_ context.Context, req *kbv1.SetDocumentVisibilityRequest, _ ...client.Option) (*kbv1.SetDocumentVisibilityResponse, error) {
	m.lastVisReq = req
	return &kbv1.SetDocumentVisibilityResponse{
		CommitSha: "vis123456789",
		Document: &kbv1.Document{
			Path:       req.Path,
			Visibility: req.Visibility,
			Kind:       "skill",
			Slug:       "agent-skill",
		},
	}, nil
}

func (m *mockClient) UpsertSkillFile(_ context.Context, req *kbv1.UpsertSkillFileRequest, _ ...client.Option) (*kbv1.UpsertSkillFileResponse, error) {
	m.lastSkillFileReq = req
	sz := int64(len(req.Content))
	if len(req.RawContent) > 0 {
		sz = int64(len(req.RawContent))
	}
	return &kbv1.UpsertSkillFileResponse{
		CommitSha: "file12345678",
		File: &kbv1.SkillFile{
			SkillSlug:   req.Slug,
			Scope:       req.Scope,
			RelPath:     req.RelPath,
			SizeBytes:   sz,
			Sha256:      "fsha",
			Executable:  req.Executable,
			IsBinary:    req.IsBinary,
			StorageMode: "git",
		},
	}, nil
}

func (m *mockClient) DeleteSkillFile(_ context.Context, req *kbv1.DeleteSkillFileRequest, _ ...client.Option) (*kbv1.DeleteSkillFileResponse, error) {
	m.lastDeletedFile = req
	return &kbv1.DeleteSkillFileResponse{
		Deleted:   true,
		CommitSha: "delfile12345",
	}, nil
}

func (m *mockClient) CreateSkillTag(_ context.Context, req *kbv1.CreateSkillTagRequest, _ ...client.Option) (*kbv1.CreateSkillTagResponse, error) {
	m.lastTagReq = req
	return &kbv1.CreateSkillTagResponse{
		TagName:   "skill/" + req.Slug + "/" + req.Version,
		CommitSha: "tag123456789",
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

func callMCPTool(t *testing.T, h http.Handler, p authctx.Principal, id int, name string, args map[string]any) map[string]any {
	t.Helper()
	return postMCP(t, h, p, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	})
}

func TestStreamableHTTPMCPWithRBAC(t *testing.T) {
	mc := &mockClient{}
	h := NewHandler(mc)
	anon := authctx.Principal{Via: "anonymous"}
	viewer := authctx.Principal{Authenticated: true, UserID: 3, Username: "bob", Role: "viewer", TokenScopes: "read", Via: "token"}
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

	// 2. tools/list -> 14 tools expected
	listResp := postMCP(t, h, anon, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	resMap := listResp["result"].(map[string]any)
	tools := resMap["tools"].([]any)
	if len(tools) != 14 {
		t.Fatalf("expected 14 MCP tools, got %d", len(tools))
	}
	toolNames := make(map[string]bool)
	for _, rawTool := range tools {
		tm := rawTool.(map[string]any)
		toolNames[tm["name"].(string)] = true
	}
	expectedNames := []string{
		"skill_search", "skill_list_files", "skill_read", "skill_upsert",
		"skill_upsert_file", "skill_delete_file", "skill_delete", "skill_tag",
		"kb_tree", "kb_search", "kb_read", "kb_upsert", "kb_delete", "kb_set_visibility",
	}
	for _, name := range expectedNames {
		if !toolNames[name] {
			t.Fatalf("missing expected MCP tool %q", name)
		}
	}

	// 3. Anonymous kb_tree forces publicOnly=true
	callMCPTool(t, h, anon, 3, "kb_tree", map[string]any{})
	if !mc.lastPublicOnly {
		t.Fatalf("expected anonymous kb_tree to set PublicOnly=true")
	}

	// 4. Write tools denied for anonymous AND viewer
	writeCalls := []struct {
		name string
		args map[string]any
	}{
		{"kb_upsert", map[string]any{"path": "notes/mcp-check", "content": "# Deny"}},
		{"kb_delete", map[string]any{"path": "knowledge/notes/mcp-check.md"}},
		{"kb_set_visibility", map[string]any{"path": "knowledge/notes/mcp-check.md", "visibility": "public"}},
		{"skill_upsert", map[string]any{"slug": "demo-skill", "content": "# Deny"}},
		{"skill_upsert_file", map[string]any{"slug": "demo-skill", "rel_path": "scripts/run.sh", "content": "echo hi"}},
		{"skill_delete_file", map[string]any{"slug": "demo-skill", "rel_path": "scripts/run.sh"}},
		{"skill_delete", map[string]any{"slug": "demo-skill"}},
		{"skill_tag", map[string]any{"slug": "demo-skill", "version": "v1.0.0"}},
	}
	for i, tc := range writeCalls {
		for _, caller := range []authctx.Principal{anon, viewer} {
			resp := callMCPTool(t, h, caller, 100+i, tc.name, tc.args)
			if !strings.Contains(mustJSON(resp), "permission denied") {
				t.Fatalf("expected permission denied for %s (%s): %v", tc.name, caller.Via, resp)
			}
		}
	}

	// 5. Editor kb_upsert with visibility succeeds
	callResp := callMCPTool(t, h, editor, 200, "kb_upsert", map[string]any{
		"path":       "notes/mcp-check",
		"content":    "# MCP Check\n\nOK",
		"visibility": "public",
	})
	if mc.upsertedPath != "knowledge/notes/mcp-check.md" || mc.upsertedVis != "public" {
		t.Fatalf("unexpected kb_upsert path=%q vis=%q", mc.upsertedPath, mc.upsertedVis)
	}
	if !strings.Contains(mustJSON(callResp), "deadbeef1234") {
		t.Fatalf("expected commit sha in response: %v", callResp)
	}

	// 6. Editor skill_upsert with batch files succeeds
	skillUpsertResp := callMCPTool(t, h, editor, 201, "skill_upsert", map[string]any{
		"slug":       "agent-skill",
		"visibility": "public",
		"content":    "---\nname: agent-skill\ndescription: Managed by agent\n---\n\n# Agent Skill\n",
		"files": []map[string]any{
			{"rel_path": "scripts/run.sh", "content": "#!/bin/sh\necho hi\n", "executable": true},
		},
	})
	if mc.upsertedPath != "skills/personal/agent-skill/SKILL.md" {
		t.Fatalf("expected skill path, got %q", mc.upsertedPath)
	}
	if mc.lastSkillFileReq == nil || mc.lastSkillFileReq.RelPath != "scripts/run.sh" || !mc.lastSkillFileReq.Executable {
		t.Fatalf("expected batch file upsert for scripts/run.sh, got %+v", mc.lastSkillFileReq)
	}
	if !strings.Contains(mustJSON(skillUpsertResp), "written_files") {
		t.Fatalf("expected written_files in skill_upsert response: %v", skillUpsertResp)
	}

	// 7. Editor skill_upsert_file with base64 binary succeeds
	b64Payload := base64.StdEncoding.EncodeToString([]byte{0x7f, 'E', 'L', 'F', 1, 2, 3})
	binResp := callMCPTool(t, h, editor, 202, "skill_upsert_file", map[string]any{
		"slug":           "agent-skill",
		"rel_path":       "bin/helper",
		"content_base64": b64Payload,
		"executable":     true,
	})
	if mc.lastSkillFileReq == nil || !mc.lastSkillFileReq.IsBinary || len(mc.lastSkillFileReq.RawContent) != 7 {
		t.Fatalf("expected decoded binary upsert, got %+v", mc.lastSkillFileReq)
	}
	if !strings.Contains(mustJSON(binResp), `\"is_binary\": true`) {
		t.Fatalf("expected is_binary true in skill_upsert_file response: %v", binResp)
	}

	// 8. skill_list_files & skill_read (text + include_base64)
	listFilesResp := callMCPTool(t, h, editor, 203, "skill_list_files", map[string]any{"slug": "agent-skill"})
	if !strings.Contains(mustJSON(listFilesResp), "SKILL.md") {
		t.Fatalf("expected SKILL.md in skill_list_files response: %v", listFilesResp)
	}
	readBinResp := callMCPTool(t, h, editor, 204, "skill_read", map[string]any{
		"slug":           "agent-skill",
		"file":           "bin/helper",
		"include_base64": true,
	})
	if !strings.Contains(mustJSON(readBinResp), b64Payload) {
		t.Fatalf("expected base64 binary in skill_read response: %v", readBinResp)
	}

	// 9. skill_tag, kb_set_visibility (slug & path), skill_delete_file, skill_delete, kb_delete
	tagResp := callMCPTool(t, h, editor, 205, "skill_tag", map[string]any{
		"slug":    "agent-skill",
		"version": "v1.2.0",
	})
	if mc.lastTagReq == nil || mc.lastTagReq.Version != "v1.2.0" || !strings.Contains(mustJSON(tagResp), "skill/agent-skill/v1.2.0") {
		t.Fatalf("unexpected skill_tag result: req=%+v resp=%v", mc.lastTagReq, tagResp)
	}

	visSlugResp := callMCPTool(t, h, editor, 206, "kb_set_visibility", map[string]any{
		"slug":       "agent-skill",
		"visibility": "private",
	})
	if mc.lastVisReq == nil || mc.lastVisReq.Path != "skills/personal/agent-skill/SKILL.md" || !strings.Contains(mustJSON(visSlugResp), "private") {
		t.Fatalf("unexpected kb_set_visibility by slug: req=%+v resp=%v", mc.lastVisReq, visSlugResp)
	}

	delFileResp := callMCPTool(t, h, editor, 207, "skill_delete_file", map[string]any{
		"slug":     "agent-skill",
		"rel_path": "bin/helper",
	})
	if mc.lastDeletedFile == nil || mc.lastDeletedFile.RelPath != "bin/helper" || !strings.Contains(mustJSON(delFileResp), "delfile12345") {
		t.Fatalf("unexpected skill_delete_file: req=%+v resp=%v", mc.lastDeletedFile, delFileResp)
	}

	delSkillResp := callMCPTool(t, h, editor, 208, "skill_delete", map[string]any{
		"slug": "agent-skill",
	})
	if mc.deletedPath != "skills/personal/agent-skill/SKILL.md" || !strings.Contains(mustJSON(delSkillResp), "del123456789") {
		t.Fatalf("unexpected skill_delete: path=%q resp=%v", mc.deletedPath, delSkillResp)
	}

	// kb_delete rejects folders/non-.md and accepts valid .md
	badKBDel := callMCPTool(t, h, editor, 209, "kb_delete", map[string]any{"path": "knowledge/notes"})
	if !strings.Contains(mustJSON(badKBDel), "must point to a .md") {
		t.Fatalf("expected folder kb_delete rejection, got: %v", badKBDel)
	}
	goodKBDel := callMCPTool(t, h, editor, 210, "kb_delete", map[string]any{"path": "notes/mcp-check.md"})
	if mc.deletedPath != "knowledge/notes/mcp-check.md" || !strings.Contains(mustJSON(goodKBDel), "del123456789") {
		t.Fatalf("unexpected kb_delete result: path=%q resp=%v", mc.deletedPath, goodKBDel)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
