import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  BookOpen,
  Columns2,
  Eye,
  FileText,
  Folder,
  GitBranch,
  ImagePlus,
  Plus,
  Save,
  Trash2,
} from 'lucide-react';
import { api, KBDocument, TreeNode } from '../api/client';
import { CodeEditor } from '../components/CodeEditor';
import { MarkdownPreview } from '../components/MarkdownPreview';
import { ModalDialog } from '../components/ModalDialog';

interface KnowledgeViewProps {
  selectedPath?: string;
  onSelectPath: (path: string) => void;
  onToggleGitDrawer: () => void;
  refreshSignal: number;
  isDark: boolean;
  notify: (msg: string) => void;
}

export const KnowledgeView: React.FC<KnowledgeViewProps> = ({
  selectedPath,
  onSelectPath,
  onToggleGitDrawer,
  refreshSignal,
  isDark,
  notify,
}) => {
  const [treeNodes, setTreeNodes] = useState<TreeNode[]>([]);
  const [doc, setDoc] = useState<KBDocument | null>(null);
  const [content, setContent] = useState<string>('');
  const [savedContent, setSavedContent] = useState<string>('');
  const [viewMode, setViewMode] = useState<'split' | 'edit' | 'preview'>('split');
  const [saving, setSaving] = useState(false);

  const [newDocOpen, setNewDocOpen] = useState(false);
  const [newDocPath, setNewDocPath] = useState('notes/my-doc.md');
  const [newDocTitle, setNewDocTitle] = useState('');
  const [deleteOpen, setDeleteOpen] = useState(false);

  const fileInputRef = useRef<HTMLInputElement>(null);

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
      }
    } catch (e) {
      notify(`加载知识库目录失败: ${(e as Error).message}`);
    }
  };

  useEffect(() => {
    void loadTree();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshSignal]);

  useEffect(() => {
    if (!selectedPath || !selectedPath.startsWith('knowledge/')) return;
    api
      .getDocument(selectedPath)
      .then((res) => {
        setDoc(res.document);
        setContent(res.document.content_md);
        setSavedContent(res.document.content_md);
      })
      .catch((e) => notify(`读取文档失败: ${(e as Error).message}`));
  }, [selectedPath, refreshSignal, notify]);

  const handleSave = async () => {
    if (!doc || saving) return;
    setSaving(true);
    try {
      const res = await api.upsertDocument(doc.path, content, `docs: update ${doc.path}`);
      setDoc(res.document);
      setSavedContent(content);
      notify(`已保存 ${doc.path} (${res.commit_sha.slice(0, 8)})`);
      await loadTree();
    } catch (e) {
      notify(`保存失败: ${(e as Error).message}`);
    } finally {
      setSaving(false);
    }
  };

  const handleUploadFile = async (file: File): Promise<string | null> => {
    try {
      const res = await api.uploadAsset(file);
      notify(`图片/附件已上传到 MinIO: ${res.key}`);
      return res.url;
    } catch (e) {
      notify(`上传失败: ${(e as Error).message}`);
      return null;
    }
  };

  const handleCreateDoc = async (e: React.FormEvent) => {
    e.preventDefault();
    let rel = newDocPath.trim().replace(/^\/+/, '');
    if (!rel.startsWith('knowledge/')) rel = 'knowledge/' + rel;
    if (!rel.endsWith('.md')) rel += '.md';
    const title = newDocTitle.trim() || rel.split('/').pop()?.replace(/\.md$/, '') || 'Untitled';
    const body = `---\ntitle: ${title}\ntags: [notes]\nsummary: ${title}\n---\n\n# ${title}\n\n在这里撰写面向 Agent 的结构化知识文档。\n`;
    try {
      await api.upsertDocument(rel, body, `docs: create ${rel}`);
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
      await api.deleteDocument(doc.path);
      setDeleteOpen(false);
      notify(`已删除 ${doc.path}`);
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
        return (
          <div key={n.path} style={{ marginLeft: `${depth * 10}px` }}>
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: '6px',
                padding: '5px 8px',
                fontSize: '12px',
                fontWeight: 600,
                color: 'var(--text-secondary)',
              }}
            >
              <Folder size={13} /> {n.name}
            </div>
            {n.children && renderTree(n.children, depth + 1)}
          </div>
        );
      }
      return (
        <button
          key={n.path}
          type="button"
          className={`tree-item ${selectedPath === n.path ? 'selected' : ''}`}
          style={{ paddingLeft: `${10 + depth * 10}px` }}
          onClick={() => onSelectPath(n.path)}
        >
          <span style={{ display: 'flex', alignItems: 'center', gap: '6px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            <FileText size={13} /> {n.title || n.name}
          </span>
        </button>
      );
    });
  };

  const dirty = content !== savedContent;

  return (
    <div style={{ display: 'contents' }}>
      <aside className="sidebar">
        <div className="sidebar-header">
          <span style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
            <BookOpen size={14} /> Knowledge Base
          </span>
          <button type="button" className="btn btn-icon" onClick={() => setNewDocOpen(true)} title="新建文档">
            <Plus size={14} />
          </button>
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
              <div key={i} style={{ fontSize: '12px', color: 'var(--text-secondary)', padding: '1px 0', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                • {h}
              </div>
            ))}
          </div>
        )}
      </aside>

      <section className="main-pane">
        {!doc ? (
          <div style={{ padding: '40px', color: 'var(--text-muted)' }}>请选择或新建一篇知识库文档</div>
        ) : (
          <>
            <div className="pane-toolbar">
              <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <strong style={{ fontSize: '14px' }}>{doc.title || doc.path}</strong>
                <code style={{ fontSize: '11.5px', color: 'var(--text-muted)' }}>{doc.path}</code>
                {doc.tags?.map((t) => (
                  <span key={t} className="badge accent">
                    #{t}
                  </span>
                ))}
                {dirty && <span className="badge warn">未保存</span>}
              </div>

              <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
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
                        setContent((prev) => prev + mdLink);
                      }
                    }
                    e.target.value = '';
                  }}
                />
                <button type="button" className="btn" onClick={() => fileInputRef.current?.click()}>
                  <ImagePlus size={14} /> 上传附件
                </button>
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
                <button type="button" className="btn btn-danger" onClick={() => setDeleteOpen(true)}>
                  <Trash2 size={14} /> 删除
                </button>
                <button type="button" className="btn btn-primary" disabled={saving} onClick={() => void handleSave()}>
                  <Save size={14} /> {saving ? '保存中...' : '保存并提交'}
                </button>
              </div>
            </div>

            <div className={`split-workbench ${viewMode === 'split' ? 'split' : ''}`}>
              {viewMode !== 'preview' && (
                <div className="editor-column">
                  <CodeEditor
                    value={content}
                    onChange={setContent}
                    onSave={() => void handleSave()}
                    onUploadFile={handleUploadFile}
                    filename={doc.path}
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
