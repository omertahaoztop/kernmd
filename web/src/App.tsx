import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  api,
  ApiError,
  LoginModal,
  type AuthSession,
  type NoteResponse,
  type TreeNode,
  type TriageReport,
} from './api/client';
import { CommandPalette } from './components/CommandPalette';
import { GraphView } from './components/GraphView';
import { InboxView } from './components/InboxView';
import { Inspector } from './components/Inspector';
import { NoteEditor, type WikiTargetItem } from './components/NoteEditor';
import { Sidebar, type ActiveView, type Theme } from './components/Sidebar';
import { TasksView } from './components/TasksView';
import { TriageView } from './components/TriageView';
import { formatString, I18nProvider, useI18n } from './i18n/strings';

const THEME_STORAGE_KEY = 'kernmd.theme';

function detectInitialTheme(): Theme {
  try {
    const saved = localStorage.getItem(THEME_STORAGE_KEY);
    if (saved === 'light' || saved === 'dark') return saved;
    if (window.matchMedia?.('(prefers-color-scheme: dark)').matches) {
      return 'dark';
    }
  } catch {
    // Ignore storage errors.
  }
  return 'light';
}

function flattenTreeFiles(node: TreeNode | null): WikiTargetItem[] {
  if (!node) return [];
  const out: WikiTargetItem[] = [];
  const walk = (cur: TreeNode) => {
    if (cur.type === 'file') {
      out.push({ path: cur.path, title: cur.title });
      return;
    }
    for (const child of cur.children ?? []) {
      walk(child);
    }
  };
  walk(node);
  return out;
}

function parseInitialRoute(): {
  view: ActiveView;
  notePath: string | null;
  clipUrl: string | null;
  clipTitle: string | null;
} {
  if (typeof window === 'undefined') {
    return { view: 'editor', notePath: null, clipUrl: null, clipTitle: null };
  }
  const p = window.location.pathname;
  const qs = new URLSearchParams(window.location.search);
  const clipUrl = qs.get('clip');
  const clipTitle = qs.get('title');

  if (p === '/tasks') {
    return { view: 'tasks', notePath: null, clipUrl: null, clipTitle: null };
  }
  if (p === '/inbox' || (p === '/' && clipUrl)) {
    return {
      view: 'inbox',
      notePath: null,
      clipUrl: clipUrl || null,
      clipTitle: clipTitle || null,
    };
  }
  if (p === '/graph') return { view: 'graph', notePath: null, clipUrl: null, clipTitle: null };
  if (p === '/triage') return { view: 'triage', notePath: null, clipUrl: null, clipTitle: null };
  if (p.startsWith('/notes/')) {
    const raw = p.slice('/notes/'.length);
    const decoded = raw
      .split('/')
      .map((s) => {
        try {
          return decodeURIComponent(s);
        } catch {
          return s;
        }
      })
      .join('/');
    return { view: 'editor', notePath: decoded || null, clipUrl: null, clipTitle: null };
  }
  return { view: 'editor', notePath: null, clipUrl: null, clipTitle: null };
}

