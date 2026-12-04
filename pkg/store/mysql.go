package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	_ "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"knowledge-base/pkg/linter"
)

var (
	ErrNotFound           = errors.New("record not found")
	ErrForbidden          = errors.New("forbidden: private resource requires authentication")
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUserDisabled       = errors.New("account is disabled")
	ErrTokenInvalid       = errors.New("invalid or revoked API token")
)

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
	OwnerID      int64
	OwnerName    string
	Visibility   string // public | private
	UpdatedAt    time.Time
}

// SkillFileRow maps to the skill_files table.
type SkillFileRow struct {
	ID          int64
	SkillSlug   string
	Scope       string
	RelPath     string
	FileType    string
	SizeBytes   int64
	SHA256      string
	Executable  bool
	IsBinary    bool
	ContentType string
	StorageMode string // git | minio
	StorageKey  string
	UpdatedAt   time.Time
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

// UserRow maps to the users table.
type UserRow struct {
	ID           int64
	Username     string
	DisplayName  string
	PasswordHash string
	Role         string // admin | editor | viewer
	Status       string // active | disabled
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// APITokenRow maps to the api_tokens table.
type APITokenRow struct {
	ID          int64
	UserID      int64
	Name        string
	TokenPrefix string
	Scopes      string // read | read_write
	ExpiresAt   *time.Time
	LastUsedAt  *time.Time
	RevokedAt   *time.Time
	CreatedAt   time.Time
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
	Name       string      `json:"name"`
	Path       string      `json:"path"`
	NodeType   string      `json:"node_type"` // dir | skill | doc
	Kind       string      `json:"kind"`
	Scope      string      `json:"scope"`
	Slug       string      `json:"slug"`
	Delivery   string      `json:"delivery"`
	Title      string      `json:"title"`
	Summary    string      `json:"summary"`
	Tags       []string    `json:"tags"`
	LintCount  int32       `json:"lint_count"`
	Visibility string      `json:"visibility"`
	OwnerID    int64       `json:"owner_id"`
	OwnerName  string      `json:"owner_name"`
	Children   []*TreeNode `json:"children"`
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
			owner_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
			owner_name VARCHAR(64) NOT NULL DEFAULT 'admin',
			visibility VARCHAR(16) NOT NULL DEFAULT 'private',
			updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
			UNIQUE KEY uk_path (path),
			KEY idx_kind_scope (kind, scope),
			KEY idx_slug (slug),
			KEY idx_visibility (visibility),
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
			is_binary TINYINT(1) NOT NULL DEFAULT 0,
			content_type VARCHAR(128) NOT NULL DEFAULT 'text/plain',
			storage_mode VARCHAR(16) NOT NULL DEFAULT 'git',
			storage_key VARCHAR(512) NOT NULL DEFAULT '',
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
		`CREATE TABLE IF NOT EXISTS users (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			username VARCHAR(64) NOT NULL,
			display_name VARCHAR(128) NOT NULL DEFAULT '',
			password_hash VARCHAR(255) NOT NULL,
			role VARCHAR(32) NOT NULL DEFAULT 'viewer',
			status VARCHAR(32) NOT NULL DEFAULT 'active',
			created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
			updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
			UNIQUE KEY uk_username (username)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS api_tokens (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			user_id BIGINT UNSIGNED NOT NULL,
			name VARCHAR(128) NOT NULL,
			token_prefix VARCHAR(32) NOT NULL,
			token_hash VARCHAR(64) NOT NULL,
			scopes VARCHAR(32) NOT NULL DEFAULT 'read',
			expires_at DATETIME(3) NULL DEFAULT NULL,
			last_used_at DATETIME(3) NULL DEFAULT NULL,
			revoked_at DATETIME(3) NULL DEFAULT NULL,
			created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
			UNIQUE KEY uk_token_hash (token_hash),
			KEY idx_user_id (user_id)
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

	// Idempotent column backfills for pre-existing tables
	colMigrations := []struct {
		table string
		col   string
		ddl   string
	}{
		{"documents", "owner_id", "ALTER TABLE documents ADD COLUMN owner_id BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER version_tag"},
		{"documents", "owner_name", "ALTER TABLE documents ADD COLUMN owner_name VARCHAR(64) NOT NULL DEFAULT 'admin' AFTER owner_id"},
		{"documents", "visibility", "ALTER TABLE documents ADD COLUMN visibility VARCHAR(16) NOT NULL DEFAULT 'private' AFTER owner_name, ADD KEY idx_visibility (visibility)"},
		{"skill_files", "is_binary", "ALTER TABLE skill_files ADD COLUMN is_binary TINYINT(1) NOT NULL DEFAULT 0 AFTER executable"},
		{"skill_files", "content_type", "ALTER TABLE skill_files ADD COLUMN content_type VARCHAR(128) NOT NULL DEFAULT 'text/plain' AFTER is_binary"},
		{"skill_files", "storage_mode", "ALTER TABLE skill_files ADD COLUMN storage_mode VARCHAR(16) NOT NULL DEFAULT 'git' AFTER content_type"},
		{"skill_files", "storage_key", "ALTER TABLE skill_files ADD COLUMN storage_key VARCHAR(512) NOT NULL DEFAULT '' AFTER storage_mode"},
	}
	for _, m := range colMigrations {
		var cnt int
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ?`, m.table, m.col).Scan(&cnt)
		if err == nil && cnt == 0 {
			if _, err2 := s.db.ExecContext(ctx, m.ddl); err2 != nil {
				return err2
			}
		}
	}
	return nil
}

