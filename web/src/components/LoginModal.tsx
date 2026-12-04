import React, { useState } from 'react';
import { LogIn } from 'lucide-react';
import { api, UserInfo } from '../api/client';
import { ModalDialog } from './ModalDialog';

interface LoginModalProps {
  open: boolean;
  onClose: () => void;
  onSuccess: (user: UserInfo) => void;
  notify: (msg: string) => void;
}

export const LoginModal: React.FC<LoginModalProps> = ({ open, onClose, onSuccess, notify }) => {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!username.trim() || !password || busy) return;
    setBusy(true);
    try {
      const res = await api.authLogin(username.trim(), password);
      setPassword('');
      onSuccess(res.user);
      onClose();
      notify(`欢迎回来，${res.user.display_name || res.user.username} (${res.user.role})`);
    } catch (err) {
      notify(`登录失败: ${(err as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  return (
    <ModalDialog open={open} onClose={onClose} title="登录 Knowledge Base">
      <form onSubmit={(e) => void handleSubmit(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div style={{ fontSize: '12.5px', color: 'var(--text-secondary)' }}>
          未登录仅可查看公开（public）知识库与 Skill；登录后可按角色（admin / editor / viewer）查看并协作团队私有资源。
        </div>
        <div>
          <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>用户名</label>
          <input
            autoFocus
            required
            className="input"
            autoComplete="username"
            placeholder="admin"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
          />
        </div>
        <div>
          <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>密码</label>
          <input
            required
            type="password"
            className="input"
            autoComplete="current-password"
            placeholder="输入账户密码..."
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
        </div>
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px', marginTop: '4px' }}>
          <button type="button" className="btn" onClick={onClose}>
            取消
          </button>
          <button type="submit" className="btn btn-primary" disabled={busy}>
            <LogIn size={14} /> {busy ? '登录中...' : '登录'}
          </button>
        </div>
      </form>
    </ModalDialog>
  );
};
