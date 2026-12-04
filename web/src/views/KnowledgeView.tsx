import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  BookOpen,
  Columns2,
  Eye,
  FileText,
  Folder,
  GitBranch,
  Globe,
  ImagePlus,
  Lock,
  Plus,
  Save,
  Trash2,
} from 'lucide-react';
import { api, KBDocument, TreeNode, UserInfo } from '../api/client';
import { CodeEditor } from '../components/CodeEditor';
import { MarkdownPreview } from '../components/MarkdownPreview';
import { ModalDialog } from '../components/ModalDialog';
import { DraftEntry, makeKBDraftKey } from '../utils/draftStore';
import { hasUnsavedChanges } from '../utils/editorState';

interface KnowledgeViewProps {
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
}

export function deriveKnowledgeFolder(path?: string): string {
  if (!path || !path.trim()) return 'notes';
  const clean = path.trim().replace(/^\/+/, '').replace(/^knowledge\/?/, '');
  if (!clean) return 'notes';
  const slashIdx = clean.lastIndexOf('/');
  if (slashIdx === -1) return '';
  return clean.slice(0, slashIdx);
}

export function buildDefaultDocPath(folder?: string, filename = 'my-doc.md'): string {
  const cleanFolder = (folder || '')
    .trim()
    .replace(/^\/+|\/+$/g, '')
    .replace(/^knowledge\/?/, '')
    .replace(/^\/+|\/+$/g, '');
  const cleanFile = filename.trim().replace(/^\/+/, '') || 'my-doc.md';
  return cleanFolder ? `${cleanFolder}/${cleanFile}` : cleanFile;
}

function collectFolders(nodes: TreeNode[]): string[] {
  const set = new Set<string>();
  const walk = (items: TreeNode[]) => {
    for (const n of items) {
      if (n.node_type === 'dir') {
        const rel = n.path === 'knowledge' ? '' : n.path.replace(/^\/+/, '').replace(/^knowledge\/?/, '').replace(/\/+$/, '');
        if (rel) set.add(rel);
        if (n.children) walk(n.children);
      }
    }
  };
  walk(nodes);
  return Array.from(set).sort();
}