// InvalidateTreeCache clears cached directory trees from Redis.
func (s *Store) InvalidateTreeCache(ctx context.Context) {
	if s.rdb == nil {
		return
	}
	_ = s.rdb.Del(ctx, "kb:tree:root:all", "kb:tree:root:public").Err()
}

// EnsureDefaultAdmin seeds the initial admin user if no admin account exists yet.
func (s *Store) EnsureDefaultAdmin(ctx context.Context, username, password string) error {
	if username == "" {
		username = "admin"
	}
	if password == "" {
		password = "admin123"
	}
	var cnt int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT IGNORE INTO users (username, display_name, password_hash, role, status) VALUES (?, 'Administrator', ?, 'admin', 'active')`,
		username, string(hash))
	return err
}

// AuthenticateUser verifies username & password and returns the user if active.
func (s *Store) AuthenticateUser(ctx context.Context, username, password string) (UserRow, error) {
	var u UserRow
	err := s.db.QueryRowContext(ctx, `SELECT id, username, display_name, password_hash, role, status, created_at, updated_at FROM users WHERE username = ? LIMIT 1`, strings.TrimSpace(username)).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &u.Status, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrInvalidCredentials
	}
	if err != nil {
		return u, err
	}
	if u.Status != "active" {
		return u, ErrUserDisabled
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
		return UserRow{}, ErrInvalidCredentials
	}
	return u, nil
}

// GetUserByID fetches a user by primary ID.
func (s *Store) GetUserByID(ctx context.Context, id int64) (UserRow, error) {
	var u UserRow
	err := s.db.QueryRowContext(ctx, `SELECT id, username, display_name, password_hash, role, status, created_at, updated_at FROM users WHERE id = ? LIMIT 1`, id).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &u.Status, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

// ListUsers lists all users ordered by ID.
func (s *Store) ListUsers(ctx context.Context) ([]UserRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, username, display_name, role, status, created_at, updated_at FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserRow
	for rows.Next() {
		var u UserRow
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.Status, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CreateUser creates a new team account with hashed password.
func (s *Store) CreateUser(ctx context.Context, username, displayName, password, role string) (UserRow, error) {
	username = strings.TrimSpace(username)
	if username == "" || len(password) < 6 {
		return UserRow{}, fmt.Errorf("username required and password must be at least 6 chars")
	}
	if role != "admin" && role != "editor" && role != "viewer" {
		return UserRow{}, fmt.Errorf("invalid role %q", role)
	}
	if displayName == "" {
		displayName = username
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return UserRow{}, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO users (username, display_name, password_hash, role, status) VALUES (?, ?, ?, ?, 'active')`,
		username, displayName, string(hash), role)
	if err != nil {
		return UserRow{}, err
	}
	id, _ := res.LastInsertId()
	return s.GetUserByID(ctx, id)
}

