import React, { useEffect, useState } from 'react';
import { GitCommitHorizontal, RotateCcw, X, Tag } from 'lucide-react';
import { api, GitCommit } from '../api/client';
import { ModalDialog } from './ModalDialog';

interface GitDrawerProps {
  path: string;
  onClose: () => void;
  onRolledBack: (newContent: string) => void;
  notify: (msg: string) => void;
}

export const GitDrawer: React.FC<GitDrawerProps> = ({ path, onClose, onRolledBack, notify }) => {
  const [commits, setCommits] = useState<GitCommit[]>([]);
  const [loading, setLoading] = useState(false);
  const [selectedSHA, setSelectedSHA] = useState<string>('');
  const [diffText, setDiffText] = useState<string>('');
  const [confirmRollbackSHA, setConfirmRollbackSHA] = useState<string>('');

  const loadHistory = async () => {
    if (!path) return;
    setLoading(true);
    try {
      const res = await api.gitHistory(path, 30);
      setCommits(res.commits || []);
      if (res.commits && res.commits.length > 0) {
        const first = res.commits[0].sha;
        setSelectedSHA(first);
        const d = await api.gitDiff(path, first);
        setDiffText(d.diff || '(No diff output)');
      } else {
        setDiffText('');
      }
    } catch (e) {
      notify(`加载 Git 历史失败: ${(e as Error).message}`);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadHistory();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [path]);

  const inspectCommit = async (sha: string) => {
    setSelectedSHA(sha);
    try {
      const d = await api.gitDiff(path, sha);
      setDiffText(d.diff || '(Initial commit or empty diff)');
    } catch (e) {
      notify(`获取 Diff 失败: ${(e as Error).message}`);
    }
  };

  const executeRollback = async () => {
    if (!confirmRollbackSHA) return;
    try {
      const res = await api.gitRollback(path, confirmRollbackSHA);
      setConfirmRollbackSHA('');
      notify(`已回滚至 ${confirmRollbackSHA.slice(0, 8)} (新提交 ${res.commit_sha.slice(0, 8)})`);
      onRolledBack(res.document.content_md);
      await loadHistory();
    } catch (e) {
      notify(`回滚失败: ${(e as Error).message}`);
    }
  };

  return (
    <aside className="drawer-pane">
      <div className="sidebar-header">
        <span style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
          <GitCommitHorizontal size={14} /> Git 历史与 Diff
        </span>
        <button type="button" className="btn btn-icon" onClick={onClose} aria-label="关闭 Git 抽屉">
          <X size={14} />
        </button>
      </div>

      <div className="scroller" style={{ flex: '0 0 42%', overflow: 'auto', padding: '10px', borderBottom: '1px solid var(--border-subtle)' }}>
        {loading && <div style={{ color: 'var(--text-muted)', fontSize: '12px' }}>加载提交记录中...</div>}
        {!loading && commits.length === 0 && (
          <div style={{ color: 'var(--text-muted)', fontSize: '12px' }}>当前路径暂无 Git 提交记录</div>
        )}
        <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
          {commits.map((c, idx) => (
            <div
              key={c.sha}
              style={{
                padding: '8px 10px',
                borderRadius: '8px',
                border: `1px solid ${selectedSHA === c.sha ? 'var(--accent)' : 'var(--border-subtle)'}`,
                background: selectedSHA === c.sha ? 'var(--accent-soft)' : 'var(--bg-app)',
                cursor: 'pointer',
              }}
              onClick={() => void inspectCommit(c.sha)}
            >
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '6px' }}>
                <code style={{ fontSize: '11.5px', fontFamily: 'var(--font-mono)', color: 'var(--accent)' }}>
                  {c.short_sha}
                </code>
                <div style={{ display: 'flex', alignItems: 'center', gap: '4px' }}>
                  {c.tags?.map((t) => (
                    <span key={t} className="badge ok">
                      <Tag size={10} /> {t}
                    </span>
                  ))}
                  {idx > 0 && (
                    <button
                      type="button"
                      className="btn"
                      style={{ padding: '2px 7px', fontSize: '11px' }}
                      onClick={(ev) => {
                        ev.stopPropagation();
                        setConfirmRollbackSHA(c.sha);
                      }}
                    >
                      <RotateCcw size={11} /> 回滚
                    </button>
                  )}
                </div>
              </div>
              <div style={{ fontSize: '12.5px', marginTop: '4px', fontWeight: 500 }}>{c.message}</div>
              <div style={{ fontSize: '11px', color: 'var(--text-muted)', marginTop: '2px' }}>
                {c.author} · {new Date(c.date).toLocaleString()}
              </div>
            </div>
          ))}
        </div>
      </div>

      <div className="scroller" style={{ flex: 1, overflow: 'auto', padding: '10px' }}>
        <div style={{ fontSize: '11.5px', color: 'var(--text-secondary)', marginBottom: '6px', fontWeight: 600 }}>
          变更 Diff ({selectedSHA ? selectedSHA.slice(0, 8) : '-'})
        </div>
        <div className="diff-box">
          {diffText.split('\n').map((line, i) => {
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
      </div>

      <ModalDialog
        open={!!confirmRollbackSHA}
        onClose={() => setConfirmRollbackSHA('')}
        title="确认回滚版本"
      >
        <p style={{ marginTop: 0 }}>
          确定将 <code>{path}</code> 回滚到提交 <code>{confirmRollbackSHA.slice(0, 8)}</code> 吗？系统会生成一条新的回滚提交并自动刷新检索索引。
        </p>
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px', marginTop: '16px' }}>
          <button type="button" className="btn" onClick={() => setConfirmRollbackSHA('')}>
            取消
          </button>
          <button type="button" className="btn btn-primary" onClick={() => void executeRollback()}>
            确认回滚
          </button>
        </div>
      </ModalDialog>
    </aside>
  );
};
