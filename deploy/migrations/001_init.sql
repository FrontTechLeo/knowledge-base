-- Knowledge Base & Agent Skill Hub schema (MySQL 8.0+)
CREATE DATABASE IF NOT EXISTS knowledge_base
  CHARACTER SET utf8mb4
  COLLATE utf8mb4_unicode_ci;

USE knowledge_base;

CREATE TABLE IF NOT EXISTS documents (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  path VARCHAR(512) NOT NULL,
  kind VARCHAR(32) NOT NULL COMMENT 'skill | kb',
  slug VARCHAR(255) NOT NULL DEFAULT '',
  scope VARCHAR(64) NOT NULL DEFAULT 'knowledge' COMMENT 'personal | external | knowledge',
  delivery VARCHAR(32) NOT NULL DEFAULT 'local' COMMENT 'local | mcp-only',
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS skill_files (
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS external_sources (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  slug VARCHAR(255) NOT NULL,
  repo_url VARCHAR(1024) NOT NULL,
  branch VARCHAR(128) NOT NULL DEFAULT 'main',
  subdir VARCHAR(512) NOT NULL DEFAULT '.',
  pinned_sha VARCHAR(64) NOT NULL DEFAULT '',
  latest_sha VARCHAR(64) NOT NULL DEFAULT '',
  sync_mode VARCHAR(32) NOT NULL DEFAULT 'readonly' COMMENT 'readonly | forked',
  status VARCHAR(32) NOT NULL DEFAULT 'synced' COMMENT 'synced | update_available | error | forked',
  last_error TEXT NOT NULL,
  last_checked_at DATETIME(3) NULL DEFAULT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_ext_slug (slug)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS sync_audits (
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
