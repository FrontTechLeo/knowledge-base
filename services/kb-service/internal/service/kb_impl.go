package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"trpc.group/trpc-go/trpc-go/errs"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/pkg/config"
	"knowledge-base/pkg/external"
	"knowledge-base/pkg/gitrepo"
	"knowledge-base/pkg/linter"
	"knowledge-base/pkg/storage"
	"knowledge-base/pkg/store"
)

// KBService implements kbv1.KnowledgeBaseServiceService.
type KBService struct {
	cfg     *config.Config
	repo    *gitrepo.Repo
	store   *store.Store
	assets  *storage.AssetStore
	rdb     *redis.Client
	pushMu  sync.RWMutex
	lastPushStatus string
	lastPushTime   string
}

// NewKBService wires all domain dependencies into a KBService instance.
func NewKBService(cfg *config.Config, repo *gitrepo.Repo, st *store.Store, assets *storage.AssetStore, rdb *redis.Client) *KBService {
	svc := &KBService{
		cfg:            cfg,
		repo:           repo,
		store:          st,
		assets:         assets,
		rdb:            rdb,
		lastPushStatus: "idle",
	}
	repo.SetPushCallback(func(ctx context.Context, sha, status, detail string) {
		svc.pushMu.Lock()
		svc.lastPushStatus = status + ": " + detail
		svc.lastPushTime = time.Now().Format(time.RFC3339)
		svc.pushMu.Unlock()
		svc.store.AddAuditLog(ctx, "git-mirror", "git_push", "origin/main", sha, status, detail)
	})
	return svc
}

// Health verifies connectivity across MySQL, Redis, MinIO, and Git workspace.
func (s *KBService) Health(ctx context.Context, _ *kbv1.HealthRequest) (*kbv1.HealthResponse, error) {
	components := s.collectComponents(ctx)
	allOK := true
	for _, c := range components {
		if !c.Ok {
			allOK = false
			break
		}
	}
	return &kbv1.HealthResponse{
		Ok:         allOK,
		Service:    "kb-service",
		Version:    s.cfg.Version,
		Components: components,
	}, nil
}

func (s *KBService) collectComponents(ctx context.Context) []*kbv1.ComponentHealth {
	var comps []*kbv1.ComponentHealth

	// MySQL
	if err := s.store.Ping(ctx); err != nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "mysql", Ok: false, Message: err.Error()})
	} else {
		comps = append(comps, &kbv1.ComponentHealth{Name: "mysql", Ok: true, Message: "connected"})
	}

	// Redis
	if s.rdb == nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "redis", Ok: false, Message: "not configured"})
	} else if err := s.rdb.Ping(ctx).Err(); err != nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "redis", Ok: false, Message: err.Error()})
	} else {
		comps = append(comps, &kbv1.ComponentHealth{Name: "redis", Ok: true, Message: "connected"})
	}

	// MinIO
	if s.assets == nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "minio", Ok: false, Message: "not configured"})
	} else if err := s.assets.Ping(ctx); err != nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "minio", Ok: false, Message: err.Error()})
	} else {
		comps = append(comps, &kbv1.ComponentHealth{Name: "minio", Ok: true, Message: "bucket " + s.cfg.MinIOBucket + " ready"})
	}

	// Git workspace
	if sha, err := s.repo.HeadSHA(ctx); err != nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "git-ssot", Ok: false, Message: err.Error()})
	} else {
		short := sha
		if len(short) > 8 {
			short = short[:8]
		}
		comps = append(comps, &kbv1.ComponentHealth{Name: "git-ssot", Ok: true, Message: "HEAD " + short})
	}
	return comps
}

func (s *KBService) GetTree(ctx context.Context, req *kbv1.GetTreeRequest) (*kbv1.GetTreeResponse, error) {
	nodes, totalSkills, totalDocs, err := s.store.GetTree(ctx, req.Path, int(req.Depth))
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	return &kbv1.GetTreeResponse{
		Nodes:       toProtoTreeNodes(nodes),
		TotalSkills: totalSkills,
		TotalDocs:   totalDocs,
	}, nil
}

func (s *KBService) ListDocuments(ctx context.Context, req *kbv1.ListDocumentsRequest) (*kbv1.ListDocumentsResponse, error) {
	docs, err := s.store.ListDocuments(ctx, req.Kind, req.Scope, req.Tag, req.Prefix)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	out := make([]*kbv1.Document, 0, len(docs))
	for _, d := range docs {
		out = append(out, toProtoDoc(d))
	}
	return &kbv1.ListDocumentsResponse{Documents: out}, nil
}

func (s *KBService) GetDocument(ctx context.Context, req *kbv1.GetDocumentRequest) (*kbv1.GetDocumentResponse, error) {
	path := req.Path
	if path != "" {
		norm, err := gitrepo.SanitizeRelPath(path)
		if err != nil {
			return nil, errs.New(400, err.Error())
		}
		path = norm
	}
	doc, err := s.store.GetDocument(ctx, path, req.Slug)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errs.New(404, "document not found")
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	if strings.TrimSpace(req.Section) != "" {
		doc.ContentMD = extractMarkdownSection(doc.ContentMD, req.Section)
	}
	return &kbv1.GetDocumentResponse{Document: toProtoDoc(doc)}, nil
}

