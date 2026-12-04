import React, { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  BookOpen,
  DownloadCloud,
  KeyRound,
  LogIn,
  LogOut,
  Moon,
  Search,
  Sun,
  UserCog,
  Users,
  Wrench,
} from 'lucide-react';
import { api, KBDocument, UserInfo } from './api/client';
import { GitDrawer } from './components/GitDrawer';
import { LoginModal } from './components/LoginModal';
import { ModalDialog } from './components/ModalDialog';
import { SearchModal } from './components/SearchModal';
import { TokensModal } from './components/TokensModal';
import { ExternalHubView } from './views/ExternalHubView';
import { KnowledgeView } from './views/KnowledgeView';
import { OpsView } from './views/OpsView';
import { SkillsView } from './views/SkillsView';
import { UsersView } from './views/UsersView';

type Tab = 'skills' | 'knowledge' | 'external' | 'ops' | 'users';

function getSystemScheme(): 'light' | 'dark' {
  if (typeof window !== 'undefined' && window.matchMedia?.('(prefers-color-scheme: dark)').matches) {
    return 'dark';
  }
  return 'light';
}

function getEffectiveScheme(): 'light' | 'dark' {
  try {
    const stored = localStorage.getItem('color-scheme');
    if (stored === 'light' || stored === 'dark') return stored;
  } catch {
    // ignore storage errors
  }
  return getSystemScheme();
}

function applyMetaScheme(stored: 'light' | 'dark' | null) {
  const meta = document.querySelector('meta[name="color-scheme"]');
  if (meta) {
    meta.setAttribute('content', stored ?? 'light dark');
  }
}

