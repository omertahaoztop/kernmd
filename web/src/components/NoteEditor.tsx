import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  Columns2,
  Eye,
  Menu,
  PanelRight,
  Pencil,
  Save,
  Trash2,
} from 'lucide-react';
import { EditorState, Compartment } from '@codemirror/state';
import {
  EditorView,
  drawSelection,
  highlightActiveLine,
  highlightActiveLineGutter,
  keymap,
  lineNumbers,
} from '@codemirror/view';
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands';
import { markdown } from '@codemirror/lang-markdown';
import { bracketMatching, defaultHighlightStyle, syntaxHighlighting } from '@codemirror/language';
import {
  autocompletion,
  type CompletionContext,
  type CompletionResult,
} from '@codemirror/autocomplete';
import { marked } from 'marked';
import DOMPurify from 'dompurify';
import { api, ApiError, type NoteResponse } from '../api/client';
import { formatString, useI18n } from '../i18n/strings';

export interface WikiTargetItem {
  path: string;
  title?: string;
}

interface NoteEditorProps {
  note: NoteResponse | null;
  loading: boolean;
  hidden?: boolean;
  reloadNonce?: number;
  readOnly: boolean;
  theme: 'light' | 'dark';
  treeFiles: WikiTargetItem[];
  targetLine: { line: number; seq: number } | null;
  externalNotice: 'updated' | 'deleted' | null;
  inspectorOpen: boolean;
  onDirtyChange?: (dirty: boolean) => void;
  onSaveSuccess: (updated: NoteResponse) => void;
  onReloadRequest: () => void;
  onDeleted: (path: string) => void;
  onOpenWikilink: (target: string) => void;
  onToggleSidebar: () => void;
  onToggleInspector: () => void;
}

type ViewMode = 'edit' | 'split' | 'preview';

function buildWikiCompletionSource(filesRef: { current: WikiTargetItem[] }) {
  return (context: CompletionContext): CompletionResult | null => {
    const line = context.state.doc.lineAt(context.pos);
    const before = line.text.slice(0, context.pos - line.from);
    const match = /\[\[([^\]|]*)$/.exec(before);
    if (!match) return null;

    const query = match[1].toLowerCase();
    const from = context.pos - match[1].length;
    const options = filesRef.current
      .filter((item) => {
        if (!query) return true;
        return (
          item.path.toLowerCase().includes(query) ||
          (item.title ?? '').toLowerCase().includes(query)
        );
      })
      .slice(0, 40)
      .map((item) => {
        const noExt = item.path.replace(/\.md$/i, '');
        return {
          label: noExt,
          detail: item.title || undefined,
          apply: `${noExt}]]`,
        };
      });

    return {
      from,
      options,
      validFor: /^[^\]|]*$/,
    };
  };
}

function escapeHtml(text: string): string {
  return text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function replaceWikilinksSegment(segment: string): string {
  return segment.replace(/\[\[([^\]\n]+)\]\]/g, (_full, inner: string) => {
    const [rawTarget, rawLabel] = inner.split('|', 2);
    const target = rawTarget.trim();
    const label = (rawLabel ?? rawTarget).trim();
    if (!target) return _full;
    return `<a href="#wikilink" class="wikilink" data-wikilink="${escapeHtml(target)}">${escapeHtml(label)}</a>`;
  });
}

function replaceWikilinksOutsideInlineCode(line: string): string {
  let out = '';
  let i = 0;
  let plainStart = 0;

  while (i < line.length) {
    if (line[i] !== '`') {
      i++;
      continue;
    }

    let ticks = 0;
    while (i + ticks < line.length && line[i + ticks] === '`') {
      ticks++;
    }
    const fence = '`'.repeat(ticks);
    const closeIdx = line.indexOf(fence, i + ticks);
    if (closeIdx === -1) {
      i += ticks;
      continue;
    }

    // Ensure closing delimiter isn't followed immediately by extra backticks.
    let afterClose = closeIdx + ticks;
    while (afterClose < line.length && line[afterClose] === '`') {
      afterClose++;
    }
    if (afterClose - closeIdx !== ticks) {
      i += ticks;
      continue;
    }

    out += replaceWikilinksSegment(line.slice(plainStart, i));
    out += line.slice(i, closeIdx + ticks);
    i = closeIdx + ticks;
    plainStart = i;
  }

  out += replaceWikilinksSegment(line.slice(plainStart));
  return out;
}

