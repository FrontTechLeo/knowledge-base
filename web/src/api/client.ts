export interface LintWarning {
  level: 'error' | 'warning' | 'info' | string;
  code: string;
  message: string;
  line: number;
}

export interface UserInfo {
  id: number;
  username: string;
  display_name: string;
  role: 'admin' | 'editor' | 'viewer' | string;
  status?: string;
  created_at?: string;
  updated_at?: string;
}

export interface APITokenInfo {
  id: number;
  user_id: number;
  name: string;
  token_prefix: string;
  scopes: 'read' | 'read_write' | string;
  expires_at?: string;
  last_used_at?: string;
  revoked_at?: string;
  created_at: string;
}

export interface KBDocument {
  id: number;
  path: string;
  kind: 'skill' | 'kb' | string;
  slug: string;
  scope: 'personal' | 'external' | 'knowledge' | string;
  delivery: 'local' | 'mcp-only' | string;
  title: string;
  description: string;
  tags: string[];
  summary: string;
  content_md: string;
  line_count: number;
  lint_warnings: LintWarning[];
  git_sha: string;
  version_tag: string;
  owner_id: number;
  owner_name: string;
  visibility: 'public' | 'private' | string;
  updated_at: string;
}

export interface TreeNode {
  name: string;
  path: string;
  node_type: 'dir' | 'skill' | 'doc';
  kind?: string;
  scope?: string;
  slug?: string;
  delivery?: string;
  title?: string;
  summary?: string;
  tags?: string[];
  lint_count?: number;
  visibility?: 'public' | 'private' | string;
  owner_id?: number;
  owner_name?: string;
  children?: TreeNode[];
}

export interface SkillFile {
  skill_slug: string;
  scope: string;
  rel_path: string;
  file_type: string;
  size_bytes: number;
  sha256: string;
  executable: boolean;
  content?: string;
  is_binary?: boolean;
  content_type?: string;
  storage_mode?: 'git' | 'minio' | string;
  storage_key?: string;
  updated_at: string;
}

export interface SearchHit {
  document: KBDocument;
  score: number;
  snippet: string;
}

export interface GitCommit {
  sha: string;
  short_sha: string;
  author: string;
  date: string;
  message: string;
  tags?: string[];
}

export interface ExternalSource {
  id: number;
  slug: string;
  repo_url: string;
  branch: string;
  subdir: string;
  pinned_sha: string;
  latest_sha: string;
  sync_mode: string;
  status: string;
  last_error: string;
  last_checked_at: string;
  updated_at: string;
}

export interface AuditLog {
  id: number;
  actor: string;
  action: string;
  target_path: string;
  commit_sha: string;
  status: string;
  detail: string;
  created_at: string;
}

export interface ComponentHealth {
  name: string;
  ok: boolean;
  message: string;
}

export interface SystemStatus {
  repo_head_sha: string;
  gitea_remote_url: string;
  gitea_web_url: string;
  total_skills: number;
  total_local_skills: number;
  total_mcp_only_skills: number;
  total_kb_docs: number;
  total_external_sources: number;
  last_push_status: string;
  last_push_time: string;
  components: ComponentHealth[];
}

async function request<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    ...init,
  });
  const text = await res.text();
  let data: unknown = {};
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = { error: text };
    }
  }
  if (!res.ok) {
    const errMsg = (data as { error?: string })?.error || `HTTP ${res.status}`;
    throw new Error(errMsg);
  }
  return data as T;
}