func (s *KBService) UpsertDocument(ctx context.Context, req *kbv1.UpsertDocumentRequest) (*kbv1.UpsertDocumentResponse, error) {
	norm, err := gitrepo.SanitizeRelPath(req.Path)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	kind, scope, slug, ok := gitrepo.ClassifyPath(norm)
	if !ok {
		return nil, errs.New(400, "path must reside under knowledge/<domain>/<doc>.md or skills/<personal|external>/<slug>/SKILL.md")
	}
	if kind == "skill" && filepath.Base(norm) != "SKILL.md" {
		return nil, errs.New(400, "UpsertDocument for skills expects SKILL.md; use UpsertSkillFile for other bundle files")
	}

	sha, err := s.repo.WriteFile(ctx, norm, []byte(req.ContentMd), false, req.CommitMessage)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}

	doc, err := s.indexDocument(ctx, norm, kind, scope, slug, req.ContentMd, sha)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	if kind == "skill" {
		sum := sha256.Sum256([]byte(req.ContentMd))
		_ = s.store.UpsertSkillFile(ctx, store.SkillFileRow{
			SkillSlug: slug,
			Scope:     scope,
			RelPath:   "SKILL.md",
			FileType:  "markdown",
			SizeBytes: int64(len(req.ContentMd)),
			SHA256:    hex.EncodeToString(sum[:]),
		})
	}
	s.store.AddAuditLog(ctx, req.Actor, "upsert_document", norm, sha, "ok", req.CommitMessage)
	return &kbv1.UpsertDocumentResponse{
		Document:  toProtoDoc(doc),
		CommitSha: sha,
	}, nil
}