function renderMarkdownWithWikilinks(rawMarkdown: string): string {
  // Strip YAML frontmatter from preview body if present, or render body directly.
  let body = rawMarkdown;
  if (body.startsWith('---\n') || body.startsWith('---\r\n')) {
    const endIdx = body.indexOf('\n---', 3);
    if (endIdx !== -1) {
      const after = body.indexOf('\n', endIdx + 4);
      body = after !== -1 ? body.slice(after + 1) : '';
    }
  }

  // Convert [[target|label]] or [[target]] outside fenced and inline code into safe links.
  const lines = body.split('\n');
  let activeFence: { char: '`' | '~'; len: number } | null = null;
  const processed = lines
    .map((line) => {
      const trimmed = line.replace(/^\s+/, '');
      if (activeFence === null) {
        const openMatch = /^(`{3,}|~{3,})(.*)$/.exec(trimmed);
        if (openMatch) {
          const marker = openMatch[1];
          const info = openMatch[2];
          const char = marker[0] as '`' | '~';
          // CommonMark backtick info strings cannot contain backticks, so ```foo``` is inline code.
          if (char === '~' || !info.includes('`')) {
            activeFence = { char, len: marker.length };
            return line;
          }
        }
        return replaceWikilinksOutsideInlineCode(line);
      }

      const closeMatch = /^(`{3,}|~{3,})\s*$/.exec(trimmed);
      if (
        closeMatch &&
        closeMatch[1][0] === activeFence.char &&
        closeMatch[1].length >= activeFence.len
      ) {
        activeFence = null;
      }
      return line;
    })
    .join('\n');

  const rawHtml = marked.parse(processed, { async: false, gfm: true, breaks: false }) as string;
  return DOMPurify.sanitize(rawHtml, {
    ADD_ATTR: ['data-wikilink'],
  });
}

export function NoteEditor({
  note,
  loading,
  hidden = false,
  reloadNonce = 0,
  readOnly,
  theme,
  treeFiles,
  targetLine,
  externalNotice,
  inspectorOpen,
  onDirtyChange,
  onSaveSuccess,
  onReloadRequest,
  onDeleted,
  onOpenWikilink,
  onToggleSidebar,
  onToggleInspector,
}: NoteEditorProps) {
  const { t } = useI18n();
  const [viewMode, setViewMode] = useState<ViewMode>(readOnly ? 'preview' : 'split');
  const [content, setContent] = useState(note?.raw_content ?? '');
  const [debouncedContent, setDebouncedContent] = useState(note?.raw_content ?? '');
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [conflict409, setConflict409] = useState(false);
  const [justSaved, setJustSaved] = useState(false);

  const editorHostRef = useRef<HTMLDivElement | null>(null);
  const editorViewRef = useRef<EditorView | null>(null);
  const previewRef = useRef<HTMLDivElement | null>(null);
  const readOnlyCompRef = useRef(new Compartment());
  const themeCompRef = useRef(new Compartment());
  const mountedPathRef = useRef<string | null>(null);
  const appliedLineSeqRef = useRef<number>(0);
  const savingRef = useRef(false);
  const hiddenRef = useRef(hidden);
  hiddenRef.current = hidden;
  const lastSelfSavedRef = useRef<{ path: string; checksum: string } | null>(null);
  const prevNoteStateRef = useRef<{ path: string; reloadNonce: number } | null>(null);
  const savedTimerRef = useRef<number | null>(null);
  const filesRef = useRef<WikiTargetItem[]>(treeFiles);
  filesRef.current = treeFiles;

  const noteRef = useRef<NoteResponse | null>(note);
  noteRef.current = note;
  const contentRef = useRef(content);
  contentRef.current = content;
  const readOnlyRef = useRef(readOnly);
  readOnlyRef.current = readOnly;

  useEffect(() => {
    if (readOnly && viewMode !== 'preview') {
      setViewMode('preview');
    }
  }, [readOnly, viewMode]);

  useEffect(() => {
    if (!note) {
      mountedPathRef.current = null;
      prevNoteStateRef.current = null;
      lastSelfSavedRef.current = null;
      setContent('');
      setDebouncedContent('');
      setConflict409(false);
      setSaveError('');
      setJustSaved(false);
      return;
    }

    const prev = prevNoteStateRef.current;
    const isExplicitReload = prev !== null && prev.reloadNonce !== reloadNonce;
    const selfSaved = lastSelfSavedRef.current;
    const isSelfSaveEcho =
      !isExplicitReload &&
      selfSaved !== null &&
      selfSaved.path === note.path &&
      selfSaved.checksum === note.checksum;

    prevNoteStateRef.current = { path: note.path, reloadNonce };

    if (isSelfSaveEcho) {
      lastSelfSavedRef.current = null;
      return;
    }

    setContent(note.raw_content);
    setDebouncedContent(note.raw_content);
    setConflict409(false);
    setSaveError('');
    setJustSaved(false);
  }, [note?.path, note?.checksum, reloadNonce]);

  useEffect(() => {
    if (!readOnly && targetLine && targetLine.line > 0 && appliedLineSeqRef.current !== targetLine.seq) {
      setViewMode((m) => (m === 'preview' ? 'split' : m));
    }
  }, [readOnly, targetLine]);

  const isDirty = Boolean(note && content !== note.raw_content);

  useEffect(() => {
    onDirtyChange?.(isDirty);
  }, [isDirty, onDirtyChange]);

  useEffect(() => {
    if (!hidden) {
      editorViewRef.current?.requestMeasure();
    }
  }, [hidden]);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedContent(content);
    }, 200);
    return () => window.clearTimeout(timer);
  }, [content]);

  useEffect(() => {
    return () => {
      if (savedTimerRef.current !== null) {
        window.clearTimeout(savedTimerRef.current);
      }
    };
  }, []);

  const handleSave = useCallback(async () => {
    const activeNote = noteRef.current;
    if (!activeNote || readOnlyRef.current || savingRef.current) return;
    if (contentRef.current === activeNote.raw_content) return;
    savingRef.current = true;
    setSaving(true);
    setSaveError('');
    setConflict409(false);
    try {
      const updated = await api.saveNote(
        activeNote.path,
        contentRef.current,
        activeNote.checksum,
      );
      lastSelfSavedRef.current = { path: updated.path, checksum: updated.checksum };
      setJustSaved(true);
      if (savedTimerRef.current !== null) {
        window.clearTimeout(savedTimerRef.current);
      }
      savedTimerRef.current = window.setTimeout(() => setJustSaved(false), 1800);
      onSaveSuccess(updated);
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        setConflict409(true);
      } else {
        setSaveError(err instanceof ApiError ? err.message : String(err));
      }
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  }, [onSaveSuccess]);

  const handleOverwrite = useCallback(async () => {
    const activeNote = noteRef.current;
    if (!activeNote || readOnlyRef.current || savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    setSaveError('');
    try {
      const latest = await api.getNote(activeNote.path, 'private');
      const updated = await api.saveNote(
        activeNote.path,
        contentRef.current,
        latest.checksum,
      );
      lastSelfSavedRef.current = { path: updated.path, checksum: updated.checksum };
      setConflict409(false);
      setJustSaved(true);
      if (savedTimerRef.current !== null) {
        window.clearTimeout(savedTimerRef.current);
      }
      savedTimerRef.current = window.setTimeout(() => setJustSaved(false), 1800);
      onSaveSuccess(updated);
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        setConflict409(true);
      } else {
        setSaveError(err instanceof ApiError ? err.message : String(err));
      }
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  }, [onSaveSuccess]);

  const handleDelete = useCallback(async () => {
    if (!note || readOnly) return;
    const confirmed = window.confirm(formatString(t.confirmDelete, { path: note.path }));
    if (!confirmed) return;
    try {
      await api.deleteNote(note.path, note.checksum);
      onDeleted(note.path);
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        setConflict409(true);
      } else {
        setSaveError(err instanceof ApiError ? err.message : String(err));
      }
    }
  }, [note, readOnly, t.confirmDelete, onDeleted]);

  const saveRef = useRef(handleSave);
  saveRef.current = handleSave;

  // Mount CodeMirror 6 instance when editor pane is visible and note is selected.
  const showEditorPane = Boolean(note) && viewMode !== 'preview' && !readOnly;

  useEffect(() => {
    if (!showEditorPane || !editorHostRef.current) {
      if (editorViewRef.current) {
        editorViewRef.current.destroy();
        editorViewRef.current = null;
      }
      return;
    }

    const cmTheme = EditorView.theme(
      {
        '&': {
          height: '100%',
          backgroundColor: 'transparent',
          color: 'var(--ink)',
        },
        '.cm-scroller': {
          fontFamily: 'var(--font-mono)',
          fontSize: '13.5px',
          lineHeight: '1.65',
          overflow: 'auto',
        },
        '.cm-content': {
          padding: '18px 16px 48px',
          caretColor: 'var(--accent)',
        },
        '.cm-gutters': {
          backgroundColor: 'transparent',
          color: 'var(--ink-muted)',
          borderRight: '1px solid var(--border)',
        },
        '.cm-activeLine': {
          backgroundColor: 'var(--surface-hover)',
        },
        '.cm-activeLineGutter': {
          backgroundColor: 'var(--surface-hover)',
          color: 'var(--ink)',
        },
      },
      { dark: theme === 'dark' },
    );

    const nextPath = note?.path ?? null;
    const isNoteSwitch = mountedPathRef.current !== nextPath;
    mountedPathRef.current = nextPath;
    const initialDoc = isNoteSwitch ? (note?.raw_content ?? '') : contentRef.current;

    const state = EditorState.create({
      doc: initialDoc,
      extensions: [
        lineNumbers(),
        highlightActiveLineGutter(),
        highlightActiveLine(),
        history(),
        drawSelection(),
        bracketMatching(),
        markdown(),
        syntaxHighlighting(defaultHighlightStyle, { fallback: true }),
        autocompletion({
          override: [buildWikiCompletionSource(filesRef)],
        }),
        EditorView.lineWrapping,
        readOnlyCompRef.current.of(EditorState.readOnly.of(readOnly)),
        themeCompRef.current.of(cmTheme),
        keymap.of([
          {
            key: 'Mod-s',
            run: () => {
              void saveRef.current();
              return true;
            },
          },
          indentWithTab,
          ...defaultKeymap,
          ...historyKeymap,
        ]),
        EditorView.updateListener.of((update) => {
          if (update.docChanged) {
            setContent(update.state.doc.toString());
          }
        }),
      ],
    });

    const view = new EditorView({
      state,
      parent: editorHostRef.current,
    });
    editorViewRef.current = view;

    return () => {
      view.destroy();
      editorViewRef.current = null;
    };
  }, [showEditorPane, note?.path]);

  // Sync external/disk reload content into existing CodeMirror document without remounting.
  useEffect(() => {
    const view = editorViewRef.current;
    if (!view) return;
    const cur = view.state.doc.toString();
    if (cur !== content) {
      view.dispatch({
        changes: { from: 0, to: cur.length, insert: content },
      });
    }
  }, [content]);

  // Reconfigure theme dynamically when Light/Dark switches.
  useEffect(() => {
    const view = editorViewRef.current;
    if (!view) return;
    const cmTheme = EditorView.theme(
      {
        '&': {
          height: '100%',
          backgroundColor: 'transparent',
          color: 'var(--ink)',
        },
        '.cm-scroller': {
          fontFamily: 'var(--font-mono)',
          fontSize: '13.5px',
          lineHeight: '1.65',
          overflow: 'auto',
        },
        '.cm-content': {
          padding: '18px 16px 48px',
          caretColor: 'var(--accent)',
        },
        '.cm-gutters': {
          backgroundColor: 'transparent',
          color: 'var(--ink-muted)',
          borderRight: '1px solid var(--border)',
        },
        '.cm-activeLine': {
          backgroundColor: 'var(--surface-hover)',
        },
        '.cm-activeLineGutter': {
          backgroundColor: 'var(--surface-hover)',
          color: 'var(--ink)',
        },
      },
      { dark: theme === 'dark' },
    );
    view.dispatch({
      effects: themeCompRef.current.reconfigure(cmTheme),
    });
  }, [theme]);

  // Jump to requested line once CodeMirror has mounted the target note's content.
  useEffect(() => {
    const view = editorViewRef.current;
    if (!view || !note || !targetLine || targetLine.line <= 0) return;
    if (appliedLineSeqRef.current === targetLine.seq) return;
    if (mountedPathRef.current !== note.path) return;
    const clamped = Math.min(targetLine.line, view.state.doc.lines);
    const lineInfo = view.state.doc.line(clamped);
    view.dispatch({
      selection: { anchor: lineInfo.from },
      effects: EditorView.scrollIntoView(lineInfo.from, { y: 'center' }),
    });
    view.focus();
    appliedLineSeqRef.current = targetLine.seq;
  }, [targetLine, showEditorPane, note?.path]);

  // Global Cmd/Ctrl+S fallback when focus is outside CodeMirror.
  useEffect(() => {
    function onKeyDown(e: globalThis.KeyboardEvent) {
      if (e.defaultPrevented || hiddenRef.current) return;
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
        if (noteRef.current && !readOnlyRef.current) {
          e.preventDefault();
          void saveRef.current();
        }
      }
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const sanitizedHtml = useMemo(() => {
    if (viewMode === 'edit' || !note) return '';
    return renderMarkdownWithWikilinks(debouncedContent);
  }, [viewMode, note?.path, debouncedContent]);

  // Lazily render ```mermaid code fences in the preview pane and re-render on theme change.
  useEffect(() => {
    if (viewMode === 'edit' || !previewRef.current) return;
    const codeBlocks = Array.from(
      previewRef.current.querySelectorAll<HTMLElement>('pre > code.language-mermaid'),
    );
    const existingDiagrams = Array.from(
      previewRef.current.querySelectorAll<HTMLElement>('.mermaid-diagram[data-mermaid-source]'),
    );
    if (codeBlocks.length === 0 && existingDiagrams.length === 0) return;

    let cancelled = false;
    void import('mermaid').then(async ({ default: mermaid }) => {
      if (cancelled) return;
      mermaid.initialize({
        startOnLoad: false,
        securityLevel: 'strict',
        htmlLabels: false,
        flowchart: { htmlLabels: false },
        theme: theme === 'dark' ? 'dark' : 'neutral',
      });

      let idx = 0;
      for (const codeEl of codeBlocks) {
        if (cancelled) return;
        const preEl = codeEl.parentElement;
        if (!preEl) continue;
        const definition = codeEl.textContent ?? '';
        try {
          const id = `kernmd-mermaid-${Date.now()}-${idx++}`;
          const { svg } = await mermaid.render(id, definition);
          if (cancelled) return;
          const wrapper = document.createElement('div');
          wrapper.className = 'mermaid-diagram';
          wrapper.dataset.mermaidSource = definition;
          wrapper.innerHTML = DOMPurify.sanitize(svg, {
            USE_PROFILES: { svg: true, svgFilters: true },
          });
          preEl.replaceWith(wrapper);
        } catch {
          // Leave raw code block if diagram syntax is invalid.
        }
      }

      for (const wrapper of existingDiagrams) {
        if (cancelled) return;
        const definition = wrapper.dataset.mermaidSource ?? '';
        if (!definition) continue;
        try {
          const id = `kernmd-mermaid-${Date.now()}-${idx++}`;
          const { svg } = await mermaid.render(id, definition);
          if (cancelled) return;
          wrapper.innerHTML = DOMPurify.sanitize(svg, {
            USE_PROFILES: { svg: true, svgFilters: true },
          });
        } catch {
          // Keep previous rendering if re-render fails.
        }
      }
    });

    return () => {
      cancelled = true;
    };
  }, [sanitizedHtml, viewMode, theme]);

  if (!note) {
    return (
      <section className={`editor-shell${hidden ? ' is-hidden' : ''}`}>
        <header className="editor-topbar">
          <button
            type="button"
            className="icon-btn mobile-only"
            onClick={onToggleSidebar}
            aria-label={t.toggleSidebar}
          >
            <Menu size={18} />
          </button>
          <span className="topbar-path muted-text">{t.appName}</span>
        </header>
        <div className="empty-state-panel">
          <h2>{t.noNoteSelectedTitle}</h2>
          <p className="muted-text">{t.noNoteSelectedHint}</p>
        </div>
      </section>
    );
  }

  return (
    <section className={`editor-shell${hidden ? ' is-hidden' : ''}`}>
      <header className="editor-topbar">
        <div className="topbar-left">
          <button
            type="button"
            className="icon-btn mobile-only"
            onClick={onToggleSidebar}
            aria-label={t.toggleSidebar}
          >
            <Menu size={18} />
          </button>
          <span className="topbar-path mono" title={note.path}>
            {note.path}
          </span>
          {isDirty && <span className="status-pill status-dirty">{t.unsaved}</span>}
          {justSaved && !isDirty && <span className="status-pill status-ok">{t.saved}</span>}
          {loading && <span className="status-pill">…</span>}
        </div>

        <div className="topbar-right">
          {!readOnly && (
            <div className="segmented-control" role="group" aria-label="Editor view mode">
              <button
                type="button"
                className={`seg-btn${viewMode === 'edit' ? ' active' : ''}`}
                onClick={() => setViewMode('edit')}
                title={t.modeEdit}
              >
                <Pencil size={13} />
                <span className="hide-sm">{t.modeEdit}</span>
              </button>
              <button
                type="button"
                className={`seg-btn${viewMode === 'split' ? ' active' : ''}`}
                onClick={() => setViewMode('split')}
                title={t.modeSplit}
              >
                <Columns2 size={13} />
                <span className="hide-sm">{t.modeSplit}</span>
              </button>
              <button
                type="button"
                className={`seg-btn${viewMode === 'preview' ? ' active' : ''}`}
                onClick={() => setViewMode('preview')}
                title={t.modePreview}
              >
                <Eye size={13} />
                <span className="hide-sm">{t.modePreview}</span>
              </button>
            </div>
          )}

          {!readOnly && (
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => void handleSave()}
              disabled={saving || !isDirty}
              title="Ctrl/Cmd+S"
            >
              <Save size={14} />
              <span>{saving ? t.saving : t.save}</span>
            </button>
          )}

          {!readOnly && (
            <button
              type="button"
              className="icon-btn danger-btn"
              onClick={() => void handleDelete()}
              title={t.deleteNote}
              aria-label={t.deleteNote}
            >
              <Trash2 size={15} />
            </button>
          )}

          <button
            type="button"
            className={`icon-btn${inspectorOpen ? ' active' : ''}`}
            onClick={onToggleInspector}
            title={t.toggleInspector}
            aria-label={t.toggleInspector}
          >
            <PanelRight size={16} />
          </button>
        </div>
      </header>

      {conflict409 && (
        <div className="notice-banner notice-warning" role="alert">
          <AlertTriangle size={16} />
          <span>{t.conflictBanner}</span>
          <div className="notice-actions">
            <button type="button" className="btn btn-secondary btn-sm" onClick={onReloadRequest}>
              {t.reloadDisk}
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => void handleOverwrite()}
              disabled={saving}
            >
              {t.overwriteDisk}
            </button>
          </div>
        </div>
      )}

      {externalNotice === 'updated' && !conflict409 && (
        <div className="notice-banner notice-info" role="status">
          <span>{t.externalChangeBanner}</span>
          <button type="button" className="btn btn-secondary btn-sm" onClick={onReloadRequest}>
            {t.reloadDisk}
          </button>
        </div>
      )}

      {externalNotice === 'deleted' && (
        <div className="notice-banner notice-warning" role="alert">
          <AlertTriangle size={16} />
          <span>{t.deletedExternallyBanner}</span>
        </div>
      )}

      {saveError && (
        <div className="notice-banner notice-error" role="alert">
          <span>{saveError}</span>
        </div>
      )}

      <div className={`editor-workspace mode-${viewMode}`}>
        {showEditorPane && (
          <div className="editor-pane" ref={editorHostRef} />
        )}
        {viewMode !== 'edit' && (
          <div
            className="preview-pane markdown-body"
            ref={previewRef}
            onClick={(e) => {
              const target = e.target as HTMLElement | null;
              const link = target?.closest<HTMLAnchorElement>('a[data-wikilink]');
              if (link) {
                e.preventDefault();
                const dest = link.getAttribute('data-wikilink');
                if (dest) onOpenWikilink(dest);
              }
            }}
            dangerouslySetInnerHTML={{ __html: sanitizedHtml }}
          />
        )}
      </div>
    </section>
  );
}
