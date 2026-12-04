package httpapi

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"trpc.group/trpc-go/trpc-go/client"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/pkg/config"
)

type mockKBClient struct {
	kbv1.KnowledgeBaseServiceClientProxy
}

func (m *mockKBClient) Health(_ context.Context, _ *kbv1.HealthRequest, _ ...client.Option) (*kbv1.HealthResponse, error) {
	return &kbv1.HealthResponse{Ok: true, Service: "kb-service", Version: "0.1.0"}, nil
}

func (m *mockKBClient) GetSkillBundle(_ context.Context, req *kbv1.GetSkillBundleRequest, _ ...client.Option) (*kbv1.GetSkillBundleResponse, error) {
	var content []byte
	if req.IncludeContent {
		content = []byte("#!/bin/sh\necho ok\n")
	}
	return &kbv1.GetSkillBundleResponse{
		GeneratedAt: "2026-12-04T00:00:00Z",
		Skills: []*kbv1.SkillBundleItem{
			{
				Slug:        "demo-skill",
				Scope:       "personal",
				Description: "demo",
				BundleHash:  "abc123",
				Files: []*kbv1.SkillBundleFile{
					{
						RelPath:    "scripts/run.sh",
						Executable: true,
						Content:    content,
					},
				},
			},
		},
	}, nil
}

func TestAuthMiddlewareTokenAndNone(t *testing.T) {
	// Token mode blocks unauthenticated calls and allows valid Bearer token
	srv := NewServer(&config.Config{
		Version:   "0.1.0",
		AuthMode:  "token",
		AuthToken: "secret-123",
	}, &mockKBClient{}, nil)
	h := srv.Handler()

	req := httptest.NewRequest(http.MethodGet, "/api/skills/manifest", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/skills/manifest", nil)
	req2.Header.Set("Authorization", "Bearer secret-123")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", rec2.Code)
	}
}

func TestSkillBundleTarball(t *testing.T) {
	srv := NewServer(&config.Config{
		Version:  "0.1.0",
		AuthMode: "none",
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
	if hdr.Name != "demo-skill/scripts/run.sh" || (hdr.Mode&0o111) == 0 {
		t.Fatalf("unexpected tar entry: name=%s mode=%o", hdr.Name, hdr.Mode)
	}
	data, _ := io.ReadAll(tr)
	if string(data) != "#!/bin/sh\necho ok\n" {
		t.Fatalf("unexpected tar payload: %q", string(data))
	}
}
