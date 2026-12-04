import React, { useMemo, useState } from 'react';
import {
  ChevronDown,
  ChevronRight,
  FileCode2,
  FileText,
  Folder,
  FolderOpen,
  Image as ImageIcon,
  TerminalSquare,
  Package,
} from 'lucide-react';
import { SkillFile } from '../api/client';

interface FileNode {
  name: string;
  path: string;
  isDir: boolean;
  file?: SkillFile;
  children: FileNode[];
}

export function buildSkillFileTree(files: SkillFile[]): FileNode[] {
  const root: FileNode = { name: '', path: '', isDir: true, children: [] };

  for (const f of files) {
    const parts = f.rel_path.split('/').filter(Boolean);
    let curr = root;
    const acc: string[] = [];
    for (let i = 0; i < parts.length; i++) {
      const seg = parts[i];
      acc.push(seg);
      const currPath = acc.join('/');
      const isLeaf = i === parts.length - 1;
      let child = curr.children.find((c) => c.path === currPath);
      if (!child) {
        child = {
          name: seg,
          path: currPath,
          isDir: !isLeaf,
          file: isLeaf ? f : undefined,
          children: [],
        };
        curr.children.push(child);
      }
      curr = child;
    }
  }

  const sortNodes = (nodes: FileNode[]) => {
    nodes.sort((a, b) => {
      if (a.path === 'SKILL.md') return -1;
      if (b.path === 'SKILL.md') return 1;
      if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
      return a.name.localeCompare(b.name);
    });
    for (const n of nodes) {
      if (n.children.length > 0) sortNodes(n.children);
    }
  };
  sortNodes(root.children);
  return root.children;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes}B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)}K`;
  return `${(bytes / (1024 * 1024)).toFixed(1)}M`;
}

function renderFileIcon(file?: SkillFile) {
  if (!file) return <FileText size={13} />;
  if (file.file_type === 'image') return <ImageIcon size={13} />;
  if (file.is_binary || file.file_type === 'binary') return <Package size={13} />;
  if (file.file_type === 'shell' || file.file_type === 'python') return <TerminalSquare size={13} />;
  if (file.file_type === 'markdown') return <FileText size={13} />;
  return <FileCode2 size={13} />;
}

function hasDirtyDescendant(node: FileNode, dirtyRelPaths?: Set<string>): boolean {
  if (!dirtyRelPaths || dirtyRelPaths.size === 0) return false;
  if (!node.isDir) return dirtyRelPaths.has(node.path);
  return node.children.some((c) => hasDirtyDescendant(c, dirtyRelPaths));
}

interface SkillFileTreeProps {
  files: SkillFile[];
  activeRelPath: string;
  dirtyRelPaths?: Set<string>;
  onSelect: (relPath: string) => void;
}

export const SkillFileTree: React.FC<SkillFileTreeProps> = ({
  files,
  activeRelPath,
  dirtyRelPaths,
  onSelect,
}) => {
  const tree = useMemo(() => buildSkillFileTree(files), [files]);
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});

  const toggleDir = (dirPath: string) => {
    setCollapsed((prev) => ({ ...prev, [dirPath]: !prev[dirPath] }));
  };

  const renderNodes = (nodes: FileNode[], depth = 0): React.ReactNode => {
    return nodes.map((n) => {
      if (n.isDir) {
        const isCollapsed = !!collapsed[n.path];
        return (
          <div key={n.path}>
            <button
              type="button"
              className="tree-item"
              style={{ paddingLeft: `${8 + depth * 12}px`, fontSize: '12.5px', color: 'var(--text-secondary)' }}
              onClick={() => toggleDir(n.path)}
            >
              <span style={{ display: 'flex', alignItems: 'center', gap: '5px', fontWeight: 600 }}>
                {isCollapsed ? <ChevronRight size={13} /> : <ChevronDown size={13} />}
                {isCollapsed ? <Folder size={13} /> : <FolderOpen size={13} />}
                {n.name}
              </span>
              <span style={{ display: 'flex', alignItems: 'center', gap: '5px' }}>
                {hasDirtyDescendant(n, dirtyRelPaths) && <span className="dirty-dot" title="目录下有未保存修改" />}
                <span style={{ fontSize: '11px', color: 'var(--text-muted)' }}>{n.children.length}</span>
              </span>
            </button>
            {!isCollapsed && renderNodes(n.children, depth + 1)}
          </div>
        );
      }

      const selected = activeRelPath === n.path;
      const isDirty = !!dirtyRelPaths?.has(n.path);
      return (
        <button
          key={n.path}
          type="button"
          className={`tree-item ${selected ? 'selected' : ''}`}
          style={{ paddingLeft: `${12 + depth * 12}px`, fontSize: '12.5px' }}
          onClick={() => onSelect(n.path)}
          title={n.path}
        >
          <span style={{ display: 'flex', alignItems: 'center', gap: '6px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            {renderFileIcon(n.file)}
            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{n.name}</span>
          </span>
          <span style={{ display: 'flex', alignItems: 'center', gap: '4px', flexShrink: 0 }}>
            {isDirty && <span className="dirty-dot" title="有未保存修改" />}
            {n.file?.executable && <span className="badge ok" style={{ padding: '0 4px', fontSize: '10px' }}>+x</span>}
            {n.file?.is_binary && (
              <span style={{ fontSize: '10.5px', color: 'var(--text-muted)' }}>
                {formatBytes(n.file.size_bytes)}
              </span>
            )}
          </span>
        </button>
      );
    });
  };

  return (
    <div className="scroller" style={{ flex: 1, overflow: 'auto', padding: '6px' }}>
      {renderNodes(tree)}
    </div>
  );
};
