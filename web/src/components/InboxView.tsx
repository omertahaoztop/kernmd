import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent,
  type FormEvent,
} from 'react';
import {
  ArrowUpRight,
  Bookmark,
  Check,
  Copy,
  ExternalLink,
  FileUp,
  Link2,
  Menu,
  RefreshCw,
  ShieldAlert,
  StickyNote,
} from 'lucide-react';
import { api, ApiError, type InboxItem } from '../api/client';
import { formatString, useI18n } from '../i18n/strings';

interface InboxViewProps {
  readOnly: boolean;
  refreshKey?: unknown;
  initialClip?: { url: string; title?: string } | null;
  onConsumeInitialClip?: () => void;
  onOpenNote: (path: string) => void;
  onToggleSidebar: () => void;
}

type CaptureMode = 'note' | 'clip' | 'file';
type InboxFilter = 'untriaged' | 'all';

const IMAGE_ASSET_EXTS = ['.png', '.jpg', '.jpeg', '.webp', '.gif', '.svg'];
const ACCEPTED_FILES = '.png,.jpg,.jpeg,.webp,.gif,.svg,.pdf,.txt,.md';

function isImageAsset(assetPath: string | undefined): boolean {
  if (!assetPath) return false;
  const lower = assetPath.toLowerCase();
  return IMAGE_ASSET_EXTS.some((ext) => lower.endsWith(ext));
}

function isSafeHttpUrl(raw: string | undefined): boolean {
  if (!raw) return false;
  try {
    const parsed = new URL(raw);
    return parsed.protocol === 'http:' || parsed.protocol === 'https:';
  } catch {
    return false;
  }
}

function parseTags(raw: string): string[] {
  return raw
    .split(',')
    .map((t) => t.trim())
    .filter(Boolean);
}