export const api = {
  authMe: () => request<{ auth_mode: string; authenticated: boolean; user: UserInfo | null }>('/api/v1/auth/me'),
  authLogin: (username: string, password: string) =>
    request<{ ok: boolean; user: UserInfo }>('/api/v1/auth/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username, password }),
    }),
  authLogout: () =>
    request<{ ok: boolean }>('/api/v1/auth/logout', {
      method: 'POST',
    }),
  changePassword: (old_password: string, new_password: string) =>
    request<{ ok: boolean }>('/api/v1/auth/password', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ old_password, new_password }),
    }),

  listTokens: () => request<{ tokens: APITokenInfo[] }>('/api/v1/tokens'),
  createToken: (name: string, scopes: 'read' | 'read_write', expires_days = 0) =>
    request<{ token: APITokenInfo; plaintext_token: string }>('/api/v1/tokens', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, scopes, expires_days }),
    }),
  revokeToken: (id: number) =>
    request<{ revoked: boolean }>(`/api/v1/tokens/${id}`, { method: 'DELETE' }),

  listUsers: () => request<{ users: UserInfo[] }>('/api/v1/admin/users'),
  createUser: (payload: { username: string; display_name: string; password: string; role: string }) =>
    request<{ user: UserInfo }>('/api/v1/admin/users', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),
  updateUser: (
    id: number,
    payload: { display_name?: string; role?: string; status?: string; new_password?: string },
  ) =>
    request<{ user: UserInfo }>(`/api/v1/admin/users/${id}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  getTree: (path = '') =>
    request<{ nodes: TreeNode[]; total_skills: number; total_docs: number }>(
      `/api/v1/tree${path ? `?path=${encodeURIComponent(path)}` : ''}`,
    ),

  listDocuments: (params?: { kind?: string; scope?: string; tag?: string; prefix?: string }) => {
    const sp = new URLSearchParams();
    if (params?.kind) sp.set('kind', params.kind);
    if (params?.scope) sp.set('scope', params.scope);
    if (params?.tag) sp.set('tag', params.tag);
    if (params?.prefix) sp.set('prefix', params.prefix);
    const qs = sp.toString();
    return request<{ documents: KBDocument[] }>(`/api/v1/documents${qs ? `?${qs}` : ''}`);
  },

  getDocument: (path: string) =>
    request<{ document: KBDocument }>(`/api/v1/documents/content?path=${encodeURIComponent(path)}`),

  upsertDocument: (path: string, content_md: string, commit_message = '', visibility = '') =>
    request<{ document: KBDocument; commit_sha: string }>('/api/v1/documents/content', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, content_md, commit_message, visibility }),
    }),

  setVisibility: (path: string, visibility: 'public' | 'private') =>
    request<{ document: KBDocument; commit_sha: string }>('/api/v1/documents/visibility', {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, visibility }),
    }),

  deleteDocument: (path: string) =>
    request<{ deleted: boolean; commit_sha: string }>(
      `/api/v1/documents/content?path=${encodeURIComponent(path)}`,
      { method: 'DELETE' },
    ),

  listSkillFiles: (slug: string, scope = '') =>
    request<{ files: SkillFile[]; skill_doc?: KBDocument }>(
      `/api/v1/skills/${encodeURIComponent(slug)}/files${scope ? `?scope=${encodeURIComponent(scope)}` : ''}`,
    ),

  getSkillFile: (slug: string, rel_path: string, scope = '') =>
    request<{ file: SkillFile }>(
      `/api/v1/skills/${encodeURIComponent(slug)}/file?rel_path=${encodeURIComponent(rel_path)}${
        scope ? `&scope=${encodeURIComponent(scope)}` : ''
      }`,
    ),

  skillDownloadUrl: (slug: string, rel_path: string, scope = '', inline = false) =>
    `/api/v1/skills/${encodeURIComponent(slug)}/download?rel_path=${encodeURIComponent(rel_path)}${
      scope ? `&scope=${encodeURIComponent(scope)}` : ''
    }${inline ? '&inline=1' : ''}`,

  upsertSkillFile: (
    slug: string,
    payload: { scope: string; rel_path: string; content: string; executable?: boolean; commit_message?: string },
  ) =>
    request<{ file: SkillFile; lint_warnings: LintWarning[]; commit_sha: string }>(
      `/api/v1/skills/${encodeURIComponent(slug)}/file`,
      {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      },
    ),

  uploadSkillFile: async (
    slug: string,
    scope: string,
    relPath: string,
    file: File,
    executable: boolean,
  ) => {
    const fd = new FormData();
    fd.append('scope', scope);
    fd.append('rel_path', relPath);
    fd.append('executable', executable ? 'true' : 'false');
    fd.append('file', file);
    return request<{ file: SkillFile; lint_warnings: LintWarning[]; commit_sha: string }>(
      `/api/v1/skills/${encodeURIComponent(slug)}/upload`,
      { method: 'POST', body: fd },
    );
  },

  deleteSkillFile: (slug: string, rel_path: string, scope = '') =>
    request<{ deleted: boolean }>(
      `/api/v1/skills/${encodeURIComponent(slug)}/file?rel_path=${encodeURIComponent(rel_path)}${
        scope ? `&scope=${encodeURIComponent(scope)}` : ''
      }`,
      { method: 'DELETE' },
    ),

  createSkillTag: (slug: string, scope: string, version: string, message = '') =>
    request<{ tag_name: string; commit_sha: string }>(`/api/v1/skills/${encodeURIComponent(slug)}/tags`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ scope, version, message }),
    }),

  search: (q: string, kind = '') =>
    request<{ hits: SearchHit[]; mode: string }>(
      `/api/v1/search?q=${encodeURIComponent(q)}${kind ? `&kind=${encodeURIComponent(kind)}` : ''}`,
    ),

  gitHistory: (path = '', limit = 30) =>
    request<{ commits: GitCommit[] }>(
      `/api/v1/git/history?limit=${limit}${path ? `&path=${encodeURIComponent(path)}` : ''}`,
    ),

  gitDiff: (path: string, to_sha: string, from_sha = '') =>
    request<{ diff: string; old_content: string; new_content: string; from_sha: string; to_sha: string }>(
      `/api/v1/git/diff?path=${encodeURIComponent(path)}&to_sha=${encodeURIComponent(to_sha)}${
        from_sha ? `&from_sha=${encodeURIComponent(from_sha)}` : ''
      }`,
    ),

  gitRollback: (path: string, target_sha: string) =>
    request<{ document: KBDocument; commit_sha: string }>('/api/v1/git/rollback', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, target_sha }),
    }),

  uploadAsset: async (file: File) => {
    const fd = new FormData();
    fd.append('file', file);
    return request<{ key: string; url: string; size_bytes: number; content_type: string }>(
      '/api/v1/assets/upload',
      {
        method: 'POST',
        body: fd,
      },
    );
  },

  listExternal: () => request<{ sources: ExternalSource[] }>('/api/v1/external'),

  importExternal: (payload: { repo_url: string; branch: string; subdir: string; slug: string }) =>
    request<{ source: ExternalSource; commit_sha: string }>('/api/v1/external/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  checkExternal: (slug: string) =>
    request<{ source: ExternalSource; has_update: boolean; upstream_diff: string }>(
      `/api/v1/external/${encodeURIComponent(slug)}/check`,
      { method: 'POST' },
    ),

  syncExternal: (slug: string) =>
    request<{ source: ExternalSource; commit_sha: string }>(
      `/api/v1/external/${encodeURIComponent(slug)}/sync`,
      { method: 'POST' },
    ),

  forkExternal: (slug: string, target_slug = '') =>
    request<{ document: KBDocument; commit_sha: string }>(
      `/api/v1/external/${encodeURIComponent(slug)}/fork`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ target_slug }),
      },
    ),

  reindexAll: () =>
    request<{ indexed_docs: number; indexed_files: number; duration_ms: number }>('/api/v1/admin/reindex', {
      method: 'POST',
    }),

  listAudits: (limit = 50) => request<{ logs: AuditLog[] }>(`/api/v1/admin/audits?limit=${limit}`),

  systemStatus: () => request<SystemStatus>('/api/v1/admin/status'),
};
