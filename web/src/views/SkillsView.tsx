import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Download,
  Eye,
  FilePlus2,
  GitBranch,
  Globe,
  ImagePlus,
  Lock,
  Package,
  Plus,
  Save,
  Tag,
  Trash2,
  Upload,
  Wrench,
} from 'lucide-react';
import { api, KBDocument, LintWarning, SkillFile, UserInfo } from '../api/client';
import { CodeEditor } from '../components/CodeEditor';
import { MarkdownPreview } from '../components/MarkdownPreview';
import { ModalDialog } from '../components/ModalDialog';
import { SkillFileTree } from '../components/SkillFileTree';
import { DraftEntry, makeSkillDraftKey } from '../utils/draftStore';
import { hasUnsavedChanges } from '../utils/editorState';

interface SkillsViewProps {
  user: UserInfo | null;
  selectedPath?: string;
  onSelectPath: (path: string) => void;
  onToggleGitDrawer: () => void;
  refreshSignal: number;
  isDark: boolean;
  notify: (msg: string) => void;
  drafts: Record<string, DraftEntry>;
  onUpsertDraft: (entry: DraftEntry) => void;
  onRemoveDraft: (key: string) => void;
  onRemoveDraftsByPrefix: (prefix: string) => void;
  pendingFileJump?: { skillPath: string; relPath: string; nonce: number } | null;
  onConsumeFileJump?: () => void;
}

