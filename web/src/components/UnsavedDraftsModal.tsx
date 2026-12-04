import React from 'react';
import { AlertTriangle, BookOpen, CheckCheck, ExternalLink, RotateCcw, Save, Wrench } from 'lucide-react';
import { ModalDialog } from './ModalDialog';
import { DraftEntry } from '../utils/draftStore';
import { normalizeLineEndings } from '../utils/editorState';

interface UnsavedDraftsModalProps {
  open: boolean;
  mode: 'manage' | 'logout' | 'recover';
  drafts: DraftEntry[];
  busyKey: string | null;
  onClose: () => void;
  onNavigate: (entry: DraftEntry) => void;
  onSaveOne: (entry: DraftEntry) => Promise<void>;
  onDiscardOne: (entry: DraftEntry) => void;
  onSaveAll: () => Promise<void>;
  onDiscardAll: () => void;
  onConfirmLogoutAfterSaveAll?: () => Promise<void>;
  onConfirmLogoutDiscardAll?: () => void;
}

export const UnsavedDraftsModal: React.FC<UnsavedDraftsModalProps> = ({
  open,
  mode,
  drafts,
  busyKey,
  onClose,
  onNavigate,
  onSaveOne,
  onDiscardOne,
  onSaveAll,
  onDiscardAll,
  onConfirmLogoutAfterSaveAll,
  onConfirmLogoutDiscardAll,
}) => {
  const isAllBusy = busyKey === '__all__';
  const isBusy = busyKey !== null;

  const title =
    mode === 'logout'
      ? `退出前存在未保存的修改 (${drafts.length})`
      : mode === 'recover'
        ? `已恢复上次未提交的草稿 (${drafts.length})`
        : `未保存的修改 (${drafts.length})`;

  const description =
    mode === 'logout'
      ? '以下文件仍有未保存提交的本地修改。退出登录后草稿将被清空，请选择先保存并提交或直接放弃：'
      : mode === 'recover'
        ? '检测到浏览器上次关闭或刷新前存在未提交的修改，已从本地草稿自动恢复到工作区。你可以逐个定位查看或一键全部保存提交：'
        : '所有已修改但尚未提交到 Git 仓库的草稿都会保留在草稿池中，切换文件或刷新页面不会丢失：';

  return (
    <ModalDialog open={open} onClose={onClose} title={title} wide>
      <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div
          style={{
            display: 'flex',
            alignItems: 'flex-start',
            gap: '8px',
            padding: '10px 12px',
            borderRadius: '8px',
            background: 'var(--warn-soft)',
            color: 'var(--warn)',
            fontSize: '13px',
          }}
        >
          <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: '2px' }} />
          <span>{description}</span>
        </div>

        <div className="scroller" style={{ display: 'flex', flexDirection: 'column', gap: '8px', maxHeight: '360px', overflow: 'auto' }}>
          {drafts.map((entry) => {
            const contentChanged =
              normalizeLineEndings(entry.content) !== normalizeLineEndings(entry.baseContent);
            const execChanged =
              entry.kind === 'skill' && Boolean(entry.executable) !== Boolean(entry.baseExecutable);
            const rowBusy = isAllBusy || busyKey === entry.key;

            return (
              <div key={entry.key} className="draft-row" data-draft-key={entry.key}>
                <div style={{ display: 'flex', flexDirection: 'column', gap: '4px', minWidth: 0, flex: 1 }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                    <span className={`badge ${entry.kind === 'kb' ? 'accent' : 'ok'}`}>
                      {entry.kind === 'kb' ? <BookOpen size={11} /> : <Wrench size={11} />}
                      {entry.kind === 'kb' ? '知识库' : 'Skill'}
                    </span>
                    <code style={{ fontSize: '12.5px', fontWeight: 600, wordBreak: 'break-all' }}>
                      {entry.displayPath}
                    </code>
                  </div>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                    {contentChanged && <span className="badge warn">内容已修改</span>}
                    {execChanged && (
                      <span className="badge warn">
                        +x 权限变更 ({entry.executable ? '启用' : '取消'})
                      </span>
                    )}
                    <span style={{ fontSize: '11.5px', color: 'var(--text-muted)' }}>
                      最近编辑: {new Date(entry.updatedAt).toLocaleTimeString()}
                    </span>
                  </div>
                </div>

                <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexShrink: 0 }}>
                  <button
                    type="button"
                    className="btn"
                    disabled={isBusy}
                    onClick={() => onNavigate(entry)}
                    title="跳转到该文件编辑位置"
                  >
                    <ExternalLink size={13} /> 定位
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary"
                    disabled={isBusy}
                    onClick={() => void onSaveOne(entry)}
                  >
                    <Save size={13} /> {rowBusy ? '保存中...' : '保存'}
                  </button>
                  <button
                    type="button"
                    className="btn btn-danger"
                    disabled={isBusy}
                    onClick={() => onDiscardOne(entry)}
                  >
                    <RotateCcw size={13} /> 放弃
                  </button>
                </div>
              </div>
            );
          })}
        </div>

        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap', paddingTop: '6px', borderTop: '1px solid var(--border-subtle)' }}>
          {mode === 'logout' ? (
            <>
              <button
                type="button"
                className="btn btn-danger"
                disabled={isBusy}
                onClick={onConfirmLogoutDiscardAll}
              >
                放弃修改并退出
              </button>
              <div style={{ display: 'flex', gap: '8px' }}>
                <button type="button" className="btn" disabled={isBusy} onClick={onClose}>
                  取消
                </button>
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={isBusy || drafts.length === 0}
                  onClick={() => void onConfirmLogoutAfterSaveAll?.()}
                >
                  <CheckCheck size={14} /> {isAllBusy ? '正在全部保存...' : '全部保存并退出'}
                </button>
              </div>
            </>
          ) : (
            <>
              <button
                type="button"
                className="btn btn-danger"
                disabled={isBusy || drafts.length === 0}
                onClick={onDiscardAll}
              >
                全部放弃
              </button>
              <div style={{ display: 'flex', gap: '8px' }}>
                <button type="button" className="btn" disabled={isBusy} onClick={onClose}>
                  继续编辑
                </button>
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={isBusy || drafts.length === 0}
                  onClick={() => void onSaveAll()}
                >
                  <CheckCheck size={14} /> {isAllBusy ? '正在全部保存...' : '全部保存并提交'}
                </button>
              </div>
            </>
          )}
        </div>
      </div>
    </ModalDialog>
  );
};
