package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	_ "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"

	"knowledge-base/pkg/linter"
)

var ErrNotFound = errors.New("record not found")

// Store wraps MySQL 8.0 persistence and Redis caching.
type Store struct {
	db  *sql.DB
	rdb *redis.Client
}

// DocumentRow maps to the documents table.
type DocumentRow struct {
	ID           int64
	Path         string
	Kind         string // skill | kb
	Slug         string
	Scope        string // personal | external | knowledge
	Delivery     string // local | mcp-only
	Title        string
	Description  string
	Tags         []string
	Summary      string
	ContentMD    string
	LineCount    int32
	LintWarnings []linter.Warning
	GitSHA       string
	VersionTag   string
	UpdatedAt    time.Time
}

// SkillFileRow maps to the skill_files table.
type SkillFileRow struct {
	ID         int64
	SkillSlug  string
	Scope      string
	RelPath    string
	FileType   string
	SizeBytes  int64
	SHA256     string
	Executable bool
	UpdatedAt  time.Time
}

// ExternalSourceRow maps to the external_sources table.
type ExternalSourceRow struct {
	ID            int64
	Slug          string
	RepoURL       string
	Branch        string
	Subdir        string
	PinnedSHA     string
	LatestSHA     string
	SyncMode      string
	Status        string
	LastError     string
	LastCheckedAt *time.Time
	UpdatedAt     time.Time
}

// AuditLogRow maps to the sync_audits table.
type AuditLogRow struct {
	ID         int64
	Actor      string
	Action     string
	TargetPath string
	CommitSHA  string
	Status     string
	Detail     string
	CreatedAt  time.Time
}

// SearchHit represents a scored document hit with snippet.
type SearchHit struct {
	Document DocumentRow
	Score    float64
	Snippet  string
}

// TreeNode represents a hierarchical folder, skill, or KB document node.
type TreeNode struct {
	Name      string      `json:"name"`
	Path      string      `json:"path"`
	NodeType  string      `json:"node_type"` // dir | skill | doc
	Kind      string      `json:"kind"`
	Scope     string      `json:"scope"`
	Slug      string      `json:"slug"`
	Delivery  string      `json:"delivery"`
	Title     string      `json:"title"`
	Summary   string      `json:"summary"`
	Tags      []string    `json:"tags"`
	LintCount int32       `json:"lint_count"`
	Children  []*TreeNode `json:"children"`
}

// New opens a MySQL connection pool, ensures schema exists, and attaches an optional Redis client.
func New(dsn string, rdb *redis.Client) (*Store, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(15 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("mysql ping: %w", err)
	}

	s := &Store{db: db, rdb: rdb}
	if err := s.ensureSchema(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ensure schema: %w", err)
	}
	return s, nil
}

// Close closes the underlying database pool.
func (s *Store) Close() error {
	return s.db.Close()
}

