import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  Activity,
  AlertTriangle,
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
  X,
} from 'lucide-react';
import { api, KBDocument, UserInfo } from './api/client';
import { GitDrawer } from './components/GitDrawer';
import { LoginModal } from './components/LoginModal';
import { ModalDialog } from './components/ModalDialog';
import { SearchModal } from './components/SearchModal';
import { TokensModal } from './components/TokensModal';
import { UnsavedDraftsModal } from './components/UnsavedDraftsModal';
import {
  clearDraftsStorage,
  DraftEntry,
  formatPageTitle,
  loadDraftsFromStorage,
  makeKBDraftKey,
  makeSkillDraftKey,
  saveDraftsToStorage,
} from './utils/draftStore';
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
  const [toastState, setToastState] = useState<{ message: string; id: number } | null>(null);
  const [toastHost, setToastHost] = useState<HTMLElement | null>(null);
  const toastRegionRef = useRef<HTMLDivElement>(null);
  const toastRef = useRef<HTMLDivElement>(null);
  const toastTimerRef = useRef<number | null>(null);
  const toastHoverRef = useRef<boolean>(false);
  const [isDark, setIsDark] = useState<boolean>(() => getEffectiveScheme() === 'dark');

  const [user, setUser] = useState<UserInfo | null>(null);
  const [loginOpen, setLoginOpen] = useState<boolean>(false);
  const [tokensOpen, setTokensOpen] = useState<boolean>(false);
  const [pwdOpen, setPwdOpen] = useState<boolean>(false);
  const [oldPwd, setOldPwd] = useState<string>('');
  const [newPwd, setNewPwd] = useState<string>('');

  const [drafts, setDrafts] = useState<Record<string, DraftEntry>>({});
  const [draftsLoadedForUser, setDraftsLoadedForUser] = useState<number | null>(null);
  const [unsavedModalOpen, setUnsavedModalOpen] = useState<boolean>(false);
  const [unsavedModalMode, setUnsavedModalMode] = useState<'manage' | 'logout' | 'recover'>('manage');
  const [savingDraftKey, setSavingDraftKey] = useState<string | null>(null);
  const [pendingSkillFileJump, setPendingSkillFileJump] = useState<{
    skillPath: string;
    relPath: string;
    nonce: number;
  } | null>(null);

  const canUserEdit = !!user && (user.role === 'admin' || user.role === 'editor');

  const draftList = useMemo(
    () => Object.values(drafts).sort((a, b) => b.updatedAt - a.updatedAt),
    [drafts],
  );
  const hasKBDirty = useMemo(() => draftList.some((d) => d.kind === 'kb'), [draftList]);
  const hasSkillDirty = useMemo(() => draftList.some((d) => d.kind === 'skill'), [draftList]);

  useEffect(() => {
    if (!user || !canUserEdit) {
      setDrafts({});
      setDraftsLoadedForUser(null);
      return;
    }
    if (draftsLoadedForUser === user.id) return;
    const restored = loadDraftsFromStorage(user.id);
    setDraftsLoadedForUser(user.id);
    setDrafts(restored);
    if (Object.keys(restored).length > 0) {
      setUnsavedModalMode('recover');
      setUnsavedModalOpen(true);
    }
  }, [user, canUserEdit, draftsLoadedForUser]);

  useEffect(() => {
    if (!user || !canUserEdit || draftsLoadedForUser !== user.id) return;
    saveDraftsToStorage(user.id, drafts);
  }, [user, canUserEdit, draftsLoadedForUser, drafts]);

  useEffect(() => {
    document.title = formatPageTitle(draftList);
  }, [draftList]);

  useEffect(() => {
    if (draftList.length === 0) return;
    const handleBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', handleBeforeUnload);
    return () => window.removeEventListener('beforeunload', handleBeforeUnload);
  }, [draftList.length]);

  const upsertDraft = useCallback((entry: DraftEntry) => {
    setDrafts((prev) => ({ ...prev, [entry.key]: entry }));
  }, []);

  const removeDraft = useCallback((key: string) => {
    setDrafts((prev) => {
      if (!prev[key]) return prev;
      const next = { ...prev };
      delete next[key];
      return next;
    });
  }, []);

  const removeDraftsByPrefix = useCallback((prefix: string) => {
    setDrafts((prev) => {
      let changed = false;
      const next: Record<string, DraftEntry> = {};
      for (const [k, v] of Object.entries(prev)) {
        if (k.startsWith(prefix)) {
          changed = true;
        } else {
          next[k] = v;
        }
      }
      return changed ? next : prev;
    });
  }, []);

  const dismissToast = useCallback(() => {
    if (toastTimerRef.current) {
      window.clearTimeout(toastTimerRef.current);
      toastTimerRef.current = null;
    }
    setToastState(null);
  }, []);

  const scheduleToastDismiss = useCallback((ms = 3500) => {
    if (toastTimerRef.current) {
      window.clearTimeout(toastTimerRef.current);
      toastTimerRef.current = null;
    }
    if (toastHoverRef.current) return;
    toastTimerRef.current = window.setTimeout(() => {
      setToastState(null);
      toastTimerRef.current = null;
    }, ms);
  }, []);

  const notify = useCallback((msg: string) => {
    const openDialogs = document.querySelectorAll('dialog[open]');
    const activeDialog = openDialogs.length > 0 ? (openDialogs[openDialogs.length - 1] as HTMLElement) : null;
    setToastHost(activeDialog || toastRegionRef.current);
    setToastState({ message: msg, id: Date.now() + Math.random() });
  }, []);

  useEffect(() => {
    const syncHostOnClose = () => {
      const openDialogs = document.querySelectorAll('dialog[open]');
      setToastHost(openDialogs.length > 0 ? (openDialogs[openDialogs.length - 1] as HTMLElement) : toastRegionRef.current);
    };
    document.addEventListener('close', syncHostOnClose, true);
    return () => document.removeEventListener('close', syncHostOnClose, true);
  }, []);

  useEffect(() => {
    const el = toastRef.current as (HTMLDivElement & { showPopover?: () => void; hidePopover?: () => void }) | null;
    if (!toastState) {
      if (el && typeof el.hidePopover === 'function') {
        try {
          if (el.matches(':popover-open')) {
            el.hidePopover();
          }
        } catch {
          // ignore
        }
      }
      return;
    }
    if (el && typeof el.showPopover === 'function') {
      try {
        if (el.matches(':popover-open')) {
          el.hidePopover();
        }
        el.showPopover();
      } catch {
        // Fallback to fixed z-index CSS via .toast-open
      }
    }
    scheduleToastDismiss(3500);
    return () => {
      if (toastTimerRef.current) {
        window.clearTimeout(toastTimerRef.current);
        toastTimerRef.current = null;
      }
    };
  }, [toastState, toastHost, scheduleToastDismiss]);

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

  const persistDraftEntry = async (entry: DraftEntry) => {
    if (entry.kind === 'kb') {
      await api.upsertDocument(entry.targetPath, entry.content, `docs: update ${entry.targetPath}`);
      return;
    }
    if (!entry.slug || !entry.scope || !entry.relPath) {
      throw new Error(`Invalid skill draft entry: ${entry.displayPath}`);
    }
    await api.upsertSkillFile(entry.slug, {
      scope: entry.scope,
      rel_path: entry.relPath,
      content: entry.content,
      executable: Boolean(entry.executable),
      commit_message: `chore(skill): update ${entry.slug}/${entry.relPath}`,
    });
  };

  const saveDraftEntry = async (entry: DraftEntry) => {
    setSavingDraftKey(entry.key);
    try {
      await persistDraftEntry(entry);
      const remaining = draftList.length - 1;
      removeDraft(entry.key);
      setRefreshSignal((n) => n + 1);
      notify(`已保存并提交 ${entry.displayPath}`);
      if (remaining <= 0 && unsavedModalMode !== 'logout') {
        setUnsavedModalOpen(false);
      }
    } catch (err) {
      notify(`保存 ${entry.displayPath} 失败: ${(err as Error).message}`);
    } finally {
      setSavingDraftKey(null);
    }
  };

  const saveAllDrafts = async (): Promise<boolean> => {
    if (draftList.length === 0) return true;
    setSavingDraftKey('__all__');
    let savedCount = 0;
    let failedCount = 0;
    let firstError = '';
    try {
      for (const entry of draftList) {
        try {
          await persistDraftEntry(entry);
          removeDraft(entry.key);
          savedCount++;
        } catch (err) {
          failedCount++;
          if (!firstError) firstError = (err as Error).message;
        }
      }
      if (savedCount > 0) {
        setRefreshSignal((n) => n + 1);
      }
      if (failedCount === 0) {
        notify(`已全部保存并提交 ${savedCount} 个文件`);
        if (unsavedModalMode !== 'logout') {
          setUnsavedModalOpen(false);
        }
        return true;
      }
      notify(`已保存 ${savedCount} 个，${failedCount} 个失败: ${firstError}`);
      return false;
    } finally {
      setSavingDraftKey(null);
    }
  };

  const discardSingleDraft = (entry: DraftEntry) => {
    const remaining = draftList.length - 1;
    removeDraft(entry.key);
    setRefreshSignal((n) => n + 1);
    notify(`已放弃对 ${entry.displayPath} 的未保存修改`);
    if (remaining <= 0 && unsavedModalMode !== 'logout') {
      setUnsavedModalOpen(false);
    }
  };

  const discardAllDrafts = () => {
    if (user) {
      clearDraftsStorage(user.id);
    }
    setDrafts({});
    setUnsavedModalOpen(false);
    setRefreshSignal((n) => n + 1);
    notify('已放弃全部未保存的修改');
  };

  const navigateToDraft = (entry: DraftEntry) => {
    setUnsavedModalOpen(false);
    if (entry.kind === 'kb') {
      setSelectedKBPath(entry.targetPath);
      setTab('knowledge');
    } else {
      setSelectedSkillPath(entry.targetPath);
      setPendingSkillFileJump({
        skillPath: entry.targetPath,
        relPath: entry.relPath || 'SKILL.md',
        nonce: Date.now(),
      });
      setTab('skills');
    }
  };

  const performLogout = async (clearStorage = false) => {
    if (clearStorage && user) {
      clearDraftsStorage(user.id);
    }
    await api.authLogout();
    setDrafts({});
    setDraftsLoadedForUser(null);
    setUnsavedModalOpen(false);
    setUser(null);
    if (tab === 'users' || tab === 'external') setTab('skills');
    setRefreshSignal((n) => n + 1);
    notify('已退出登录（当前为公开只读模式）');
  };

  const handleLogoutClick = () => {
    if (draftList.length > 0) {
      setUnsavedModalMode('logout');
      setUnsavedModalOpen(true);
      return;
    }
    void performLogout(false);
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
          {draftList.length > 0 && (
            <button
              type="button"
              className="btn btn-warn"
              data-testid="unsaved-drafts-btn"
              onClick={() => {
                setUnsavedModalMode('manage');
                setUnsavedModalOpen(true);
              }}
              title="查看并管理所有未保存的文件修改"
            >
              <AlertTriangle size={14} /> 未保存 ({draftList.length})
            </button>
          )}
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
              <button type="button" className="btn" onClick={handleLogoutClick}>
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
            {hasSkillDirty && <span className="rail-dot" title="Skills 存在未保存修改" />}
          </button>
          <button
            type="button"
            className={`rail-btn ${tab === 'knowledge' ? 'active' : ''}`}
            onClick={() => setTab('knowledge')}
            title="Knowledge Base"
            aria-label="Knowledge Base"
          >
            <BookOpen size={18} />
            {hasKBDirty && <span className="rail-dot" title="知识库存在未保存修改" />}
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
              drafts={drafts}
              onUpsertDraft={upsertDraft}
              onRemoveDraft={removeDraft}
              onRemoveDraftsByPrefix={removeDraftsByPrefix}
              pendingFileJump={pendingSkillFileJump}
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
              drafts={drafts}
              onUpsertDraft={upsertDraft}
              onRemoveDraft={removeDraft}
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
              onRolledBack={() => {
                if (activePath.startsWith('knowledge/')) {
                  removeDraft(makeKBDraftKey(activePath));
                } else {
                  const m = activePath.match(/^skills\/([^/]+)\/([^/]+)\/SKILL\.md$/);
                  if (m) {
                    removeDraft(makeSkillDraftKey(m[1], m[2], 'SKILL.md'));
                  }
                }
                setRefreshSignal((n) => n + 1);
              }}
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

      <UnsavedDraftsModal
        open={unsavedModalOpen}
        mode={unsavedModalMode}
        drafts={draftList}
        busyKey={savingDraftKey}
        onClose={() => setUnsavedModalOpen(false)}
        onNavigate={navigateToDraft}
        onSaveOne={saveDraftEntry}
        onDiscardOne={discardSingleDraft}
        onSaveAll={async () => {
          await saveAllDrafts();
        }}
        onDiscardAll={discardAllDrafts}
        onConfirmLogoutAfterSaveAll={async () => {
          const allOk = await saveAllDrafts();
          if (allOk) {
            await performLogout(true);
          }
        }}
        onConfirmLogoutDiscardAll={() => void performLogout(true)}
      />

      <div ref={toastRegionRef} role="region" aria-label="系统通知">
        {(() => {
          const portalTarget = toastHost && toastHost.isConnected ? toastHost : toastRegionRef.current;
          const banner = (
            <div
              ref={toastRef}
              className={`toast-banner ${toastState ? 'toast-open' : ''}`}
              role="status"
              aria-live="polite"
              onMouseEnter={() => {
                toastHoverRef.current = true;
                if (toastTimerRef.current) {
                  window.clearTimeout(toastTimerRef.current);
                  toastTimerRef.current = null;
                }
              }}
              onMouseLeave={() => {
                toastHoverRef.current = false;
                if (toastState) scheduleToastDismiss(1800);
              }}
              {...({ popover: 'manual' } as Record<string, string>)}
            >
              <span>{toastState?.message || ''}</span>
              {toastState && (
                <button
                  type="button"
                  className="toast-close"
                  onClick={dismissToast}
                  aria-label="关闭通知"
                >
                  <X size={13} />
                </button>
              )}
            </div>
          );
          return portalTarget ? createPortal(banner, portalTarget) : banner;
        })()}
      </div>
    </div>
  );
};
