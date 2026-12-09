import { useMemo, useState, type FormEvent } from 'react';
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  FilePlus,
  FileText,
  Folder,
  FolderOpen,
  Inbox,
  ListTodo,
  LogOut,
  Moon,
  Network,
  RefreshCw,
  Search,
  Sun,
  X,
} from 'lucide-react';
import { api, ApiError, type ServerMode, type TreeNode } from '../api/client';
import { formatString, useI18n } from '../i18n/strings';

export type ActiveView = 'editor' | 'tasks' | 'inbox' | 'graph' | 'triage';
export type Theme = 'light' | 'dark';

interface SidebarProps {
  tree: TreeNode | null;
  totalFiles: number;
  selectedPath: string | null;
  activeView: ActiveView;
  readOnly: boolean;
  serverMode: ServerMode;
  theme: Theme;
  mobileOpen: boolean;
  syncing: boolean;
  onSelectNote: (path: string) => void;
  onChangeView: (view: ActiveView) => void;
  onOpenSearch: () => void;
  onToggleTheme: () => void;
  onSyncVault: () => void;
  onNoteCreated: (path: string) => void;
  onLogout: () => void;
  onCloseMobile: () => void;
}

function filterTreeNode(node: TreeNode, query: string): TreeNode | null {
  if (!query) return node;
  if (node.type === 'file') {
    const hay = `${node.name} ${node.path} ${node.title ?? ''}`.toLowerCase();
    return hay.includes(query) ? node : null;
  }
  const filteredChildren = (node.children ?? [])
    .map((child) => filterTreeNode(child, query))
    .filter((child): child is TreeNode => child !== null);
  if (filteredChildren.length === 0 && node.path !== '') {
    return null;
  }
  const fileCount = filteredChildren.reduce(
    (sum, child) => sum + (child.type === 'file' ? 1 : (child.file_count ?? 0)),
    0,
  );
  return {
    ...node,
    file_count: fileCount,
    children: filteredChildren,
  };
}