// Ping verifies MySQL connectivity.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func (s *Store) ensureSchema(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS documents (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			path VARCHAR(512) NOT NULL,
			kind VARCHAR(32) NOT NULL,
			slug VARCHAR(255) NOT NULL DEFAULT '',
			scope VARCHAR(64) NOT NULL DEFAULT 'knowledge',
			delivery VARCHAR(32) NOT NULL DEFAULT 'local',
			title VARCHAR(255) NOT NULL DEFAULT '',
			description TEXT NOT NULL,
			tags JSON NOT NULL,
			summary TEXT NOT NULL,
			content_md MEDIUMTEXT NOT NULL,
			line_count INT NOT NULL DEFAULT 0,
			lint_warnings JSON NOT NULL,
			git_sha VARCHAR(64) NOT NULL DEFAULT '',
			version_tag VARCHAR(64) NOT NULL DEFAULT '',
			updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
			UNIQUE KEY uk_path (path),
			KEY idx_kind_scope (kind, scope),
			KEY idx_slug (slug),
			FULLTEXT KEY ft_doc (title, description, summary, content_md) WITH PARSER ngram
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS skill_files (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			skill_slug VARCHAR(160) NOT NULL,
			scope VARCHAR(32) NOT NULL DEFAULT 'personal',
			rel_path VARCHAR(384) NOT NULL,
			file_type VARCHAR(64) NOT NULL DEFAULT 'text',
			size_bytes BIGINT NOT NULL DEFAULT 0,
			sha256 VARCHAR(64) NOT NULL DEFAULT '',
			executable TINYINT(1) NOT NULL DEFAULT 0,
			updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
			UNIQUE KEY uk_skill_file (scope, skill_slug, rel_path),
			KEY idx_skill_slug (skill_slug)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS external_sources (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			slug VARCHAR(255) NOT NULL,
			repo_url VARCHAR(1024) NOT NULL,
			branch VARCHAR(128) NOT NULL DEFAULT 'main',
			subdir VARCHAR(512) NOT NULL DEFAULT '.',
			pinned_sha VARCHAR(64) NOT NULL DEFAULT '',
			latest_sha VARCHAR(64) NOT NULL DEFAULT '',
			sync_mode VARCHAR(32) NOT NULL DEFAULT 'readonly',
			status VARCHAR(32) NOT NULL DEFAULT 'synced',
			last_error TEXT NOT NULL,
			last_checked_at DATETIME(3) NULL DEFAULT NULL,
			created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
			updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
			UNIQUE KEY uk_ext_slug (slug)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS sync_audits (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			actor VARCHAR(128) NOT NULL DEFAULT 'web',
			action VARCHAR(64) NOT NULL,
			target_path VARCHAR(512) NOT NULL DEFAULT '',
			commit_sha VARCHAR(64) NOT NULL DEFAULT '',
			status VARCHAR(32) NOT NULL DEFAULT 'ok',
			detail TEXT NOT NULL,
			created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
			KEY idx_created_at (created_at),
			KEY idx_action (action)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// InvalidateTreeCache clears cached directory trees from Redis.
func (s *Store) InvalidateTreeCache(ctx context.Context) {
	if s.rdb == nil {
		return
	}
	_ = s.rdb.Del(ctx, "kb:tree:root").Err()
}

// CountDocuments returns the number of indexed documents.
func (s *Store) CountDocuments(ctx context.Context) (int64, error) {
	var cnt int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents`).Scan(&cnt)
	return cnt, err
}

// UpsertDocument inserts or updates a document index row.
func (s *Store) UpsertDocument(ctx context.Context, doc DocumentRow) error {
	if doc.Tags == nil {
		doc.Tags = []string{}
	}
	if doc.LintWarnings == nil {
		doc.LintWarnings = []linter.Warning{}
	}
	tagsJSON, _ := json.Marshal(doc.Tags)
	lintJSON, _ := json.Marshal(doc.LintWarnings)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO documents (path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			kind = VALUES(kind),
			slug = VALUES(slug),
			scope = VALUES(scope),
			delivery = VALUES(delivery),
			title = VALUES(title),
			description = VALUES(description),
			tags = VALUES(tags),
			summary = VALUES(summary),
			content_md = VALUES(content_md),
			line_count = VALUES(line_count),
			lint_warnings = VALUES(lint_warnings),
			git_sha = VALUES(git_sha),
			version_tag = IF(VALUES(version_tag) <> '', VALUES(version_tag), version_tag)
	`, doc.Path, doc.Kind, doc.Slug, doc.Scope, doc.Delivery, doc.Title, doc.Description, string(tagsJSON), doc.Summary, doc.ContentMD, doc.LineCount, string(lintJSON), doc.GitSHA, doc.VersionTag)
	if err == nil {
		s.InvalidateTreeCache(ctx)
	}
	return err
}

// UpdateDocumentVersionTag updates the version_tag field for a skill document.
func (s *Store) UpdateDocumentVersionTag(ctx context.Context, path, tag string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE documents SET version_tag = ? WHERE path = ?`, tag, path)
	if err == nil {
		s.InvalidateTreeCache(ctx)
	}
	return err
}

// DeleteDocumentByPath removes a document index row (or prefix when deleting a skill dir).
func (s *Store) DeleteDocumentByPath(ctx context.Context, path string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM documents WHERE path = ? OR path LIKE ?`, path, path+"/%")
	if err == nil {
		s.InvalidateTreeCache(ctx)
	}
	return err
}

// GetDocument fetches a document by exact path or by skill slug.
func (s *Store) GetDocument(ctx context.Context, path string, slug string) (DocumentRow, error) {
	var row *sql.Row
	if path != "" {
		row = s.db.QueryRowContext(ctx, `SELECT id, path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, updated_at FROM documents WHERE path = ? LIMIT 1`, path)
	} else {
		row = s.db.QueryRowContext(ctx, `SELECT id, path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, updated_at FROM documents WHERE kind = 'skill' AND slug = ? ORDER BY FIELD(scope, 'personal', 'external') LIMIT 1`, slug)
	}
	return scanDocumentRow(row)
}

// ListDocuments returns filtered document summaries and metadata.
func (s *Store) ListDocuments(ctx context.Context, kind, scope, tag, prefix string) ([]DocumentRow, error) {
	var where []string
	var args []any
	if kind != "" {
		where = append(where, "kind = ?")
		args = append(args, kind)
	}
	if scope != "" {
		where = append(where, "scope = ?")
		args = append(args, scope)
	}
	if prefix != "" {
		where = append(where, "path LIKE ?")
		args = append(args, prefix+"%")
	}
	if tag != "" {
		where = append(where, "JSON_CONTAINS(tags, JSON_QUOTE(?))")
		args = append(args, tag)
	}

	q := `SELECT id, path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, updated_at FROM documents`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY path ASC"

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var docs []DocumentRow
	for rows.Next() {
		d, err := scanDocumentRow(rows)
		if err != nil {
			return nil, err
		}
		docs = append(docs, d)
	}
	return docs, rows.Err()
}

// UpsertSkillFile inserts or updates a file record belonging to a skill bundle.
func (s *Store) UpsertSkillFile(ctx context.Context, f SkillFileRow) error {
	execInt := 0
	if f.Executable {
		execInt = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO skill_files (skill_slug, scope, rel_path, file_type, size_bytes, sha256, executable)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			file_type = VALUES(file_type),
			size_bytes = VALUES(size_bytes),
			sha256 = VALUES(sha256),
			executable = VALUES(executable)
	`, f.SkillSlug, f.Scope, f.RelPath, f.FileType, f.SizeBytes, f.SHA256, execInt)
	return err
}

// DeleteSkillFile removes a single file record from skill_files.
func (s *Store) DeleteSkillFile(ctx context.Context, scope, slug, relPath string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM skill_files WHERE scope = ? AND skill_slug = ? AND rel_path = ?`, scope, slug, relPath)
	return err
}

// DeleteSkillFilesBySkill removes all files for a skill.
func (s *Store) DeleteSkillFilesBySkill(ctx context.Context, scope, slug string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM skill_files WHERE scope = ? AND skill_slug = ?`, scope, slug)
	return err
}

// ListSkillFiles returns all indexed files for a skill.
func (s *Store) ListSkillFiles(ctx context.Context, scope, slug string) ([]SkillFileRow, error) {
	q := `SELECT id, skill_slug, scope, rel_path, file_type, size_bytes, sha256, executable, updated_at FROM skill_files WHERE skill_slug = ?`
	args := []any{slug}
	if scope != "" {
		q += ` AND scope = ?`
		args = append(args, scope)
	}
	q += ` ORDER BY CASE WHEN rel_path = 'SKILL.md' THEN 0 ELSE 1 END, rel_path ASC`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SkillFileRow
	for rows.Next() {
		var r SkillFileRow
		var execInt int
		if err := rows.Scan(&r.ID, &r.SkillSlug, &r.Scope, &r.RelPath, &r.FileType, &r.SizeBytes, &r.SHA256, &execInt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Executable = execInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// SearchDocuments performs MySQL 8.0 ngram FULLTEXT search and falls back to parameterized LIKE for short/edge queries.
func (s *Store) SearchDocuments(ctx context.Context, query, kind, scope, tag, domain string, topK int) ([]SearchHit, string, error) {
	if topK <= 0 || topK > 50 {
		topK = 15
	}
	query = strings.TrimSpace(query)
	if query == "" {
		docs, err := s.ListDocuments(ctx, kind, scope, tag, domainPrefix(domain))
		if err != nil {
			return nil, "like", err
		}
		hits := make([]SearchHit, 0, minInt(len(docs), topK))
		for i, d := range docs {
			if i >= topK {
				break
			}
			hits = append(hits, SearchHit{Document: d, Score: 1.0, Snippet: d.Summary})
		}
		return hits, "like", nil
	}

	var filters []string
	var filterArgs []any
	if kind != "" {
		filters = append(filters, "kind = ?")
		filterArgs = append(filterArgs, kind)
	}
	if scope != "" {
		filters = append(filters, "scope = ?")
		filterArgs = append(filterArgs, scope)
	}
	if tag != "" {
		filters = append(filters, "JSON_CONTAINS(tags, JSON_QUOTE(?))")
		filterArgs = append(filterArgs, tag)
	}
	if pfx := domainPrefix(domain); pfx != "" {
		filters = append(filters, "path LIKE ?")
		filterArgs = append(filterArgs, pfx+"%")
	}

	// ngram parser requires >= 2 chars for meaningful tokens; fallback to LIKE if < 2 runes or FTS yields 0 rows.
	if utf8.RuneCountInString(query) >= 2 {
		args := []any{query, query}
		args = append(args, filterArgs...)
		args = append(args, topK)

		whereClause := "MATCH(title, description, summary, content_md) AGAINST (? IN NATURAL LANGUAGE MODE)"
		if len(filters) > 0 {
			whereClause += " AND " + strings.Join(filters, " AND ")
		}

		q := fmt.Sprintf(`
			SELECT id, path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, updated_at,
				   MATCH(title, description, summary, content_md) AGAINST (? IN NATURAL LANGUAGE MODE) AS score
			FROM documents
			WHERE %s
			ORDER BY score DESC, updated_at DESC
			LIMIT ?`, whereClause)

		rows, err := s.db.QueryContext(ctx, q, args...)
		if err == nil {
			defer rows.Close()
			var hits []SearchHit
			for rows.Next() {
				d, score, scanErr := scanSearchRow(rows)
				if scanErr != nil {
					break
				}
				hits = append(hits, SearchHit{
					Document: d,
					Score:    score,
					Snippet:  buildSnippet(d, query),
				})
			}
			if len(hits) > 0 {
				return hits, "ngram", nil
			}
		}
	}

	// Fallback LIKE search
	likePattern := "%" + escapeLike(query) + "%"
	args := []any{likePattern, likePattern, likePattern, likePattern, likePattern}
	args = append(args, filterArgs...)
	args = append(args, topK)

	whereClause := `(title LIKE ? ESCAPE '\\' OR slug LIKE ? ESCAPE '\\' OR path LIKE ? ESCAPE '\\' OR description LIKE ? ESCAPE '\\' OR content_md LIKE ? ESCAPE '\\')`
	if len(filters) > 0 {
		whereClause += " AND " + strings.Join(filters, " AND ")
	}
	q := fmt.Sprintf(`
		SELECT id, path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, updated_at
		FROM documents
		WHERE %s
		ORDER BY updated_at DESC
		LIMIT ?`, whereClause)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "like", err
	}
	defer rows.Close()

	var hits []SearchHit
	for rows.Next() {
		d, err := scanDocumentRow(rows)
		if err != nil {
			return nil, "like", err
		}
		hits = append(hits, SearchHit{
			Document: d,
			Score:    0.5,
			Snippet:  buildSnippet(d, query),
		})
	}
	return hits, "like", rows.Err()
}

// GetTree constructs the hierarchical tree of skills and KB docs, caching the full root tree in Redis.
func (s *Store) GetTree(ctx context.Context, pathFilter string, depth int) ([]*TreeNode, int32, int32, error) {
	if pathFilter == "" && depth <= 0 && s.rdb != nil {
		if raw, err := s.rdb.Get(ctx, "kb:tree:root").Bytes(); err == nil && len(raw) > 0 {
			var cached struct {
				Nodes       []*TreeNode `json:"nodes"`
				TotalSkills int32       `json:"total_skills"`
				TotalDocs   int32       `json:"total_docs"`
			}
			if json.Unmarshal(raw, &cached) == nil {
				return cached.Nodes, cached.TotalSkills, cached.TotalDocs, nil
			}
		}
	}

	docs, err := s.ListDocuments(ctx, "", "", "", pathFilter)
	if err != nil {
		return nil, 0, 0, err
	}

	root := &TreeNode{NodeType: "dir"}
	var totalSkills, totalDocs int32

	for _, d := range docs {
		if d.Kind == "skill" {
			totalSkills++
		} else {
			totalDocs++
		}
		parts := strings.Split(d.Path, "/")
		// For skills, collapse skills/<scope>/<slug>/SKILL.md into the skill node at skills/<scope>/<slug>
		if d.Kind == "skill" && len(parts) >= 4 && parts[len(parts)-1] == "SKILL.md" {
			parts = parts[:len(parts)-1]
		}
		curr := root
		var prefixParts []string
		for idx, seg := range parts {
			prefixParts = append(prefixParts, seg)
			currPath := strings.Join(prefixParts, "/")
			isLeaf := idx == len(parts)-1

			var child *TreeNode
			for _, c := range curr.Children {
				if c.Path == currPath {
					child = c
					break
				}
			}
			if child == nil {
				child = &TreeNode{
					Name:     seg,
					Path:     currPath,
					NodeType: "dir",
				}
				if isLeaf {
					if d.Kind == "skill" {
						child.NodeType = "skill"
					} else {
						child.NodeType = "doc"
					}
					child.Kind = d.Kind
					child.Scope = d.Scope
					child.Slug = d.Slug
					child.Delivery = d.Delivery
					child.Title = d.Title
					child.Summary = d.Summary
					child.Tags = d.Tags
					child.LintCount = int32(len(d.LintWarnings))
					child.Path = d.Path
				}
				curr.Children = append(curr.Children, child)
			}
			curr = child
		}
	}

	sortTree(root.Children)
	if depth > 0 {
		trimTreeDepth(root.Children, 1, depth)
	}

	if pathFilter == "" && depth <= 0 && s.rdb != nil {
		payload, _ := json.Marshal(map[string]any{
			"nodes":        root.Children,
			"total_skills": totalSkills,
			"total_docs":   totalDocs,
		})
		_ = s.rdb.Set(ctx, "kb:tree:root", payload, 30*time.Second).Err()
	}

	return root.Children, totalSkills, totalDocs, nil
}

func sortTree(nodes []*TreeNode) {
	sort.Slice(nodes, func(i, j int) bool {
		if (nodes[i].NodeType == "dir") != (nodes[j].NodeType == "dir") {
			return nodes[i].NodeType == "dir"
		}
		return nodes[i].Name < nodes[j].Name
	})
	for _, n := range nodes {
		if len(n.Children) > 0 {
			sortTree(n.Children)
		}
	}
}

func trimTreeDepth(nodes []*TreeNode, curDepth, maxDepth int) {
	for _, n := range nodes {
		if curDepth >= maxDepth {
			n.Children = nil
		} else if len(n.Children) > 0 {
			trimTreeDepth(n.Children, curDepth+1, maxDepth)
		}
	}
}

// ClearIndex truncates documents and skill_files inside a transaction before full reindex.
func (s *Store) ClearIndex(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM documents`); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM skill_files`); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.InvalidateTreeCache(ctx)
	return nil
}

// UpsertExternalSource saves or updates an external skill source record.
func (s *Store) UpsertExternalSource(ctx context.Context, src ExternalSourceRow) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO external_sources (slug, repo_url, branch, subdir, pinned_sha, latest_sha, sync_mode, status, last_error, last_checked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			repo_url = VALUES(repo_url),
			branch = VALUES(branch),
			subdir = VALUES(subdir),
			pinned_sha = VALUES(pinned_sha),
			latest_sha = VALUES(latest_sha),
			sync_mode = VALUES(sync_mode),
			status = VALUES(status),
			last_error = VALUES(last_error),
			last_checked_at = VALUES(last_checked_at)
	`, src.Slug, src.RepoURL, src.Branch, src.Subdir, src.PinnedSHA, src.LatestSHA, src.SyncMode, src.Status, src.LastError, src.LastCheckedAt)
	return err
}

