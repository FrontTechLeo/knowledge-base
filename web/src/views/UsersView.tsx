import React, { useEffect, useState } from 'react';
import { ShieldCheck, UserPlus, Key } from 'lucide-react';
import { api, UserInfo } from '../api/client';
import { ModalDialog } from '../components/ModalDialog';

interface UsersViewProps {
  currentUser: UserInfo | null;
  notify: (msg: string) => void;
}

export const UsersView: React.FC<UsersViewProps> = ({ currentUser, notify }) => {
  const [users, setUsers] = useState<UserInfo[]>([]);
  const [username, setUsername] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<'editor' | 'viewer' | 'admin'>('editor');
  const [busy, setBusy] = useState(false);

  const [resetUser, setResetUser] = useState<UserInfo | null>(null);
  const [resetPass, setResetPass] = useState('');

  const load = async () => {
    try {
      const res = await api.listUsers();
      setUsers(res.users || []);
    } catch (err) {
      notify(`加载账户列表失败: ${(err as Error).message}`);
    }
  };

  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!username.trim() || password.length < 6 || busy) return;
    setBusy(true);
    try {
      await api.createUser({
        username: username.trim(),
        display_name: displayName.trim() || username.trim(),
        password,
        role,
      });
      setUsername('');
      setDisplayName('');
      setPassword('');
      notify(`已创建账户 ${username.trim()}`);
      await load();
    } catch (err) {
      notify(`创建失败: ${(err as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  const handleUpdate = async (u: UserInfo, patch: { role?: string; status?: string }) => {
    try {
      await api.updateUser(u.id, patch);
      notify(`已更新账户 ${u.username}`);
      await load();
    } catch (err) {
      notify(`更新失败: ${(err as Error).message}`);
    }
  };

  const handleResetPassword = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!resetUser || resetPass.length < 6) return;
    try {
      await api.updateUser(resetUser.id, { new_password: resetPass });
      setResetUser(null);
      setResetPass('');
      notify(`已重置 ${resetUser.username} 的密码`);
    } catch (err) {
      notify(`重置失败: ${(err as Error).message}`);
    }
  };

  return (
    <div className="page-container scroller" style={{ gridColumn: '1 / -1' }}>
      <div style={{ maxWidth: '1080px', margin: '0 auto', display: 'flex', flexDirection: 'column', gap: '18px' }}>
        <div className="card">
          <h2 style={{ margin: '0 0 12px', fontSize: '16px', display: 'flex', alignItems: 'center', gap: '8px' }}>
            <UserPlus size={18} /> 分配新账户（仅管理员可创建，关闭开放注册）
          </h2>
          <form
            onSubmit={(e) => void handleCreate(e)}
            style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr 170px auto', gap: '10px', alignItems: 'end' }}
          >
            <div>
              <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px', color: 'var(--text-secondary)' }}>
                用户名
              </label>
              <input
                required
                className="input"
                placeholder="e.g. alice"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
              />
            </div>
            <div>
              <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px', color: 'var(--text-secondary)' }}>
                显示名称
              </label>
              <input
                className="input"
                placeholder="Alice"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
              />
            </div>
            <div>
              <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px', color: 'var(--text-secondary)' }}>
                初始密码 (≥6位)
              </label>
              <input
                required
                minLength={6}
                type="password"
                className="input"
                placeholder="至少6位字符"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            </div>
            <div>
              <label style={{ display: 'block', fontSize: '12px', marginBottom: '4px', color: 'var(--text-secondary)' }}>
                角色权限
              </label>
              <select className="select" value={role} onChange={(e) => setRole(e.target.value as 'editor' | 'viewer' | 'admin')}>
                <option value="editor">editor（编辑与查看）</option>
                <option value="viewer">viewer（仅查看）</option>
                <option value="admin">admin（管理员）</option>
              </select>
            </div>
            <button type="submit" className="btn btn-primary" disabled={busy}>
              {busy ? '创建中...' : '创建账户'}
            </button>
          </form>
        </div>

        <div className="card">
          <h3 style={{ margin: '0 0 12px', fontSize: '15px', display: 'flex', alignItems: 'center', gap: '7px' }}>
            <ShieldCheck size={16} /> 团队账户列表 ({users.length})
          </h3>
          <div className="scroller" style={{ overflowX: 'auto' }}>
            <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '13px' }}>
              <thead>
                <tr style={{ borderBottom: '1px solid var(--border-strong)', textAlign: 'left', color: 'var(--text-secondary)' }}>
                  <th style={{ padding: '8px' }}>ID</th>
                  <th style={{ padding: '8px' }}>用户名</th>
                  <th style={{ padding: '8px' }}>显示名称</th>
                  <th style={{ padding: '8px' }}>角色</th>
                  <th style={{ padding: '8px' }}>状态</th>
                  <th style={{ padding: '8px' }}>操作</th>
                </tr>
              </thead>
              <tbody>
                {users.map((u) => {
                  const isSelf = currentUser?.id === u.id;
                  return (
                    <tr key={u.id} style={{ borderBottom: '1px solid var(--border-subtle)' }}>
                      <td style={{ padding: '8px', color: 'var(--text-muted)' }}>#{u.id}</td>
                      <td style={{ padding: '8px', fontWeight: 600 }}>
                        {u.username} {isSelf && <span className="badge accent">当前</span>}
                      </td>
                      <td style={{ padding: '8px' }}>{u.display_name}</td>
                      <td style={{ padding: '8px' }}>
                        <select
                          className="select"
                          style={{ width: '150px', padding: '4px 8px' }}
                          value={u.role}
                          disabled={isSelf}
                          onChange={(e) => void handleUpdate(u, { role: e.target.value })}
                        >
                          <option value="admin">admin</option>
                          <option value="editor">editor</option>
                          <option value="viewer">viewer</option>
                        </select>
                      </td>
                      <td style={{ padding: '8px' }}>
                        <span className={`badge ${u.status === 'active' ? 'ok' : 'err'}`}>{u.status}</span>
                      </td>
                      <td style={{ padding: '8px', display: 'flex', gap: '6px' }}>
                        <button
                          type="button"
                          className="btn"
                          style={{ padding: '4px 9px', fontSize: '12px' }}
                          onClick={() => {
                            setResetUser(u);
                            setResetPass('');
                          }}
                        >
                          <Key size={12} /> 重置密码
                        </button>
                        {!isSelf && (
                          <button
                            type="button"
                            className={`btn ${u.status === 'active' ? 'btn-danger' : ''}`}
                            style={{ padding: '4px 9px', fontSize: '12px' }}
                            onClick={() =>
                              void handleUpdate(u, { status: u.status === 'active' ? 'disabled' : 'active' })
                            }
                          >
                            {u.status === 'active' ? '禁用' : '启用'}
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <ModalDialog
        open={!!resetUser}
        onClose={() => setResetUser(null)}
        title={`重置密码: ${resetUser?.username ?? ''}`}
      >
        <form onSubmit={(e) => void handleResetPassword(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <input
            type="password"
            required
            minLength={6}
            className="input"
            placeholder="输入新密码（至少6位）"
            value={resetPass}
            onChange={(e) => setResetPass(e.target.value)}
          />
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn" onClick={() => setResetUser(null)}>
              取消
            </button>
            <button type="submit" className="btn btn-primary">
              确认重置
            </button>
          </div>
        </form>
      </ModalDialog>
    </div>
  );
};