// UpdateUser updates role, status, display name, or password for a user.
func (s *Store) UpdateUser(ctx context.Context, id int64, displayName, role, status, newPassword string) (UserRow, error) {
	existing, err := s.GetUserByID(ctx, id)
	if err != nil {
		return UserRow{}, err
	}
	if displayName != "" {
		existing.DisplayName = strings.TrimSpace(displayName)
	}
	if role != "" {
		if role != "admin" && role != "editor" && role != "viewer" {
			return UserRow{}, fmt.Errorf("invalid role %q", role)
		}
		existing.Role = role
	}
	if status != "" {
		if status != "active" && status != "disabled" {
			return UserRow{}, fmt.Errorf("invalid status %q", status)
		}
		existing.Status = status
	}
	if newPassword != "" {
		if len(newPassword) < 6 {
			return UserRow{}, fmt.Errorf("password must be at least 6 chars")
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
		if err != nil {
			return UserRow{}, err
		}
		existing.PasswordHash = string(hash)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE users SET display_name = ?, role = ?, status = ?, password_hash = ? WHERE id = ?`,
		existing.DisplayName, existing.Role, existing.Status, existing.PasswordHash, id)
	if err != nil {
		return UserRow{}, err
	}
	return s.GetUserByID(ctx, id)
}

// ChangeOwnPassword verifies oldPassword and updates to newPassword.
func (s *Store) ChangeOwnPassword(ctx context.Context, userID int64, oldPassword, newPassword string) error {
	if len(newPassword) < 6 {
		return fmt.Errorf("new password must be at least 6 chars")
	}
	u, err := s.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(oldPassword)); err != nil {
		return ErrInvalidCredentials
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, string(hash), userID)
	return err
}

// CreateAPIToken generates a new kb_pat_ token, storing only its SHA-256 hash.
func (s *Store) CreateAPIToken(ctx context.Context, userID int64, name, scopes string, expiresDays int) (APITokenRow, string, error) {
	u, err := s.GetUserByID(ctx, userID)
	if err != nil {
		return APITokenRow{}, "", err
	}
	if scopes != "read" && scopes != "read_write" {
		scopes = "read"
	}
	if u.Role == "viewer" {
		scopes = "read"
	}
	rawBytes := make([]byte, 24)
	if _, err := rand.Read(rawBytes); err != nil {
		return APITokenRow{}, "", err
	}
	plaintext := "kb_pat_" + hex.EncodeToString(rawBytes)
	prefix := plaintext[:15]
	sum := sha256.Sum256([]byte(plaintext))
	hashHex := hex.EncodeToString(sum[:])

	var exp *time.Time
	if expiresDays > 0 {
		t := time.Now().Add(time.Duration(expiresDays) * 24 * time.Hour)
		exp = &t
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO api_tokens (user_id, name, token_prefix, token_hash, scopes, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		userID, strings.TrimSpace(name), prefix, hashHex, scopes, exp)
	if err != nil {
		return APITokenRow{}, "", err
	}
	id, _ := res.LastInsertId()
	tok := APITokenRow{
		ID:          id,
		UserID:      userID,
		Name:        strings.TrimSpace(name),
		TokenPrefix: prefix,
		Scopes:      scopes,
		ExpiresAt:   exp,
		CreatedAt:   time.Now(),
	}
	return tok, plaintext, nil
}

// ValidateAPIToken verifies a raw bearer token and returns the owning active user and scopes.
func (s *Store) ValidateAPIToken(ctx context.Context, rawToken string) (UserRow, string, int64, error) {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawToken)))
	hashHex := hex.EncodeToString(sum[:])

	var tokID, userID int64
	var scopes string
	var exp, rev sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT id, user_id, scopes, expires_at, revoked_at FROM api_tokens WHERE token_hash = ? LIMIT 1`, hashHex).
		Scan(&tokID, &userID, &scopes, &exp, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return UserRow{}, "", 0, ErrTokenInvalid
	}
	if err != nil {
		return UserRow{}, "", 0, err
	}
	if rev.Valid {
		return UserRow{}, "", 0, ErrTokenInvalid
	}
	if exp.Valid && time.Now().After(exp.Time) {
		return UserRow{}, "", 0, ErrTokenInvalid
	}
	u, err := s.GetUserByID(ctx, userID)
	if err != nil {
		return UserRow{}, "", 0, ErrTokenInvalid
	}
	if u.Status != "active" {
		return UserRow{}, "", 0, ErrUserDisabled
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = NOW(3) WHERE id = ?`, tokID)
	return u, scopes, tokID, nil
}

// ListAPITokens lists tokens belonging to userID.
func (s *Store) ListAPITokens(ctx context.Context, userID int64) ([]APITokenRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, user_id, name, token_prefix, scopes, expires_at, last_used_at, revoked_at, created_at FROM api_tokens WHERE user_id = ? ORDER BY id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APITokenRow
	for rows.Next() {
		var t APITokenRow
		var exp, used, rev sql.NullTime
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.TokenPrefix, &t.Scopes, &exp, &used, &rev, &t.CreatedAt); err != nil {
			return nil, err
		}
		if exp.Valid {
			v := exp.Time
			t.ExpiresAt = &v
		}
		if used.Valid {
			v := used.Time
			t.LastUsedAt = &v
		}
		if rev.Valid {
			v := rev.Time
			t.RevokedAt = &v
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeAPIToken revokes a token owned by userID (or any token if userID == 0).
func (s *Store) RevokeAPIToken(ctx context.Context, id, userID int64) (bool, error) {
	var res sql.Result
	var err error
	if userID > 0 {
		res, err = s.db.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = NOW(3) WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, id, userID)
	} else {
		res, err = s.db.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = NOW(3) WHERE id = ? AND revoked_at IS NULL`, id)
	}
	if err != nil {
		return false, err
	}
	aff, _ := res.RowsAffected()
	return aff > 0, nil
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
	if doc.Visibility != "public" {
		doc.Visibility = "private"
	}
	if doc.OwnerName == "" {
		doc.OwnerName = "admin"
	}
	tagsJSON, _ := json.Marshal(doc.Tags)
	lintJSON, _ := json.Marshal(doc.LintWarnings)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO documents (path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, owner_id, owner_name, visibility)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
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
			version_tag = IF(VALUES(version_tag) <> '', VALUES(version_tag), version_tag),
			owner_id = IF(owner_id = 0 AND VALUES(owner_id) > 0, VALUES(owner_id), owner_id),
			owner_name = IF(owner_name = 'admin' AND VALUES(owner_name) <> '' AND VALUES(owner_name) <> 'admin', VALUES(owner_name), owner_name),
			visibility = VALUES(visibility)
	`, doc.Path, doc.Kind, doc.Slug, doc.Scope, doc.Delivery, doc.Title, doc.Description, string(tagsJSON), doc.Summary, doc.ContentMD, doc.LineCount, string(lintJSON), doc.GitSHA, doc.VersionTag, doc.OwnerID, doc.OwnerName, doc.Visibility)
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

// GetDocument fetches a document by exact path or by skill slug. Enforces publicOnly if set.
func (s *Store) GetDocument(ctx context.Context, path string, slug string, publicOnly bool) (DocumentRow, error) {
	const cols = `id, path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, owner_id, owner_name, visibility, updated_at`
	var row *sql.Row
	if path != "" {
		row = s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM documents WHERE path = ? LIMIT 1`, path)
	} else {
		row = s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM documents WHERE kind = 'skill' AND slug = ? ORDER BY FIELD(scope, 'personal', 'external') LIMIT 1`, slug)
	}
	d, err := scanDocumentRow(row)
	if err != nil {
		return d, err
	}
	if publicOnly && d.Visibility != "public" {
		return DocumentRow{}, ErrForbidden
	}
	return d, nil
}

// ListDocuments returns filtered document summaries and metadata.
func (s *Store) ListDocuments(ctx context.Context, kind, scope, tag, prefix string, publicOnly bool) ([]DocumentRow, error) {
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
	if publicOnly {
		where = append(where, "visibility = 'public'")
	}

	q := `SELECT id, path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, owner_id, owner_name, visibility, updated_at FROM documents`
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
	binInt := 0
	if f.IsBinary {
		binInt = 1
	}
	if f.ContentType == "" {
		f.ContentType = "text/plain"
	}
	if f.StorageMode == "" {
		f.StorageMode = "git"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO skill_files (skill_slug, scope, rel_path, file_type, size_bytes, sha256, executable, is_binary, content_type, storage_mode, storage_key)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			file_type = VALUES(file_type),
			size_bytes = VALUES(size_bytes),
			sha256 = VALUES(sha256),
			executable = VALUES(executable),
			is_binary = VALUES(is_binary),
			content_type = VALUES(content_type),
			storage_mode = VALUES(storage_mode),
			storage_key = VALUES(storage_key)
	`, f.SkillSlug, f.Scope, f.RelPath, f.FileType, f.SizeBytes, f.SHA256, execInt, binInt, f.ContentType, f.StorageMode, f.StorageKey)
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

