package httpapi

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"trpc.group/trpc-go/trpc-go/client"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/pkg/config"
)

type mockKBClient struct {
	kbv1.KnowledgeBaseServiceClientProxy
	lastPublicOnly bool
}

func (m *mockKBClient) Health(_ context.Context, _ *kbv1.HealthRequest, _ ...client.Option) (*kbv1.HealthResponse, error) {
	return &kbv1.HealthResponse{Ok: true, Service: "kb-service", Version: "0.2.0"}, nil
}

func (m *mockKBClient) ValidateAPIToken(_ context.Context, req *kbv1.ValidateAPITokenRequest, _ ...client.Option) (*kbv1.ValidateAPITokenResponse, error) {
	switch req.RawToken {
	case "kb_pat_viewer":
		return &kbv1.ValidateAPITokenResponse{
			User:   &kbv1.UserInfo{Id: 2, Username: "bob", Role: "viewer", Status: "active"},
			Scopes: "read",
		}, nil
	case "kb_pat_editor":
		return &kbv1.ValidateAPITokenResponse{
			User:   &kbv1.UserInfo{Id: 3, Username: "alice", Role: "editor", Status: "active"},
			Scopes: "read_write",
		}, nil
	default:
		return nil, context.DeadlineExceeded
	}
}

func (m *mockKBClient) UpsertDocument(_ context.Context, req *kbv1.UpsertDocumentRequest, _ ...client.Option) (*kbv1.UpsertDocumentResponse, error) {
	return &kbv1.UpsertDocumentResponse{
		CommitSha: "abc12345",
		Document:  &kbv1.Document{Path: req.Path, Title: "Test", Visibility: "private"},
	}, nil
}

func (m *mockKBClient) GetSkillBundle(_ context.Context, req *kbv1.GetSkillBundleRequest, _ ...client.Option) (*kbv1.GetSkillBundleResponse, error) {
	m.lastPublicOnly = req.PublicOnly
	var content []byte
	if req.IncludeContent {
		content = []byte("#!/bin/sh\necho ok\n")
	}
	skills := []*kbv1.SkillBundleItem{
		{
			Slug:       "public-skill",
			Scope:      "personal",
			Visibility: "public",
			BundleHash: "abc123",
			Files: []*kbv1.SkillBundleFile{
				{RelPath: "scripts/run.sh", Executable: true, Content: content},
			},
		},
	}
	if !req.PublicOnly {
		skills = append(skills, &kbv1.SkillBundleItem{
			Slug:       "private-skill",
			Scope:      "personal",
			Visibility: "private",
			BundleHash: "def456",
		})
	}
	return &kbv1.GetSkillBundleResponse{
		GeneratedAt: "2026-12-04T00:00:00Z",
		Skills:      skills,
	}, nil
}

func TestRBACPublicAnonymousViewerEditor(t *testing.T) {
	mc := &mockKBClient{}
	srv := NewServer(&config.Config{
		Version:  "0.2.0",
		AuthMode: "rbac",
	}, mc, nil)
	h := srv.Handler()

	// 1. Anonymous manifest sees publicOnly=true
	req := httptest.NewRequest(http.MethodGet, "/api/skills/manifest", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !mc.lastPublicOnly {
		t.Fatalf("expected 200 & publicOnly=true, got code=%d publicOnly=%v", rec.Code, mc.lastPublicOnly)
	}

	// 2. Anonymous write returns 401
	reqW := httptest.NewRequest(http.MethodPut, "/api/v1/documents/content", strings.NewReader(`{"path":"knowledge/a/b.md","content_md":"# hi"}`))
	recW := httptest.NewRecorder()
	h.ServeHTTP(recW, reqW)
	if recW.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous write, got %d", recW.Code)
	}

	// 3. Viewer token gets private manifest (publicOnly=false), but blocked 403 on write
	reqV := httptest.NewRequest(http.MethodGet, "/api/skills/manifest", nil)
	reqV.Header.Set("Authorization", "Bearer kb_pat_viewer")
	recV := httptest.NewRecorder()
	h.ServeHTTP(recV, reqV)
	if recV.Code != http.StatusOK || mc.lastPublicOnly {
		t.Fatalf("expected viewer to get full manifest, code=%d publicOnly=%v", recV.Code, mc.lastPublicOnly)
	}

	reqVW := httptest.NewRequest(http.MethodPut, "/api/v1/documents/content", strings.NewReader(`{"path":"knowledge/a/b.md","content_md":"# hi"}`))
	reqVW.Header.Set("Authorization", "Bearer kb_pat_viewer")
	recVW := httptest.NewRecorder()
	h.ServeHTTP(recVW, reqVW)
	if recVW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer write, got %d", recVW.Code)
	}

	// 4. Editor token can write
	reqEW := httptest.NewRequest(http.MethodPut, "/api/v1/documents/content", strings.NewReader(`{"path":"knowledge/a/b.md","content_md":"# hi"}`))
	reqEW.Header.Set("Authorization", "Bearer kb_pat_editor")
	recEW := httptest.NewRecorder()
	h.ServeHTTP(recEW, reqEW)
	if recEW.Code != http.StatusOK {
		t.Fatalf("expected 200 for editor write, got %d (%s)", recEW.Code, recEW.Body.String())
	}
}

