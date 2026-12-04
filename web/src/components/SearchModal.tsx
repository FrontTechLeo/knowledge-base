import React, { useEffect, useState } from 'react';
import { Search, FileText, Wrench } from 'lucide-react';
import { api, KBDocument, SearchHit } from '../api/client';
import { ModalDialog } from './ModalDialog';

interface SearchModalProps {
  open: boolean;
  onClose: () => void;
  onSelect: (doc: KBDocument) => void;
}

export const SearchModal: React.FC<SearchModalProps> = ({ open, onClose, onSelect }) => {
  const [query, setQuery] = useState('');
  const [kind, setKind] = useState('');
  const [hits, setHits] = useState<SearchHit[]>([]);
  const [mode, setMode] = useState('');
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    if (!open) return;
    const timer = setTimeout(async () => {
      setLoading(true);
      try {
        const res = await api.search(query.trim(), kind);
        setHits(res.hits || []);
        setMode(res.mode);
      } catch {
        setHits([]);
      } finally {
        setLoading(false);
      }
    }, 150);
    return () => clearTimeout(timer);
  }, [open, query, kind]);

  return (
    <ModalDialog open={open} onClose={onClose} title="全局检索 (MySQL ngram + LIKE)" wide>
      <div style={{ display: 'flex', gap: '8px', alignItems: 'center', marginBottom: '12px' }}>
        <div style={{ position: 'relative', flex: 1 }}>
          <Search
            size={15}
            style={{ position: 'absolute', left: '10px', top: '50%', transform: 'translateY(-50%)', color: 'var(--text-muted)' }}
          />
          <input
            autoFocus
            className="input"
            style={{ paddingLeft: '32px' }}
            placeholder="输入中英文关键词、Skill 名称或标签..."
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </div>
        <select className="select" style={{ width: '130px' }} value={kind} onChange={(e) => setKind(e.target.value)}>
          <option value="">全部类型</option>
          <option value="skill">仅 Skills</option>
          <option value="kb">仅知识库</option>
        </select>
        {mode && <span className="badge accent">引擎: {mode}</span>}
      </div>

      <div className="scroller" style={{ maxHeight: '52vh', overflow: 'auto', display: 'flex', flexDirection: 'column', gap: '6px' }}>
        {loading && <div style={{ color: 'var(--text-muted)', padding: '12px' }}>搜索中...</div>}
        {!loading && hits.length === 0 && (
          <div style={{ color: 'var(--text-muted)', padding: '18px', textAlign: 'center' }}>
            未找到匹配文档或 Skill
          </div>
        )}
        {hits.map((h) => (
          <button
            key={h.document.path}
            type="button"
            className="tree-item"
            style={{
              flexDirection: 'column',
              alignItems: 'flex-start',
              padding: '10px 12px',
              border: '1px solid var(--border-subtle)',
              background: 'var(--bg-app)',
            }}
            onClick={() => {
              onSelect(h.document);
              onClose();
            }}
          >
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', width: '100%' }}>
              <span style={{ display: 'flex', alignItems: 'center', gap: '6px', fontWeight: 600 }}>
                {h.document.kind === 'skill' ? <Wrench size={14} /> : <FileText size={14} />}
                {h.document.title || h.document.slug}
              </span>
              <div style={{ display: 'flex', gap: '6px' }}>
                <span className="badge">{h.document.scope}</span>
                {h.document.kind === 'skill' && (
                  <span className={`badge ${h.document.delivery === 'mcp-only' ? 'warn' : 'ok'}`}>
                    {h.document.delivery}
                  </span>
                )}
              </div>
            </div>
            <div style={{ fontSize: '11.5px', color: 'var(--text-muted)', fontFamily: 'var(--font-mono)' }}>
              {h.document.path}
            </div>
            {h.snippet && (
              <div style={{ fontSize: '12.5px', color: 'var(--text-secondary)', marginTop: '4px' }}>
                {h.snippet}
              </div>
            )}
          </button>
        ))}
      </div>
    </ModalDialog>
  );
};