// GetSkillFileRow reads metadata for one file in a skill bundle.
func (s *Store) GetSkillFileRow(ctx context.Context, scope, slug, relPath string) (SkillFileRow, error) {
	var r SkillFileRow
	var execInt, binInt int
	err := s.db.QueryRowContext(ctx, `SELECT id, skill_slug, scope, rel_path, file_type, size_bytes, sha256, executable, is_binary, content_type, storage_mode, storage_key, updated_at FROM skill_files WHERE scope = ? AND skill_slug = ? AND rel_path = ? LIMIT 1`,
		scope, slug, relPath).Scan(&r.ID, &r.SkillSlug, &r.Scope, &r.RelPath, &r.FileType, &r.SizeBytes, &r.SHA256, &execInt, &binInt, &r.ContentType, &r.StorageMode, &r.StorageKey, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	r.Executable = execInt != 0
	r.IsBinary = binInt != 0
	return r, nil
}

// ListSkillFiles returns all indexed files for a skill.
func (s *Store) ListSkillFiles(ctx context.Context, scope, slug string) ([]SkillFileRow, error) {
	q := `SELECT id, skill_slug, scope, rel_path, file_type, size_bytes, sha256, executable, is_binary, content_type, storage_mode, storage_key, updated_at FROM skill_files WHERE skill_slug = ?`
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
		var execInt, binInt int
		if err := rows.Scan(&r.ID, &r.SkillSlug, &r.Scope, &r.RelPath, &r.FileType, &r.SizeBytes, &r.SHA256, &execInt, &binInt, &r.ContentType, &r.StorageMode, &r.StorageKey, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Executable = execInt != 0
		r.IsBinary = binInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// SearchDocuments performs MySQL 8.0 ngram FULLTEXT search and falls back to parameterized LIKE for short/edge queries.
func (s *Store) SearchDocuments(ctx context.Context, query, kind, scope, tag, domain string, topK int, publicOnly bool) ([]SearchHit, string, error) {
	if topK <= 0 || topK > 50 {
		topK = 15
	}
	query = strings.TrimSpace(query)
	if query == "" {
		docs, err := s.ListDocuments(ctx, kind, scope, tag, domainPrefix(domain), publicOnly)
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
	if publicOnly {
		filters = append(filters, "visibility = 'public'")
	}

	if utf8.RuneCountInString(query) >= 2 {
		args := []any{query, query}
		args = append(args, filterArgs...)
		args = append(args, topK)

		whereClause := "MATCH(title, description, summary, content_md) AGAINST (? IN NATURAL LANGUAGE MODE)"
		if len(filters) > 0 {
			whereClause += " AND " + strings.Join(filters, " AND ")
		}

		q := fmt.Sprintf(`
			SELECT id, path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, owner_id, owner_name, visibility, updated_at,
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

	likePattern := "%" + escapeLike(query) + "%"
	args := []any{likePattern, likePattern, likePattern, likePattern, likePattern}
	args = append(args, filterArgs...)
	args = append(args, topK)

	whereClause := `(title LIKE ? ESCAPE '\\' OR slug LIKE ? ESCAPE '\\' OR path LIKE ? ESCAPE '\\' OR description LIKE ? ESCAPE '\\' OR content_md LIKE ? ESCAPE '\\')`
	if len(filters) > 0 {
		whereClause += " AND " + strings.Join(filters, " AND ")
	}
	q := fmt.Sprintf(`
		SELECT id, path, kind, slug, scope, delivery, title, description, tags, summary, content_md, line_count, lint_warnings, git_sha, version_tag, owner_id, owner_name, visibility, updated_at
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

// GetTree constructs the hierarchical tree of skills and KB docs, caching full root trees in Redis.
func (s *Store) GetTree(ctx context.Context, pathFilter string, depth int, publicOnly bool) ([]*TreeNode, int32, int32, error) {
	cacheKey := "kb:tree:root:all"
	if publicOnly {
		cacheKey = "kb:tree:root:public"
	}
	if pathFilter == "" && depth <= 0 && s.rdb != nil {
		if raw, err := s.rdb.Get(ctx, cacheKey).Bytes(); err == nil && len(raw) > 0 {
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

	docs, err := s.ListDocuments(ctx, "", "", "", pathFilter, publicOnly)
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
					child.Visibility = d.Visibility
					child.OwnerID = d.OwnerID
					child.OwnerName = d.OwnerName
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
		_ = s.rdb.Set(ctx, cacheKey, payload, 30*time.Second).Err()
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
	err := r.Scan(&d.ID, &d.Path, &d.Kind, &d.Slug, &d.Scope, &d.Delivery, &d.Title, &d.Description, &tagsRaw, &d.Summary, &d.ContentMD, &d.LineCount, &lintRaw, &d.GitSHA, &d.VersionTag, &d.OwnerID, &d.OwnerName, &d.Visibility, &d.UpdatedAt)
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
	err := r.Scan(&d.ID, &d.Path, &d.Kind, &d.Slug, &d.Scope, &d.Delivery, &d.Title, &d.Description, &tagsRaw, &d.Summary, &d.ContentMD, &d.LineCount, &lintRaw, &d.GitSHA, &d.VersionTag, &d.OwnerID, &d.OwnerName, &d.Visibility, &d.UpdatedAt, &score)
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