export const KnowledgeView: React.FC<KnowledgeViewProps> = ({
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
}) => {
  const [treeNodes, setTreeNodes] = useState<TreeNode[]>([]);
  const [doc, setDoc] = useState<KBDocument | null>(null);
  const [content, setContent] = useState<string>('');
  const [savedContent, setSavedContent] = useState<string>('');
  const [viewMode, setViewMode] = useState<'split' | 'edit' | 'preview'>(user ? 'split' : 'preview');
  const [saving, setSaving] = useState(false);
  const [activeFolder, setActiveFolder] = useState<string | null>(() => deriveKnowledgeFolder(selectedPath));

  const [newDocOpen, setNewDocOpen] = useState(false);
  const [newDocPath, setNewDocPath] = useState(() => buildDefaultDocPath(deriveKnowledgeFolder(selectedPath)));
  const [newDocTitle, setNewDocTitle] = useState('');
  const [newDocVis, setNewDocVis] = useState<'private' | 'public'>('private');
  const [deleteOpen, setDeleteOpen] = useState(false);

  const fileInputRef = useRef<HTMLInputElement>(null);
  const draftsRef = useRef(drafts);
  draftsRef.current = drafts;

  const canEdit = !!user && (user.role === 'admin' || user.role === 'editor');
  const canToggleVis =
    !!user &&
    !!doc &&
    (user.role === 'admin' || (user.role === 'editor' && (doc.owner_id === 0 || doc.owner_id === user.id)));

  useEffect(() => {
    setViewMode(canEdit ? 'split' : 'preview');
  }, [canEdit]);

  const flattenDocs = (nodes: TreeNode[]): TreeNode[] => {
    const out: TreeNode[] = [];
    for (const n of nodes) {
      if (n.node_type === 'doc') out.push(n);
      if (n.children) out.push(...flattenDocs(n.children));
    }
    return out;
  };

  const loadTree = async () => {
    try {
      const res = await api.getTree('knowledge');
      const nodes = res.nodes || [];
      setTreeNodes(nodes);
      const all = flattenDocs(nodes);
      if (all.length > 0 && (!selectedPath || !all.some((d) => d.path === selectedPath))) {
        onSelectPath(all[0].path);
      } else if (all.length === 0) {
        setDoc(null);
      }
    } catch (e) {
      notify(`加载知识库目录失败: ${(e as Error).message}`);
    }
  };

  useEffect(() => {
    void loadTree();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshSignal, user?.id]);

  useEffect(() => {
    if (!selectedPath || !selectedPath.startsWith('knowledge/')) return;
    setActiveFolder(deriveKnowledgeFolder(selectedPath));
    api
      .getDocument(selectedPath)
      .then((res) => {
        const serverDoc = res.document;
        const serverContent = serverDoc.content_md;
        setDoc(serverDoc);
        setSavedContent(serverContent);
        const key = makeKBDraftKey(serverDoc.path);
        const existingDraft = draftsRef.current[key];
        if (existingDraft && canEdit && hasUnsavedChanges({ content: existingDraft.content, savedContent: serverContent })) {
          setContent(existingDraft.content);
        } else {
          setContent(serverContent);
          if (existingDraft) onRemoveDraft(key);
        }
      })
      .catch((e) => notify(`读取文档失败: ${(e as Error).message}`));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedPath, refreshSignal, user?.id, canEdit, notify]);

  const dirty = hasUnsavedChanges({ content, savedContent });

  const handleContentChange = (nextContent: string) => {
    setContent(nextContent);
    if (!doc || !canEdit) return;
    const key = makeKBDraftKey(doc.path);
    if (hasUnsavedChanges({ content: nextContent, savedContent })) {
      onUpsertDraft({
        key,
        kind: 'kb',
        targetPath: doc.path,
        displayPath: doc.path,
        title: doc.title,
        content: nextContent,
        baseContent: savedContent,
        updatedAt: Date.now(),
      });
    } else {
      onRemoveDraft(key);
    }
  };

  const handleSave = async () => {
    if (!doc || !canEdit || saving || !dirty) return;
    setSaving(true);
    try {
      const res = await api.upsertDocument(doc.path, content, `docs: update ${doc.path}`);
      setDoc(res.document);
      setSavedContent(content);
      onRemoveDraft(makeKBDraftKey(doc.path));
      notify(`已保存 ${doc.path} (${res.commit_sha.slice(0, 8)})`);
      await loadTree();
    } catch (e) {
      notify(`保存失败: ${(e as Error).message}`);
    } finally {
      setSaving(false);
    }
  };

  const handleToggleVisibility = async () => {
    if (!doc || !canToggleVis) return;
    const nextVis = doc.visibility === 'public' ? 'private' : 'public';
    try {
      const res = await api.setVisibility(doc.path, nextVis);
      setDoc(res.document);
      setContent(res.document.content_md);
      setSavedContent(res.document.content_md);
      onRemoveDraft(makeKBDraftKey(doc.path));
      notify(`文档已设为 ${nextVis === 'public' ? '公开' : '私有'}`);
      await loadTree();
    } catch (err) {
      notify(`切换可见性失败: ${(err as Error).message}`);
    }
  };

  const handleUploadFile = async (file: File): Promise<string | null> => {
    if (!canEdit) return null;
    try {
      const res = await api.uploadAsset(file);
      notify(`图片/附件已上传到 MinIO: ${res.key}`);
      return res.url;
    } catch (e) {
      notify(`上传失败: ${(e as Error).message}`);
      return null;
    }
  };

  const existingFolders = useMemo(() => collectFolders(treeNodes), [treeNodes]);

  const openNewDocModal = (folderOverride?: string) => {
    const targetFolder =
      folderOverride !== undefined
        ? folderOverride
        : activeFolder !== null
          ? activeFolder
          : deriveKnowledgeFolder(selectedPath || doc?.path);
    setNewDocPath(buildDefaultDocPath(targetFolder));
    setNewDocTitle('');
    setNewDocOpen(true);
  };

  const handleCreateDoc = async (e: React.FormEvent) => {
    e.preventDefault();
    let rel = newDocPath.trim().replace(/^\/+/, '');
    if (!rel.startsWith('knowledge/')) rel = 'knowledge/' + rel;
    if (!rel.endsWith('.md')) rel += '.md';
    const title = newDocTitle.trim() || rel.split('/').pop()?.replace(/\.md$/, '') || 'Untitled';
    const relUnderKB = rel.replace(/^knowledge\//, '');
    const firstSegment = relUnderKB.includes('/') ? relUnderKB.split('/')[0] : 'notes';
    const body = `---\ntitle: ${title}\ntags: [${firstSegment}]\nvisibility: ${newDocVis}\nsummary: ${title}\n---\n\n# ${title}\n\n在这里撰写面向 Agent 的结构化知识文档。\n`;
    try {
      await api.upsertDocument(rel, body, `docs: create ${rel}`, newDocVis);
      setNewDocOpen(false);
      setNewDocTitle('');
      notify(`已新建文档 ${rel}`);
      await loadTree();
      onSelectPath(rel);
    } catch (err) {
      notify(`新建文档失败: ${(err as Error).message}`);
    }
  };

  const handleDeleteDoc = async () => {
    if (!doc) return;
    try {
      const deletedPath = doc.path;
      await api.deleteDocument(deletedPath);
      onRemoveDraft(makeKBDraftKey(deletedPath));
      setDeleteOpen(false);
      notify(`已删除 ${deletedPath}`);
      onSelectPath('');
      setDoc(null);
      await loadTree();
    } catch (err) {
      notify(`删除失败: ${(err as Error).message}`);
    }
  };

  const headings = useMemo(() => {
    return content
      .split('\n')
      .filter((l) => /^#{1,3}\s+/.test(l))
      .slice(0, 16)
      .map((l) => l.replace(/^#{1,3}\s+/, '').trim());
  }, [content]);

  const renderTree = (nodes: TreeNode[], depth = 0): React.ReactNode => {
    return nodes.map((n) => {
      if (n.node_type === 'dir') {
        const dirRel = n.path === 'knowledge' ? '' : n.path.replace(/^\/+/, '').replace(/^knowledge\/?/, '').replace(/\/+$/, '');
        return (
          <div key={n.path} style={{ marginLeft: `${depth * 10}px` }}>
            <div
              className="tree-dir-row"
              onClick={() => setActiveFolder(dirRel)}
              title={dirRel ? `当前目录：knowledge/${dirRel}` : '根目录：knowledge/'}
            >
              <span style={{ display: 'flex', alignItems: 'center', gap: '6px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                <Folder size={13} /> {n.name}
              </span>
              {canEdit && (
                <button
                  type="button"
                  className="tree-dir-add"
                  data-folder-add={dirRel || 'root'}
                  title="在此文件夹下新建文档"
                  onClick={(e) => {
                    e.stopPropagation();
                    openNewDocModal(dirRel);
                  }}
                >
                  <Plus size={12} />
                </button>
              )}
            </div>
            {n.children && renderTree(n.children, depth + 1)}
          </div>
        );
      }
      const hasDraft = !!drafts[makeKBDraftKey(n.path)];
      return (
        <button
          key={n.path}
          type="button"
          className={`tree-item ${selectedPath === n.path ? 'selected' : ''}`}
          style={{ paddingLeft: `${10 + depth * 10}px` }}
          onClick={() => onSelectPath(n.path)}
        >
          <span style={{ display: 'flex', alignItems: 'center', gap: '6px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            {n.visibility === 'public' ? <Globe size={12} /> : <Lock size={12} />}
            <FileText size={13} />
            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {n.title || n.name}
            </span>
          </span>
          {hasDraft && <span className="dirty-dot" title="有未保存修改" />}
        </button>
      );
    });
  };

  return (
    <div style={{ display: 'contents' }}>
      <aside className="sidebar">
        <div className="sidebar-header">
          <span style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
            <BookOpen size={14} /> Knowledge Base
          </span>
          {canEdit && (
            <button type="button" className="btn btn-icon" onClick={() => openNewDocModal()} title="新建文档">
              <Plus size={14} />
            </button>
          )}
        </div>

        <div className="scroller" style={{ flex: 1, overflow: 'auto', padding: '8px' }}>
          {renderTree(treeNodes)}
        </div>

        {headings.length > 0 && (
          <div
            className="scroller"
            style={{
              maxHeight: '160px',
              overflow: 'auto',
              padding: '8px 12px',
              borderTop: '1px solid var(--border-subtle)',
            }}
          >
            <div style={{ fontSize: '11px', fontWeight: 600, color: 'var(--text-muted)', marginBottom: '4px' }}>
              文档大纲
            </div>
            {headings.map((h, i) => (
              <div
                key={i}
                style={{
                  fontSize: '12px',
                  color: 'var(--text-secondary)',
                  padding: '1px 0',
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                }}
              >
                • {h}
              </div>
            ))}
          </div>
        )}
      </aside>

      <section className="main-pane">
        {!doc ? (
          <div style={{ padding: '40px', color: 'var(--text-muted)' }}>
            {user ? '请选择或新建一篇知识库文档' : '当前暂无公开文档，请登录后查看私有文档'}
          </div>
        ) : (
          <>
            <div className="pane-toolbar">
              <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <strong style={{ fontSize: '14px' }}>{doc.title || doc.path}</strong>
                <code style={{ fontSize: '11.5px', color: 'var(--text-muted)' }}>{doc.path}</code>
                <span className={`badge ${doc.visibility === 'public' ? 'ok' : ''}`}>
                  {doc.visibility === 'public' ? <Globe size={11} /> : <Lock size={11} />}
                  {doc.visibility === 'public' ? '公开' : '私有'}
                </span>
                {doc.tags?.map((t) => (
                  <span key={t} className="badge accent">
                    #{t}
                  </span>
                ))}
                {dirty && <span className="badge warn">未保存</span>}
              </div>

              <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                {canEdit && (
                  <>
                    <input
                      ref={fileInputRef}
                      type="file"
                      accept="image/*,.pdf,.txt,.md"
                      style={{ display: 'none' }}
                      onChange={async (e) => {
                        const f = e.target.files?.[0];
                        if (f) {
                          const url = await handleUploadFile(f);
                          if (url) {
                            const mdLink = f.type.startsWith('image/') ? `\n![${f.name}](${url})\n` : `\n[${f.name}](${url})\n`;
                            handleContentChange(content + mdLink);
                          }
                        }
                        e.target.value = '';
                      }}
                    />
                    <button type="button" className="btn" onClick={() => fileInputRef.current?.click()}>
                      <ImagePlus size={14} /> 插入图片/附件
                    </button>
                  </>
                )}
                {canToggleVis && (
                  <button type="button" className="btn" onClick={() => void handleToggleVisibility()}>
                    {doc.visibility === 'public' ? <Lock size={14} /> : <Globe size={14} />}
                    {doc.visibility === 'public' ? '设为私有' : '设为公开'}
                  </button>
                )}
                <button
                  type="button"
                  className="btn"
                  onClick={() =>
                    setViewMode((m) => (m === 'split' ? 'preview' : m === 'preview' ? 'edit' : 'split'))
                  }
                >
                  {viewMode === 'split' ? <Columns2 size={14} /> : <Eye size={14} />}
                  {viewMode === 'split' ? '双栏' : viewMode === 'preview' ? '纯预览' : '纯源码'}
                </button>
                <button type="button" className="btn" onClick={onToggleGitDrawer}>
                  <GitBranch size={14} /> Git 历史
                </button>
                {canEdit && (
                  <>
                    <button type="button" className="btn btn-danger" onClick={() => setDeleteOpen(true)}>
                      <Trash2 size={14} /> 删除
                    </button>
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
                  </>
                )}
              </div>
            </div>

            <div className={`split-workbench ${viewMode === 'split' ? 'split' : ''}`}>
              {viewMode !== 'preview' && (
                <div className="editor-column">
                  <CodeEditor
                    value={content}
                    onChange={handleContentChange}
                    onSave={() => void handleSave()}
                    onUploadFile={canEdit ? handleUploadFile : undefined}
                    filename={doc.path}
                    readOnly={!canEdit}
                    isDark={isDark}
                  />
                </div>
              )}
              {viewMode !== 'edit' && (
                <div className="preview-column scroller">
                  <MarkdownPreview content={content} isDark={isDark} />
                </div>
              )}
            </div>
          </>
        )}
      </section>

      <ModalDialog open={newDocOpen} onClose={() => setNewDocOpen(false)} title="新建知识库文档">
        <form onSubmit={(e) => void handleCreateDoc(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              文档路径（knowledge/ 下）
            </label>
            <input
              required
              className="input"
              placeholder="architecture/cache-design.md"
              value={newDocPath}
              onChange={(e) => setNewDocPath(e.target.value)}
            />
            {existingFolders.length > 0 && (
              <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap', marginTop: '8px' }}>
                <span style={{ fontSize: '11.5px', color: 'var(--text-muted)' }}>当前目录快捷切换：</span>
                {existingFolders.map((folder) => {
                  const trimmed = newDocPath.trim().replace(/^\/+/, '').replace(/^knowledge\/?/, '');
                  const curDir = trimmed.includes('/') ? trimmed.slice(0, trimmed.lastIndexOf('/')) : '';
                  const isMatch = curDir === folder;
                  return (
                    <button
                      key={folder}
                      type="button"
                      className={`folder-chip ${isMatch ? 'active' : ''}`}
                      onClick={() => {
                        const filename = trimmed.split('/').pop() || 'my-doc.md';
                        setNewDocPath(buildDefaultDocPath(folder, filename));
                      }}
                    >
                      <Folder size={11} /> {folder}
                    </button>
                  );
                })}
              </div>
            )}
          </div>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              文档标题
            </label>
            <input
              className="input"
              placeholder="缓存架构设计规范"
              value={newDocTitle}
              onChange={(e) => setNewDocTitle(e.target.value)}
            />
          </div>
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              可见性 (visibility)
            </label>
            <select
              className="select"
              value={newDocVis}
              onChange={(e) => setNewDocVis(e.target.value as 'private' | 'public')}
            >
              <option value="private">private（团队私有，需登录或 Token）</option>
              <option value="public">public（公开，免凭证查看）</option>
            </select>
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn" onClick={() => setNewDocOpen(false)}>
              取消
            </button>
            <button type="submit" className="btn btn-primary">
              创建文档
            </button>
          </div>
        </form>
      </ModalDialog>

      <ModalDialog open={deleteOpen} onClose={() => setDeleteOpen(false)} title="确认删除文档">
        <p style={{ marginTop: 0 }}>
          确定要删除 <code>{doc?.path}</code> 吗？删除后仍可在 Git 历史中找回。
        </p>
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
          <button type="button" className="btn" onClick={() => setDeleteOpen(false)}>
            取消
          </button>
          <button type="button" className="btn btn-danger" onClick={() => void handleDeleteDoc()}>
            确认删除
          </button>
        </div>
      </ModalDialog>
    </div>
  );
};