export function Sidebar({
  tree,
  totalFiles,
  selectedPath,
  activeView,
  readOnly,
  serverMode,
  theme,
  mobileOpen,
  syncing,
  onSelectNote,
  onChangeView,
  onOpenSearch,
  onToggleTheme,
  onSyncVault,
  onNoteCreated,
  onLogout,
  onCloseMobile,
}: SidebarProps) {
  const { t, locale, toggleLocale } = useI18n();
  const [filterText, setFilterText] = useState('');
  const [collapsedDirs, setCollapsedDirs] = useState<Record<string, boolean>>({});
  const [createOpen, setCreateOpen] = useState(false);

  const normalizedQuery = filterText.trim().toLowerCase();
  const visibleTree = useMemo(() => {
    if (!tree) return null;
    return filterTreeNode(tree, normalizedQuery);
  }, [tree, normalizedQuery]);

  function toggleDir(dirPath: string) {
    setCollapsedDirs((prev) => ({
      ...prev,
      [dirPath]: !prev[dirPath],
    }));
  }

  function renderNode(node: TreeNode, depth: number) {
    if (node.type === 'dir') {
      const isCollapsed = normalizedQuery ? false : Boolean(collapsedDirs[node.path]);
      return (
        <div key={node.path || '__root__'} className="tree-branch">
          {node.path !== '' && (
            <button
              type="button"
              className="tree-dir-row"
              style={{ paddingLeft: `${depth * 14 + 10}px` }}
              onClick={() => toggleDir(node.path)}
              aria-expanded={!isCollapsed}
            >
              <span className="tree-chevron">
                {isCollapsed ? <ChevronRight size={14} /> : <ChevronDown size={14} />}
              </span>
              {isCollapsed ? <Folder size={14} /> : <FolderOpen size={14} />}
              <span className="tree-name">{node.name}</span>
              {node.file_count !== undefined && (
                <span className="tree-count">{node.file_count}</span>
              )}
            </button>
          )}
          {!isCollapsed &&
            (node.children ?? []).map((child) =>
              renderNode(child, node.path === '' ? depth : depth + 1),
            )}
        </div>
      );
    }

    const active = selectedPath === node.path && activeView === 'editor';
    return (
      <button
        key={node.path}
        type="button"
        className={`tree-file-row${active ? ' active' : ''}`}
        style={{ paddingLeft: `${depth * 14 + 10}px` }}
        onClick={() => {
          onSelectNote(node.path);
          onCloseMobile();
        }}
        title={node.path}
      >
        <FileText size={14} className="tree-file-icon" />
        <span className="tree-name">{node.title || node.name}</span>
        {node.kind && <span className="tree-kind-tag">{node.kind}</span>}
      </button>
    );
  }

  return (
    <>
      {mobileOpen && <div className="drawer-scrim" onClick={onCloseMobile} aria-hidden="true" />}
      <aside className={`sidebar${mobileOpen ? ' open' : ''}`} aria-label="Vault navigation">
        <div className="sidebar-brand">
          <div className="brand-title-row">
            <span className="brand-wordmark">{t.appName}</span>
            <span className="badge-subtle">
              {readOnly
                ? t.readOnlyBadge
                : serverMode === 'local'
                  ? t.localModeBadge
                  : t.serverModeBadge}
            </span>
          </div>
          <button
            type="button"
            className="icon-btn mobile-only"
            onClick={onCloseMobile}
            aria-label="Close sidebar"
          >
            <X size={16} />
          </button>
        </div>

        <nav className="view-switcher" aria-label="Views">
          <button
            type="button"
            className={`view-tab${activeView === 'editor' ? ' active' : ''}`}
            onClick={() => {
              onChangeView('editor');
              onCloseMobile();
            }}
          >
            <FileText size={14} />
            <span>{t.viewEditor}</span>
          </button>
          <button
            type="button"
            className={`view-tab${activeView === 'tasks' ? ' active' : ''}`}
            onClick={() => {
              onChangeView('tasks');
              onCloseMobile();
            }}
          >
            <ListTodo size={14} />
            <span>{t.viewTasks}</span>
          </button>
          <button
            type="button"
            className={`view-tab${activeView === 'inbox' ? ' active' : ''}`}
            onClick={() => {
              onChangeView('inbox');
              onCloseMobile();
            }}
          >
            <Inbox size={14} />
            <span>{t.viewInbox}</span>
          </button>
          <button
            type="button"
            className={`view-tab${activeView === 'graph' ? ' active' : ''}`}
            onClick={() => {
              onChangeView('graph');
              onCloseMobile();
            }}
          >
            <Network size={14} />
            <span>{t.viewGraph}</span>
          </button>
          <button
            type="button"
            className={`view-tab${activeView === 'triage' ? ' active' : ''}`}
            onClick={() => {
              onChangeView('triage');
              onCloseMobile();
            }}
          >
            <AlertTriangle size={14} />
            <span>{t.viewTriage}</span>
          </button>
        </nav>

        <div className="sidebar-actions">
          <button type="button" className="btn btn-secondary btn-full" onClick={onOpenSearch}>
            <Search size={14} />
            <span>{t.searchShortcut}</span>
            <kbd className="kbd-hint">⌘K</kbd>
          </button>
          {!readOnly && (
            <button
              type="button"
              className="btn btn-primary btn-full"
              onClick={() => setCreateOpen(true)}
            >
              <FilePlus size={14} />
              <span>{t.newNote}</span>
            </button>
          )}
        </div>

        <div className="tree-filter-wrap">
          <input
            type="search"
            className="tree-filter-input"
            placeholder={t.folderFilterPlaceholder}
            value={filterText}
            onChange={(e) => setFilterText(e.target.value)}
            aria-label={t.folderFilterPlaceholder}
          />
          <span className="tree-total-count">
            {formatString(t.notesCount, { n: totalFiles })}
          </span>
        </div>

        <div className="tree-scroll">
          {visibleTree && (visibleTree.children?.length ?? 0) > 0 ? (
            renderNode(visibleTree, 0)
          ) : (
            <div className="empty-hint">{t.emptyTree}</div>
          )}
        </div>

        <div className="sidebar-footer">
          {!readOnly && (
            <button
              type="button"
              className="icon-btn-labeled"
              onClick={onSyncVault}
              disabled={syncing}
              title={t.syncNow}
            >
              <RefreshCw size={14} className={syncing ? 'spin' : ''} />
              <span>{syncing ? t.syncing : t.syncNow}</span>
            </button>
          )}
          <div className="sidebar-footer-row">
            <button
              type="button"
              className="icon-btn-labeled"
              onClick={toggleLocale}
              title={t.languageLabel}
            >
              <span>{locale.toUpperCase()}</span>
            </button>
            <button
              type="button"
              className="icon-btn-labeled"
              onClick={onToggleTheme}
              title={theme === 'light' ? t.themeDark : t.themeLight}
            >
              {theme === 'light' ? <Moon size={14} /> : <Sun size={14} />}
              <span>{theme === 'light' ? t.themeDark : t.themeLight}</span>
            </button>
            {serverMode === 'server' && (
              <button
                type="button"
                className="icon-btn-labeled"
                onClick={onLogout}
                title={t.logout}
              >
                <LogOut size={14} />
                <span>{t.logout}</span>
              </button>
            )}
          </div>
        </div>
      </aside>

      {createOpen && (
        <CreateNoteModal
          onClose={() => setCreateOpen(false)}
          onCreated={(path) => {
            setCreateOpen(false);
            onNoteCreated(path);
            onCloseMobile();
          }}
        />
      )}
    </>
  );
}

