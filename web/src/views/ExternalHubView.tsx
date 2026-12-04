import React, { useEffect, useState } from 'react';
import { DownloadCloud, GitFork, RefreshCw, ArrowUpCircle } from 'lucide-react';
import { api, ExternalSource } from '../api/client';
import { ModalDialog } from '../components/ModalDialog';

interface ExternalHubViewProps {
  onForkedToSkill: (skillPath: string) => void;
  notify: (msg: string) => void;
}

export const ExternalHubView: React.FC<ExternalHubViewProps> = ({ onForkedToSkill, notify }) => {
  const [sources, setSources] = useState<ExternalSource[]>([]);
  const [repoURL, setRepoURL] = useState('');
  const [branch, setBranch] = useState('main');
  const [subdir, setSubdir] = useState('.');
  const [slug, setSlug] = useState('');
  const [busy, setBusy] = useState(false);

  const [diffModal, setDiffModal] = useState<{ slug: string; diff: string; hasUpdate: boolean } | null>(null);

  const load = async () => {
    try {
      const res = await api.listExternal();
      setSources(res.sources || []);
    } catch (e) {
      notify(`加载外部源失败: ${(e as Error).message}`);
    }
  };

  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleImport = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!repoURL.trim() || busy) return;
    setBusy(true);
    try {
      const res = await api.importExternal({
        repo_url: repoURL.trim(),
        branch: branch.trim() || 'main',
        subdir: subdir.trim() || '.',
        slug: slug.trim(),
      });
      notify(`已导入外部 Skill ${res.source.slug} @ ${res.source.pinned_sha.slice(0, 8)}`);
      setRepoURL('');
      setSlug('');
      await load();
    } catch (err) {
      notify(`导入失败: ${(err as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  const handleCheck = async (s: ExternalSource) => {
    try {
      const res = await api.checkExternal(s.slug);
      await load();
      setDiffModal({
        slug: s.slug,
        hasUpdate: res.has_update,
        diff: res.upstream_diff || (res.has_update ? '(上游存在非 SKILL.md 文件变更)' : '当前已是上游最新 Commit'),
      });
    } catch (err) {
      notify(`检查更新失败: ${(err as Error).message}`);
    }
  };

  const handleSync = async (targetSlug: string) => {
    try {
      const res = await api.syncExternal(targetSlug);
      setDiffModal(null);
      notify(`已同步 ${targetSlug} 至 ${res.source.pinned_sha.slice(0, 8)}`);
      await load();
    } catch (err) {
      notify(`同步失败: ${(err as Error).message}`);
    }
  };

  const handleFork = async (targetSlug: string) => {
    try {
      const res = await api.forkExternal(targetSlug);
      notify(`已 Fork 至个人目录: ${res.document.path}`);
      onForkedToSkill(res.document.path);
    } catch (err) {
      notify(`Fork 失败: ${(err as Error).message}`);
    }
  };

  return (
    <div className="page-container scroller" style={{ gridColumn: '1 / -1' }}>
      <div style={{ maxWidth: '1080px', margin: '0 auto', display: 'flex', flexDirection: 'column', gap: '18px' }}>
        <div className="card">
          <h2 style={{ margin: '0 0 12px', fontSize: '16px', display: 'flex', alignItems: 'center', gap: '8px' }}>
            <DownloadCloud size={18} /> 导入外部 Git Skill（SHA 锁定防漂移）
          </h2>
          <form
            onSubmit={(e) => void handleImport(e)}
            style={{ display: 'grid', gridTemplateColumns: '2fr 1fr 1fr 1fr auto', gap: '10px', alignItems: 'end' }}
          >
            <div>
              <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px', color: 'var(--text-secondary)' }}>
                Git 仓库 URL (GitHub / Gitea)
              </label>
              <input
                required
                className="input"
                placeholder="https://github.com/org/repo.git"
                value={repoURL}
                onChange={(e) => setRepoURL(e.target.value)}
              />
            </div>
            <div>
              <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px', color: 'var(--text-secondary)' }}>
                分支
              </label>
              <input className="input" value={branch} onChange={(e) => setBranch(e.target.value)} />
            </div>
            <div>
              <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px', color: 'var(--text-secondary)' }}>
                子目录 (subdir)
              </label>
              <input className="input" placeholder="skills/my-skill" value={subdir} onChange={(e) => setSubdir(e.target.value)} />
            </div>
            <div>
              <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px', color: 'var(--text-secondary)' }}>
                本地 Slug (可选)
              </label>
              <input className="input" placeholder="自动推导" value={slug} onChange={(e) => setSlug(e.target.value)} />
            </div>
            <button type="submit" className="btn btn-primary" disabled={busy}>
              {busy ? '导入中...' : '拉取并锁定'}
            </button>
          </form>
        </div>

        <div className="card">
          <h3 style={{ margin: '0 0 12px', fontSize: '15px' }}>已汇聚外部 Skill 源 ({sources.length})</h3>
          {sources.length === 0 ? (
            <div style={{ padding: '20px', color: 'var(--text-muted)', textAlign: 'center' }}>
              暂无外部 Skill，可在上方输入任意包含 SKILL.md 的 Git 仓库导入。
            </div>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
              {sources.map((s) => (
                <div
                  key={s.slug}
                  style={{
                    padding: '12px 14px',
                    borderRadius: '8px',
                    border: '1px solid var(--border-subtle)',
                    background: 'var(--bg-app)',
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: '12px',
                    flexWrap: 'wrap',
                  }}
                >
                  <div>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                      <strong>{s.slug}</strong>
                      <span
                        className={`badge ${
                          s.status === 'update_available'
                            ? 'warn'
                            : s.status === 'error'
                              ? 'err'
                              : s.status === 'forked'
                                ? 'accent'
                                : 'ok'
                        }`}
                      >
                        {s.status}
                      </span>
                      <span className="badge">{s.sync_mode}</span>
                    </div>
                    <div style={{ fontSize: '12px', color: 'var(--text-secondary)', marginTop: '4px' }}>
                      {s.repo_url} ({s.branch}, subdir: <code>{s.subdir}</code>)
                    </div>
                    <div style={{ fontSize: '11.5px', color: 'var(--text-muted)', marginTop: '2px', fontFamily: 'var(--font-mono)' }}>
                      pinned: {s.pinned_sha.slice(0, 10)} · latest: {s.latest_sha ? s.latest_sha.slice(0, 10) : '-'}
                    </div>
                  </div>

                  <div style={{ display: 'flex', gap: '8px' }}>
                    <button type="button" className="btn" onClick={() => void handleCheck(s)}>
                      <RefreshCw size={13} /> 检查更新
                    </button>
                    <button type="button" className="btn" onClick={() => void handleSync(s.slug)}>
                      <ArrowUpCircle size={13} /> 同步上游
                    </button>
                    <button type="button" className="btn btn-primary" onClick={() => void handleFork(s.slug)}>
                      <GitFork size={13} /> Fork 为个人版
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      <ModalDialog
        open={!!diffModal}
        onClose={() => setDiffModal(null)}
        title={`上游更新对比: ${diffModal?.slug ?? ''}`}
        wide
      >
        <div className="diff-box" style={{ maxHeight: '55vh' }}>
          {(diffModal?.diff || '').split('\n').map((line, i) => {
            let cls = 'diff-line';
            if (line.startsWith('+') && !line.startsWith('+++')) cls += ' add';
            else if (line.startsWith('-') && !line.startsWith('---')) cls += ' del';
            else if (line.startsWith('@@')) cls += ' hunk';
            return (
              <div key={i} className={cls}>
                {line || ' '}
              </div>
            );
          })}
        </div>
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px', marginTop: '14px' }}>
          <button type="button" className="btn" onClick={() => setDiffModal(null)}>
            关闭
          </button>
          {diffModal?.hasUpdate && (
            <button type="button" className="btn btn-primary" onClick={() => void handleSync(diffModal.slug)}>
              确认合并上游更新
            </button>
          )}
        </div>
      </ModalDialog>
    </div>
  );
};
