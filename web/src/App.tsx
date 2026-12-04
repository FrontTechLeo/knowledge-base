import React, { useCallback, useEffect, useState } from 'react';
import {
  Activity,
  BookOpen,
  DownloadCloud,
  KeyRound,
  Moon,
  Search,
  Sun,
  Wrench,
} from 'lucide-react';
import { api, KBDocument } from './api/client';
import { GitDrawer } from './components/GitDrawer';
import { SearchModal } from './components/SearchModal';
import { ExternalHubView } from './views/ExternalHubView';
import { KnowledgeView } from './views/KnowledgeView';
import { OpsView } from './views/OpsView';
import { SkillsView } from './views/SkillsView';

type Tab = 'skills' | 'knowledge' | 'external' | 'ops';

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

  const [authNeeded, setAuthNeeded] = useState<boolean>(false);
  const [loginToken, setLoginToken] = useState<string>('');

  const notify = useCallback((msg: string) => {
    setToast(msg);
  }, []);

  useEffect(() => {
    if (!toast) return;
    const t = setTimeout(() => setToast(''), 3500);
    return () => clearTimeout(t);
  }, [toast]);

  // Auth status check
  useEffect(() => {
    api
      .authStatus()
      .then((res) => {
        setAuthNeeded(res.auth_mode === 'token' && !res.authenticated);
      })
      .catch(() => {
        // ignore startup check error
      });
  }, []);

  // Theme sync with OS changes & cross-tab storage events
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

  // Cmd/Ctrl + K search shortcut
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

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.authLogin(loginToken);
      setAuthNeeded(false);
      setRefreshSignal((n) => n + 1);
      notify('登录成功');
    } catch (err) {
      notify(`认证失败: ${(err as Error).message}`);
    }
  };

  const activePath = tab === 'skills' ? selectedSkillPath : tab === 'knowledge' ? selectedKBPath : '';
  const showDrawer = gitDrawerOpen && (tab === 'skills' || tab === 'knowledge') && !!activePath;

  if (authNeeded) {
    return (
      <div style={{ height: '100%', display: 'grid', placeItems: 'center', padding: '20px' }}>
        <form onSubmit={(e) => void handleLogin(e)} className="card" style={{ width: '100%', maxWidth: '380px', display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', fontWeight: 600, fontSize: '16px' }}>
            <KeyRound size={18} /> 访问认证 (AUTH_MODE=token)
          </div>
          <input
            type="password"
            required
            className="input"
            placeholder="输入 KB_AUTH_TOKEN..."
            value={loginToken}
            onChange={(e) => setLoginToken(e.target.value)}
          />
          <button type="submit" className="btn btn-primary">
            登录工作台
          </button>
        </form>
      </div>
    );
  }

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="topbar-brand">
          <div className="brand-mark">KB</div>
          <span>Knowledge Base &amp; Skill Hub</span>
          <span className="badge accent">trpc-go + Git SSOT + MCP</span>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <button type="button" className="btn" onClick={() => setSearchOpen(true)}>
            <Search size={14} /> 全局搜索 <kbd style={{ fontSize: '11px', opacity: 0.7 }}>Ctrl+K</kbd>
          </button>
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
          <button
            type="button"
            className={`rail-btn ${tab === 'external' ? 'active' : ''}`}
            onClick={() => setTab('external')}
            title="External Skill Hub"
            aria-label="External Skill Hub"
          >
            <DownloadCloud size={18} />
          </button>
          <button
            type="button"
            className={`rail-btn ${tab === 'ops' ? 'active' : ''}`}
            onClick={() => setTab('ops')}
            title="Ops & Agent Integration"
            aria-label="Ops & Agent Integration"
          >
            <Activity size={18} />
          </button>
        </nav>

        <main className={`ide-grid ${showDrawer ? 'with-drawer' : ''}`}>
          {tab === 'skills' && (
            <SkillsView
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
              selectedPath={selectedKBPath}
              onSelectPath={setSelectedKBPath}
              onToggleGitDrawer={() => setGitDrawerOpen((v) => !v)}
              refreshSignal={refreshSignal}
              isDark={isDark}
              notify={notify}
            />
          )}

          {tab === 'external' && (
            <ExternalHubView
              onForkedToSkill={(skillPath) => {
                setTab('skills');
                setSelectedSkillPath(skillPath);
                setRefreshSignal((n) => n + 1);
              }}
              notify={notify}
            />
          )}

          {tab === 'ops' && <OpsView notify={notify} />}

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

      {toast && (
        <div className="toast-banner" role="status" aria-live="polite">
          {toast}
        </div>
      )}
    </div>
  );
};