export const App: React.FC = () => {
  const [tab, setTab] = useState<Tab>('skills');
  const [selectedSkillPath, setSelectedSkillPath] = useState<string>('');
  const [selectedKBPath, setSelectedKBPath] = useState<string>('');
  const [gitDrawerOpen, setGitDrawerOpen] = useState<boolean>(false);
  const [searchOpen, setSearchOpen] = useState<boolean>(false);
  const [refreshSignal, setRefreshSignal] = useState<number>(0);
  const [toast, setToast] = useState<string>('');
  const [isDark, setIsDark] = useState<boolean>(() => getEffectiveScheme() === 'dark');

  const [user, setUser] = useState<UserInfo | null>(null);
  const [loginOpen, setLoginOpen] = useState<boolean>(false);
  const [tokensOpen, setTokensOpen] = useState<boolean>(false);
  const [pwdOpen, setPwdOpen] = useState<boolean>(false);
  const [oldPwd, setOldPwd] = useState<string>('');
  const [newPwd, setNewPwd] = useState<string>('');

  const notify = useCallback((msg: string) => {
    setToast(msg);
  }, []);

  useEffect(() => {
    if (!toast) return;
    const t = setTimeout(() => setToast(''), 3500);
    return () => clearTimeout(t);
  }, [toast]);

  const loadAuth = useCallback(async () => {
    try {
      const res = await api.authMe();
      setUser(res.authenticated ? res.user : null);
    } catch {
      setUser(null);
    }
  }, []);

  useEffect(() => {
    void loadAuth();
  }, [loadAuth]);

  useEffect(() => {
    const mq = window.matchMedia?.('(prefers-color-scheme: dark)');
    const sync = () => setIsDark(getEffectiveScheme() === 'dark');
    const onStorage = (e: StorageEvent) => {
      if (e.key === 'color-scheme') {
        const val = e.newValue === 'light' || e.newValue === 'dark' ? e.newValue : null;
        applyMetaScheme(val);
        sync();
      }
    };
    mq?.addEventListener('change', sync);
    window.addEventListener('storage', onStorage);
    return () => {
      mq?.removeEventListener('change', sync);
      window.removeEventListener('storage', onStorage);
    };
  }, []);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setSearchOpen((v) => !v);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const toggleTheme = () => {
    const current = getEffectiveScheme();
    const target: 'light' | 'dark' = current === 'dark' ? 'light' : 'dark';
    const sys = getSystemScheme();
    try {
      if (target === sys) {
        localStorage.removeItem('color-scheme');
        applyMetaScheme(null);
      } else {
        localStorage.setItem('color-scheme', target);
        applyMetaScheme(target);
      }
    } catch {
      applyMetaScheme(target);
    }
    setIsDark(target === 'dark');
  };

  const handleSearchSelect = (doc: KBDocument) => {
    if (doc.kind === 'skill') {
      setTab('skills');
      setSelectedSkillPath(doc.path);
    } else {
      setTab('knowledge');
      setSelectedKBPath(doc.path);
    }
  };

  const handleLogout = async () => {
    await api.authLogout();
    setUser(null);
    if (tab === 'users' || tab === 'external') setTab('skills');
    setRefreshSignal((n) => n + 1);
    notify('已退出登录（当前为公开只读模式）');
  };

  const handleChangePassword = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.changePassword(oldPwd, newPwd);
      setPwdOpen(false);
      setOldPwd('');
      setNewPwd('');
      notify('密码已更新');
    } catch (err) {
      notify(`修改密码失败: ${(err as Error).message}`);
    }
  };

  const activePath = tab === 'skills' ? selectedSkillPath : tab === 'knowledge' ? selectedKBPath : '';
  const showDrawer = gitDrawerOpen && (tab === 'skills' || tab === 'knowledge') && !!activePath;

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="topbar-brand">
          <div className="brand-mark">KB</div>
          <span>Knowledge Base &amp; Skill Hub</span>
          {!user ? (
            <span className="badge warn">公开只读模式（仅显示 public 资源）</span>
          ) : (
            <span className="badge accent">
              {user.display_name || user.username} · {user.role}
            </span>
          )}
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <button type="button" className="btn" onClick={() => setSearchOpen(true)}>
            <Search size={14} /> 全局搜索 <kbd style={{ fontSize: '11px', opacity: 0.7 }}>Ctrl+K</kbd>
          </button>

          {user ? (
            <>
              <button type="button" className="btn" onClick={() => setTokensOpen(true)}>
                <KeyRound size={14} /> 个人 Token
              </button>
              <button type="button" className="btn" onClick={() => setPwdOpen(true)}>
                <UserCog size={14} /> 改密
              </button>
              <button type="button" className="btn" onClick={() => void handleLogout()}>
                <LogOut size={14} /> 退出
              </button>
            </>
          ) : (
            <button type="button" className="btn btn-primary" onClick={() => setLoginOpen(true)}>
              <LogIn size={14} /> 登录
            </button>
          )}

          <button
            type="button"
            className="btn btn-icon"
            onClick={toggleTheme}
            aria-label={isDark ? '切换至浅色模式' : '切换至深色模式'}
            title={isDark ? '切换至浅色模式' : '切换至深色模式'}
          >
            {isDark ? <Sun size={15} /> : <Moon size={15} />}
          </button>
        </div>
      </header>

      <div className="workspace-body">
        <nav className="activity-rail" aria-label="主导航">
          <button
            type="button"
            className={`rail-btn ${tab === 'skills' ? 'active' : ''}`}
            onClick={() => setTab('skills')}
            title="Skills IDE"
            aria-label="Skills IDE"
          >
            <Wrench size={18} />
          </button>
          <button
            type="button"
            className={`rail-btn ${tab === 'knowledge' ? 'active' : ''}`}
            onClick={() => setTab('knowledge')}
            title="Knowledge Base"
            aria-label="Knowledge Base"
          >
            <BookOpen size={18} />
          </button>
          {user && (
            <button
              type="button"
              className={`rail-btn ${tab === 'external' ? 'active' : ''}`}
              onClick={() => setTab('external')}
              title="External Skill Hub"
              aria-label="External Skill Hub"
            >
              <DownloadCloud size={18} />
            </button>
          )}
          <button
            type="button"
            className={`rail-btn ${tab === 'ops' ? 'active' : ''}`}
            onClick={() => setTab('ops')}
            title="Ops & Agent Integration"
            aria-label="Ops & Agent Integration"
          >
            <Activity size={18} />
          </button>
          {user?.role === 'admin' && (
            <button
              type="button"
              className={`rail-btn ${tab === 'users' ? 'active' : ''}`}
              onClick={() => setTab('users')}
              title="账户与权限管理"
              aria-label="账户与权限管理"
            >
              <Users size={18} />
            </button>
          )}
        </nav>

        <main className={`ide-grid ${showDrawer ? 'with-drawer' : ''}`}>
          {tab === 'skills' && (
            <SkillsView
              user={user}
              selectedPath={selectedSkillPath}
              onSelectPath={setSelectedSkillPath}
              onToggleGitDrawer={() => setGitDrawerOpen((v) => !v)}
              refreshSignal={refreshSignal}
              isDark={isDark}
              notify={notify}
            />
          )}

          {tab === 'knowledge' && (
            <KnowledgeView
              user={user}
              selectedPath={selectedKBPath}
              onSelectPath={setSelectedKBPath}
              onToggleGitDrawer={() => setGitDrawerOpen((v) => !v)}
              refreshSignal={refreshSignal}
              isDark={isDark}
              notify={notify}
            />
          )}

          {tab === 'external' && user && (
            <ExternalHubView
              onForkedToSkill={(skillPath) => {
                setTab('skills');
                setSelectedSkillPath(skillPath);
                setRefreshSignal((n) => n + 1);
              }}
              notify={notify}
            />
          )}

          {tab === 'ops' && <OpsView user={user} notify={notify} />}

          {tab === 'users' && user?.role === 'admin' && <UsersView currentUser={user} notify={notify} />}

          {showDrawer && (
            <GitDrawer
              path={activePath}
              onClose={() => setGitDrawerOpen(false)}
              onRolledBack={() => setRefreshSignal((n) => n + 1)}
              notify={notify}
            />
          )}
        </main>
      </div>

      <SearchModal open={searchOpen} onClose={() => setSearchOpen(false)} onSelect={handleSearchSelect} />

      <LoginModal
        open={loginOpen}
        onClose={() => setLoginOpen(false)}
        onSuccess={(u) => {
          setUser(u);
          setRefreshSignal((n) => n + 1);
        }}
        notify={notify}
      />

      <TokensModal open={tokensOpen} onClose={() => setTokensOpen(false)} user={user} notify={notify} />

      <ModalDialog open={pwdOpen} onClose={() => setPwdOpen(false)} title="修改登录密码">
        <form onSubmit={(e) => void handleChangePassword(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>当前密码</label>
            <input
              required
              type="password"
              className="input"
              value={oldPwd}
              onChange={(e) => setOldPwd(e.target.value)}
            />
          </div>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>新密码 (≥6位)</label>
            <input
              required
              minLength={6}
              type="password"
              className="input"
              value={newPwd}
              onChange={(e) => setNewPwd(e.target.value)}
            />
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn" onClick={() => setPwdOpen(false)}>
              取消
            </button>
            <button type="submit" className="btn btn-primary">
              更新密码
            </button>
          </div>
        </form>
      </ModalDialog>

      {toast && (
        <div className="toast-banner" role="status" aria-live="polite">
          {toast}
        </div>
      )}
    </div>
  );
};