function KernmdApp() {
  const { t } = useI18n();
  const initialRoute = useMemo(parseInitialRoute, []);
  const [session, setSession] = useState<AuthSession | null>(null);
  const [authChecked, setAuthChecked] = useState(false);
  const [needsLogin, setNeedsLogin] = useState(false);

  const [theme, setTheme] = useState<Theme>(detectInitialTheme);
  const [activeView, setActiveView] = useState<ActiveView>(initialRoute.view);
  const [pendingClip, setPendingClip] = useState<{ url: string; title?: string } | null>(
    initialRoute.clipUrl
      ? { url: initialRoute.clipUrl, title: initialRoute.clipTitle ?? undefined }
      : null,
  );
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const [inspectorOpen, setInspectorOpen] = useState(
    typeof window !== 'undefined' ? window.innerWidth >= 1100 : true,
  );
  const [paletteOpen, setPaletteOpen] = useState(false);

  const [tree, setTree] = useState<TreeNode | null>(null);
  const [totalFiles, setTotalFiles] = useState(0);
  const [selectedNote, setSelectedNote] = useState<NoteResponse | null>(null);
  const [noteLoading, setNoteLoading] = useState(false);
  const [noteOpenError, setNoteOpenError] = useState('');
  const [reloadNonce, setReloadNonce] = useState(0);
  const [editorDirty, setEditorDirty] = useState(false);
  const [targetLine, setTargetLine] = useState<{ line: number; seq: number } | null>(null);
  const [externalNotice, setExternalNotice] = useState<'updated' | 'deleted' | null>(null);

  const [triage, setTriage] = useState<TriageReport | null>(null);
  const [triageLoading, setTriageLoading] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [vaultRev, setVaultRev] = useState(0);

  const selectedPathRef = useRef<string | null>(null);
  selectedPathRef.current = selectedNote?.path ?? null;
  const editorDirtyRef = useRef(false);
  editorDirtyRef.current = editorDirty;
  const needsLoginRef = useRef(false);
  needsLoginRef.current = needsLogin;
  const lastSelfSaveRef = useRef<{ path: string; at: number } | null>(null);
  const lineSeqRef = useRef(0);
  const openReqSeqRef = useRef(0);
  const wikilinkReqSeqRef = useRef(0);
  const treeLoadedRef = useRef(false);

  const readOnly = session?.scope !== 'readwrite';

  const clearAuthState = useCallback(() => {
    openReqSeqRef.current += 1;
    wikilinkReqSeqRef.current += 1;
    treeLoadedRef.current = false;
    setSession(null);
    setSelectedNote(null);
    setTree(null);
    setTotalFiles(0);
    setTriage(null);
    setPaletteOpen(false);
    setExternalNotice(null);
    setNoteOpenError('');
    setEditorDirty(false);
    setTargetLine(null);
    setNeedsLogin(true);
  }, []);

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    try {
      localStorage.setItem(THEME_STORAGE_KEY, theme);
    } catch {
      // Ignore storage errors.
    }
  }, [theme]);

  useEffect(() => {
    if (!editorDirty) return;
    const handleBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', handleBeforeUnload);
    return () => window.removeEventListener('beforeunload', handleBeforeUnload);
  }, [editorDirty]);

  useEffect(() => {
    api.setUnauthorizedHandler(clearAuthState);
    return () => api.setUnauthorizedHandler(null);
  }, [clearAuthState]);

  const refreshTree = useCallback(async (isReadOnly: boolean) => {
    try {
      const res = await api.getTree(isReadOnly ? undefined : 'private');
      setTree(res.root);
      setTotalFiles(res.total_files);
      if (treeLoadedRef.current) {
        setVaultRev((n) => n + 1);
      } else {
        treeLoadedRef.current = true;
      }
    } catch {
      // Ignore transient errors.
    }
  }, []);

  const refreshTriage = useCallback(async () => {
    setTriageLoading(true);
    try {
      const report = await api.getTriage();
      setTriage(report);
    } catch {
      // Ignore transient errors.
    } finally {
      setTriageLoading(false);
    }
  }, []);

  const openNote = useCallback(
    async (path: string, line?: number, opts?: { forceReload?: boolean }) => {
      const sameNote = selectedPathRef.current === path;
      if (!opts?.forceReload && sameNote) {
        setActiveView('editor');
        if (line && line > 0) {
          lineSeqRef.current += 1;
          setTargetLine({ line, seq: lineSeqRef.current });
        }
        const encoded = path.split('/').map(encodeURIComponent).join('/');
        window.history.replaceState(null, '', `/notes/${encoded}`);
        return;
      }

      if (!opts?.forceReload && editorDirtyRef.current && !sameNote) {
        if (!window.confirm(t.discardUnsavedPrompt)) {
          return;
        }
      }

      const reqId = ++openReqSeqRef.current;
      setActiveView('editor');
      setNoteLoading(true);
      setNoteOpenError('');
      setExternalNotice(null);
      try {
        const audience = readOnly ? undefined : 'private';
        const loaded = await api.getNote(path, audience);
        if (reqId !== openReqSeqRef.current) return;
        setSelectedNote(loaded);
        if (opts?.forceReload) {
          setReloadNonce((n) => n + 1);
        }
        if (line && line > 0) {
          lineSeqRef.current += 1;
          setTargetLine({ line, seq: lineSeqRef.current });
        } else {
          setTargetLine(null);
        }
        const encoded = loaded.path.split('/').map(encodeURIComponent).join('/');
        window.history.replaceState(null, '', `/notes/${encoded}`);
      } catch (err) {
        if (reqId !== openReqSeqRef.current) return;
        const msg = err instanceof ApiError ? err.message : String(err);
        setNoteOpenError(formatString(t.openNoteFailed, { err: msg }));
      } finally {
        if (reqId === openReqSeqRef.current) {
          setNoteLoading(false);
        }
      }
    },
    [readOnly, t.discardUnsavedPrompt, t.openNoteFailed],
  );

  // Initial session check.
  useEffect(() => {
    let cancelled = false;
    void api
      .getSession()
      .then((s) => {
        if (cancelled) return;
        setSession(s);
        setNeedsLogin(false);
        setAuthChecked(true);
      })
      .catch(() => {
        if (cancelled) return;
        setNeedsLogin(true);
        setAuthChecked(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // Load initial vault data once authenticated.
  useEffect(() => {
    if (!session?.authenticated) return;
    const isRO = session.scope !== 'readwrite';
    void refreshTree(isRO);
    void refreshTriage();
    if (initialRoute.notePath && !selectedPathRef.current) {
      void openNote(initialRoute.notePath);
    }
  }, [session, refreshTree, refreshTriage, initialRoute.notePath, openNote]);

  // Subscribe to SSE vault events.
  useEffect(() => {
    if (!session?.authenticated) return;
    const isRO = session.scope !== 'readwrite';
    let treeTimer: number | null = null;
    const unsubscribe = api.subscribeEvents((ev) => {
      if (treeTimer !== null) {
        window.clearTimeout(treeTimer);
      }
      treeTimer = window.setTimeout(() => {
        treeTimer = null;
        void refreshTree(isRO);
      }, 250);
      if (ev.path && ev.path === selectedPathRef.current) {
        if (ev.type === 'deleted') {
          setExternalNotice('deleted');
        } else if (ev.type === 'updated') {
          const self = lastSelfSaveRef.current;
          if (!self || self.path !== ev.path || Date.now() - self.at > 2000) {
            setExternalNotice('updated');
          }
        }
      }
    });
    return () => {
      if (treeTimer !== null) {
        window.clearTimeout(treeTimer);
      }
      unsubscribe();
    };
  }, [session, refreshTree]);

  // Global Cmd/Ctrl+K for Command Palette.
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (needsLoginRef.current) return;
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setPaletteOpen((prev) => !prev);
      }
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const treeFiles = useMemo(() => flattenTreeFiles(tree), [tree]);

  const handleOpenWikilink = useCallback(
    (rawTarget: string) => {
      const cleaned = rawTarget.replace(/#.*$/, '').trim();
      if (!cleaned) return;
      const lower = cleaned.toLowerCase();
      const withMd = lower.endsWith('.md') ? lower : `${lower}.md`;

      const exact = treeFiles.find(
        (f) => f.path.toLowerCase() === lower || f.path.toLowerCase() === withMd,
      );
      if (exact) {
        void openNote(exact.path);
        return;
      }

      if (!cleaned.includes('/')) {
        const byStem = treeFiles.find((f) => {
          const stem = f.path.replace(/\.md$/i, '').split('/').pop()?.toLowerCase();
          return stem === lower;
        });
        if (byStem) {
          void openNote(byStem.path);
          return;
        }
      }

      const reqSeq = ++wikilinkReqSeqRef.current;
      const openSeq = openReqSeqRef.current;
      void (async () => {
        try {
          const graph = await api.getGraph({
            include_orphans: true,
            audience: readOnly ? undefined : 'private',
          });
          if (reqSeq !== wikilinkReqSeqRef.current || openSeq !== openReqSeqRef.current) {
            return;
          }
          const nodes = graph.nodes ?? [];
          const byId =
            nodes.find((n) => n.id === cleaned) ??
            nodes.find((n) => n.id?.toLowerCase() === lower);
          if (byId) {
            void openNote(byId.path);
            return;
          }
          const byPath = nodes.find(
            (n) => n.path.toLowerCase() === lower || n.path.toLowerCase() === withMd,
          );
          if (byPath) {
            void openNote(byPath.path);
            return;
          }
          if (!cleaned.includes('/')) {
            const byNodeStem = nodes.find((n) => {
              const stem = n.path.replace(/\.md$/i, '').split('/').pop()?.toLowerCase();
              return stem === lower;
            });
            if (byNodeStem) {
              void openNote(byNodeStem.path);
              return;
            }
          }
        } catch {
          // Fall back to direct path open if graph lookup fails.
        }
        if (reqSeq !== wikilinkReqSeqRef.current || openSeq !== openReqSeqRef.current) {
          return;
        }
        void openNote(cleaned.endsWith('.md') ? cleaned : `${cleaned}.md`);
      })();
    },
    [treeFiles, readOnly, openNote],
  );

  const handleSaveSuccess = useCallback(
    (updated: NoteResponse) => {
      lastSelfSaveRef.current = { path: updated.path, at: Date.now() };
      setSelectedNote(updated);
      setExternalNotice(null);
      void refreshTree(readOnly);
      void refreshTriage();
    },
    [readOnly, refreshTree, refreshTriage],
  );

  const handleSyncVault = useCallback(async () => {
    if (readOnly) return;
    setSyncing(true);
    try {
      await api.syncVault();
      await Promise.all([refreshTree(readOnly), refreshTriage()]);
    } finally {
      setSyncing(false);
    }
  }, [readOnly, refreshTree, refreshTriage]);

  const handleChangeView = useCallback((view: ActiveView) => {
    setActiveView(view);
    if (view === 'tasks') window.history.replaceState(null, '', '/tasks');
    else if (view === 'inbox') window.history.replaceState(null, '', '/inbox');
    else if (view === 'graph') window.history.replaceState(null, '', '/graph');
    else if (view === 'triage') window.history.replaceState(null, '', '/triage');
    else if (selectedPathRef.current) {
      const encoded = selectedPathRef.current.split('/').map(encodeURIComponent).join('/');
      window.history.replaceState(null, '', `/notes/${encoded}`);
    } else {
      window.history.replaceState(null, '', '/');
    }
  }, []);

  const handleConsumeInitialClip = useCallback(() => {
    setPendingClip(null);
    window.history.replaceState(null, '', '/inbox');
  }, []);

  const handleLogout = useCallback(async () => {
    try {
      await api.logout();
    } catch {
      // Clear local session state even if server logout fails.
    } finally {
      clearAuthState();
    }
  }, [clearAuthState]);

  if (!authChecked) {
    return <div className="boot-screen">kernmd</div>;
  }

  if (needsLogin) {
    return (
      <div className="auth-gate">
        <LoginModal
          onSuccess={(nextSession) => {
            setSession(nextSession);
            setNeedsLogin(false);
          }}
        />
      </div>
    );
  }

  return (
    <div className="app-shell">
      <Sidebar
        tree={tree}
        totalFiles={totalFiles}
        selectedPath={selectedNote?.path ?? null}
        activeView={activeView}
        readOnly={readOnly}
        serverMode={session?.mode ?? 'server'}
        theme={theme}
        mobileOpen={sidebarOpen}
        syncing={syncing}
        onSelectNote={(path) => void openNote(path)}
        onChangeView={handleChangeView}
        onOpenSearch={() => setPaletteOpen(true)}
        onToggleTheme={() => setTheme((prev) => (prev === 'light' ? 'dark' : 'light'))}
        onSyncVault={() => void handleSyncVault()}
        onNoteCreated={(path) => {
          void refreshTree(readOnly);
          void openNote(path);
        }}
        onLogout={() => void handleLogout()}
        onCloseMobile={() => setSidebarOpen(false)}
      />

      <main className="main-stage">
        {noteOpenError && (
          <div className="notice-banner notice-error" role="alert">
            <span>{noteOpenError}</span>
            <div className="notice-actions">
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setNoteOpenError('')}
              >
                {t.dismiss}
              </button>
            </div>
          </div>
        )}

        <NoteEditor
          note={selectedNote}
          loading={noteLoading}
          hidden={activeView !== 'editor'}
          reloadNonce={reloadNonce}
          readOnly={readOnly}
          theme={theme}
          treeFiles={treeFiles}
          targetLine={targetLine}
          externalNotice={externalNotice}
          inspectorOpen={inspectorOpen}
          onDirtyChange={setEditorDirty}
          onSaveSuccess={handleSaveSuccess}
          onReloadRequest={() => {
            if (selectedNote) void openNote(selectedNote.path, undefined, { forceReload: true });
          }}
          onDeleted={() => {
            setSelectedNote(null);
            setExternalNotice(null);
            setEditorDirty(false);
            window.history.replaceState(null, '', '/');
            void refreshTree(readOnly);
            void refreshTriage();
          }}
          onOpenWikilink={handleOpenWikilink}
          onToggleSidebar={() => setSidebarOpen((v) => !v)}
          onToggleInspector={() => setInspectorOpen((v) => !v)}
        />

        {activeView === 'tasks' && (
          <TasksView
            readOnly={readOnly}
            refreshKey={vaultRev}
            onOpenNote={(path) => void openNote(path)}
            onToggleSidebar={() => setSidebarOpen((v) => !v)}
          />
        )}

        {activeView === 'inbox' && (
          <InboxView
            readOnly={readOnly}
            refreshKey={vaultRev}
            initialClip={pendingClip}
            onConsumeInitialClip={handleConsumeInitialClip}
            onOpenNote={(path) => void openNote(path)}
            onToggleSidebar={() => setSidebarOpen((v) => !v)}
          />
        )}

        {activeView === 'graph' && (
          <GraphView
            readOnly={readOnly}
            theme={theme}
            selectedPath={selectedNote?.path ?? null}
            refreshKey={vaultRev}
            onOpenNote={(path) => void openNote(path)}
            onToggleSidebar={() => setSidebarOpen((v) => !v)}
          />
        )}

        {activeView === 'triage' && (
          <TriageView
            report={triage}
            loading={triageLoading}
            onRefresh={() => void refreshTriage()}
            onOpenNote={(path, line) => void openNote(path, line)}
            onOpenInbox={() => handleChangeView('inbox')}
            onToggleSidebar={() => setSidebarOpen((v) => !v)}
          />
        )}
      </main>

      {activeView === 'editor' && (
        <Inspector
          note={selectedNote}
          open={inspectorOpen}
          readOnly={readOnly}
          triage={triage}
          onClose={() => setInspectorOpen(false)}
          onOpenNote={(path, line) => void openNote(path, line)}
        />
      )}

      <CommandPalette
        open={paletteOpen}
        readOnly={readOnly}
        onClose={() => setPaletteOpen(false)}
        onSelect={(path, line) => void openNote(path, line)}
      />
    </div>
  );
}

export function App() {
  return (
    <I18nProvider>
      <KernmdApp />
    </I18nProvider>
  );
}