func (s *KBService) DeleteDocument(ctx context.Context, req *kbv1.DeleteDocumentRequest) (*kbv1.DeleteDocumentResponse, error) {
	norm, err := gitrepo.SanitizeRelPath(req.Path)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	target := norm
	kind, scope, slug, ok := gitrepo.ClassifyPath(norm)
	if ok && kind == "skill" && filepath.Base(norm) == "SKILL.md" {
		target = filepath.ToSlash(filepath.Dir(norm))
	}

	sha, err := s.repo.DeletePath(ctx, target, req.CommitMessage)
	if errors.Is(err, gitrepo.ErrNotFound) {
		return nil, errs.New(404, "not found")
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	_ = s.store.DeleteDocumentByPath(ctx, target)
	if ok && kind == "skill" {
		_ = s.store.DeleteSkillFilesBySkill(ctx, scope, slug)
	}
	s.store.AddAuditLog(ctx, req.Actor, "delete_document", target, sha, "ok", req.CommitMessage)
	return &kbv1.DeleteDocumentResponse{Deleted: true, CommitSha: sha}, nil
}

func (s *KBService) ListSkillFiles(ctx context.Context, req *kbv1.ListSkillFilesRequest) (*kbv1.ListSkillFilesResponse, error) {
	scope := req.Scope
	if scope == "" {
		doc, err := s.store.GetDocument(ctx, "", req.Slug)
		if err == nil {
			scope = doc.Scope
		} else {
			scope = "personal"
		}
	}
	files, err := s.store.ListSkillFiles(ctx, scope, req.Slug)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	out := make([]*kbv1.SkillFile, 0, len(files))
	for _, f := range files {
		out = append(out, &kbv1.SkillFile{
			SkillSlug:  f.SkillSlug,
			Scope:      f.Scope,
			RelPath:    f.RelPath,
			FileType:   f.FileType,
			SizeBytes:  f.SizeBytes,
			Sha256:     f.SHA256,
			Executable: f.Executable,
			UpdatedAt:  f.UpdatedAt.Format(time.RFC3339),
		})
	}
	resp := &kbv1.ListSkillFilesResponse{Files: out}
	if doc, err := s.store.GetDocument(ctx, fmt.Sprintf("skills/%s/%s/SKILL.md", scope, req.Slug), req.Slug); err == nil {
		resp.SkillDoc = toProtoDoc(doc)
	}
	return resp, nil
}

func (s *KBService) GetSkillFile(ctx context.Context, req *kbv1.GetSkillFileRequest) (*kbv1.GetSkillFileResponse, error) {
	scope := req.Scope
	if scope == "" {
		if doc, err := s.store.GetDocument(ctx, "", req.Slug); err == nil {
			scope = doc.Scope
		} else {
			scope = "personal"
		}
	}
	rel, err := gitrepo.SanitizeRelPath(req.RelPath)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	fullRel := fmt.Sprintf("skills/%s/%s/%s", scope, req.Slug, rel)
	entry, err := s.repo.ReadFile(fullRel)
	if errors.Is(err, gitrepo.ErrNotFound) {
		return nil, errs.New(404, "skill file not found")
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	return &kbv1.GetSkillFileResponse{
		File: &kbv1.SkillFile{
			SkillSlug:  req.Slug,
			Scope:      scope,
			RelPath:    rel,
			FileType:   detectFileType(rel),
			SizeBytes:  entry.SizeBytes,
			Sha256:     entry.SHA256,
			Executable: entry.Executable,
			Content:    string(entry.Content),
			UpdatedAt:  entry.ModTime.Format(time.RFC3339),
		},
	}, nil
}

func (s *KBService) UpsertSkillFile(ctx context.Context, req *kbv1.UpsertSkillFileRequest) (*kbv1.UpsertSkillFileResponse, error) {
	scope := req.Scope
	if scope == "" {
		scope = "personal"
	}
	if scope != "personal" && scope != "external" {
		return nil, errs.New(400, "invalid skill scope")
	}
	rel, err := gitrepo.SanitizeRelPath(req.RelPath)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	fullRel := fmt.Sprintf("skills/%s/%s/%s", scope, req.Slug, rel)
	execFlag := req.Executable || strings.HasSuffix(rel, ".sh")
	sha, err := s.repo.WriteFile(ctx, fullRel, []byte(req.Content), execFlag, req.CommitMessage)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	sum := sha256.Sum256([]byte(req.Content))
	_ = s.store.UpsertSkillFile(ctx, store.SkillFileRow{
		SkillSlug:  req.Slug,
		Scope:      scope,
		RelPath:    rel,
		FileType:   detectFileType(rel),
		SizeBytes:  int64(len(req.Content)),
		SHA256:     hex.EncodeToString(sum[:]),
		Executable: execFlag,
	})

	// Re-lint SKILL.md whenever any file in the skill changes (relative links may resolve now).
	var warnings []linter.Warning
	skillMDPath := fmt.Sprintf("skills/%s/%s/SKILL.md", scope, req.Slug)
	if entry, err := s.repo.ReadFile(skillMDPath); err == nil {
		doc, errIdx := s.indexDocument(ctx, skillMDPath, "skill", scope, req.Slug, string(entry.Content), sha)
		if errIdx == nil {
			warnings = doc.LintWarnings
		}
	}
	s.store.AddAuditLog(ctx, req.Actor, "upsert_skill_file", fullRel, sha, "ok", req.CommitMessage)

	return &kbv1.UpsertSkillFileResponse{
		File: &kbv1.SkillFile{
			SkillSlug:  req.Slug,
			Scope:      scope,
			RelPath:    rel,
			FileType:   detectFileType(rel),
			SizeBytes:  int64(len(req.Content)),
			Sha256:     hex.EncodeToString(sum[:]),
			Executable: execFlag,
			Content:    req.Content,
			UpdatedAt:  time.Now().Format(time.RFC3339),
		},
		LintWarnings: toProtoWarnings(warnings),
		CommitSha:    sha,
	}, nil
}

func (s *KBService) DeleteSkillFile(ctx context.Context, req *kbv1.DeleteSkillFileRequest) (*kbv1.DeleteSkillFileResponse, error) {
	scope := req.Scope
	if scope == "" {
		scope = "personal"
	}
	rel, err := gitrepo.SanitizeRelPath(req.RelPath)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	if rel == "SKILL.md" {
		return nil, errs.New(400, "cannot delete SKILL.md via DeleteSkillFile; use DeleteDocument to remove the entire skill")
	}
	fullRel := fmt.Sprintf("skills/%s/%s/%s", scope, req.Slug, rel)
	sha, err := s.repo.DeletePath(ctx, fullRel, req.CommitMessage)
	if errors.Is(err, gitrepo.ErrNotFound) {
		return nil, errs.New(404, "skill file not found")
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	_ = s.store.DeleteSkillFile(ctx, scope, req.Slug, rel)
	skillMDPath := fmt.Sprintf("skills/%s/%s/SKILL.md", scope, req.Slug)
	if entry, err := s.repo.ReadFile(skillMDPath); err == nil {
		_, _ = s.indexDocument(ctx, skillMDPath, "skill", scope, req.Slug, string(entry.Content), sha)
	}
	s.store.AddAuditLog(ctx, req.Actor, "delete_skill_file", fullRel, sha, "ok", req.CommitMessage)
	return &kbv1.DeleteSkillFileResponse{Deleted: true, CommitSha: sha}, nil
}

func (s *KBService) CreateSkillTag(ctx context.Context, req *kbv1.CreateSkillTagRequest) (*kbv1.CreateSkillTagResponse, error) {
	scope := req.Scope
	if scope == "" {
		scope = "personal"
	}
	version := strings.TrimSpace(req.Version)
	if version == "" {
		return nil, errs.New(400, "version is required (e.g. v1.0.0)")
	}
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	tagName := fmt.Sprintf("skill/%s/%s", req.Slug, version)
	sha, err := s.repo.CreateTag(ctx, tagName, req.Message)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	skillMDPath := fmt.Sprintf("skills/%s/%s/SKILL.md", scope, req.Slug)
	_ = s.store.UpdateDocumentVersionTag(ctx, skillMDPath, version)
	s.store.AddAuditLog(ctx, req.Actor, "create_skill_tag", skillMDPath, sha, "ok", tagName)
	return &kbv1.CreateSkillTagResponse{
		TagName:   tagName,
		CommitSha: sha,
	}, nil
}

func (s *KBService) SearchDocuments(ctx context.Context, req *kbv1.SearchDocumentsRequest) (*kbv1.SearchDocumentsResponse, error) {
	hits, mode, err := s.store.SearchDocuments(ctx, req.Query, req.Kind, req.Scope, req.Tag, req.Domain, int(req.TopK))
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	out := make([]*kbv1.SearchHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, &kbv1.SearchHit{
			Document: toProtoDoc(h.Document),
			Score:    h.Score,
			Snippet:  h.Snippet,
		})
	}
	return &kbv1.SearchDocumentsResponse{
		Hits: out,
		Mode: mode,
	}, nil
}

func (s *KBService) ListGitHistory(ctx context.Context, req *kbv1.ListGitHistoryRequest) (*kbv1.ListGitHistoryResponse, error) {
	commits, err := s.repo.ListHistory(ctx, req.Path, int(req.Limit))
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	out := make([]*kbv1.GitCommit, 0, len(commits))
	for _, c := range commits {
		out = append(out, &kbv1.GitCommit{
			Sha:      c.SHA,
			ShortSha: c.ShortSHA,
			Author:   c.Author,
			Date:     c.Date,
			Message:  c.Message,
			Tags:     c.Tags,
		})
	}
	return &kbv1.ListGitHistoryResponse{Commits: out}, nil
}

func (s *KBService) GetGitDiff(ctx context.Context, req *kbv1.GetGitDiffRequest) (*kbv1.GetGitDiffResponse, error) {
	res, err := s.repo.GetDiff(ctx, req.Path, req.FromSha, req.ToSha)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	return &kbv1.GetGitDiffResponse{
		Diff:       res.Diff,
		OldContent: res.OldContent,
		NewContent: res.NewContent,
		FromSha:    res.FromSHA,
		ToSha:      res.ToSHA,
	}, nil
}

func (s *KBService) RollbackDocument(ctx context.Context, req *kbv1.RollbackDocumentRequest) (*kbv1.RollbackDocumentResponse, error) {
	norm, err := gitrepo.SanitizeRelPath(req.Path)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	sha, content, err := s.repo.Rollback(ctx, norm, req.TargetSha)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	kind, scope, slug, ok := gitrepo.ClassifyPath(norm)
	var doc store.DocumentRow
	if ok && (kind == "kb" || filepath.Base(norm) == "SKILL.md") {
		doc, _ = s.indexDocument(ctx, norm, kind, scope, slug, string(content), sha)
	}
	s.store.AddAuditLog(ctx, req.Actor, "rollback_document", norm, sha, "ok", "rolled back to "+req.TargetSha)
	return &kbv1.RollbackDocumentResponse{
		Document:  toProtoDoc(doc),
		CommitSha: sha,
	}, nil
}

func (s *KBService) GetSkillBundle(ctx context.Context, req *kbv1.GetSkillBundleRequest) (*kbv1.GetSkillBundleResponse, error) {
	docs, err := s.store.ListDocuments(ctx, "skill", "", "", "")
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	// Deduplicate by slug, preferring personal over external if same slug exists.
	selected := map[string]store.DocumentRow{}
	for _, d := range docs {
		if d.Delivery == "mcp-only" {
			continue
		}
		if prev, ok := selected[d.Slug]; !ok || (prev.Scope == "external" && d.Scope == "personal") {
			selected[d.Slug] = d
		}
	}

	slugs := make([]string, 0, len(selected))
	for slug := range selected {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)

	items := make([]*kbv1.SkillBundleItem, 0, len(slugs))
	for _, slug := range slugs {
		d := selected[slug]
		prefix := fmt.Sprintf("skills/%s/%s", d.Scope, d.Slug)
		entries, err := s.repo.WalkPrefix(prefix)
		if err != nil {
			continue
		}
		h := sha256.New()
		var files []*kbv1.SkillBundleFile
		for _, e := range entries {
			rel := strings.TrimPrefix(e.RelPath, prefix+"/")
			h.Write([]byte(rel))
			h.Write([]byte(e.SHA256))
			bf := &kbv1.SkillBundleFile{
				RelPath:    rel,
				Executable: e.Executable,
				Sha256:     e.SHA256,
			}
			if req.IncludeContent {
				bf.Content = e.Content
			}
			files = append(files, bf)
		}
		items = append(items, &kbv1.SkillBundleItem{
			Slug:        d.Slug,
			Scope:       d.Scope,
			Description: d.Description,
			VersionTag:  d.VersionTag,
			BundleHash:  hex.EncodeToString(h.Sum(nil)),
			Files:       files,
		})
	}
	return &kbv1.GetSkillBundleResponse{
		Skills:      items,
		GeneratedAt: time.Now().Format(time.RFC3339),
	}, nil
}

func (s *KBService) UploadAsset(ctx context.Context, req *kbv1.UploadAssetRequest) (*kbv1.UploadAssetResponse, error) {
	if s.assets == nil {
		return nil, errs.New(503, "MinIO storage is not configured")
	}
	if len(req.Data) == 0 {
		return nil, errs.New(400, "empty file")
	}
	key, err := s.assets.Upload(ctx, req.Filename, req.ContentType, req.Data)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	s.store.AddAuditLog(ctx, req.Actor, "upload_asset", key, "", "ok", fmt.Sprintf("%d bytes", len(req.Data)))
	return &kbv1.UploadAssetResponse{
		Key:         key,
		Url:         "/api/v1/assets/" + key,
		SizeBytes:   int64(len(req.Data)),
		ContentType: req.ContentType,
	}, nil
}

func (s *KBService) GetAsset(ctx context.Context, req *kbv1.GetAssetRequest) (*kbv1.GetAssetResponse, error) {
	if s.assets == nil {
		return nil, errs.New(503, "MinIO storage is not configured")
	}
	data, contentType, err := s.assets.Get(ctx, req.Key)
	if err != nil {
		return nil, errs.New(404, err.Error())
	}
	return &kbv1.GetAssetResponse{
		Data:        data,
		ContentType: contentType,
	}, nil
}

func (s *KBService) ListExternalSources(ctx context.Context, _ *kbv1.ListExternalSourcesRequest) (*kbv1.ListExternalSourcesResponse, error) {
	rows, err := s.store.ListExternalSources(ctx)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	out := make([]*kbv1.ExternalSource, 0, len(rows))
	for _, r := range rows {
		out = append(out, toProtoExternalSource(r))
	}
	return &kbv1.ListExternalSourcesResponse{Sources: out}, nil
}

func (s *KBService) ImportExternalSkill(ctx context.Context, req *kbv1.ImportExternalSkillRequest) (*kbv1.ImportExternalSkillResponse, error) {
	fetched, err := external.FetchSkill(ctx, req.RepoUrl, req.Branch, req.Subdir, req.Slug)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	prefix := fmt.Sprintf("skills/external/%s", fetched.Slug)
	commitSHA, err := s.repo.WriteSkillBatch(ctx, prefix, fetched.Files, fmt.Sprintf("feat: import external skill %s@%s", fetched.Slug, shortSHA(fetched.PinnedSHA)))
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	_ = external.UpsertManifest(ctx, s.repo, external.ManifestSource{
		Slug:      fetched.Slug,
		RepoURL:   req.RepoUrl,
		Branch:    fetched.Branch,
		Subdir:    fetched.Subdir,
		PinnedSHA: fetched.PinnedSHA,
		SyncMode:  "readonly",
	})

	now := time.Now()
	srcRow := store.ExternalSourceRow{
		Slug:          fetched.Slug,
		RepoURL:       req.RepoUrl,
		Branch:        fetched.Branch,
		Subdir:        fetched.Subdir,
		PinnedSHA:     fetched.PinnedSHA,
		LatestSHA:     fetched.PinnedSHA,
		SyncMode:      "readonly",
		Status:        "synced",
		LastCheckedAt: &now,
	}
	if err := s.store.UpsertExternalSource(ctx, srcRow); err != nil {
		return nil, errs.New(500, err.Error())
	}

	doc, err := s.reindexSkillPrefix(ctx, "external", fetched.Slug, commitSHA)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	s.store.AddAuditLog(ctx, req.Actor, "import_external_skill", prefix, commitSHA, "ok", req.RepoUrl)

	return &kbv1.ImportExternalSkillResponse{
		Source:    toProtoExternalSource(srcRow),
		Document:  toProtoDoc(doc),
		CommitSha: commitSHA,
	}, nil
}

func (s *KBService) CheckExternalUpdate(ctx context.Context, req *kbv1.CheckExternalUpdateRequest) (*kbv1.CheckExternalUpdateResponse, error) {
	src, err := s.store.GetExternalSource(ctx, req.Slug)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errs.New(404, "external source not found")
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	latestSHA, hasUpdate, diffText, checkErr := external.CheckUpstream(ctx, s.repo, src.Slug, src.RepoURL, src.Branch, src.Subdir, src.PinnedSHA)
	now := time.Now()
	src.LastCheckedAt = &now
	if checkErr != nil {
		src.Status = "error"
		src.LastError = checkErr.Error()
		_ = s.store.UpsertExternalSource(ctx, src)
		return nil, errs.New(502, checkErr.Error())
	}
	src.LatestSHA = latestSHA
	src.LastError = ""
	if hasUpdate {
		src.Status = "update_available"
	} else if src.SyncMode == "forked" {
		src.Status = "forked"
	} else {
		src.Status = "synced"
	}
	_ = s.store.UpsertExternalSource(ctx, src)
	return &kbv1.CheckExternalUpdateResponse{
		Source:       toProtoExternalSource(src),
		HasUpdate:    hasUpdate,
		UpstreamDiff: diffText,
	}, nil
}

func (s *KBService) SyncExternalSkill(ctx context.Context, req *kbv1.SyncExternalSkillRequest) (*kbv1.SyncExternalSkillResponse, error) {
	src, err := s.store.GetExternalSource(ctx, req.Slug)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errs.New(404, "external source not found")
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	fetched, err := external.FetchSkill(ctx, src.RepoURL, src.Branch, src.Subdir, src.Slug)
	if err != nil {
		return nil, errs.New(502, err.Error())
	}
	prefix := fmt.Sprintf("skills/external/%s", src.Slug)
	commitSHA, err := s.repo.WriteSkillBatch(ctx, prefix, fetched.Files, fmt.Sprintf("chore: sync external skill %s to %s", src.Slug, shortSHA(fetched.PinnedSHA)))
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	_ = external.UpsertManifest(ctx, s.repo, external.ManifestSource{
		Slug:      src.Slug,
		RepoURL:   src.RepoURL,
		Branch:    src.Branch,
		Subdir:    src.Subdir,
		PinnedSHA: fetched.PinnedSHA,
		SyncMode:  src.SyncMode,
	})
	now := time.Now()
	src.PinnedSHA = fetched.PinnedSHA
	src.LatestSHA = fetched.PinnedSHA
	src.Status = "synced"
	src.LastError = ""
	src.LastCheckedAt = &now
	_ = s.store.UpsertExternalSource(ctx, src)
	_, _ = s.reindexSkillPrefix(ctx, "external", src.Slug, commitSHA)
	s.store.AddAuditLog(ctx, req.Actor, "sync_external_skill", prefix, commitSHA, "ok", fetched.PinnedSHA)
	return &kbv1.SyncExternalSkillResponse{
		Source:    toProtoExternalSource(src),
		CommitSha: commitSHA,
	}, nil
}

func (s *KBService) ForkExternalSkill(ctx context.Context, req *kbv1.ForkExternalSkillRequest) (*kbv1.ForkExternalSkillResponse, error) {
	src, err := s.store.GetExternalSource(ctx, req.Slug)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errs.New(404, "external source not found")
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	targetSlug := strings.TrimSpace(req.TargetSlug)
	if targetSlug == "" {
		targetSlug = src.Slug
	}
	targetSlug = external.DeriveSlug(targetSlug, "", "")

	extPrefix := fmt.Sprintf("skills/external/%s", src.Slug)
	entries, err := s.repo.WalkPrefix(extPrefix)
	if err != nil || len(entries) == 0 {
		return nil, errs.New(404, "external skill files missing")
	}

	var newFiles []gitrepo.FileEntry
	for _, e := range entries {
		rel := strings.TrimPrefix(e.RelPath, extPrefix+"/")
		content := e.Content
		if rel == "SKILL.md" {
			content = external.InjectForkName(content, targetSlug)
		}
		newFiles = append(newFiles, gitrepo.FileEntry{
			RelPath:    rel,
			Content:    content,
			Executable: e.Executable,
		})
	}

	personalPrefix := fmt.Sprintf("skills/personal/%s", targetSlug)
	commitSHA, err := s.repo.WriteSkillBatch(ctx, personalPrefix, newFiles, fmt.Sprintf("feat: fork external skill %s to %s", src.Slug, targetSlug))
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	src.SyncMode = "forked"
	src.Status = "forked"
	_ = s.store.UpsertExternalSource(ctx, src)
	doc, err := s.reindexSkillPrefix(ctx, "personal", targetSlug, commitSHA)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	s.store.AddAuditLog(ctx, req.Actor, "fork_external_skill", personalPrefix, commitSHA, "ok", "forked from "+src.Slug)
	return &kbv1.ForkExternalSkillResponse{
		Document:  toProtoDoc(doc),
		CommitSha: commitSHA,
	}, nil
}

// ReindexAll rebuilds the entire MySQL documents & skill_files index from the Git SSOT workspace.
func (s *KBService) ReindexAll(ctx context.Context, req *kbv1.ReindexAllRequest) (*kbv1.ReindexAllResponse, error) {
	start := time.Now()
	entries, err := s.repo.WalkPrefix("")
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	if err := s.store.ClearIndex(ctx); err != nil {
		return nil, errs.New(500, err.Error())
	}
	headSHA, _ := s.repo.HeadSHA(ctx)

	// Group skill files by scope/slug so relative link linter checks complete bundles.
	type skillKey struct{ scope, slug string }
	skillBundles := map[skillKey][]gitrepo.FileEntry{}
	var docsCount, filesCount int32

	for _, e := range entries {
		kind, scope, slug, ok := gitrepo.ClassifyPath(e.RelPath)
		if !ok {
			continue
		}
		if kind == "skill" {
			k := skillKey{scope, slug}
			skillBundles[k] = append(skillBundles[k], e)
			continue
		}
		if _, err := s.indexDocument(ctx, e.RelPath, "kb", scope, slug, string(e.Content), headSHA); err == nil {
			docsCount++
		}
	}

	for k, files := range skillBundles {
		prefix := fmt.Sprintf("skills/%s/%s/", k.scope, k.slug)
		existingMap := map[string]bool{}
		var skillMD string
		for _, f := range files {
			rel := strings.TrimPrefix(f.RelPath, prefix)
			existingMap[rel] = true
			if rel == "SKILL.md" {
				skillMD = string(f.Content)
			}
			_ = s.store.UpsertSkillFile(ctx, store.SkillFileRow{
				SkillSlug:  k.slug,
				Scope:      k.scope,
				RelPath:    rel,
				FileType:   detectFileType(rel),
				SizeBytes:  f.SizeBytes,
				SHA256:     f.SHA256,
				Executable: f.Executable,
			})
			filesCount++
		}
		if skillMD != "" {
			if _, err := s.indexSkillWithFiles(ctx, prefix+"SKILL.md", k.scope, k.slug, skillMD, headSHA, existingMap); err == nil {
				docsCount++
			}
		}
	}

	dur := time.Since(start).Milliseconds()
	s.store.AddAuditLog(ctx, req.Actor, "reindex_all", "/", headSHA, "ok", fmt.Sprintf("indexed %d docs, %d skill files in %dms", docsCount, filesCount, dur))
	return &kbv1.ReindexAllResponse{
		IndexedDocs:  docsCount,
		IndexedFiles: filesCount,
		DurationMs:   dur,
	}, nil
}

func (s *KBService) ListAuditLogs(ctx context.Context, req *kbv1.ListAuditLogsRequest) (*kbv1.ListAuditLogsResponse, error) {
	rows, err := s.store.ListAuditLogs(ctx, int(req.Limit))
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	out := make([]*kbv1.AuditLog, 0, len(rows))
	for _, r := range rows {
		out = append(out, &kbv1.AuditLog{
			Id:         r.ID,
			Actor:      r.Actor,
			Action:     r.Action,
			TargetPath: r.TargetPath,
			CommitSha:  r.CommitSHA,
			Status:     r.Status,
			Detail:     r.Detail,
			CreatedAt:  r.CreatedAt.Format(time.RFC3339),
		})
	}
	return &kbv1.ListAuditLogsResponse{Logs: out}, nil
}

func (s *KBService) GetSystemStatus(ctx context.Context, _ *kbv1.GetSystemStatusRequest) (*kbv1.GetSystemStatusResponse, error) {
	head, _ := s.repo.HeadSHA(ctx)
	docs, _ := s.store.ListDocuments(ctx, "", "", "", "")
	exts, _ := s.store.ListExternalSources(ctx)

	var totalSkills, localSkills, mcpOnlySkills, kbDocs int32
	for _, d := range docs {
		if d.Kind == "skill" {
			totalSkills++
			if d.Delivery == "mcp-only" {
				mcpOnlySkills++
			} else {
				localSkills++
			}
		} else {
			kbDocs++
		}
	}
	s.pushMu.RLock()
	pushStatus := s.lastPushStatus
	pushTime := s.lastPushTime
	s.pushMu.RUnlock()

	return &kbv1.GetSystemStatusResponse{
		RepoHeadSha:          head,
		GiteaRemoteUrl:       redactRemoteURL(s.cfg.GiteaContentRepoURL),
		GiteaWebUrl:          s.cfg.GiteaWebBaseURL,
		TotalSkills:          totalSkills,
		TotalLocalSkills:     localSkills,
		TotalMcpOnlySkills:   mcpOnlySkills,
		TotalKbDocs:          kbDocs,
		TotalExternalSources: int32(len(exts)),
		LastPushStatus:       pushStatus,
		LastPushTime:         pushTime,
		Components:           s.collectComponents(ctx),
	}, nil
}

func (s *KBService) indexDocument(ctx context.Context, path, kind, scope, slug, content, sha string) (store.DocumentRow, error) {
	if kind == "skill" {
		existingMap := map[string]bool{}
		prefix := fmt.Sprintf("skills/%s/%s", scope, slug)
		if entries, err := s.repo.WalkPrefix(prefix); err == nil {
			for _, e := range entries {
				existingMap[strings.TrimPrefix(e.RelPath, prefix+"/")] = true
			}
		}
		return s.indexSkillWithFiles(ctx, path, scope, slug, content, sha, existingMap)
	}
	parsed := linter.ParseMarkdown(content, filepath.Base(slug))
	row := store.DocumentRow{
		Path:        path,
		Kind:        "kb",
		Slug:        slug,
		Scope:       "knowledge",
		Delivery:    "local",
		Title:       parsed.Title,
		Description: parsed.Description,
		Tags:        parsed.Tags,
		Summary:     parsed.Summary,
		ContentMD:   content,
		LineCount:   parsed.LineCount,
		GitSHA:      sha,
	}
	if err := s.store.UpsertDocument(ctx, row); err != nil {
		return row, err
	}
	return s.store.GetDocument(ctx, path, "")
}

func (s *KBService) indexSkillWithFiles(ctx context.Context, path, scope, slug, content, sha string, existingFiles map[string]bool) (store.DocumentRow, error) {
	parsed, warnings := linter.LintSkill(slug, content, existingFiles)
	var latestTag string
	if tags, err := s.repo.ListTagsForPrefix(ctx, fmt.Sprintf("skill/%s/", slug)); err == nil && len(tags) > 0 {
		latestTag = strings.TrimPrefix(tags[0], fmt.Sprintf("skill/%s/", slug))
	}
	row := store.DocumentRow{
		Path:         path,
		Kind:         "skill",
		Slug:         slug,
		Scope:        scope,
		Delivery:     parsed.Delivery,
		Title:        parsed.Title,
		Description:  parsed.Description,
		Tags:         parsed.Tags,
		Summary:      parsed.Summary,
		ContentMD:    content,
		LineCount:    parsed.LineCount,
		LintWarnings: warnings,
		GitSHA:       sha,
		VersionTag:   latestTag,
	}
	if err := s.store.UpsertDocument(ctx, row); err != nil {
		return row, err
	}
	return s.store.GetDocument(ctx, path, "")
}

func (s *KBService) reindexSkillPrefix(ctx context.Context, scope, slug, sha string) (store.DocumentRow, error) {
	prefix := fmt.Sprintf("skills/%s/%s", scope, slug)
	entries, err := s.repo.WalkPrefix(prefix)
	if err != nil {
		return store.DocumentRow{}, err
	}
	_ = s.store.DeleteSkillFilesBySkill(ctx, scope, slug)
	existingMap := map[string]bool{}
	var skillMD string
	for _, e := range entries {
		rel := strings.TrimPrefix(e.RelPath, prefix+"/")
		existingMap[rel] = true
		if rel == "SKILL.md" {
			skillMD = string(e.Content)
		}
		_ = s.store.UpsertSkillFile(ctx, store.SkillFileRow{
			SkillSlug:  slug,
			Scope:      scope,
			RelPath:    rel,
			FileType:   detectFileType(rel),
			SizeBytes:  e.SizeBytes,
			SHA256:     e.SHA256,
			Executable: e.Executable,
		})
	}
	if skillMD == "" {
		return store.DocumentRow{}, errors.New("SKILL.md missing in skill bundle")
	}
	return s.indexSkillWithFiles(ctx, prefix+"/SKILL.md", scope, slug, skillMD, sha, existingMap)
}

func extractMarkdownSection(md, section string) string {
	target := strings.ToLower(strings.TrimSpace(strings.TrimLeft(section, "# ")))
	if target == "" {
		return md
	}
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	startIdx := -1
	startLevel := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#") {
			continue
		}
		level := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
		heading := strings.ToLower(strings.TrimSpace(trimmed[level:]))
		if heading == target || strings.Contains(heading, target) {
			startIdx = i
			startLevel = level
			break
		}
	}
	if startIdx < 0 {
		return md
	}
	endIdx := len(lines)
	for i := startIdx + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "#") {
			level := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
			if level <= startLevel {
				endIdx = i
				break
			}
		}
	}
	return strings.Join(lines[startIdx:endIdx], "\n")
}