export const SkillsView: React.FC<SkillsViewProps> = ({
  user,
  selectedPath,
  onSelectPath,
  onToggleGitDrawer,
  refreshSignal,
  isDark,
  notify,
  drafts,
  onUpsertDraft,
  onRemoveDraft,
  onRemoveDraftsByPrefix,
  pendingFileJump,
  onConsumeFileJump,
}) => {
  const [skills, setSkills] = useState<KBDocument[]>([]);
  const [files, setFiles] = useState<SkillFile[]>([]);
  const [activeRelPath, setActiveRelPath] = useState<string>('SKILL.md');
  const [activeFileMeta, setActiveFileMeta] = useState<SkillFile | null>(null);
  const [content, setContent] = useState<string>('');
  const [savedContent, setSavedContent] = useState<string>('');
  const [executable, setExecutable] = useState<boolean>(false);
  const [savedExecutable, setSavedExecutable] = useState<boolean>(false);
  const [warnings, setWarnings] = useState<LintWarning[]>([]);
  const [showPreview, setShowPreview] = useState<boolean>(false);
  const [saving, setSaving] = useState<boolean>(false);

  // Dialog states
  const [newSkillOpen, setNewSkillOpen] = useState(false);
  const [newSkillSlug, setNewSkillSlug] = useState('');
  const [newSkillDelivery, setNewSkillDelivery] = useState<'local' | 'mcp-only'>('local');
  const [newSkillVisibility, setNewSkillVisibility] = useState<'private' | 'public'>('private');
  const [newSkillDesc, setNewSkillDesc] = useState('');

  const [newFileOpen, setNewFileOpen] = useState(false);
  const [newFileRelPath, setNewFileRelPath] = useState('scripts/helper.sh');

  const [uploadModalOpen, setUploadModalOpen] = useState(false);
  const [uploadTargetDir, setUploadTargetDir] = useState('bin');
  const [uploadCustomName, setUploadCustomName] = useState('');
  const [uploadExec, setUploadExec] = useState(true);
  const [uploadPickedFile, setUploadPickedFile] = useState<File | null>(null);
  const [uploading, setUploading] = useState(false);

  const [tagDialogOpen, setTagDialogOpen] = useState(false);
  const [tagVersion, setTagVersion] = useState('v1.0.0');
  const [tagMessage, setTagMessage] = useState('');

  const [deleteSkillOpen, setDeleteSkillOpen] = useState(false);

  const mdImgInputRef = useRef<HTMLInputElement>(null);
  const draftsRef = useRef(drafts);
  draftsRef.current = drafts;
  const activeRelPathRef = useRef(activeRelPath);
  activeRelPathRef.current = activeRelPath;
  const prevSkillPathRef = useRef<string>('');
  const consumedJumpNonceRef = useRef<number>(0);

  const canEdit = !!user && (user.role === 'admin' || user.role === 'editor');

  const selectedSkill = useMemo(() => {
    if (!skills.length) return undefined;
    return skills.find((s) => s.path === selectedPath) || skills[0];
  }, [skills, selectedPath]);

  const canToggleVisibility =
    !!user &&
    !!selectedSkill &&
    (user.role === 'admin' ||
      (user.role === 'editor' && (selectedSkill.owner_id === 0 || selectedSkill.owner_id === user.id)));

  const loadSkills = async () => {
    try {
      const res = await api.listDocuments({ kind: 'skill' });
      const list = res.documents || [];
      setSkills(list);
      if (list.length > 0 && (!selectedPath || !list.some((s) => s.path === selectedPath))) {
        const preferred = list.find((s) => s.scope === 'personal') || list[0];
        onSelectPath(preferred.path);
      }
    } catch (e) {
      notify(`加载 Skills 失败: ${(e as Error).message}`);
    }
  };

  useEffect(() => {
    void loadSkills();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshSignal, user?.id]);

  const applyLoadedSkillFile = (skill: KBDocument, file: SkillFile, skipDraftForRel?: string) => {
    const serverTxt = file.content || '';
    const serverExec = Boolean(file.executable);
    setActiveFileMeta(file);
    setSavedContent(serverTxt);
    setSavedExecutable(serverExec);
    if (!file.is_binary && canEdit && skipDraftForRel !== file.rel_path) {
      const key = makeSkillDraftKey(skill.scope, skill.slug, file.rel_path);
      const existing = draftsRef.current[key];
      if (
        existing &&
        hasUnsavedChanges({
          content: existing.content,
          savedContent: serverTxt,
          executable: existing.executable,
          savedExecutable: serverExec,
        })
      ) {
        setContent(existing.content);
        setExecutable(existing.executable !== undefined ? Boolean(existing.executable) : serverExec);
        return;
      }
      if (existing) {
        onRemoveDraft(key);
      }
    }
    setContent(serverTxt);
    setExecutable(serverExec);
  };

  const loadSkillBundle = async (skill: KBDocument, targetRel = 'SKILL.md', skipDraftForRel?: string) => {
    try {
      const res = await api.listSkillFiles(skill.slug, skill.scope);
      const fileList = res.files || [];
      setFiles(fileList);
      setWarnings(res.skill_doc?.lint_warnings || skill.lint_warnings || []);
      const picked = fileList.some((f) => f.rel_path === targetRel) ? targetRel : 'SKILL.md';
      setActiveRelPath(picked);
      const fRes = await api.getSkillFile(skill.slug, picked, skill.scope);
      applyLoadedSkillFile(skill, fRes.file, skipDraftForRel);
    } catch (e) {
      notify(`加载 Skill 文件失败: ${(e as Error).message}`);
    }
  };

  useEffect(() => {
    if (!selectedSkill) return;
    let targetRel = 'SKILL.md';
    if (
      pendingFileJump &&
      pendingFileJump.nonce !== consumedJumpNonceRef.current &&
      pendingFileJump.skillPath === selectedSkill.path
    ) {
      consumedJumpNonceRef.current = pendingFileJump.nonce;
      targetRel = pendingFileJump.relPath || 'SKILL.md';
      onConsumeFileJump?.();
    } else if (prevSkillPathRef.current === selectedSkill.path) {
      targetRel = activeRelPathRef.current || 'SKILL.md';
    }
    prevSkillPathRef.current = selectedSkill.path;
    void loadSkillBundle(selectedSkill, targetRel);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedSkill?.path, refreshSignal, pendingFileJump?.nonce]);

  const switchBundleFile = async (rel: string) => {
    if (!selectedSkill) return;
    try {
      setActiveRelPath(rel);
      const res = await api.getSkillFile(selectedSkill.slug, rel, selectedSkill.scope);
      applyLoadedSkillFile(selectedSkill, res.file);
    } catch (e) {
      notify(`读取文件失败: ${(e as Error).message}`);
    }
  };

  const dirty = hasUnsavedChanges({
    content,
    savedContent,
    executable,
    savedExecutable,
    isBinary: !!activeFileMeta?.is_binary,
  });

  const syncSkillDraft = (nextContent: string, nextExecutable: boolean) => {
    if (!selectedSkill || !canEdit || activeFileMeta?.is_binary) return;
    const key = makeSkillDraftKey(selectedSkill.scope, selectedSkill.slug, activeRelPath);
    if (
      hasUnsavedChanges({
        content: nextContent,
        savedContent,
        executable: nextExecutable,
        savedExecutable,
        isBinary: false,
      })
    ) {
      onUpsertDraft({
        key,
        kind: 'skill',
        targetPath: selectedSkill.path,
        displayPath: `${selectedSkill.slug} / ${activeRelPath}`,
        scope: selectedSkill.scope,
        slug: selectedSkill.slug,
        relPath: activeRelPath,
        content: nextContent,
        baseContent: savedContent,
        executable: nextExecutable,
        baseExecutable: savedExecutable,
        updatedAt: Date.now(),
      });
    } else {
      onRemoveDraft(key);
    }
  };

  const handleSave = async () => {
    if (!selectedSkill || !canEdit || saving || activeFileMeta?.is_binary || !dirty) return;
    setSaving(true);
    try {
      const res = await api.upsertSkillFile(selectedSkill.slug, {
        scope: selectedSkill.scope,
        rel_path: activeRelPath,
        content,
        executable,
        commit_message: `chore(skill): update ${selectedSkill.slug}/${activeRelPath}`,
      });
      setSavedContent(content);
      setSavedExecutable(executable);
      onRemoveDraft(makeSkillDraftKey(selectedSkill.scope, selectedSkill.slug, activeRelPath));
      setWarnings(res.lint_warnings || []);
      notify(`已保存并提交 ${selectedSkill.slug}/${activeRelPath} (${res.commit_sha.slice(0, 8)})`);
      await loadSkills();
      const filesRes = await api.listSkillFiles(selectedSkill.slug, selectedSkill.scope);
      setFiles(filesRes.files || []);
    } catch (e) {
      notify(`保存失败: ${(e as Error).message}`);
    } finally {
      setSaving(false);
    }
  };

  const handleToggleVisibility = async () => {
    if (!selectedSkill || !canToggleVisibility) return;
    const nextVis = selectedSkill.visibility === 'public' ? 'private' : 'public';
    try {
      await api.setVisibility(selectedSkill.path, nextVis);
      onRemoveDraft(makeSkillDraftKey(selectedSkill.scope, selectedSkill.slug, 'SKILL.md'));
      notify(`已将 ${selectedSkill.slug} 设为 ${nextVis === 'public' ? '公开' : '私有'}`);
      await loadSkills();
      await loadSkillBundle(selectedSkill, activeRelPath, 'SKILL.md');
    } catch (err) {
      notify(`切换可见性失败: ${(err as Error).message}`);
    }
  };

  const handleUploadImageForMarkdown = async (file: File): Promise<string | null> => {
    if (!canEdit) return null;
    try {
      const res = await api.uploadAsset(file);
      notify(`图片已上传到 MinIO: ${res.key}`);
      return res.url;
    } catch (e) {
      notify(`图片上传失败: ${(e as Error).message}`);
      return null;
    }
  };

  const handleUploadBinarySubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedSkill || !uploadPickedFile || uploading) return;
    setUploading(true);
    try {
      const dir = uploadTargetDir.trim().replace(/^\/+|\/+$/g, '');
      const fname = uploadCustomName.trim() || uploadPickedFile.name;
      const rel = dir ? `${dir}/${fname}` : fname;
      const res = await api.uploadSkillFile(
        selectedSkill.slug,
        selectedSkill.scope,
        rel,
        uploadPickedFile,
        uploadExec,
      );
      setUploadModalOpen(false);
      setUploadPickedFile(null);
      setUploadCustomName('');
      notify(`已上传 ${rel} (${res.file.storage_mode}, ${res.file.size_bytes} bytes)`);
      await loadSkillBundle(selectedSkill, rel);
    } catch (err) {
      notify(`上传失败: ${(err as Error).message}`);
    } finally {
      setUploading(false);
    }
  };

  const handleCreateSkill = async (e: React.FormEvent) => {
    e.preventDefault();
    const slug = newSkillSlug.trim().toLowerCase();
    if (!slug) return;
    const desc =
      newSkillDesc.trim() ||
      `Use this skill when working with ${slug} workflows and operational procedures.`;
    const template = `---\nname: ${slug}\ndescription: ${desc}\ndelivery: ${newSkillDelivery}\nvisibility: ${newSkillVisibility}\ntags:\n  - custom\n---\n\n# ${slug}\n\nDescribe step-by-step instructions for agents here.\n`;
    const targetPath = `skills/personal/${slug}/SKILL.md`;
    try {
      await api.upsertDocument(targetPath, template, `feat(skill): create ${slug}`, newSkillVisibility);
      setNewSkillOpen(false);
      setNewSkillSlug('');
      setNewSkillDesc('');
      notify(`已创建 Skill: ${slug}`);
      await loadSkills();
      onSelectPath(targetPath);
    } catch (err) {
      notify(`创建 Skill 失败: ${(err as Error).message}`);
    }
  };

  const handleCreateFile = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedSkill) return;
    const rel = newFileRelPath.trim().replace(/^\/+/, '');
    if (!rel) return;
    const initial = rel.endsWith('.sh')
      ? '#!/usr/bin/env bash\nset -euo pipefail\necho "ok"\n'
      : rel.endsWith('.py')
        ? '#!/usr/bin/env python3\nprint("ok")\n'
        : `# ${rel}\n`;
    try {
      await api.upsertSkillFile(selectedSkill.slug, {
        scope: selectedSkill.scope,
        rel_path: rel,
        content: initial,
        executable: rel.endsWith('.sh'),
        commit_message: `feat(skill): add ${selectedSkill.slug}/${rel}`,
      });
      setNewFileOpen(false);
      await loadSkillBundle(selectedSkill, rel);
      notify(`已添加文件 ${rel}`);
    } catch (err) {
      notify(`添加文件失败: ${(err as Error).message}`);
    }
  };

  const handleDeleteCurrentFile = async () => {
    if (!selectedSkill || activeRelPath === 'SKILL.md') return;
    try {
      const removedRel = activeRelPath;
      await api.deleteSkillFile(selectedSkill.slug, removedRel, selectedSkill.scope);
      onRemoveDraft(makeSkillDraftKey(selectedSkill.scope, selectedSkill.slug, removedRel));
      notify(`已删除文件 ${removedRel}`);
      await loadSkillBundle(selectedSkill, 'SKILL.md');
    } catch (err) {
      notify(`删除文件失败: ${(err as Error).message}`);
    }
  };

  const handleCreateTag = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedSkill || !tagVersion.trim()) return;
    try {
      const res = await api.createSkillTag(
        selectedSkill.slug,
        selectedSkill.scope,
        tagVersion.trim(),
        tagMessage.trim(),
      );
      setTagDialogOpen(false);
      setTagMessage('');
      notify(`已打发布 Tag: ${res.tag_name}`);
      await loadSkills();
    } catch (err) {
      notify(`创建 Tag 失败: ${(err as Error).message}`);
    }
  };

  const handleDeleteSkill = async () => {
    if (!selectedSkill) return;
    try {
      await api.deleteDocument(selectedSkill.path);
      onRemoveDraftsByPrefix(`skill:${selectedSkill.scope}:${selectedSkill.slug}:`);
      setDeleteSkillOpen(false);
      notify(`已删除 Skill ${selectedSkill.slug}`);
      onSelectPath('');
      await loadSkills();
    } catch (err) {
      notify(`删除失败: ${(err as Error).message}`);
    }
  };

  const personalSkills = skills.filter((s) => s.scope === 'personal');
  const externalSkills = skills.filter((s) => s.scope === 'external');
  const isMarkdownFile = activeRelPath.toLowerCase().endsWith('.md');

  const dirtySkillKeys = useMemo(() => {
    const set = new Set<string>();
    for (const d of Object.values(drafts)) {
      if (d.kind === 'skill' && d.scope && d.slug) {
        set.add(`${d.scope}:${d.slug}`);
      }
    }
    return set;
  }, [drafts]);

  const dirtyRelPaths = useMemo(() => {
    const set = new Set<string>();
    if (!selectedSkill) return set;
    for (const d of Object.values(drafts)) {
      if (d.kind === 'skill' && d.scope === selectedSkill.scope && d.slug === selectedSkill.slug && d.relPath) {
        set.add(d.relPath);
      }
    }
    return set;
  }, [drafts, selectedSkill]);

  return (
    <div style={{ display: 'contents' }}>
      <aside className="sidebar">
        <div className="sidebar-header">
          <span style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
            <Wrench size={14} /> Skills ({skills.length})
          </span>
          {canEdit && (
            <button type="button" className="btn btn-icon" onClick={() => setNewSkillOpen(true)} title="新建 Skill">
              <Plus size={14} />
            </button>
          )}
        </div>

        <div className="scroller" style={{ flex: 1, overflow: 'auto', padding: '10px 8px' }}>
          <div style={{ fontSize: '11px', fontWeight: 600, color: 'var(--text-muted)', padding: '4px 8px' }}>
            PERSONAL ({personalSkills.length})
          </div>
          {personalSkills.map((s) => (
            <button
              key={s.path}
              type="button"
              className={`tree-item ${selectedSkill?.path === s.path ? 'selected' : ''}`}
              onClick={() => onSelectPath(s.path)}
            >
              <span style={{ display: 'flex', alignItems: 'center', gap: '5px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                {s.visibility === 'public' ? <Globe size={12} /> : <Lock size={12} />}
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{s.slug}</span>
              </span>
              <span style={{ display: 'flex', alignItems: 'center', gap: '4px', flexShrink: 0 }}>
                {dirtySkillKeys.has(`${s.scope}:${s.slug}`) && <span className="dirty-dot" title="有未保存修改" />}
                <span className={`badge ${s.delivery === 'mcp-only' ? 'warn' : 'ok'}`}>
                  {s.delivery === 'mcp-only' ? 'mcp' : 'local'}
                </span>
                {s.lint_warnings?.length > 0 && <span className="badge err">{s.lint_warnings.length}</span>}
              </span>
            </button>
          ))}

          <div style={{ fontSize: '11px', fontWeight: 600, color: 'var(--text-muted)', padding: '12px 8px 4px' }}>
            EXTERNAL ({externalSkills.length})
          </div>
          {externalSkills.length === 0 && (
            <div style={{ fontSize: '12px', color: 'var(--text-muted)', padding: '4px 8px' }}>
              暂无公开外部 Skill
            </div>
          )}
          {externalSkills.map((s) => (
            <button
              key={s.path}
              type="button"
              className={`tree-item ${selectedSkill?.path === s.path ? 'selected' : ''}`}
              onClick={() => onSelectPath(s.path)}
            >
              <span style={{ display: 'flex', alignItems: 'center', gap: '5px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                {s.visibility === 'public' ? <Globe size={12} /> : <Lock size={12} />}
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{s.slug}</span>
              </span>
              <span style={{ display: 'flex', alignItems: 'center', gap: '4px', flexShrink: 0 }}>
                {dirtySkillKeys.has(`${s.scope}:${s.slug}`) && <span className="dirty-dot" title="有未保存修改" />}
                <span className="badge accent">ext</span>
              </span>
            </button>
          ))}
        </div>
      </aside>

      <section className="main-pane">
        {!selectedSkill ? (
          <div style={{ padding: '40px', color: 'var(--text-muted)' }}>
            {user ? '请选择或新建一个 Skill' : '当前暂无公开 Skill，请登录后查看私有 Skill'}
          </div>
        ) : (
          <>
            <div className="pane-toolbar">
              <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <strong style={{ fontSize: '14px' }}>{selectedSkill.slug}</strong>
                <code style={{ fontSize: '11.5px', color: 'var(--text-muted)' }}>/ {activeRelPath}</code>
                <span className={`badge ${selectedSkill.visibility === 'public' ? 'ok' : ''}`}>
                  {selectedSkill.visibility === 'public' ? <Globe size={11} /> : <Lock size={11} />}
                  {selectedSkill.visibility === 'public' ? '公开' : '私有'}
                </span>
                <span className={`badge ${selectedSkill.delivery === 'mcp-only' ? 'warn' : 'ok'}`}>
                  {selectedSkill.delivery}
                </span>
                {selectedSkill.version_tag && (
                  <span className="badge accent">
                    <Tag size={11} /> {selectedSkill.version_tag}
                  </span>
                )}
                {dirty && <span className="badge warn">未保存</span>}
              </div>

              <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                {canEdit && activeRelPath !== 'SKILL.md' && !activeFileMeta?.is_binary && (
                  <label style={{ display: 'inline-flex', alignItems: 'center', gap: '4px', fontSize: '12px', marginRight: '4px' }}>
                    <input
                      type="checkbox"
                      checked={executable}
                      onChange={(e) => {
                        const nextExec = e.target.checked;
                        setExecutable(nextExec);
                        syncSkillDraft(content, nextExec);
                      }}
                    />
                    可执行 (+x)
                  </label>
                )}
                {canEdit && isMarkdownFile && (
                  <>
                    <input
                      ref={mdImgInputRef}
                      type="file"
                      accept="image/*"
                      style={{ display: 'none' }}
                      onChange={async (e) => {
                        const f = e.target.files?.[0];
                        if (f) {
                          const url = await handleUploadImageForMarkdown(f);
                          if (url) {
                            const next = `${content}\n![${f.name}](${url})\n`;
                            setContent(next);
                            syncSkillDraft(next, executable);
                          }
                        }
                        e.target.value = '';
                      }}
                    />
                    <button type="button" className="btn" onClick={() => mdImgInputRef.current?.click()}>
                      <ImagePlus size={14} /> 插入图片
                    </button>
                  </>
                )}
                {canToggleVisibility && (
                  <button type="button" className="btn" onClick={() => void handleToggleVisibility()}>
                    {selectedSkill.visibility === 'public' ? <Lock size={14} /> : <Globe size={14} />}
                    {selectedSkill.visibility === 'public' ? '设为私有' : '设为公开'}
                  </button>
                )}
                {!activeFileMeta?.is_binary && (
                  <button type="button" className="btn" onClick={() => setShowPreview((v) => !v)}>
                    <Eye size={14} /> {showPreview ? '隐藏预览' : '分栏预览'}
                  </button>
                )}
                {canEdit && (
                  <button type="button" className="btn" onClick={() => setTagDialogOpen(true)}>
                    <Tag size={14} /> 发布 Tag
                  </button>
                )}
                <button type="button" className="btn" onClick={onToggleGitDrawer}>
                  <GitBranch size={14} /> Git 历史
                </button>
                {canEdit && (
                  <>
                    <button type="button" className="btn btn-danger" onClick={() => setDeleteSkillOpen(true)}>
                      <Trash2 size={14} /> 删除
                    </button>
                    {!activeFileMeta?.is_binary && (
                      <button
                        type="button"
                        className={dirty || saving ? 'btn btn-primary' : 'btn'}
                        data-dirty={dirty ? 'true' : 'false'}
                        disabled={!dirty || saving}
                        title={dirty ? '保存并提交到 Git (Ctrl/Cmd+S)' : '当前没有未保存的修改'}
                        onClick={() => void handleSave()}
                      >
                        <Save size={14} /> {saving ? '保存中...' : '保存并提交'}
                      </button>
                    )}
                  </>
                )}
              </div>
            </div>

            {/* Skill Bundle Explorer + Editor/Inspector */}
            <div style={{ flex: 1, display: 'grid', gridTemplateColumns: '230px 1fr', minHeight: 0, overflow: 'hidden' }}>
              <div
                style={{
                  borderRight: '1px solid var(--border-subtle)',
                  background: 'var(--bg-surface)',
                  display: 'flex',
                  flexDirection: 'column',
                  minHeight: 0,
                }}
              >
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: '4px',
                    padding: '7px 8px',
                    borderBottom: '1px solid var(--border-subtle)',
                    background: 'var(--bg-elevated)',
                  }}
                >
                  <span style={{ fontSize: '11.5px', fontWeight: 600, color: 'var(--text-secondary)' }}>
                    目录文件 ({files.length})
                  </span>
                  {canEdit && (
                    <div style={{ display: 'flex', gap: '4px' }}>
                      <button
                        type="button"
                        className="btn"
                        style={{ padding: '2px 6px', fontSize: '11px' }}
                        onClick={() => setNewFileOpen(true)}
                        title="新建文本或脚本文件"
                      >
                        <FilePlus2 size={12} /> 文本
                      </button>
                      <button
                        type="button"
                        className="btn"
                        style={{ padding: '2px 6px', fontSize: '11px' }}
                        onClick={() => {
                          setUploadTargetDir('bin');
                          setUploadCustomName('');
                          setUploadPickedFile(null);
                          setUploadExec(true);
                          setUploadModalOpen(true);
                        }}
                        title="上传二进制或资源文件"
                      >
                        <Upload size={12} /> 上传
                      </button>
                    </div>
                  )}
                </div>

                <SkillFileTree
                  files={files}
                  activeRelPath={activeRelPath}
                  dirtyRelPaths={dirtyRelPaths}
                  onSelect={(rel) => void switchBundleFile(rel)}
                />

                {canEdit && activeRelPath !== 'SKILL.md' && (
                  <div style={{ padding: '6px 8px', borderTop: '1px solid var(--border-subtle)' }}>
                    <button
                      type="button"
                      className="btn btn-danger"
                      style={{ width: '100%', justifyContent: 'center', fontSize: '12px', padding: '4px 8px' }}
                      onClick={() => void handleDeleteCurrentFile()}
                    >
                      <Trash2 size={12} /> 删除 {activeRelPath}
                    </button>
                  </div>
                )}
              </div>

              {activeFileMeta?.is_binary ? (
                <div className="page-container scroller">
                  <div className="card" style={{ maxWidth: '640px', display: 'flex', flexDirection: 'column', gap: '12px' }}>
                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                      <span style={{ display: 'flex', alignItems: 'center', gap: '8px', fontWeight: 600, fontSize: '15px' }}>
                        <Package size={18} /> 二进制 / 资源文件: {activeFileMeta.rel_path}
                      </span>
                      <span className="badge accent">
                        存储: {activeFileMeta.storage_mode === 'minio' ? 'MinIO 对象存储' : 'Git 仓库'}
                      </span>
                    </div>

                    <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '8px', fontSize: '13px' }}>
                      <div>MIME 类型: <code>{activeFileMeta.content_type}</code></div>
                      <div>文件大小: <strong>{activeFileMeta.size_bytes.toLocaleString()} bytes</strong></div>
                      <div>可执行权限: {activeFileMeta.executable ? <span className="badge ok">0755 (+x)</span> : <span className="badge">0644</span>}</div>
                      <div>SHA-256: <code style={{ fontSize: '11.5px' }}>{activeFileMeta.sha256.slice(0, 16)}...</code></div>
                    </div>

                    {activeFileMeta.content_type?.startsWith('image/') && (
                      <div style={{ padding: '10px', borderRadius: '8px', background: 'var(--bg-app)', border: '1px solid var(--border-subtle)' }}>
                        <img
                          src={api.skillDownloadUrl(selectedSkill.slug, activeFileMeta.rel_path, selectedSkill.scope, true)}
                          alt={activeFileMeta.rel_path}
                          style={{ maxWidth: '100%', maxHeight: '320px', borderRadius: '6px' }}
                        />
                      </div>
                    )}

                    <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
                      <a
                        className="btn btn-primary"
                        href={api.skillDownloadUrl(selectedSkill.slug, activeFileMeta.rel_path, selectedSkill.scope)}
                      >
                        <Download size={14} /> 下载文件
                      </a>
                      {canEdit && (
                        <button
                          type="button"
                          className="btn"
                          onClick={() => {
                            const parts = activeFileMeta.rel_path.split('/');
                            const fname = parts.pop() || '';
                            setUploadTargetDir(parts.join('/'));
                            setUploadCustomName(fname);
                            setUploadExec(activeFileMeta.executable);
                            setUploadPickedFile(null);
                            setUploadModalOpen(true);
                          }}
                        >
                          <Upload size={14} /> 替换上传
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              ) : (
                <div className={`split-workbench ${showPreview ? 'split' : ''}`}>
                  <div className="editor-column">
                    <CodeEditor
                      value={content}
                      onChange={(val) => {
                        setContent(val);
                        syncSkillDraft(val, executable);
                      }}
                      onSave={() => void handleSave()}
                      onUploadFile={canEdit && isMarkdownFile ? handleUploadImageForMarkdown : undefined}
                      filename={activeRelPath}
                      readOnly={!canEdit}
                      isDark={isDark}
                    />
                  </div>
                  {showPreview && (
                    <div className="preview-column scroller">
                      <MarkdownPreview content={content} isDark={isDark} />
                    </div>
                  )}
                </div>
              )}
            </div>

            {/* Bottom Skill Linter Diagnostics */}
            <div
              className="scroller"
              style={{
                height: '105px',
                overflow: 'auto',
                padding: '8px 14px',
                background: 'var(--bg-surface)',
                borderTop: '1px solid var(--border-subtle)',
              }}
            >
              <div style={{ fontSize: '11.5px', fontWeight: 600, color: 'var(--text-secondary)', marginBottom: '6px' }}>
                SKILL.md 规范 Linter 诊断 ({warnings.length})
              </div>
              {warnings.length === 0 ? (
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px', color: 'var(--ok)', fontSize: '12.5px' }}>
                  <CheckCircle2 size={14} /> 符合 SKILL.md 规范（Frontmatter 完整、命名合法、正文行数与相对路径均正常）
                </div>
              ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                  {warnings.map((w, i) => (
                    <div key={i} style={{ display: 'flex', alignItems: 'center', gap: '8px', fontSize: '12.5px' }}>
                      <span className={`badge ${w.level === 'error' ? 'err' : 'warn'}`}>
                        <AlertTriangle size={11} /> {w.level.toUpperCase()}
                      </span>
                      <code style={{ fontSize: '11.5px', color: 'var(--text-muted)' }}>
                        L{w.line} [{w.code}]
                      </code>
                      <span>{w.message}</span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </>
        )}
      </section>

      <ModalDialog open={newSkillOpen} onClose={() => setNewSkillOpen(false)} title="新建 Skill">
        <form onSubmit={(e) => void handleCreateSkill(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              Skill Slug（小写字母与连字符）
            </label>
            <input
              required
              pattern="^[a-z0-9][a-z0-9-]{0,63}$"
              className="input"
              placeholder="e.g. deploy-checker"
              value={newSkillSlug}
              onChange={(e) => setNewSkillSlug(e.target.value)}
            />
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '10px' }}>
            <div>
              <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
                分发模式 (delivery)
              </label>
              <select
                className="select"
                value={newSkillDelivery}
                onChange={(e) => setNewSkillDelivery(e.target.value as 'local' | 'mcp-only')}
              >
                <option value="local">local（kb-sync 同步 + MCP）</option>
                <option value="mcp-only">mcp-only（仅 MCP 按需读取）</option>
              </select>
            </div>
            <div>
              <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
                可见性 (visibility)
              </label>
              <select
                className="select"
                value={newSkillVisibility}
                onChange={(e) => setNewSkillVisibility(e.target.value as 'private' | 'public')}
              >
                <option value="private">private（团队私有，需凭证）</option>
                <option value="public">public（公开，免凭证查看/拉取）</option>
              </select>
            </div>
          </div>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              触发描述 (description)
            </label>
            <textarea
              rows={3}
              className="textarea"
              placeholder="描述何种场景下 Agent 应该激活本 Skill..."
              value={newSkillDesc}
              onChange={(e) => setNewSkillDesc(e.target.value)}
            />
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn" onClick={() => setNewSkillOpen(false)}>
              取消
            </button>
            <button type="submit" className="btn btn-primary">
              创建 Skill
            </button>
          </div>
        </form>
      </ModalDialog>

      <ModalDialog open={newFileOpen} onClose={() => setNewFileOpen(false)} title="新增 Skill 文本/脚本文件">
        <form onSubmit={(e) => void handleCreateFile(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              相对路径（如 scripts/check.sh 或 references/guide.md）
            </label>
            <input
              required
              className="input"
              value={newFileRelPath}
              onChange={(e) => setNewFileRelPath(e.target.value)}
            />
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn" onClick={() => setNewFileOpen(false)}>
              取消
            </button>
            <button type="submit" className="btn btn-primary">
              创建文件
            </button>
          </div>
        </form>
      </ModalDialog>

      <ModalDialog open={uploadModalOpen} onClose={() => setUploadModalOpen(false)} title="上传 Skill 二进制 / 资源文件">
        <form onSubmit={(e) => void handleUploadBinarySubmit(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div style={{ fontSize: '12.5px', color: 'var(--text-secondary)' }}>
            支持上传可执行程序、工具包或图片附件（最大 50MB；≤2MB 直接存 Git，&gt;2MB 自动存 MinIO 并在 <code>kb-sync</code> 时透明还原）。
          </div>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              选择本地文件
            </label>
            <input
              required
              type="file"
              className="input"
              onChange={(e) => setUploadPickedFile(e.target.files?.[0] || null)}
            />
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '10px' }}>
            <div>
              <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
                目标子目录（如 bin、scripts、assets）
              </label>
              <input
                className="input"
                placeholder="bin"
                value={uploadTargetDir}
                onChange={(e) => setUploadTargetDir(e.target.value)}
              />
            </div>
            <div>
              <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
                保存文件名（留空用原文件名）
              </label>
              <input
                className="input"
                placeholder={uploadPickedFile?.name || 'my-tool'}
                value={uploadCustomName}
                onChange={(e) => setUploadCustomName(e.target.value)}
              />
            </div>
          </div>
          <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13px' }}>
            <input type="checkbox" checked={uploadExec} onChange={(e) => setUploadExec(e.target.checked)} />
            赋予可执行权限 (<code>chmod +x</code> / 0755)
          </label>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn" onClick={() => setUploadModalOpen(false)}>
              取消
            </button>
            <button type="submit" className="btn btn-primary" disabled={uploading || !uploadPickedFile}>
              <Upload size={14} /> {uploading ? '上传中...' : '上传并提交'}
            </button>
          </div>
        </form>
      </ModalDialog>

      <ModalDialog open={tagDialogOpen} onClose={() => setTagDialogOpen(false)} title="发布 Skill 版本 Tag">
        <form onSubmit={(e) => void handleCreateTag(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              SemVer 版本号
            </label>
            <input
              required
              className="input"
              placeholder="v1.0.0"
              value={tagVersion}
              onChange={(e) => setTagVersion(e.target.value)}
            />
          </div>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              发布说明
            </label>
            <input
              className="input"
              placeholder="Release notes..."
              value={tagMessage}
              onChange={(e) => setTagMessage(e.target.value)}
            />
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn" onClick={() => setTagDialogOpen(false)}>
              取消
            </button>
            <button type="submit" className="btn btn-primary">
              创建 Git Tag
            </button>
          </div>
        </form>
      </ModalDialog>

      <ModalDialog open={deleteSkillOpen} onClose={() => setDeleteSkillOpen(false)} title="确认删除 Skill">
        <p style={{ marginTop: 0 }}>
          确定要删除 Skill <code>{selectedSkill?.slug}</code>（包含其所有脚本、二进制和参考文档）吗？该操作会写入 Git 删除提交。
        </p>
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
          <button type="button" className="btn" onClick={() => setDeleteSkillOpen(false)}>
            取消
          </button>
          <button type="button" className="btn btn-danger" onClick={() => void handleDeleteSkill()}>
            确认删除
          </button>
        </div>
      </ModalDialog>
    </div>
  );
};