// ListExternalSources lists all tracked external skill sources.
func (s *Store) ListExternalSources(ctx context.Context) ([]ExternalSourceRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, slug, repo_url, branch, subdir, pinned_sha, latest_sha, sync_mode, status, last_error, last_checked_at, updated_at FROM external_sources ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ExternalSourceRow
	for rows.Next() {
		var r ExternalSourceRow
		var checked sql.NullTime
		if err := rows.Scan(&r.ID, &r.Slug, &r.RepoURL, &r.Branch, &r.Subdir, &r.PinnedSHA, &r.LatestSHA, &r.SyncMode, &r.Status, &r.LastError, &checked, &r.UpdatedAt); err != nil {
			return nil, err
		}
		if checked.Valid {
			t := checked.Time
			r.LastCheckedAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetExternalSource fetches one external skill source by slug.
func (s *Store) GetExternalSource(ctx context.Context, slug string) (ExternalSourceRow, error) {
	var r ExternalSourceRow
	var checked sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT id, slug, repo_url, branch, subdir, pinned_sha, latest_sha, sync_mode, status, last_error, last_checked_at, updated_at FROM external_sources WHERE slug = ? LIMIT 1`, slug).
		Scan(&r.ID, &r.Slug, &r.RepoURL, &r.Branch, &r.Subdir, &r.PinnedSHA, &r.LatestSHA, &r.SyncMode, &r.Status, &r.LastError, &checked, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if checked.Valid {
		t := checked.Time
		r.LastCheckedAt = &t
	}
	return r, nil
}

// AddAuditLog records an operation or sync event.
func (s *Store) AddAuditLog(ctx context.Context, actor, action, targetPath, commitSHA, status, detail string) {
	if actor == "" {
		actor = "web"
	}
	if status == "" {
		status = "ok"
	}
	_, _ = s.db.ExecContext(ctx, `INSERT INTO sync_audits (actor, action, target_path, commit_sha, status, detail) VALUES (?, ?, ?, ?, ?, ?)`,
		actor, action, targetPath, commitSHA, status, detail)
}

// ListAuditLogs returns recent audit log entries.
func (s *Store) ListAuditLogs(ctx context.Context, limit int) ([]AuditLogRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, actor, action, target_path, commit_sha, status, detail, created_at FROM sync_audits ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditLogRow
	for rows.Next() {
		var r AuditLogRow
		if err := rows.Scan(&r.ID, &r.Actor, &r.Action, &r.TargetPath, &r.CommitSHA, &r.Status, &r.Detail, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDocumentRow(r rowScanner) (DocumentRow, error) {
	var d DocumentRow
	var tagsRaw, lintRaw []byte
	err := r.Scan(&d.ID, &d.Path, &d.Kind, &d.Slug, &d.Scope, &d.Delivery, &d.Title, &d.Description, &tagsRaw, &d.Summary, &d.ContentMD, &d.LineCount, &lintRaw, &d.GitSHA, &d.VersionTag, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	_ = json.Unmarshal(tagsRaw, &d.Tags)
	_ = json.Unmarshal(lintRaw, &d.LintWarnings)
	return d, nil
}

func scanSearchRow(r rowScanner) (DocumentRow, float64, error) {
	var d DocumentRow
	var tagsRaw, lintRaw []byte
	var score float64
	err := r.Scan(&d.ID, &d.Path, &d.Kind, &d.Slug, &d.Scope, &d.Delivery, &d.Title, &d.Description, &tagsRaw, &d.Summary, &d.ContentMD, &d.LineCount, &lintRaw, &d.GitSHA, &d.VersionTag, &d.UpdatedAt, &score)
	if err != nil {
		return d, 0, err
	}
	_ = json.Unmarshal(tagsRaw, &d.Tags)
	_ = json.Unmarshal(lintRaw, &d.LintWarnings)
	return d, score, nil
}

func domainPrefix(domain string) string {
	domain = strings.Trim(strings.TrimSpace(domain), "/")
	if domain == "" {
		return ""
	}
	if strings.HasPrefix(domain, "knowledge/") {
		return domain + "/"
	}
	return "knowledge/" + domain + "/"
}

func escapeLike(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(s)
}

func buildSnippet(d DocumentRow, query string) string {
	text := d.ContentMD
	lowerText := strings.ToLower(text)
	lowerQ := strings.ToLower(query)
	idx := strings.Index(lowerText, lowerQ)
	if idx < 0 {
		if d.Summary != "" {
			return d.Summary
		}
		return d.Description
	}
	byteStart := idx
	start := maxInt(0, byteStart-80)
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	end := minInt(len(text), byteStart+len(query)+140)
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	snip := strings.ReplaceAll(strings.TrimSpace(text[start:end]), "\n", " ")
	if start > 0 {
		snip = "..." + snip
	}
	if end < len(text) {
		snip += "..."
	}
	return snip
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
