export interface LintWarning {
  level: 'error' | 'warning' | 'info' | string;
  code: string;
  message: string;
  line: number;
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
  authStatus: () => request<{ auth_mode: string; authenticated: boolean }>('/api/v1/auth/status'),
  authLogin: (token: string) =>
    request<{ ok: boolean }>('/api/v1/auth/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token }),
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

  upsertDocument: (path: string, content_md: string, commit_message = '') =>
    request<{ document: KBDocument; commit_sha: string }>('/api/v1/documents/content', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path, content_md, commit_message }),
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
