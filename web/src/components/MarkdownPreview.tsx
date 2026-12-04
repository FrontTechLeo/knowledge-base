import React, { useEffect, useId, useState } from 'react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import mermaid from 'mermaid';

interface MarkdownPreviewProps {
  content: string;
  isDark?: boolean;
}

function stripFrontmatter(md: string): { meta: Record<string, string>; body: string } {
  const normalized = md.replace(/\r\n/g, '\n');
  if (!normalized.startsWith('---\n')) {
    return { meta: {}, body: normalized };
  }
  const rest = normalized.slice(4);
  const idx = rest.indexOf('\n---\n');
  if (idx < 0) return { meta: {}, body: normalized };
  const fmLines = rest.slice(0, idx).split('\n');
  const meta: Record<string, string> = {};
  for (const l of fmLines) {
    const colon = l.indexOf(':');
    if (colon > 0) {
      meta[l.slice(0, colon).trim()] = l.slice(colon + 1).trim();
    }
  }
  return { meta, body: rest.slice(idx + 5) };
}

const MermaidBlock: React.FC<{ code: string; isDark?: boolean }> = ({ code, isDark }) => {
  const id = useId().replace(/:/g, '_');
  const [svg, setSvg] = useState<string>('');
  const [err, setErr] = useState<string>('');

  useEffect(() => {
    let active = true;
    mermaid.initialize({
      startOnLoad: false,
      theme: isDark ? 'dark' : 'default',
      securityLevel: 'strict',
    });
    mermaid
      .render(`mmd_${id}`, code)
      .then((res) => {
        if (active) {
          setSvg(res.svg);
          setErr('');
        }
      })
      .catch((e) => {
        if (active) setErr(e instanceof Error ? e.message : 'Mermaid render error');
      });
    return () => {
      active = false;
    };
  }, [code, id, isDark]);

  if (err) {
    return (
      <pre>
        <code>{code}</code>
      </pre>
    );
  }
  return (
    <div
      style={{
        padding: '12px',
        margin: '12px 0',
        borderRadius: '8px',
        border: '1px solid var(--border-subtle)',
        background: 'var(--bg-app)',
        overflowX: 'auto',
      }}
      dangerouslySetInnerHTML={{ __html: svg }}
    />
  );
};

export const MarkdownPreview: React.FC<MarkdownPreviewProps> = ({ content, isDark }) => {
  const { meta, body } = stripFrontmatter(content);

  return (
    <div className="markdown-body">
      {Object.keys(meta).length > 0 && (
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            gap: '8px',
            marginBottom: '14px',
            paddingBottom: '10px',
            borderBottom: '1px dashed var(--border-subtle)',
          }}
        >
          {Object.entries(meta)
            .slice(0, 5)
            .map(([k, v]) => (
              <span key={k} className="badge">
                <strong>{k}:</strong> {v.slice(0, 60)}
              </span>
            ))}
        </div>
      )}
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          code({ className, children, ...props }) {
            const match = /language-(\w+)/.exec(className || '');
            const text = String(children).replace(/\n$/, '');
            if (match && match[1] === 'mermaid') {
              return <MermaidBlock code={text} isDark={isDark} />;
            }
            return (
              <code className={className} {...props}>
                {children}
              </code>
            );
          },
        }}
      >
        {body}
      </ReactMarkdown>
    </div>
  );
};
