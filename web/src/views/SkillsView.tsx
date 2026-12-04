import React, { useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Eye,
  FileCode2,
  FilePlus2,
  GitBranch,
  Plus,
  Save,
  Tag,
  Trash2,
  Wrench,
} from 'lucide-react';
import { api, KBDocument, LintWarning, SkillFile } from '../api/client';
import { CodeEditor } from '../components/CodeEditor';
import { MarkdownPreview } from '../components/MarkdownPreview';
import { ModalDialog } from '../components/ModalDialog';

interface SkillsViewProps {
  selectedPath?: string;
  onSelectPath: (path: string) => void;
  onToggleGitDrawer: () => void;
  refreshSignal: number;
  isDark: boolean;
  notify: (msg: string) => void;
}

export const SkillsView: React.FC<SkillsViewProps> = ({
  selectedPath,
  onSelectPath,
  onToggleGitDrawer,
  refreshSignal,
  isDark,
  notify,
}) => {
  const [skills, setSkills] = useState<KBDocument[]>([]);
  const [files, setFiles] = useState<SkillFile[]>([]);
  const [activeRelPath, setActiveRelPath] = useState<string>('SKILL.md');
  const [content, setContent] = useState<string>('');
  const [savedContent, setSavedContent] = useState<string>('');
  const [executable, setExecutable] = useState<boolean>(false);
  const [warnings, setWarnings] = useState<LintWarning[]>([]);
  const [showPreview, setShowPreview] = useState<boolean>(false);
  const [saving, setSaving] = useState<boolean>(false);

  // Dialog states
  const [newSkillOpen, setNewSkillOpen] = useState(false);
  const [newSkillSlug, setNewSkillSlug] = useState('');
  const [newSkillDelivery, setNewSkillDelivery] = useState<'local' | 'mcp-only'>('local');
  const [newSkillDesc, setNewSkillDesc] = useState('');

  const [newFileOpen, setNewFileOpen] = useState(false);
  const [newFileRelPath, setNewFileRelPath] = useState('scripts/helper.sh');

  const [tagDialogOpen, setTagDialogOpen] = useState(false);
  const [tagVersion, setTagVersion] = useState('v1.0.0');
  const [tagMessage, setTagMessage] = useState('');

  const [deleteSkillOpen, setDeleteSkillOpen] = useState(false);

  const selectedSkill = useMemo(() => {
    if (!skills.length) return undefined;
    return skills.find((s) => s.path === selectedPath) || skills[0];
  }, [skills, selectedPath]);

  const loadSkills = async () => {
    try {
      const res = await api.listDocuments({ kind: 'skill' });
      const list = res.documents || [];
      setSkills(list);
      if (list.length > 0 && (!selectedPath || !list.some((s) => s.path === selectedPath))) {
        onSelectPath(list[0].path);
      }
    } catch (e) {
      notify(`加载 Skills 失败: ${(e as Error).message}`);
    }
  };

  useEffect(() => {
    void loadSkills();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshSignal]);

  const loadSkillBundle = async (skill: KBDocument, targetRel = 'SKILL.md') => {
    try {
      const res = await api.listSkillFiles(skill.slug, skill.scope);
      const fileList = res.files || [];
      setFiles(fileList);
      setWarnings(res.skill_doc?.lint_warnings || skill.lint_warnings || []);
      const picked = fileList.some((f) => f.rel_path === targetRel) ? targetRel : 'SKILL.md';
      setActiveRelPath(picked);
      const fRes = await api.getSkillFile(skill.slug, picked, skill.scope);
      const txt = fRes.file.content || '';
      setContent(txt);
      setSavedContent(txt);
      setExecutable(fRes.file.executable);
    } catch (e) {
      notify(`加载 Skill 文件失败: ${(e as Error).message}`);
    }
  };

  useEffect(() => {
    if (selectedSkill) {
      void loadSkillBundle(selectedSkill, 'SKILL.md');
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedSkill?.path, refreshSignal]);

  const switchBundleFile = async (rel: string) => {
    if (!selectedSkill) return;
    try {
      setActiveRelPath(rel);
      const res = await api.getSkillFile(selectedSkill.slug, rel, selectedSkill.scope);
      const txt = res.file.content || '';
      setContent(txt);
      setSavedContent(txt);
      setExecutable(res.file.executable);
    } catch (e) {
      notify(`读取文件失败: ${(e as Error).message}`);
    }
  };

  const handleSave = async () => {
    if (!selectedSkill || saving) return;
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

  const handleCreateSkill = async (e: React.FormEvent) => {
    e.preventDefault();
    const slug = newSkillSlug.trim().toLowerCase();
    if (!slug) return;
    const desc =
      newSkillDesc.trim() ||
      `Use this skill when working with ${slug} workflows and operational procedures.`;
    const template = `---\nname: ${slug}\ndescription: ${desc}\ndelivery: ${newSkillDelivery}\ntags:\n  - custom\n---\n\n# ${slug}\n\nDescribe step-by-step instructions for agents here.\n`;
    const targetPath = `skills/personal/${slug}/SKILL.md`;
    try {
      await api.upsertDocument(targetPath, template, `feat(skill): create ${slug}`);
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
      await api.deleteSkillFile(selectedSkill.slug, activeRelPath, selectedSkill.scope);
      notify(`已删除文件 ${activeRelPath}`);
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
  const dirty = content !== savedContent;

  return (
    <div style={{ display: 'contents' }}>
      <aside className="sidebar">
        <div className="sidebar-header">
          <span style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
            <Wrench size={14} /> Skills ({skills.length})
          </span>
          <button type="button" className="btn btn-icon" onClick={() => setNewSkillOpen(true)} title="新建 Skill">
            <Plus size={14} />
          </button>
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
              <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{s.slug}</span>
              <span style={{ display: 'flex', gap: '4px', flexShrink: 0 }}>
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
              暂无外部 Skill，可前往 External Hub 导入
            </div>
          )}
          {externalSkills.map((s) => (
            <button
              key={s.path}
              type="button"
              className={`tree-item ${selectedSkill?.path === s.path ? 'selected' : ''}`}
              onClick={() => onSelectPath(s.path)}
            >
              <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{s.slug}</span>
              <span className="badge accent">ext</span>
            </button>
          ))}
        </div>
      </aside>

      <section className="main-pane">
        {!selectedSkill ? (
          <div style={{ padding: '40px', color: 'var(--text-muted)' }}>请选择或新建一个 Skill</div>
        ) : (
          <>
            <div className="pane-toolbar">
              <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <strong style={{ fontSize: '14px' }}>{selectedSkill.slug}</strong>
                <span className="badge">{selectedSkill.scope}</span>
                <span className={`badge ${selectedSkill.delivery === 'mcp-only' ? 'warn' : 'ok'}`}>
                  delivery: {selectedSkill.delivery}
                </span>
                {selectedSkill.version_tag && (
                  <span className="badge accent">
                    <Tag size={11} /> {selectedSkill.version_tag}
                  </span>
                )}
                {dirty && <span className="badge warn">未保存</span>}
              </div>

              <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                {activeRelPath !== 'SKILL.md' && (
                  <label style={{ display: 'inline-flex', alignItems: 'center', gap: '4px', fontSize: '12px', marginRight: '4px' }}>
                    <input
                      type="checkbox"
                      checked={executable}
                      onChange={(e) => setExecutable(e.target.checked)}
                    />
                    可执行 (+x)
                  </label>
                )}
                <button type="button" className="btn" onClick={() => setShowPreview((v) => !v)}>
                  <Eye size={14} /> {showPreview ? '隐藏预览' : '分栏预览'}
                </button>
                <button type="button" className="btn" onClick={() => setTagDialogOpen(true)}>
                  <Tag size={14} /> 发布 Tag
                </button>
                <button type="button" className="btn" onClick={onToggleGitDrawer}>
                  <GitBranch size={14} /> Git 历史
                </button>
                <button type="button" className="btn btn-danger" onClick={() => setDeleteSkillOpen(true)}>
                  <Trash2 size={14} /> 删除
                </button>
                <button type="button" className="btn btn-primary" disabled={saving} onClick={() => void handleSave()}>
                  <Save size={14} /> {saving ? '保存中...' : '保存并提交'}
                </button>
              </div>
            </div>

            {/* Bundle File Tabs */}
            <div
              className="scroller"
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: '4px',
                padding: '6px 12px',
                background: 'var(--bg-elevated)',
                borderBottom: '1px solid var(--border-subtle)',
                overflowX: 'auto',
              }}
            >
              {files.map((f) => (
                <button
                  key={f.rel_path}
                  type="button"
                  className={`btn ${activeRelPath === f.rel_path ? 'btn-primary' : ''}`}
                  style={{ padding: '4px 9px', fontSize: '12px' }}
                  onClick={() => void switchBundleFile(f.rel_path)}
                >
                  <FileCode2 size={12} /> {f.rel_path}
                </button>
              ))}
              <button
                type="button"
                className="btn"
                style={{ padding: '4px 8px', fontSize: '12px' }}
                onClick={() => setNewFileOpen(true)}
              >
                <FilePlus2 size={12} /> 新增文件
              </button>
              {activeRelPath !== 'SKILL.md' && (
                <button
                  type="button"
                  className="btn btn-danger"
                  style={{ padding: '4px 8px', fontSize: '12px', marginLeft: 'auto' }}
                  onClick={() => void handleDeleteCurrentFile()}
                >
                  <Trash2 size={12} /> 删除此文件
                </button>
              )}
            </div>

            <div className={`split-workbench ${showPreview ? 'split' : ''}`}>
              <div className="editor-column">
                <CodeEditor
                  value={content}
                  onChange={setContent}
                  onSave={() => void handleSave()}
                  filename={activeRelPath}
                  isDark={isDark}
                />
              </div>
              {showPreview && (
                <div className="preview-column scroller">
                  <MarkdownPreview content={content} isDark={isDark} />
                </div>
              )}
            </div>

            {/* Bottom Skill Linter Diagnostics */}
            <div
              className="scroller"
              style={{
                height: '115px',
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
          <div>
            <label style={{ display: 'block', marginBottom: '4px', fontSize: '12.5px', fontWeight: 600 }}>
              分发模式 (delivery)
            </label>
            <select
              className="select"
              value={newSkillDelivery}
              onChange={(e) => setNewSkillDelivery(e.target.value as 'local' | 'mcp-only')}
            >
              <option value="local">local（kb-sync 同步至本地 + MCP 可查）</option>
              <option value="mcp-only">mcp-only（仅通过 MCP 按需加载，不占本地窗口）</option>
            </select>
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

      <ModalDialog open={newFileOpen} onClose={() => setNewFileOpen(false)} title="新增 Skill 附属文件">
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
          确定要删除 Skill <code>{selectedSkill?.slug}</code>（包含其所有脚本和参考文档）吗？该操作会写入 Git 删除提交。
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
