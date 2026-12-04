import React, { useEffect, useRef } from 'react';
import { EditorState, Compartment } from '@codemirror/state';
import { EditorView, keymap, lineNumbers, highlightActiveLine, drawSelection } from '@codemirror/view';
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands';
import { markdown } from '@codemirror/lang-markdown';
import { yaml } from '@codemirror/lang-yaml';
import { javascript } from '@codemirror/lang-javascript';
import { python } from '@codemirror/lang-python';
import { json } from '@codemirror/lang-json';
import { oneDark } from '@codemirror/theme-one-dark';
import { syntaxHighlighting, defaultHighlightStyle } from '@codemirror/language';
import { normalizeLineEndings } from '../utils/editorState';

interface CodeEditorProps {
  value: string;
  onChange?: (value: string) => void;
  onSave?: () => void;
  onUploadFile?: (file: File) => Promise<string | null>;
  filename?: string;
  readOnly?: boolean;
  isDark?: boolean;
}

function getLangExtension(filename = 'doc.md') {
  const lower = filename.toLowerCase();
  if (lower.endsWith('.yaml') || lower.endsWith('.yml')) return yaml();
  if (lower.endsWith('.py')) return python();
  if (lower.endsWith('.json')) return json();
  if (lower.endsWith('.js') || lower.endsWith('.ts') || lower.endsWith('.tsx') || lower.endsWith('.jsx')) {
    return javascript({ typescript: lower.endsWith('.ts') || lower.endsWith('.tsx') });
  }
  return markdown();
}

function extractFilesFromClipboard(cd: DataTransfer | null): File[] {
  if (!cd) return [];
  const out: File[] = [];
  if (cd.items && cd.items.length > 0) {
    for (const item of Array.from(cd.items)) {
      if (item.kind === 'file') {
        const f = item.getAsFile();
        if (f) out.push(f);
      }
    }
  }
  if (out.length === 0 && cd.files && cd.files.length > 0) {
    out.push(...Array.from(cd.files));
  }
  return out;
}

function normalizeClipboardFile(file: File): File {
  const name = file.name && file.name !== 'image.png' ? file.name : '';
  if (name) return file;
  const ext = file.type.split('/')[1]?.replace('+xml', '') || 'png';
  const stamp = new Date().toISOString().replace(/[-:T.]/g, '').slice(0, 14);
  return new File([file], `paste-${stamp}.${ext}`, { type: file.type || 'image/png' });
}

export const CodeEditor: React.FC<CodeEditorProps> = ({
  value,
  onChange,
  onSave,
  onUploadFile,
  filename = 'doc.md',
  readOnly = false,
  isDark = true,
}) => {
  const hostRef = useRef<HTMLDivElement>(null);
  const viewRef = useRef<EditorView | null>(null);
  const langCompartment = useRef(new Compartment());
  const themeCompartment = useRef(new Compartment());
  const readOnlyCompartment = useRef(new Compartment());
  const onChangeRef = useRef(onChange);
  const onSaveRef = useRef(onSave);
  const onUploadRef = useRef(onUploadFile);
  const isSyncingPropRef = useRef(false);

  onChangeRef.current = onChange;
  onSaveRef.current = onSave;
  onUploadRef.current = onUploadFile;

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;

    const baseTheme = EditorView.theme({
      '&': {
        height: '100%',
        fontSize: '13.5px',
        fontFamily: 'var(--font-mono)',
        backgroundColor: 'var(--bg-app)',
        color: 'var(--text-primary)',
      },
      '.cm-scroller': {
        overflow: 'auto',
        fontFamily: 'var(--font-mono)',
        lineHeight: '1.6',
      },
      '.cm-content': {
        padding: '12px 0',
      },
      '.cm-gutters': {
        backgroundColor: 'var(--bg-surface)',
        color: 'var(--text-muted)',
        borderRight: '1px solid var(--border-subtle)',
      },
    });

    const handleAssetInsertion = async (view: EditorView, rawFiles: File[]) => {
      if (rawFiles.length === 0 || !onUploadRef.current) return false;
      const picked = rawFiles.find((f) => f.type.startsWith('image/')) || rawFiles[0];
      if (!picked) return false;
      const file = normalizeClipboardFile(picked);

      const placeholder = `![Uploading ${file.name}...]()`;
      const pos = view.state.selection.main.head;
      view.dispatch({
        changes: { from: pos, to: pos, insert: placeholder },
      });

      const url = await onUploadRef.current(file);
      const currentDoc = view.state.doc.toString();
      const idx = currentDoc.indexOf(placeholder);
      if (idx >= 0) {
        const replacement = url
          ? file.type.startsWith('image/')
            ? `![${file.name}](${url})`
            : `[${file.name}](${url})`
          : '';
        view.dispatch({
          changes: { from: idx, to: idx + placeholder.length, insert: replacement },
        });
      }
      return true;
    };

    const state = EditorState.create({
      doc: value,
      extensions: [
        lineNumbers(),
        highlightActiveLine(),
        drawSelection(),
        history(),
        EditorView.lineWrapping,
        baseTheme,
        syntaxHighlighting(defaultHighlightStyle, { fallback: true }),
        langCompartment.current.of(getLangExtension(filename)),
        themeCompartment.current.of(isDark ? oneDark : []),
        readOnlyCompartment.current.of(EditorState.readOnly.of(readOnly)),
        keymap.of([
          ...defaultKeymap,
          ...historyKeymap,
          indentWithTab,
          {
            key: 'Mod-s',
            run: () => {
              onSaveRef.current?.();
              return true;
            },
          },
        ]),
        EditorView.updateListener.of((update) => {
          if (update.docChanged && !isSyncingPropRef.current) {
            onChangeRef.current?.(update.state.doc.toString());
          }
        }),
        EditorView.domEventHandlers({
          paste: (event, view) => {
            if (view.state.readOnly || !onUploadRef.current) return false;
            const files = extractFilesFromClipboard(event.clipboardData);
            if (files.length > 0) {
              event.preventDefault();
              void handleAssetInsertion(view, files);
              return true;
            }
            return false;
          },
          drop: (event, view) => {
            if (view.state.readOnly || !onUploadRef.current) return false;
            const files = extractFilesFromClipboard(event.dataTransfer);
            if (files.length > 0) {
              event.preventDefault();
              void handleAssetInsertion(view, files);
              return true;
            }
            return false;
          },
        }),
      ],
    });

    const view = new EditorView({ state, parent: host });
    viewRef.current = view;

    return () => {
      view.destroy();
      viewRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    const view = viewRef.current;
    if (!view) return;
    const current = view.state.doc.toString();
    if (normalizeLineEndings(value) !== current) {
      isSyncingPropRef.current = true;
      try {
        view.dispatch({
          changes: { from: 0, to: current.length, insert: value },
        });
      } finally {
        isSyncingPropRef.current = false;
      }
    }
  }, [value]);

  useEffect(() => {
    const view = viewRef.current;
    if (!view) return;
    view.dispatch({
      effects: [
        langCompartment.current.reconfigure(getLangExtension(filename)),
        themeCompartment.current.reconfigure(isDark ? oneDark : []),
        readOnlyCompartment.current.reconfigure(EditorState.readOnly.of(readOnly)),
      ],
    });
  }, [filename, isDark, readOnly]);

  return (
    <div
      ref={hostRef}
      className="scroller"
      style={{ flex: 1, minHeight: 0, overflow: 'hidden', display: 'flex', flexDirection: 'column' }}
    />
  );
};