export function InboxView({
  readOnly,
  refreshKey,
  initialClip,
  onConsumeInitialClip,
  onOpenNote,
  onToggleSidebar,
}: InboxViewProps) {
  const { t } = useI18n();
  const [items, setItems] = useState<InboxItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [filter, setFilter] = useState<InboxFilter>('untriaged');
  const [captureMode, setCaptureMode] = useState<CaptureMode>('note');

  const [noteTitle, setNoteTitle] = useState('');
  const [noteContent, setNoteContent] = useState('');
  const [clipUrl, setClipUrl] = useState('');
  const [clipNotes, setClipNotes] = useState('');
  const [fileNotes, setFileNotes] = useState('');
  const [tagsText, setTagsText] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const [dragActive, setDragActive] = useState(false);
  const [copiedBookmarklet, setCopiedBookmarklet] = useState(false);
  const [bookmarkletOpen, setBookmarkletOpen] = useState(false);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const bookmarkletAnchorRef = useRef<HTMLAnchorElement | null>(null);

  const origin = typeof window !== 'undefined' ? window.location.origin : '';
  const bookmarkletCode = useMemo(
    () =>
      `javascript:(function(){window.open(${JSON.stringify(
        `${origin}/inbox?clip=`,
      )}+encodeURIComponent(location.href)+'&title='+encodeURIComponent(document.title),'_blank','noopener');})();`,
    [origin],
  );

  // Set javascript: href via DOM ref to bypass React 19's static href protocol block.
  useEffect(() => {
    if (bookmarkletAnchorRef.current) {
      bookmarkletAnchorRef.current.setAttribute('href', bookmarkletCode);
    }
  }, [bookmarkletCode, bookmarkletOpen]);

  useEffect(() => {
    if (!initialClip?.url) return;
    setCaptureMode('clip');
    setClipUrl(initialClip.url);
    if (initialClip.title) {
      setClipNotes(formatString(t.inboxBookmarkletPrefill, { title: initialClip.title }));
    }
    onConsumeInitialClip?.();
  }, [initialClip, onConsumeInitialClip, t.inboxBookmarkletPrefill]);

  const loadInbox = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const list = await api.listInbox({
        include_compiled: filter === 'all',
        audience: readOnly ? undefined : 'private',
      });
      setItems(list);
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setError(formatString(t.inboxLoadFailed, { err: msg }));
    } finally {
      setLoading(false);
    }
  }, [filter, readOnly, t.inboxLoadFailed]);

  useEffect(() => {
    void loadInbox();
  }, [loadInbox, refreshKey]);

  async function handleAddNote(e: FormEvent) {
    e.preventDefault();
    if (readOnly) return;
    const title = noteTitle.trim();
    const content = noteContent.trim();
    if (!title && !content) {
      setError(t.inboxNoteRequired);
      return;
    }
    setError('');
    setSubmitting(true);
    try {
      const created = await api.addInboxNote({
        title: title || undefined,
        content,
        tags: parseTags(tagsText),
      });
      setItems((prev) => [created, ...prev]);
      setNoteTitle('');
      setNoteContent('');
      setTagsText('');
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setError(formatString(t.inboxCaptureFailed, { err: msg }));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleClipURL(e: FormEvent) {
    e.preventDefault();
    if (readOnly) return;
    const url = clipUrl.trim();
    if (!isSafeHttpUrl(url)) {
      setError(t.inboxUrlRequired);
      return;
    }
    setError('');
    setSubmitting(true);
    try {
      const created = await api.clipInboxURL({
        url,
        notes: clipNotes.trim() || undefined,
        tags: parseTags(tagsText),
      });
      setItems((prev) => [created, ...prev]);
      setClipUrl('');
      setClipNotes('');
      setTagsText('');
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setError(formatString(t.inboxCaptureFailed, { err: msg }));
    } finally {
      setSubmitting(false);
    }
  }

  async function uploadFiles(files: FileList | null) {
    if (readOnly || !files || files.length === 0) return;
    setError('');
    setSubmitting(true);
    const tags = parseTags(tagsText);
    const notes = fileNotes.trim() || undefined;
    try {
      const uploaded: InboxItem[] = [];
      for (const file of Array.from(files)) {
        const created = await api.uploadInboxAsset(file, { notes, tags });
        uploaded.push(created);
      }
      setItems((prev) => [...uploaded.reverse(), ...prev]);
      setFileNotes('');
      setTagsText('');
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setError(formatString(t.inboxCaptureFailed, { err: msg }));
    } finally {
      setSubmitting(false);
      if (fileInputRef.current) {
        fileInputRef.current.value = '';
      }
    }
  }

  function handleDrop(e: DragEvent<HTMLDivElement>) {
    e.preventDefault();
    setDragActive(false);
    if (readOnly) return;
    void uploadFiles(e.dataTransfer.files);
  }

  async function handleCopyBookmarklet() {
    try {
      await navigator.clipboard.writeText(bookmarkletCode);
      setCopiedBookmarklet(true);
      window.setTimeout(() => setCopiedBookmarklet(false), 1800);
    } catch {
      // Ignore clipboard permission errors in restricted contexts.
    }
  }

  return (
    <section className="inbox-shell">
      <header className="view-topbar">
        <div className="topbar-left">
          <button
            type="button"
            className="icon-btn mobile-only"
            onClick={onToggleSidebar}
            aria-label={t.toggleSidebar}
          >
            <Menu size={18} />
          </button>
          <h1 className="view-title">{t.inboxTitle}</h1>
          <span className="badge-subtle mono">
            {formatString(t.inboxItemsCount, { n: items.length })}
          </span>
        </div>

        <div className="topbar-right">
          <div className="segmented-control" role="group" aria-label={t.inboxTitle}>
            <button
              type="button"
              className={`seg-btn${filter === 'untriaged' ? ' active' : ''}`}
              onClick={() => setFilter('untriaged')}
            >
              {t.inboxFilterUntriaged}
            </button>
            <button
              type="button"
              className={`seg-btn${filter === 'all' ? ' active' : ''}`}
              onClick={() => setFilter('all')}
            >
              {t.inboxFilterAll}
            </button>
          </div>

          <button
            type="button"
            className={`btn btn-secondary btn-sm${bookmarkletOpen ? ' active' : ''}`}
            onClick={() => setBookmarkletOpen((v) => !v)}
          >
            <Bookmark size={13} />
            <span className="hide-sm">{t.inboxBookmarkletTitle}</span>
          </button>

          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void loadInbox()}
            disabled={loading}
          >
            <RefreshCw size={13} className={loading ? 'spin' : ''} />
            <span className="hide-sm">{t.refresh}</span>
          </button>
        </div>
      </header>

      {bookmarkletOpen && (
        <div className="bookmarklet-panel">
          <div className="bookmarklet-copy">
            <strong>{t.inboxBookmarkletTitle}</strong>
            <span className="muted-text small-text">{t.inboxBookmarkletHint}</span>
          </div>
          <div className="bookmarklet-actions">
            <a
              ref={bookmarkletAnchorRef}
              className="btn btn-secondary btn-sm bookmarklet-drag"
              onClick={(e) => e.preventDefault()}
            >
              <Bookmark size={13} />
              <span>{t.inboxBookmarkletLabel}</span>
            </a>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => void handleCopyBookmarklet()}
            >
              {copiedBookmarklet ? <Check size={13} /> : <Copy size={13} />}
              <span>{copiedBookmarklet ? t.inboxBookmarkletCopied : t.inboxBookmarkletCopy}</span>
            </button>
          </div>
        </div>
      )}

      {!readOnly && (
        <div className="inbox-capture-bar">
          <div className="inbox-capture-tabs">
            <button
              type="button"
              className={`triage-tab${captureMode === 'note' ? ' active' : ''}`}
              onClick={() => setCaptureMode('note')}
            >
              <StickyNote size={13} />
              <span>{t.inboxModeNote}</span>
            </button>
            <button
              type="button"
              className={`triage-tab${captureMode === 'clip' ? ' active' : ''}`}
              onClick={() => setCaptureMode('clip')}
            >
              <Link2 size={13} />
              <span>{t.inboxModeUrl}</span>
            </button>
            <button
              type="button"
              className={`triage-tab${captureMode === 'file' ? ' active' : ''}`}
              onClick={() => setCaptureMode('file')}
            >
              <FileUp size={13} />
              <span>{t.inboxModeFile}</span>
            </button>
          </div>

          {captureMode === 'note' && (
            <form className="inbox-form" onSubmit={handleAddNote}>
              <div className="inbox-form-row">
                <input
                  type="text"
                  className="text-input"
                  placeholder={t.inboxNoteTitlePlaceholder}
                  value={noteTitle}
                  onChange={(e) => setNoteTitle(e.target.value)}
                />
                <input
                  type="text"
                  className="text-input"
                  placeholder={t.inboxTagsPlaceholder}
                  value={tagsText}
                  onChange={(e) => setTagsText(e.target.value)}
                />
              </div>
              <textarea
                className="text-input inbox-textarea"
                rows={3}
                placeholder={t.inboxNoteContentPlaceholder}
                value={noteContent}
                onChange={(e) => setNoteContent(e.target.value)}
              />
              <div className="inbox-form-actions">
                <button type="submit" className="btn btn-primary btn-sm" disabled={submitting}>
                  {submitting ? t.inboxSaving : t.inboxAddNote}
                </button>
              </div>
            </form>
          )}

          {captureMode === 'clip' && (
            <form className="inbox-form" onSubmit={handleClipURL}>
              <div className="inbox-form-row">
                <input
                  type="url"
                  className="text-input mono"
                  placeholder={t.inboxUrlPlaceholder}
                  value={clipUrl}
                  onChange={(e) => setClipUrl(e.target.value)}
                />
                <input
                  type="text"
                  className="text-input"
                  placeholder={t.inboxTagsPlaceholder}
                  value={tagsText}
                  onChange={(e) => setTagsText(e.target.value)}
                />
              </div>
              <input
                type="text"
                className="text-input"
                placeholder={t.inboxClipNotesPlaceholder}
                value={clipNotes}
                onChange={(e) => setClipNotes(e.target.value)}
              />
              <div className="inbox-form-actions">
                <button type="submit" className="btn btn-primary btn-sm" disabled={submitting}>
                  {submitting ? t.inboxSaving : t.inboxClipUrl}
                </button>
              </div>
            </form>
          )}

          {captureMode === 'file' && (
            <div className="inbox-form">
              <div className="inbox-form-row">
                <input
                  type="text"
                  className="text-input"
                  placeholder={t.inboxClipNotesPlaceholder}
                  value={fileNotes}
                  onChange={(e) => setFileNotes(e.target.value)}
                />
                <input
                  type="text"
                  className="text-input"
                  placeholder={t.inboxTagsPlaceholder}
                  value={tagsText}
                  onChange={(e) => setTagsText(e.target.value)}
                />
              </div>
              <div
                className={`inbox-dropzone${dragActive ? ' drag-active' : ''}`}
                role="button"
                tabIndex={0}
                onClick={() => fileInputRef.current?.click()}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    fileInputRef.current?.click();
                  }
                }}
                onDragOver={(e) => {
                  e.preventDefault();
                  setDragActive(true);
                }}
                onDragLeave={(e) => {
                  if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                    setDragActive(false);
                  }
                }}
                onDrop={handleDrop}
              >
                <FileUp size={18} />
                <span>{submitting ? t.inboxUploading : t.inboxDropHint}</span>
                <input
                  ref={fileInputRef}
                  type="file"
                  accept={ACCEPTED_FILES}
                  multiple
                  className="is-hidden"
                  onChange={(e) => void uploadFiles(e.target.files)}
                />
              </div>
            </div>
          )}
        </div>
      )}

      {error && (
        <div className="notice-banner notice-error" role="alert">
          <span>{error}</span>
          <div className="notice-actions">
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() => setError('')}
            >
              {t.dismiss}
            </button>
          </div>
        </div>
      )}

      <div className="inbox-list-wrap">
        {items.length === 0 ? (
          <div className="empty-state-inline muted-text">{t.inboxEmpty}</div>
        ) : (
          <div className="inbox-grid">
            {items.map((item) => {
              const showImage = isImageAsset(item.asset_path);
              const safeUrl = isSafeHttpUrl(item.source_url) ? item.source_url : undefined;
              return (
                <article key={item.path} className="inbox-card">
                  <div className="inbox-card-header">
                    <div className="inbox-card-heading">
                      <button
                        type="button"
                        className="inbox-card-title"
                        onClick={() => onOpenNote(item.path)}
                      >
                        {item.title || item.path}
                      </button>
                      <span className="inbox-card-path mono">{item.path}</span>
                    </div>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => onOpenNote(item.path)}
                    >
                      <span>{t.openInEditor}</span>
                      <ArrowUpRight size={13} />
                    </button>
                  </div>

                  <div className="inbox-badges">
                    <span className="inbox-badge inbox-badge-untrusted">
                      <ShieldAlert size={11} />
                      <span>{t.inboxUntrustedBadge}</span>
                    </span>
                    <span
                      className={`inbox-badge${
                        item.compiled ? ' inbox-badge-compiled' : ' inbox-badge-untriaged'
                      }`}
                    >
                      {item.compiled ? t.inboxCompiledBadge : t.inboxUntriagedBadge}
                    </span>
                    {safeUrl && (
                      <a
                        href={safeUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inbox-source-link"
                      >
                        <span>{t.inboxSourceLink}</span>
                        <ExternalLink size={11} />
                      </a>
                    )}
                  </div>

                  {showImage && item.asset_path && (
                    <div className="inbox-asset-preview">
                      <img
                        src={api.rawAssetUrl(item.asset_path)}
                        alt={item.title || item.asset_path}
                        loading="lazy"
                      />
                    </div>
                  )}

                  {item.excerpt && <p className="inbox-excerpt">{item.excerpt}</p>}

                  {item.compiled && (item.compiled_by?.length ?? 0) > 0 && (
                    <div className="inbox-provenance">
                      <span className="muted-text small-text">{t.inboxCompiledBy}:</span>
                      {(item.compiled_by ?? []).map((compilerPath) => (
                        <button
                          key={compilerPath}
                          type="button"
                          className="provenance-chip mono"
                          onClick={() => onOpenNote(compilerPath)}
                        >
                          <span>{compilerPath}</span>
                          <ArrowUpRight size={11} />
                        </button>
                      ))}
                    </div>
                  )}

                  {(item.tags?.length ?? 0) > 0 && (
                    <div className="task-tags">
                      {(item.tags ?? []).map((tag) => (
                        <span key={tag} className="badge-subtle">
                          #{tag}
                        </span>
                      ))}
                    </div>
                  )}
                </article>
              );
            })}
          </div>
        )}
      </div>
    </section>
  );
}