func detectFileType(relPath string) string {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".md", ".mdx":
		return "markdown"
	case ".sh", ".bash":
		return "shell"
	case ".py":
		return "python"
	case ".ts", ".tsx", ".js", ".mjs":
		return "typescript"
	case ".yaml", ".yml":
		return "yaml"
	case ".json":
		return "json"
	case ".go":
		return "go"
	default:
		return "text"
	}
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func redactRemoteURL(raw string) string {
	if raw == "" {
		return ""
	}
	if idx := strings.Index(raw, "@"); idx > 0 {
		if proto := strings.Index(raw, "://"); proto >= 0 && proto+3 < idx {
			return raw[:proto+3] + "***@" + raw[idx+1:]
		}
	}
	return raw
}

func toProtoWarnings(in []linter.Warning) []*kbv1.LintWarning {
	out := make([]*kbv1.LintWarning, 0, len(in))
	for _, w := range in {
		out = append(out, &kbv1.LintWarning{
			Level:   w.Level,
			Code:    w.Code,
			Message: w.Message,
			Line:    w.Line,
		})
	}
	return out
}

func toProtoDoc(d store.DocumentRow) *kbv1.Document {
	return &kbv1.Document{
		Id:           d.ID,
		Path:         d.Path,
		Kind:         d.Kind,
		Slug:         d.Slug,
		Scope:        d.Scope,
		Delivery:     d.Delivery,
		Title:        d.Title,
		Description:  d.Description,
		Tags:         d.Tags,
		Summary:      d.Summary,
		ContentMd:    d.ContentMD,
		LineCount:    d.LineCount,
		LintWarnings: toProtoWarnings(d.LintWarnings),
		GitSha:       d.GitSHA,
		VersionTag:   d.VersionTag,
		UpdatedAt:    d.UpdatedAt.Format(time.RFC3339),
	}
}