interface CreateNoteModalProps {
  onClose: () => void;
  onCreated: (path: string) => void;
}

function CreateNoteModal({ onClose, onCreated }: CreateNoteModalProps) {
  const { t } = useI18n();
  const [template, setTemplate] = useState<'note' | 'wiki' | 'incident' | 'decision' | 'runbook'>('wiki');
  const [path, setPath] = useState('wiki/');
  const [title, setTitle] = useState('');
  const [kind, setKind] = useState('');
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);

  function handleTemplateChange(next: 'note' | 'wiki' | 'incident' | 'decision' | 'runbook') {
    setTemplate(next);
    if (path === '' || path.endsWith('/')) {
      const prefixMap: Record<typeof next, string> = {
        note: 'notes/',
        wiki: 'wiki/',
        incident: 'incidents/',
        decision: 'decisions/',
        runbook: 'runbooks/',
      };
      setPath(prefixMap[next]);
    }
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    const cleaned = path.trim();
    if (!cleaned || cleaned.endsWith('/')) {
      setError(t.pathRequired);
      return;
    }
    const finalPath = cleaned.endsWith('.md') ? cleaned : `${cleaned}.md`;
    setError('');
    setSubmitting(true);
    try {
      const note = await api.createNote({
        path: finalPath,
        template,
        title: title.trim() || undefined,
        kind: kind.trim() || undefined,
      });
      onCreated(note.path);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : String(err));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="create-note-title">
      <form className="modal-card" onSubmit={handleSubmit}>
        <div className="modal-header">
          <h2 id="create-note-title">{t.createNoteTitle}</h2>
          <button type="button" className="icon-btn" onClick={onClose} aria-label={t.cancelButton}>
            <X size={16} />
          </button>
        </div>

        <label className="field-label">
          <span>{t.templateLabel}</span>
          <select
            className="text-input"
            value={template}
            onChange={(e) => handleTemplateChange(e.target.value as typeof template)}
          >
            <option value="wiki">{t.templateWiki}</option>
            <option value="note">{t.templateNote}</option>
            <option value="incident">{t.templateIncident}</option>
            <option value="decision">{t.templateDecision}</option>
            <option value="runbook">{t.templateRunbook}</option>
          </select>
        </label>

        <label className="field-label">
          <span>{t.notePathLabel}</span>
          <input
            type="text"
            className="text-input mono"
            placeholder={t.notePathPlaceholder}
            value={path}
            onChange={(e) => setPath(e.target.value)}
            autoFocus
          />
        </label>

        <label className="field-label">
          <span>{t.noteTitleLabel}</span>
          <input
            type="text"
            className="text-input"
            placeholder={t.noteTitlePlaceholder}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
        </label>

        {template === 'wiki' && (
          <label className="field-label">
            <span>{t.kindLabel}</span>
            <select
              className="text-input"
              value={kind}
              onChange={(e) => setKind(e.target.value)}
            >
              <option value="">entity</option>
              <option value="dc">dc</option>
              <option value="network">network</option>
              <option value="firewall">firewall</option>
              <option value="cluster">cluster</option>
              <option value="host">host</option>
              <option value="service">service</option>
              <option value="customer">customer</option>
              <option value="personal">personal</option>
            </select>
          </label>
        )}

        {error && <div className="error-banner">{error}</div>}

        <div className="modal-actions">
          <button type="button" className="btn btn-secondary" onClick={onClose}>
            {t.cancelButton}
          </button>
          <button type="submit" className="btn btn-primary" disabled={submitting}>
            {t.createButton}
          </button>
        </div>
      </form>
    </div>
  );
}
