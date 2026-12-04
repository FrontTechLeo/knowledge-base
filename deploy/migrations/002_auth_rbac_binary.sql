USE knowledge_base;

CREATE TABLE IF NOT EXISTS users (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  username VARCHAR(64) NOT NULL,
  display_name VARCHAR(128) NOT NULL DEFAULT '',
  password_hash VARCHAR(255) NOT NULL,
  role VARCHAR(32) NOT NULL DEFAULT 'viewer' COMMENT 'admin | editor | viewer',
  status VARCHAR(32) NOT NULL DEFAULT 'active' COMMENT 'active | disabled',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_username (username)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS api_tokens (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  user_id BIGINT UNSIGNED NOT NULL,
  name VARCHAR(128) NOT NULL,
  token_prefix VARCHAR(32) NOT NULL,
  token_hash VARCHAR(64) NOT NULL,
  scopes VARCHAR(32) NOT NULL DEFAULT 'read' COMMENT 'read | read_write',
  expires_at DATETIME(3) NULL DEFAULT NULL,
  last_used_at DATETIME(3) NULL DEFAULT NULL,
  revoked_at DATETIME(3) NULL DEFAULT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_token_hash (token_hash),
  KEY idx_user_id (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

ALTER TABLE documents
  ADD COLUMN owner_id BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER version_tag,
  ADD COLUMN owner_name VARCHAR(64) NOT NULL DEFAULT 'admin' AFTER owner_id,
  ADD COLUMN visibility VARCHAR(16) NOT NULL DEFAULT 'private' AFTER owner_name,
  ADD KEY idx_visibility (visibility);

ALTER TABLE skill_files
  ADD COLUMN is_binary TINYINT(1) NOT NULL DEFAULT 0 AFTER executable,
  ADD COLUMN content_type VARCHAR(128) NOT NULL DEFAULT 'text/plain' AFTER is_binary,
  ADD COLUMN storage_mode VARCHAR(16) NOT NULL DEFAULT 'git' AFTER content_type,
  ADD COLUMN storage_key VARCHAR(512) NOT NULL DEFAULT '' AFTER storage_mode;