func TestSkillBundleTarballAndCLIInstallScript(t *testing.T) {
	srv := NewServer(&config.Config{
		Version:  "0.2.0",
		AuthMode: "rbac",
	}, &mockKBClient{}, nil)
	h := srv.Handler()

	req := httptest.NewRequest(http.MethodGet, "/api/skills/bundle.tar.gz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	gzr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip open failed: %v", err)
	}
	tr := tar.NewReader(gzr)
	hdr, err := tr.Next()
	if err != nil {
		t.Fatalf("tar next failed: %v", err)
	}
	if hdr.Name != "public-skill/scripts/run.sh" || (hdr.Mode&0o111) == 0 {
		t.Fatalf("unexpected tar entry: name=%s mode=%o", hdr.Name, hdr.Mode)
	}
	data, _ := io.ReadAll(tr)
	if string(data) != "#!/bin/sh\necho ok\n" {
		t.Fatalf("unexpected tar payload: %q", string(data))
	}

	// CLI install script check (Linux / macOS / Git Bash)
	reqCLI := httptest.NewRequest(http.MethodGet, "/api/cli/install.sh", nil)
	reqCLI.Host = "192.168.137.240:3800"
	recCLI := httptest.NewRecorder()
	h.ServeHTTP(recCLI, reqCLI)
	if recCLI.Code != http.StatusOK ||
		!strings.Contains(recCLI.Body.String(), `BASE_URL="http://192.168.137.240:3800"`) ||
		!strings.Contains(recCLI.Body.String(), `/api/cli/${BIN_NAME}`) ||
		!strings.Contains(recCLI.Body.String(), `mingw*|msys*|cygwin*`) {
		t.Fatalf("unexpected install.sh output: code=%d body=%s", recCLI.Code, recCLI.Body.String())
	}

	// Windows PowerShell installer check
	reqPS1 := httptest.NewRequest(http.MethodGet, "/api/cli/install.ps1", nil)
	reqPS1.Host = "192.168.137.240:3800"
	recPS1 := httptest.NewRecorder()
	h.ServeHTTP(recPS1, reqPS1)
	if recPS1.Code != http.StatusOK ||
		!strings.Contains(recPS1.Body.String(), `$BaseUrl = "http://192.168.137.240:3800"`) ||
		!strings.Contains(recPS1.Body.String(), `kb-sync-windows-`) ||
		!strings.Contains(recPS1.Body.String(), `Invoke-WebRequest`) {
		t.Fatalf("unexpected install.ps1 output: code=%d body=%s", recPS1.Code, recPS1.Body.String())
	}

	if !allowedCLIBinaries["kb-sync-windows-amd64.exe"] || !allowedCLIBinaries["kb-sync-windows-arm64.exe"] {
		t.Fatalf("expected windows amd64 & arm64 CLI binaries to be allowed")
	}
}
