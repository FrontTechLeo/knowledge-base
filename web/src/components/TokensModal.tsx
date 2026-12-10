import React, { useEffect, useRef, useState } from 'react';
import { Check, Copy, KeyRound, Plus, Trash2 } from 'lucide-react';
import { api, APITokenInfo, UserInfo } from '../api/client';
import { copyTextToClipboard } from '../utils/clipboard';
import { ModalDialog } from './ModalDialog';

interface TokensModalProps {
  open: boolean;
  onClose: () => void;
  user: UserInfo | null;
  notify: (msg: string) => void;
}

export const TokensModal: React.FC<TokensModalProps> = ({ open, onClose, user, notify }) => {
  const [tokens, setTokens] = useState<APITokenInfo[]>([]);
  const [name, setName] = useState('');
  const [scopes, setScopes] = useState<'read' | 'read_write'>('read');
  const [expiresDays, setExpiresDays] = useState<number>(90);
  const [createdPlaintext, setCreatedPlaintext] = useState<string>('');
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<number | null>(null);

  const load = async () => {
    if (!user) return;
    try {
      const res = await api.listTokens();
      setTokens(res.tokens || []);
    } catch (err) {
      notify(`加载 Token 失败: ${(err as Error).message}`);
    }
  };

  useEffect(() => {
    if (open && user) {
      setCreatedPlaintext('');
      setCopied(false);
      setScopes(user.role === 'viewer' ? 'read' : 'read_write');
      void load();
    }
    return () => {
      if (copyTimerRef.current) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, user?.id]);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!user || busy) return;
    setBusy(true);
    try {
      const res = await api.createToken(name.trim() || 'agent-cli-token', scopes, expiresDays);
      setCreatedPlaintext(res.plaintext_token);
      setCopied(false);
      setName('');
      notify('已生成个人访问 Token（仅展示一次，请妥善保存）');
      await load();
    } catch (err) {
      notify(`签发失败: ${(err as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  const handleRevoke = async (id: number) => {
    try {
      await api.revokeToken(id);
      notify('Token 已吊销');
      await load();
    } catch (err) {
      notify(`吊销失败: ${(err as Error).message}`);
    }
  };

  return (
    <ModalDialog open={open} onClose={onClose} title="个人访问 Token (PAT)" wide>
      <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
        <div style={{ fontSize: '12.5px', color: 'var(--text-secondary)' }}>
          用于本地 <code>kb-sync --token</code> 或 Codex / Antigravity / DeepSeek Harness 读取并维护团队私有知识库与 Skill。公开资源无需 Token。
        </div>

        <form
          onSubmit={(e) => void handleCreate(e)}
          style={{ display: 'grid', gridTemplateColumns: '1.5fr 1fr 110px auto', gap: '8px', alignItems: 'end' }}
        >
          <div>
            <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px' }}>Token 名称</label>
            <input
              className="input"
              placeholder="e.g. macbook-codex"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div>
            <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px' }}>权限范围</label>
            <select
              className="select"
              value={scopes}
              disabled={user?.role === 'viewer'}
              onChange={(e) => setScopes(e.target.value as 'read' | 'read_write')}
            >
              <option value="read">read（仅拉取与检索）</option>
              {user?.role !== 'viewer' && <option value="read_write">read_write（支持知识库与 Skill 全量 MCP 读写维护）</option>}
            </select>
          </div>
          <div>
            <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px' }}>有效期(天)</label>
            <input
              type="number"
              min={0}
              max={3650}
              className="input"
              value={expiresDays}
              onChange={(e) => setExpiresDays(Number(e.target.value) || 0)}
            />
          </div>
          <button type="submit" className="btn btn-primary" disabled={busy}>
            <Plus size={14} /> 生成 Token
          </button>
        </form>

        {createdPlaintext && (
          <div
            style={{
              padding: '10px 12px',
              borderRadius: '8px',
              border: '1px solid var(--ok)',
              background: 'var(--ok-soft)',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: '8px',
            }}
          >
            <div style={{ minWidth: 0 }}>
              <div style={{ fontSize: '12px', fontWeight: 600, color: 'var(--ok)' }}>
                新 Token 已生成（关闭弹窗后将无法再次查看完整明文）：
              </div>
              <code style={{ fontSize: '12.5px', wordBreak: 'break-all', fontFamily: 'var(--font-mono)', userSelect: 'all' }}>
                {createdPlaintext}
              </code>
            </div>
            <button
              type="button"
              className="btn btn-primary"
              data-testid="copy-token-btn"
              onClick={async (e) => {
                const dialogEl = e.currentTarget.closest('dialog') as HTMLElement | null;
                const ok = await copyTextToClipboard(createdPlaintext, dialogEl);
                if (ok) {
                  setCopied(true);
                  if (copyTimerRef.current) window.clearTimeout(copyTimerRef.current);
                  copyTimerRef.current = window.setTimeout(() => setCopied(false), 2000);
                  notify('已复制 Token 到剪贴板');
                } else {
                  notify('复制失败，请手动选中上方 Token 进行复制');
                }
              }}
            >
              {copied ? <Check size={13} /> : <Copy size={13} />} {copied ? '已复制' : '复制'}
            </button>
          </div>
        )}

        <div className="scroller" style={{ maxHeight: '42vh', overflow: 'auto' }}>
          <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '12.5px' }}>
            <thead>
              <tr style={{ borderBottom: '1px solid var(--border-strong)', textAlign: 'left', color: 'var(--text-secondary)' }}>
                <th style={{ padding: '7px' }}>名称</th>
                <th style={{ padding: '7px' }}>前缀</th>
                <th style={{ padding: '7px' }}>作用域</th>
                <th style={{ padding: '7px' }}>状态</th>
                <th style={{ padding: '7px' }}>最近使用</th>
                <th style={{ padding: '7px' }}>操作</th>
              </tr>
            </thead>
            <tbody>
              {tokens.map((t) => (
                <tr key={t.id} style={{ borderBottom: '1px solid var(--border-subtle)' }}>
                  <td style={{ padding: '7px', fontWeight: 500 }}>
                    <span style={{ display: 'inline-flex', alignItems: 'center', gap: '5px' }}>
                      <KeyRound size={12} /> {t.name}
                    </span>
                  </td>
                  <td style={{ padding: '7px', fontFamily: 'var(--font-mono)' }}>{t.token_prefix}...</td>
                  <td style={{ padding: '7px' }}>
                    <span className={`badge ${t.scopes === 'read_write' ? 'accent' : ''}`}>{t.scopes}</span>
                  </td>
                  <td style={{ padding: '7px' }}>
                    {t.revoked_at ? (
                      <span className="badge err">已吊销</span>
                    ) : (
                      <span className="badge ok">有效</span>
                    )}
                  </td>
                  <td style={{ padding: '7px', color: 'var(--text-muted)' }}>
                    {t.last_used_at ? new Date(t.last_used_at).toLocaleString() : '未使用'}
                  </td>
                  <td style={{ padding: '7px' }}>
                    {!t.revoked_at && (
                      <button
                        type="button"
                        className="btn btn-danger"
                        style={{ padding: '3px 8px', fontSize: '11.5px' }}
                        onClick={() => void handleRevoke(t.id)}
                      >
                        <Trash2 size={11} /> 吊销
                      </button>
                    )}
                  </td>
                </tr>
              ))}
              {tokens.length === 0 && (
                <tr>
                  <td colSpan={6} style={{ padding: '16px', textAlign: 'center', color: 'var(--text-muted)' }}>
                    暂无个人 Token
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>
    </ModalDialog>
  );
};
