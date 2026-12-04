import React, { useEffect, useState } from 'react';
import { Activity, CheckCircle2, Copy, RefreshCw, Server, Terminal, XCircle } from 'lucide-react';
import { api, AuditLog, SystemStatus } from '../api/client';

interface OpsViewProps {
  notify: (msg: string) => void;
}

export const OpsView: React.FC<OpsViewProps> = ({ notify }) => {
  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [audits, setAudits] = useState<AuditLog[]>([]);
  const [reindexing, setReindexing] = useState(false);

  const load = async () => {
    try {
      const [st, au] = await Promise.all([api.systemStatus(), api.listAudits(50)]);
      setStatus(st);
      setAudits(au.logs || []);
    } catch (e) {
      notify(`加载系统状态失败: ${(e as Error).message}`);
    }
  };

  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleReindex = async () => {
    setReindexing(true);
    try {
      const res = await api.reindexAll();
      notify(`全量索引重建完成: ${res.indexed_docs} 篇文档, ${res.indexed_files} 个 Skill 文件 (${res.duration_ms}ms)`);
      await load();
    } catch (e) {
      notify(`重建失败: ${(e as Error).message}`);
    } finally {
      setReindexing(false);
    }
  };

  const copySnippet = (label: string, text: string) => {
    void navigator.clipboard?.writeText(text);
    notify(`已复制 ${label} 配置`);
  };

  const mcpURL = `${window.location.origin}/api/mcp`;

  const snippets = [
    {
      name: 'Codex CLI',
      code: `codex mcp add local-kb --url ${mcpURL}`,
    },
    {
      name: 'Antigravity (~/.gemini/config/mcp_config.json)',
      code: JSON.stringify({ mcpServers: { 'local-kb': { url: mcpURL } } }, null, 2),
    },
    {
      name: 'DeepSeek Harness (~/.dsh/profiles/web/cordis.patch.yml)',
      code: `- insert:\n    - id: mcp-kb\n      name: '@deepseek-ai/dsh-mcp-client'\n      config:\n        serverName: kb\n        transport: streamable-http\n        url: ${mcpURL}`,
    },
    {
      name: '本地 Skill 同步 CLI',
      code: `kb-sync --url ${window.location.origin}`,
    },
  ];

  return (
    <div className="page-container scroller" style={{ gridColumn: '1 / -1' }}>
      <div style={{ maxWidth: '1120px', margin: '0 auto', display: 'flex', flexDirection: 'column', gap: '18px' }}>
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: '10px' }}>
          <h2 style={{ margin: 0, fontSize: '17px', display: 'flex', alignItems: 'center', gap: '8px' }}>
            <Activity size={18} /> 基础设施状态 &amp; 三端 Agent 接入
          </h2>
          <div style={{ display: 'flex', gap: '8px' }}>
            <button type="button" className="btn" onClick={() => void load()}>
              <RefreshCw size={14} /> 刷新
            </button>
            <button type="button" className="btn btn-primary" disabled={reindexing} onClick={() => void handleReindex()}>
              <Server size={14} /> {reindexing ? '重建索引中...' : '从 Git 全量重建 MySQL 索引'}
            </button>
          </div>
        </div>

        {/* Component Health & Stats */}
        <div className="grid-cards">
          {status?.components?.map((c) => (
            <div key={c.name} className="card">
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                <strong style={{ textTransform: 'uppercase', fontSize: '12.5px' }}>{c.name}</strong>
                {c.ok ? (
                  <span className="badge ok">
                    <CheckCircle2 size={12} /> OK
                  </span>
                ) : (
                  <span className="badge err">
                    <XCircle size={12} /> DOWN
                  </span>
                )}
              </div>
              <div style={{ marginTop: '8px', fontSize: '12.5px', color: 'var(--text-secondary)', wordBreak: 'break-all' }}>
                {c.message}
              </div>
            </div>
          ))}
        </div>

        {status && (
          <div className="card" style={{ display: 'flex', gap: '20px', flexWrap: 'wrap', alignItems: 'center' }}>
            <span>Skills: <strong>{status.total_skills}</strong> (Local: {status.total_local_skills}, MCP-only: {status.total_mcp_only_skills})</span>
            <span>知识文档: <strong>{status.total_kb_docs}</strong></span>
            <span>外部源: <strong>{status.total_external_sources}</strong></span>
            <span>HEAD: <code>{status.repo_head_sha?.slice(0, 10) || '-'}</code></span>
            {status.gitea_remote_url && (
              <span>
                Gitea Mirror: <code>{status.last_push_status}</code>
              </span>
            )}
          </div>
        )}

        {/* Agent Integration Snippets */}
        <div className="card">
          <h3 style={{ margin: '0 0 12px', fontSize: '15px', display: 'flex', alignItems: 'center', gap: '7px' }}>
            <Terminal size={16} /> Codex / Antigravity / DeepSeek Harness 一键接入命令
          </h3>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(360px, 1fr))', gap: '12px' }}>
            {snippets.map((item) => (
              <div
                key={item.name}
                style={{
                  padding: '10px 12px',
                  borderRadius: '8px',
                  border: '1px solid var(--border-subtle)',
                  background: 'var(--bg-app)',
                }}
              >
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '6px' }}>
                  <span style={{ fontSize: '12.5px', fontWeight: 600 }}>{item.name}</span>
                  <button
                    type="button"
                    className="btn"
                    style={{ padding: '2px 7px', fontSize: '11px' }}
                    onClick={() => copySnippet(item.name, item.code)}
                  >
                    <Copy size={11} /> 复制
                  </button>
                </div>
                <pre style={{ margin: 0, fontSize: '12px', fontFamily: 'var(--font-mono)', overflowX: 'auto' }}>
                  {item.code}
                </pre>
              </div>
            ))}
          </div>
        </div>

        {/* Audit Logs */}
        <div className="card">
          <h3 style={{ margin: '0 0 12px', fontSize: '15px' }}>最近操作与 Agent 回写审计日志</h3>
          <div className="scroller" style={{ overflowX: 'auto' }}>
            <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '12.5px' }}>
              <thead>
                <tr style={{ borderBottom: '1px solid var(--border-strong)', textAlign: 'left', color: 'var(--text-secondary)' }}>
                  <th style={{ padding: '8px' }}>时间</th>
                  <th style={{ padding: '8px' }}>来源 (Actor)</th>
                  <th style={{ padding: '8px' }}>动作</th>
                  <th style={{ padding: '8px' }}>目标路径</th>
                  <th style={{ padding: '8px' }}>Commit</th>
                  <th style={{ padding: '8px' }}>状态</th>
                  <th style={{ padding: '8px' }}>详情</th>
                </tr>
              </thead>
              <tbody>
                {audits.map((a) => (
                  <tr key={a.id} style={{ borderBottom: '1px solid var(--border-subtle)' }}>
                    <td style={{ padding: '7px 8px', whiteSpace: 'nowrap', color: 'var(--text-muted)' }}>
                      {new Date(a.created_at).toLocaleString()}
                    </td>
                    <td style={{ padding: '7px 8px' }}>
                      <span className="badge accent">{a.actor}</span>
                    </td>
                    <td style={{ padding: '7px 8px' }}>{a.action}</td>
                    <td style={{ padding: '7px 8px', fontFamily: 'var(--font-mono)', fontSize: '12px' }}>{a.target_path}</td>
                    <td style={{ padding: '7px 8px', fontFamily: 'var(--font-mono)', fontSize: '12px' }}>
                      {a.commit_sha ? a.commit_sha.slice(0, 8) : '-'}
                    </td>
                    <td style={{ padding: '7px 8px' }}>
                      <span className={`badge ${a.status === 'ok' ? 'ok' : 'err'}`}>{a.status}</span>
                    </td>
                    <td style={{ padding: '7px 8px', color: 'var(--text-secondary)' }}>{a.detail}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </div>
  );
};
