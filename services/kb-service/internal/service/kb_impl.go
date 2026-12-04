package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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
	cfg            *config.Config
	repo           *gitrepo.Repo
	store          *store.Store
	assets         *storage.AssetStore
	rdb            *redis.Client
	pushMu         sync.RWMutex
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
	if err := s.store.Ping(ctx); err != nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "mysql", Ok: false, Message: err.Error()})
	} else {
		comps = append(comps, &kbv1.ComponentHealth{Name: "mysql", Ok: true, Message: "connected"})
	}
	if s.rdb == nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "redis", Ok: false, Message: "not configured"})
	} else if err := s.rdb.Ping(ctx).Err(); err != nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "redis", Ok: false, Message: err.Error()})
	} else {
		comps = append(comps, &kbv1.ComponentHealth{Name: "redis", Ok: true, Message: "connected"})
	}
	if s.assets == nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "minio", Ok: false, Message: "not configured"})
	} else if err := s.assets.Ping(ctx); err != nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "minio", Ok: false, Message: err.Error()})
	} else {
		comps = append(comps, &kbv1.ComponentHealth{Name: "minio", Ok: true, Message: "bucket " + s.cfg.MinIOBucket + " ready"})
	}
	if sha, err := s.repo.HeadSHA(ctx); err != nil {
		comps = append(comps, &kbv1.ComponentHealth{Name: "git-ssot", Ok: false, Message: err.Error()})
	} else {
		comps = append(comps, &kbv1.ComponentHealth{Name: "git-ssot", Ok: true, Message: "HEAD " + shortSHA(sha)})
	}
	return comps
}

func (s *KBService) GetTree(ctx context.Context, req *kbv1.GetTreeRequest) (*kbv1.GetTreeResponse, error) {
	nodes, totalSkills, totalDocs, err := s.store.GetTree(ctx, req.Path, int(req.Depth), req.PublicOnly)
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
	docs, err := s.store.ListDocuments(ctx, req.Kind, req.Scope, req.Tag, req.Prefix, req.PublicOnly)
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
	doc, err := s.store.GetDocument(ctx, path, req.Slug, req.PublicOnly)
	if errors.Is(err, store.ErrForbidden) {
		return nil, errs.New(403, store.ErrForbidden.Error())
	}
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

	contentMD := req.ContentMd
	if req.Visibility == "public" || req.Visibility == "private" {
		contentMD = linter.SetFrontmatterField(contentMD, "visibility", req.Visibility)
	}

	sha, err := s.repo.WriteFile(ctx, norm, []byte(contentMD), false, req.CommitMessage)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}

	doc, err := s.indexDocument(ctx, norm, kind, scope, slug, contentMD, sha, req.OwnerId, req.OwnerName)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	if kind == "skill" {
		sum := sha256.Sum256([]byte(contentMD))
		_ = s.store.UpsertSkillFile(ctx, store.SkillFileRow{
			SkillSlug:   slug,
			Scope:       scope,
			RelPath:     "SKILL.md",
			FileType:    "markdown",
			SizeBytes:   int64(len(contentMD)),
			SHA256:      hex.EncodeToString(sum[:]),
			ContentType: "text/markdown",
			StorageMode: "git",
		})
	}
	s.store.AddAuditLog(ctx, req.Actor, "upsert_document", norm, sha, "ok", req.CommitMessage)
	return &kbv1.UpsertDocumentResponse{
		Document:  toProtoDoc(doc),
		CommitSha: sha,
	}, nil
}