func toProtoTreeNodes(in []*store.TreeNode) []*kbv1.TreeNode {
	out := make([]*kbv1.TreeNode, 0, len(in))
	for _, n := range in {
		out = append(out, &kbv1.TreeNode{
			Name:      n.Name,
			Path:      n.Path,
			NodeType:  n.NodeType,
			Kind:      n.Kind,
			Scope:     n.Scope,
			Slug:      n.Slug,
			Delivery:  n.Delivery,
			Title:     n.Title,
			Summary:   n.Summary,
			Tags:      n.Tags,
			LintCount: n.LintCount,
			Children:  toProtoTreeNodes(n.Children),
		})
	}
	return out
}

func toProtoExternalSource(r store.ExternalSourceRow) *kbv1.ExternalSource {
	var checked string
	if r.LastCheckedAt != nil {
		checked = r.LastCheckedAt.Format(time.RFC3339)
	}
	return &kbv1.ExternalSource{
		Id:            r.ID,
		Slug:          r.Slug,
		RepoUrl:       r.RepoURL,
		Branch:        r.Branch,
		Subdir:        r.Subdir,
		PinnedSha:     r.PinnedSHA,
		LatestSha:     r.LatestSHA,
		SyncMode:      r.SyncMode,
		Status:        r.Status,
		LastError:     r.LastError,
		LastCheckedAt: checked,
		UpdatedAt:     r.UpdatedAt.Format(time.RFC3339),
	}
}