func (s *KBService) SetDocumentVisibility(ctx context.Context, req *kbv1.SetDocumentVisibilityRequest) (*kbv1.SetDocumentVisibilityResponse, error) {
	norm, err := gitrepo.SanitizeRelPath(req.Path)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	vis := strings.ToLower(strings.TrimSpace(req.Visibility))
	if vis != "public" && vis != "private" {
		return nil, errs.New(400, "visibility must be 'public' or 'private'")
	}

	existing, err := s.store.GetDocument(ctx, norm, "", false)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errs.New(404, "document not found")
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	if req.ActorRole != "admin" && existing.OwnerID != 0 && req.ActorUserId != existing.OwnerID {
		return nil, errs.New(403, "only the creator or admin can change visibility")
	}

	kind, scope, slug, ok := gitrepo.ClassifyPath(norm)
	if !ok {
		return nil, errs.New(400, "unsupported document path")
	}

	updatedMD := linter.SetFrontmatterField(existing.ContentMD, "visibility", vis)
	msg := fmt.Sprintf("chore(visibility): set %s to %s", norm, vis)
	sha, err := s.repo.WriteFile(ctx, norm, []byte(updatedMD), false, msg)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	doc, err := s.indexDocument(ctx, norm, kind, scope, slug, updatedMD, sha, existing.OwnerID, existing.OwnerName)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	s.store.AddAuditLog(ctx, req.Actor, "set_visibility", norm, sha, "ok", vis)
	return &kbv1.SetDocumentVisibilityResponse{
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
	doc, err := s.store.GetDocument(ctx, "", req.Slug, req.PublicOnly)
	if errors.Is(err, store.ErrForbidden) {
		return nil, errs.New(403, store.ErrForbidden.Error())
	}
	scope := req.Scope
	if scope == "" && err == nil {
		scope = doc.Scope
	}
	if scope == "" {
		scope = "personal"
	}
	files, err := s.store.ListSkillFiles(ctx, scope, req.Slug)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	out := make([]*kbv1.SkillFile, 0, len(files))
	for _, f := range files {
		out = append(out, &kbv1.SkillFile{
			SkillSlug:   f.SkillSlug,
			Scope:       f.Scope,
			RelPath:     f.RelPath,
			FileType:    f.FileType,
			SizeBytes:   f.SizeBytes,
			Sha256:      f.SHA256,
			Executable:  f.Executable,
			IsBinary:    f.IsBinary,
			ContentType: f.ContentType,
			StorageMode: f.StorageMode,
			StorageKey:  f.StorageKey,
			UpdatedAt:   f.UpdatedAt.Format(time.RFC3339),
		})
	}
	resp := &kbv1.ListSkillFilesResponse{Files: out}
	if doc.Path != "" {
		resp.SkillDoc = toProtoDoc(doc)
	}
	return resp, nil
}

func (s *KBService) GetSkillFile(ctx context.Context, req *kbv1.GetSkillFileRequest) (*kbv1.GetSkillFileResponse, error) {
	doc, err := s.store.GetDocument(ctx, "", req.Slug, req.PublicOnly)
	if errors.Is(err, store.ErrForbidden) {
		return nil, errs.New(403, store.ErrForbidden.Error())
	}
	scope := req.Scope
	if scope == "" && err == nil {
		scope = doc.Scope
	}
	if scope == "" {
		scope = "personal"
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

	raw := entry.Content
	isBin := isBinaryPayload(rel, raw)
	ct := detectContentType(rel, raw)
	storageMode := "git"
	storageKey := ""
	execFlag := entry.Executable

	if ptr, ok := gitrepo.ParseBinaryPointer(raw); ok {
		storageMode = "minio"
		storageKey = ptr.StorageKey
		isBin = true
		execFlag = ptr.Executable
		if ptr.ContentType != "" {
			ct = ptr.ContentType
		}
		if s.assets == nil {
			return nil, errs.New(503, "MinIO storage unavailable for binary skill asset")
		}
		data, assetCT, errGet := s.assets.Get(ctx, ptr.StorageKey)
		if errGet != nil {
			return nil, errs.New(502, "failed to load binary from MinIO: "+errGet.Error())
		}
		raw = data
		if assetCT != "" && ct == "application/octet-stream" {
			ct = assetCT
		}
	} else if row, errRow := s.store.GetSkillFileRow(ctx, scope, req.Slug, rel); errRow == nil {
		if row.IsBinary {
			isBin = true
		}
		if row.ContentType != "" {
			ct = row.ContentType
		}
	}

	textContent := ""
	if !isBin {
		textContent = string(raw)
	}
	sum := sha256.Sum256(raw)

	return &kbv1.GetSkillFileResponse{
		File: &kbv1.SkillFile{
			SkillSlug:   req.Slug,
			Scope:       scope,
			RelPath:     rel,
			FileType:    detectFileType(rel, isBin),
			SizeBytes:   int64(len(raw)),
			Sha256:      hex.EncodeToString(sum[:]),
			Executable:  execFlag,
			Content:     textContent,
			RawContent:  raw,
			IsBinary:    isBin,
			ContentType: ct,
			StorageMode: storageMode,
			StorageKey:  storageKey,
			UpdatedAt:   entry.ModTime.Format(time.RFC3339),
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

	payload := req.RawContent
	if len(payload) == 0 && req.Content != "" {
		payload = []byte(req.Content)
	}
	isBin := req.IsBinary || isBinaryPayload(rel, payload)
	ct := strings.TrimSpace(req.ContentType)
	if ct == "" {
		ct = detectContentType(rel, payload)
	}
	execFlag := req.Executable || strings.HasSuffix(rel, ".sh") || strings.Contains(ct, "executable")

	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])

	fullRel := fmt.Sprintf("skills/%s/%s/%s", scope, req.Slug, rel)
	storageMode := "git"
	storageKey := ""
	var commitSHA string

	if len(payload) > s.cfg.MaxGitBinaryBytes {
		if s.assets == nil {
			return nil, errs.New(503, "MinIO storage is required for files larger than 2MB")
		}
		storageMode = "minio"
		isBin = true
		key, errUp := s.assets.Upload(ctx, filepath.Base(rel), ct, payload)
		if errUp != nil {
			return nil, errs.New(500, "upload skill binary to MinIO failed: "+errUp.Error())
		}
		storageKey = key
		ptrBytes := gitrepo.MarshalBinaryPointer(gitrepo.BinaryPointer{
			StorageKey:  key,
			SHA256:      shaHex,
			SizeBytes:   int64(len(payload)),
			ContentType: ct,
			Executable:  execFlag,
		})
		commitSHA, err = s.repo.WriteFile(ctx, fullRel, ptrBytes, execFlag, req.CommitMessage)
		if err != nil {
			return nil, errs.New(500, err.Error())
		}
	} else {
		commitSHA, err = s.repo.WriteFile(ctx, fullRel, payload, execFlag, req.CommitMessage)
		if err != nil {
			return nil, errs.New(500, err.Error())
		}
	}

	_ = s.store.UpsertSkillFile(ctx, store.SkillFileRow{
		SkillSlug:   req.Slug,
		Scope:       scope,
		RelPath:     rel,
		FileType:    detectFileType(rel, isBin),
		SizeBytes:   int64(len(payload)),
		SHA256:      shaHex,
		Executable:  execFlag,
		IsBinary:    isBin,
		ContentType: ct,
		StorageMode: storageMode,
		StorageKey:  storageKey,
	})

	var warnings []linter.Warning
	skillMDPath := fmt.Sprintf("skills/%s/%s/SKILL.md", scope, req.Slug)
	if entry, err := s.repo.ReadFile(skillMDPath); err == nil {
		doc, errIdx := s.indexDocument(ctx, skillMDPath, "skill", scope, req.Slug, string(entry.Content), commitSHA, req.OwnerId, req.OwnerName)
		if errIdx == nil {
			warnings = doc.LintWarnings
		}
	}
	s.store.AddAuditLog(ctx, req.Actor, "upsert_skill_file", fullRel, commitSHA, "ok", fmt.Sprintf("%s (%d bytes, %s)", storageMode, len(payload), req.CommitMessage))

	textContent := ""
	if !isBin {
		textContent = string(payload)
	}
	return &kbv1.UpsertSkillFileResponse{
		File: &kbv1.SkillFile{
			SkillSlug:   req.Slug,
			Scope:       scope,
			RelPath:     rel,
			FileType:    detectFileType(rel, isBin),
			SizeBytes:   int64(len(payload)),
			Sha256:      shaHex,
			Executable:  execFlag,
			Content:     textContent,
			IsBinary:    isBin,
			ContentType: ct,
			StorageMode: storageMode,
			StorageKey:  storageKey,
			UpdatedAt:   time.Now().Format(time.RFC3339),
		},
		LintWarnings: toProtoWarnings(warnings),
		CommitSha:    commitSHA,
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
		_, _ = s.indexDocument(ctx, skillMDPath, "skill", scope, req.Slug, string(entry.Content), sha, 0, "")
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
	hits, mode, err := s.store.SearchDocuments(ctx, req.Query, req.Kind, req.Scope, req.Tag, req.Domain, int(req.TopK), req.PublicOnly)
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
		doc, _ = s.indexDocument(ctx, norm, kind, scope, slug, string(content), sha, 0, "")
	}
	s.store.AddAuditLog(ctx, req.Actor, "rollback_document", norm, sha, "ok", "rolled back to "+req.TargetSha)
	return &kbv1.RollbackDocumentResponse{
		Document:  toProtoDoc(doc),
		CommitSha: sha,
	}, nil
}

func (s *KBService) GetSkillBundle(ctx context.Context, req *kbv1.GetSkillBundleRequest) (*kbv1.GetSkillBundleResponse, error) {
	docs, err := s.store.ListDocuments(ctx, "skill", "", "", "", req.PublicOnly)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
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
			payload := e.Content
			execFlag := e.Executable
			shaHex := e.SHA256
			if ptr, isPtr := gitrepo.ParseBinaryPointer(payload); isPtr {
				execFlag = ptr.Executable
				shaHex = ptr.SHA256
				if req.IncludeContent && s.assets != nil {
					if binData, _, errGet := s.assets.Get(ctx, ptr.StorageKey); errGet == nil {
						payload = binData
					}
				}
			}
			h.Write([]byte(rel))
			h.Write([]byte(shaHex))
			bf := &kbv1.SkillBundleFile{
				RelPath:    rel,
				Executable: execFlag,
				Sha256:     shaHex,
			}
			if req.IncludeContent {
				bf.Content = payload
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
			Visibility:  d.Visibility,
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

	doc, err := s.reindexSkillPrefix(ctx, "external", fetched.Slug, commitSHA, req.OwnerId, req.OwnerName)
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
	_, _ = s.reindexSkillPrefix(ctx, "external", src.Slug, commitSHA, 0, "")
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
	doc, err := s.reindexSkillPrefix(ctx, "personal", targetSlug, commitSHA, req.OwnerId, req.OwnerName)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	s.store.AddAuditLog(ctx, req.Actor, "fork_external_skill", personalPrefix, commitSHA, "ok", "forked from "+src.Slug)
	return &kbv1.ForkExternalSkillResponse{
		Document:  toProtoDoc(doc),
		CommitSha: commitSHA,
	}, nil
}

// --- Auth, Users & API Tokens RPCs ---

func (s *KBService) AuthenticateUser(ctx context.Context, req *kbv1.AuthenticateUserRequest) (*kbv1.AuthenticateUserResponse, error) {
	u, err := s.store.AuthenticateUser(ctx, req.Username, req.Password)
	if errors.Is(err, store.ErrInvalidCredentials) {
		return nil, errs.New(401, err.Error())
	}
	if errors.Is(err, store.ErrUserDisabled) {
		return nil, errs.New(403, err.Error())
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	return &kbv1.AuthenticateUserResponse{User: toProtoUser(u)}, nil
}

func (s *KBService) GetUserByID(ctx context.Context, req *kbv1.GetUserByIDRequest) (*kbv1.GetUserByIDResponse, error) {
	u, err := s.store.GetUserByID(ctx, req.Id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errs.New(404, "user not found")
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	return &kbv1.GetUserByIDResponse{User: toProtoUser(u)}, nil
}

func (s *KBService) ValidateAPIToken(ctx context.Context, req *kbv1.ValidateAPITokenRequest) (*kbv1.ValidateAPITokenResponse, error) {
	u, scopes, tokID, err := s.store.ValidateAPIToken(ctx, req.RawToken)
	if errors.Is(err, store.ErrTokenInvalid) || errors.Is(err, store.ErrUserDisabled) {
		return nil, errs.New(401, err.Error())
	}
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	return &kbv1.ValidateAPITokenResponse{
		User:    toProtoUser(u),
		Scopes:  scopes,
		TokenId: tokID,
	}, nil
}

func (s *KBService) ListUsers(ctx context.Context, _ *kbv1.ListUsersRequest) (*kbv1.ListUsersResponse, error) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	out := make([]*kbv1.UserInfo, 0, len(users))
	for _, u := range users {
		out = append(out, toProtoUser(u))
	}
	return &kbv1.ListUsersResponse{Users: out}, nil
}

func (s *KBService) CreateUser(ctx context.Context, req *kbv1.CreateUserRequest) (*kbv1.CreateUserResponse, error) {
	u, err := s.store.CreateUser(ctx, req.Username, req.DisplayName, req.Password, req.Role)
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	s.store.AddAuditLog(ctx, req.Actor, "create_user", u.Username, "", "ok", "role="+u.Role)
	return &kbv1.CreateUserResponse{User: toProtoUser(u)}, nil
}

func (s *KBService) UpdateUser(ctx context.Context, req *kbv1.UpdateUserRequest) (*kbv1.UpdateUserResponse, error) {
	u, err := s.store.UpdateUser(ctx, req.Id, req.DisplayName, req.Role, req.Status, req.NewPassword)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errs.New(404, "user not found")
	}
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	s.store.AddAuditLog(ctx, req.Actor, "update_user", u.Username, "", "ok", fmt.Sprintf("role=%s status=%s", u.Role, u.Status))
	return &kbv1.UpdateUserResponse{User: toProtoUser(u)}, nil
}

func (s *KBService) ChangeOwnPassword(ctx context.Context, req *kbv1.ChangeOwnPasswordRequest) (*kbv1.ChangeOwnPasswordResponse, error) {
	err := s.store.ChangeOwnPassword(ctx, req.UserId, req.OldPassword, req.NewPassword)
	if errors.Is(err, store.ErrInvalidCredentials) {
		return nil, errs.New(401, "current password is incorrect")
	}
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	return &kbv1.ChangeOwnPasswordResponse{Ok: true}, nil
}

func (s *KBService) ListAPITokens(ctx context.Context, req *kbv1.ListAPITokensRequest) (*kbv1.ListAPITokensResponse, error) {
	tokens, err := s.store.ListAPITokens(ctx, req.UserId)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	out := make([]*kbv1.APITokenInfo, 0, len(tokens))
	for _, t := range tokens {
		out = append(out, toProtoToken(t))
	}
	return &kbv1.ListAPITokensResponse{Tokens: out}, nil
}

func (s *KBService) CreateAPIToken(ctx context.Context, req *kbv1.CreateAPITokenRequest) (*kbv1.CreateAPITokenResponse, error) {
	tok, plaintext, err := s.store.CreateAPIToken(ctx, req.UserId, req.Name, req.Scopes, int(req.ExpiresDays))
	if err != nil {
		return nil, errs.New(400, err.Error())
	}
	s.store.AddAuditLog(ctx, req.Actor, "create_api_token", tok.TokenPrefix, "", "ok", fmt.Sprintf("name=%s scopes=%s", tok.Name, tok.Scopes))
	return &kbv1.CreateAPITokenResponse{
		Token:          toProtoToken(tok),
		PlaintextToken: plaintext,
	}, nil
}

func (s *KBService) RevokeAPIToken(ctx context.Context, req *kbv1.RevokeAPITokenRequest) (*kbv1.RevokeAPITokenResponse, error) {
	ok, err := s.store.RevokeAPIToken(ctx, req.Id, req.UserId)
	if err != nil {
		return nil, errs.New(500, err.Error())
	}
	if ok {
		s.store.AddAuditLog(ctx, req.Actor, "revoke_api_token", fmt.Sprintf("token#%d", req.Id), "", "ok", "")
	}
	return &kbv1.RevokeAPITokenResponse{Revoked: ok}, nil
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
		if _, err := s.indexDocument(ctx, e.RelPath, "kb", scope, slug, string(e.Content), headSHA, 0, ""); err == nil {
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
			row := buildSkillFileRow(k.scope, k.slug, rel, f)
			_ = s.store.UpsertSkillFile(ctx, row)
			filesCount++
		}
		if skillMD != "" {
			if _, err := s.indexSkillWithFiles(ctx, prefix+"SKILL.md", k.scope, k.slug, skillMD, headSHA, existingMap, 0, ""); err == nil {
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
	docs, _ := s.store.ListDocuments(ctx, "", "", "", "", false)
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

func (s *KBService) indexDocument(ctx context.Context, path, kind, scope, slug, content, sha string, ownerID int64, ownerName string) (store.DocumentRow, error) {
	if kind == "skill" {
		existingMap := map[string]bool{}
		prefix := fmt.Sprintf("skills/%s/%s", scope, slug)
		if entries, err := s.repo.WalkPrefix(prefix); err == nil {
			for _, e := range entries {
				existingMap[strings.TrimPrefix(e.RelPath, prefix+"/")] = true
			}
		}
		return s.indexSkillWithFiles(ctx, path, scope, slug, content, sha, existingMap, ownerID, ownerName)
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
		OwnerID:     ownerID,
		OwnerName:   ownerName,
		Visibility:  parsed.Visibility,
	}
	if err := s.store.UpsertDocument(ctx, row); err != nil {
		return row, err
	}
	return s.store.GetDocument(ctx, path, "", false)
}

func (s *KBService) indexSkillWithFiles(ctx context.Context, path, scope, slug, content, sha string, existingFiles map[string]bool, ownerID int64, ownerName string) (store.DocumentRow, error) {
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
		OwnerID:      ownerID,
		OwnerName:    ownerName,
		Visibility:   parsed.Visibility,
	}
	if err := s.store.UpsertDocument(ctx, row); err != nil {
		return row, err
	}
	return s.store.GetDocument(ctx, path, "", false)
}

func (s *KBService) reindexSkillPrefix(ctx context.Context, scope, slug, sha string, ownerID int64, ownerName string) (store.DocumentRow, error) {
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
		_ = s.store.UpsertSkillFile(ctx, buildSkillFileRow(scope, slug, rel, e))
	}
	if skillMD == "" {
		return store.DocumentRow{}, errors.New("SKILL.md missing in skill bundle")
	}
	return s.indexSkillWithFiles(ctx, prefix+"/SKILL.md", scope, slug, skillMD, sha, existingMap, ownerID, ownerName)
}

func buildSkillFileRow(scope, slug, rel string, f gitrepo.FileEntry) store.SkillFileRow {
	if ptr, ok := gitrepo.ParseBinaryPointer(f.Content); ok {
		return store.SkillFileRow{
			SkillSlug:   slug,
			Scope:       scope,
			RelPath:     rel,
			FileType:    detectFileType(rel, true),
			SizeBytes:   ptr.SizeBytes,
			SHA256:      ptr.SHA256,
			Executable:  ptr.Executable,
			IsBinary:    true,
			ContentType: ptr.ContentType,
			StorageMode: "minio",
			StorageKey:  ptr.StorageKey,
		}
	}
	isBin := isBinaryPayload(rel, f.Content)
	return store.SkillFileRow{
		SkillSlug:   slug,
		Scope:       scope,
		RelPath:     rel,
		FileType:    detectFileType(rel, isBin),
		SizeBytes:   f.SizeBytes,
		SHA256:      f.SHA256,
		Executable:  f.Executable,
		IsBinary:    isBin,
		ContentType: detectContentType(rel, f.Content),
		StorageMode: "git",
	}
}

func isBinaryPayload(relPath string, data []byte) bool {
	ext := strings.ToLower(filepath.Ext(relPath))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".pdf", ".zip", ".gz", ".tar", ".tgz", ".wasm", ".bin", ".exe", ".so", ".dylib", ".dll", ".o", ".a":
		return true
	}
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	return !utf8.Valid(sample)
}

func detectContentType(relPath string, data []byte) string {
	switch strings.ToLower(filepath.Ext(relPath)) {
	case ".md", ".mdx":
		return "text/markdown"
	case ".sh", ".bash":
		return "text/x-shellscript"
	case ".py":
		return "text/x-python"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "text/yaml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".svg":
		return "image/svg+xml"
	case ".wasm":
		return "application/wasm"
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "text/plain"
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

func detectFileType(relPath string, isBin bool) string {
	ext := strings.ToLower(filepath.Ext(relPath))
	switch ext {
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
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return "image"
	}
	if isBin {
		return "binary"
	}
	return "text"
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
		OwnerId:      d.OwnerID,
		OwnerName:    d.OwnerName,
		Visibility:   d.Visibility,
		UpdatedAt:    d.UpdatedAt.Format(time.RFC3339),
	}
}

func toProtoTreeNodes(in []*store.TreeNode) []*kbv1.TreeNode {
	out := make([]*kbv1.TreeNode, 0, len(in))
	for _, n := range in {
		out = append(out, &kbv1.TreeNode{
			Name:       n.Name,
			Path:       n.Path,
			NodeType:   n.NodeType,
			Kind:       n.Kind,
			Scope:      n.Scope,
			Slug:       n.Slug,
			Delivery:   n.Delivery,
			Title:      n.Title,
			Summary:    n.Summary,
			Tags:       n.Tags,
			LintCount:  n.LintCount,
			Visibility: n.Visibility,
			OwnerId:    n.OwnerID,
			OwnerName:  n.OwnerName,
			Children:   toProtoTreeNodes(n.Children),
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

func toProtoUser(u store.UserRow) *kbv1.UserInfo {
	return &kbv1.UserInfo{
		Id:          u.ID,
		Username:    u.Username,
		DisplayName: u.DisplayName,
		Role:        u.Role,
		Status:      u.Status,
		CreatedAt:   u.CreatedAt.Format(time.RFC3339),
		UpdatedAt:   u.UpdatedAt.Format(time.RFC3339),
	}
}

func toProtoToken(t store.APITokenRow) *kbv1.APITokenInfo {
	var exp, used, rev string
	if t.ExpiresAt != nil {
		exp = t.ExpiresAt.Format(time.RFC3339)
	}
	if t.LastUsedAt != nil {
		used = t.LastUsedAt.Format(time.RFC3339)
	}
	if t.RevokedAt != nil {
		rev = t.RevokedAt.Format(time.RFC3339)
	}
	return &kbv1.APITokenInfo{
		Id:          t.ID,
		UserId:      t.UserID,
		Name:        t.Name,
		TokenPrefix: t.TokenPrefix,
		Scopes:      t.Scopes,
		ExpiresAt:   exp,
		LastUsedAt:  used,
		RevokedAt:   rev,
		CreatedAt:   t.CreatedAt.Format(time.RFC3339),
	}
}
