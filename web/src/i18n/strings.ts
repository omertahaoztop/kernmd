import { createContext, createElement, useCallback, useContext, useEffect, useState, type ReactNode } from 'react';

export type Locale = 'tr' | 'en';

export interface Dictionary {
  appName: string;
  loginTitle: string;
  loginSubtitle: string;
  tokenPlaceholder: string;
  signIn: string;
  signingIn: string;
  invalidToken: string;
  logout: string;
  readOnlyBadge: string;
  localModeBadge: string;
  serverModeBadge: string;

  viewEditor: string;
  viewTasks: string;
  viewInbox: string;
  viewGraph: string;
  viewTriage: string;
  newNote: string;
  searchShortcut: string;
  syncNow: string;
  syncing: string;
  notesCount: string;
  emptyTree: string;
  folderFilterPlaceholder: string;
  themeLight: string;
  themeDark: string;
  languageLabel: string;

  createNoteTitle: string;
  notePathLabel: string;
  notePathPlaceholder: string;
  noteTitleLabel: string;
  noteTitlePlaceholder: string;
  templateLabel: string;
  templateNote: string;
  templateWiki: string;
  templateIncident: string;
  templateDecision: string;
  templateRunbook: string;
  kindLabel: string;
  createButton: string;
  cancelButton: string;
  pathRequired: string;

  searchPlaceholder: string;
  modeHybrid: string;
  modeText: string;
  modeSemantic: string;
  modeTitle: string;
  noResults: string;
  searching: string;
  paletteHint: string;

  noNoteSelectedTitle: string;
  noNoteSelectedHint: string;
  modeEdit: string;
  modeSplit: string;
  modePreview: string;
  save: string;
  saving: string;
  saved: string;
  unsaved: string;
  discardUnsavedPrompt: string;
  openNoteFailed: string;
  searchFailed: string;
  dismiss: string;
  deleteNote: string;
  confirmDelete: string;
  conflictBanner: string;
  reloadDisk: string;
  overwriteDisk: string;
  externalChangeBanner: string;
  deletedExternallyBanner: string;
  toggleInspector: string;
  toggleSidebar: string;

  inspectorTitle: string;
  metadataSection: string;
  outgoingLinks: string;
  backlinks: string;
  gitHistory: string;
  noteWarnings: string;
  noMetadata: string;
  noLinks: string;
  notGitRepo: string;
  noCommits: string;
  fieldKind: string;
  fieldStatus: string;
  fieldVisibility: string;
  fieldTrust: string;
  fieldProject: string;
  fieldReviewAt: string;
  fieldTags: string;

  graphTitle: string;
  filterFolder: string;
  filterKind: string;
  filterTag: string;
  allOption: string;
  includeOrphans: string;
  resetZoom: string;
  graphStats: string;
  graphEmpty: string;
  graphHint: string;

  triageTitle: string;
  refresh: string;
  summaryNotes: string;
  summaryWiki: string;
  summaryLinks: string;
  summaryEmbeddings: string;
  summaryStubs: string;
  summaryOrphanRate: string;
  tabBrokenLinks: string;
  tabSecrets: string;
  tabReviewDue: string;
  tabStale: string;
  tabSupersedes: string;
  tabDuplicates: string;
  tabContradictions: string;
  tabOrphans: string;
  tabSchema: string;
  tabUntriagedRaw: string;
  tabLowConfidence: string;
  emptyTriageTab: string;
  lineLabel: string;
  openInEditor: string;
  triageOpenInbox: string;
  exportBundle: string;
  relatedNoteLabel: string;

  tasksTitle: string;
  tasksBoardView: string;
  tasksListView: string;
  tasksNewTask: string;
  tasksCreateTitle: string;
  tasksTitlePlaceholder: string;
  tasksProjectPlaceholder: string;
  tasksDueDateLabel: string;
  tasksTagsPlaceholder: string;
  tasksBodyPlaceholder: string;
  tasksFilterPlaceholder: string;
  tasksOverdueOnly: string;
  tasksColumnInbox: string;
  tasksColumnActive: string;
  tasksColumnWaiting: string;
  tasksColumnDone: string;
  tasksPriorityNone: string;
  tasksPriorityLow: string;
  tasksPriorityMedium: string;
  tasksPriorityHigh: string;
  tasksPriorityUrgent: string;
  tasksOverdueBadge: string;
  tasksEmptyColumn: string;
  tasksEmptyList: string;
  tasksStatusLabel: string;
  tasksPriorityLabel: string;
  tasksProjectLabel: string;
  tasksDueLabel: string;
  tasksActionLabel: string;
  tasksConflictError: string;
  tasksLoadFailed: string;
  tasksUpdateFailed: string;
  tasksTitleRequired: string;
  tasksCount: string;

  inboxTitle: string;
  inboxFilterUntriaged: string;
  inboxFilterAll: string;
  inboxModeNote: string;
  inboxModeUrl: string;
  inboxModeFile: string;
  inboxNoteTitlePlaceholder: string;
  inboxNoteContentPlaceholder: string;
  inboxUrlPlaceholder: string;
  inboxClipNotesPlaceholder: string;
  inboxTagsPlaceholder: string;
  inboxAddNote: string;
  inboxClipUrl: string;
  inboxSaving: string;
  inboxDropHint: string;
  inboxUploading: string;
  inboxUntrustedBadge: string;
  inboxCompiledBadge: string;
  inboxUntriagedBadge: string;
  inboxCompiledBy: string;
  inboxSourceLink: string;
  inboxEmpty: string;
  inboxLoadFailed: string;
  inboxCaptureFailed: string;
  inboxUrlRequired: string;
  inboxNoteRequired: string;
  inboxBookmarkletTitle: string;
  inboxBookmarkletHint: string;
  inboxBookmarkletLabel: string;
  inboxBookmarkletCopy: string;
  inboxBookmarkletCopied: string;
  inboxBookmarkletPrefill: string;
  inboxItemsCount: string;
}

const en: Dictionary = {
  appName: 'kernmd',
  loginTitle: 'Connect to vault',
  loginSubtitle: 'Enter your read or read-write access token to continue.',
  tokenPlaceholder: 'Access token',
  signIn: 'Sign in',
  signingIn: 'Signing in…',
  invalidToken: 'Invalid access token',
  logout: 'Sign out',
  readOnlyBadge: 'Read-only',
  localModeBadge: 'Local',
  serverModeBadge: 'Server',

  viewEditor: 'Notes',
  viewTasks: 'Tasks',
  viewInbox: 'Inbox',
  viewGraph: 'Graph',
  viewTriage: 'Triage',
  newNote: 'New note',
  searchShortcut: 'Search',
  syncNow: 'Sync vault',
  syncing: 'Syncing…',
  notesCount: '{n} notes',
  emptyTree: 'No notes indexed yet.',
  folderFilterPlaceholder: 'Filter files…',
  themeLight: 'Light',
  themeDark: 'Dark',
  languageLabel: 'TR / EN',

  createNoteTitle: 'Create new note',
  notePathLabel: 'Path',
  notePathPlaceholder: 'wiki/service-name.md',
  noteTitleLabel: 'Title',
  noteTitlePlaceholder: 'Service Name',
  templateLabel: 'Template',
  templateNote: 'Blank note',
  templateWiki: 'Wiki entity',
  templateIncident: 'Incident',
  templateDecision: 'Decision',
  templateRunbook: 'Runbook',
  kindLabel: 'Kind',
  createButton: 'Create',
  cancelButton: 'Cancel',
  pathRequired: 'Note path is required.',

  searchPlaceholder: 'Search notes by content, title, or path…',
  modeHybrid: 'Hybrid',
  modeText: 'Text',
  modeSemantic: 'Semantic',
  modeTitle: 'Title',
  noResults: 'No matching notes.',
  searching: 'Searching…',
  paletteHint: '↑↓ navigate · ↵ open · Esc close',

  noNoteSelectedTitle: 'Select a note to start',
  noNoteSelectedHint: 'Choose a file from the sidebar, press Ctrl/Cmd+K to search, or switch to Graph or Triage.',
  modeEdit: 'Edit',
  modeSplit: 'Split',
  modePreview: 'Preview',
  save: 'Save',
  saving: 'Saving…',
  saved: 'Saved',
  unsaved: 'Unsaved changes',
  discardUnsavedPrompt: 'You have unsaved changes. Discard them and switch notes?',
  openNoteFailed: 'Failed to open note: {err}',
  searchFailed: 'Search failed: {err}',
  dismiss: 'Dismiss',
  deleteNote: 'Delete',
  confirmDelete: 'Delete {path}? This removes the file from disk.',
  conflictBanner: 'This note changed on disk since you opened it.',
  reloadDisk: 'Reload from disk',
  overwriteDisk: 'Overwrite anyway',
  externalChangeBanner: 'Updated externally on disk.',
  deletedExternallyBanner: 'This note was deleted on disk.',
  toggleInspector: 'Inspector',
  toggleSidebar: 'Menu',

  inspectorTitle: 'Inspector',
  metadataSection: 'Metadata',
  outgoingLinks: 'Outgoing links',
  backlinks: 'Backlinks',
  gitHistory: 'Git history',
  noteWarnings: 'Health warnings',
  noMetadata: 'No frontmatter metadata',
  noLinks: 'None',
  notGitRepo: 'Vault is not a git repository.',
  noCommits: 'No commits recorded for this file.',
  fieldKind: 'Kind',
  fieldStatus: 'Status',
  fieldVisibility: 'Visibility',
  fieldTrust: 'Trust',
  fieldProject: 'Project',
  fieldReviewAt: 'Review at',
  fieldTags: 'Tags',

  graphTitle: 'Knowledge graph',
  filterFolder: 'Folder',
  filterKind: 'Kind',
  filterTag: 'Tag',
  allOption: 'All',
  includeOrphans: 'Show orphans',
  resetZoom: 'Reset view',
  graphStats: '{nodes} nodes · {edges} links',
  graphEmpty: 'No nodes match the current filters.',
  graphHint: 'Drag to pan · Scroll to zoom · Click a node to open',

  triageTitle: 'Vault triage',
  refresh: 'Refresh',
  summaryNotes: 'Notes',
  summaryWiki: 'Wiki',
  summaryLinks: 'Links',
  summaryEmbeddings: 'Embeddings',
  summaryStubs: 'Stubs',
  summaryOrphanRate: 'Orphan rate',
  tabBrokenLinks: 'Broken links',
  tabSecrets: 'Secret warnings',
  tabReviewDue: 'Review due',
  tabStale: 'Git-stale',
  tabSupersedes: 'Supersedes',
  tabDuplicates: 'Duplicates',
  tabContradictions: 'Contradictions',
  tabOrphans: 'Orphans',
  tabSchema: 'Schema',
  tabUntriagedRaw: 'Untriaged raw',
  tabLowConfidence: 'Low confidence',
  emptyTriageTab: 'No issues in this category.',
  lineLabel: 'Line {n}',
  openInEditor: 'Open',
  triageOpenInbox: 'Open inbox',
  exportBundle: 'Export AI bundle',
  relatedNoteLabel: 'Related: {path}',

  tasksTitle: 'Tasks',
  tasksBoardView: 'Board',
  tasksListView: 'List',
  tasksNewTask: 'New task',
  tasksCreateTitle: 'Create task',
  tasksTitlePlaceholder: 'Task title…',
  tasksProjectPlaceholder: 'Project (optional)',
  tasksDueDateLabel: 'Due date',
  tasksTagsPlaceholder: 'Tags (comma-separated)',
  tasksBodyPlaceholder: 'Notes or checklist…',
  tasksFilterPlaceholder: 'Filter tasks…',
  tasksOverdueOnly: 'Overdue only',
  tasksColumnInbox: 'Inbox',
  tasksColumnActive: 'Active',
  tasksColumnWaiting: 'Waiting',
  tasksColumnDone: 'Done',
  tasksPriorityNone: 'None',
  tasksPriorityLow: 'Low',
  tasksPriorityMedium: 'Medium',
  tasksPriorityHigh: 'High',
  tasksPriorityUrgent: 'Urgent',
  tasksOverdueBadge: 'Overdue',
  tasksEmptyColumn: 'No tasks',
  tasksEmptyList: 'No matching tasks.',
  tasksStatusLabel: 'Status',
  tasksPriorityLabel: 'Priority',
  tasksProjectLabel: 'Project',
  tasksDueLabel: 'Due',
  tasksActionLabel: 'Note',
  tasksConflictError: 'This task changed on disk. Refreshing list…',
  tasksLoadFailed: 'Failed to load tasks: {err}',
  tasksUpdateFailed: 'Failed to update task: {err}',
  tasksTitleRequired: 'Task title is required.',
  tasksCount: '{n} tasks',

  inboxTitle: 'Raw inbox',
  inboxFilterUntriaged: 'Untriaged',
  inboxFilterAll: 'All',
  inboxModeNote: 'Note',
  inboxModeUrl: 'Clip URL',
  inboxModeFile: 'Upload file',
  inboxNoteTitlePlaceholder: 'Optional title…',
  inboxNoteContentPlaceholder: 'Write raw note, paste snippet, or margin thought…',
  inboxUrlPlaceholder: 'https://example.com/article',
  inboxClipNotesPlaceholder: 'Context or margin notes (optional)…',
  inboxTagsPlaceholder: 'Tags (comma-separated)',
  inboxAddNote: 'Save to raw/',
  inboxClipUrl: 'Clip URL',
  inboxSaving: 'Saving…',
  inboxDropHint: 'Drop a file here or click to choose (.png, .jpg, .webp, .gif, .svg, .pdf, .txt, .md · max 10 MB)',
  inboxUploading: 'Uploading…',
  inboxUntrustedBadge: 'Untrusted raw',
  inboxCompiledBadge: 'Compiled',
  inboxUntriagedBadge: 'Untriaged',
  inboxCompiledBy: 'Compiled in',
  inboxSourceLink: 'Source',
  inboxEmpty: 'No inbox items.',
  inboxLoadFailed: 'Failed to load inbox: {err}',
  inboxCaptureFailed: 'Capture failed: {err}',
  inboxUrlRequired: 'Enter a valid http(s) URL.',
  inboxNoteRequired: 'Enter a title or content.',
  inboxBookmarkletTitle: 'Browser bookmarklet',
  inboxBookmarkletHint: 'Drag to your bookmarks bar or copy the script to clip the active tab into kernmd.',
  inboxBookmarkletLabel: 'Clip to kernmd',
  inboxBookmarkletCopy: 'Copy code',
  inboxBookmarkletCopied: 'Copied',
  inboxBookmarkletPrefill: 'Clipped from bookmarklet: {title}',
  inboxItemsCount: '{n} items',
};

const tr: Dictionary = {
  appName: 'kernmd',
  loginTitle: 'Kasaya bağlan',
  loginSubtitle: 'Devam etmek için okuma veya yazma erişim belirtecini gir.',
  tokenPlaceholder: 'Erişim belirteci',
  signIn: 'Giriş yap',
  signingIn: 'Giriş yapılıyor…',
  invalidToken: 'Geçersiz erişim belirteci',
  logout: 'Çıkış',
  readOnlyBadge: 'Salt okunur',
  localModeBadge: 'Yerel',
  serverModeBadge: 'Sunucu',

  viewEditor: 'Notlar',
  viewTasks: 'Görevler',
  viewInbox: 'Gelen',
  viewGraph: 'Graf',
  viewTriage: 'Bakım',
  newNote: 'Yeni not',
  searchShortcut: 'Ara',
  syncNow: 'Kasayı eşitle',
  syncing: 'Eşitleniyor…',
  notesCount: '{n} not',
  emptyTree: 'Henüz dizinlenmiş not yok.',
  folderFilterPlaceholder: 'Dosya süz…',
  themeLight: 'Açık',
  themeDark: 'Koyu',
  languageLabel: 'TR / EN',

  createNoteTitle: 'Yeni not oluştur',
  notePathLabel: 'Yol',
  notePathPlaceholder: 'wiki/servis-adi.md',
  noteTitleLabel: 'Başlık',
  noteTitlePlaceholder: 'Servis Adı',
  templateLabel: 'Şablon',
  templateNote: 'Boş not',
  templateWiki: 'Wiki varlığı',
  templateIncident: 'Olay',
  templateDecision: 'Karar',
  templateRunbook: 'Runbook',
  kindLabel: 'Tür',
  createButton: 'Oluştur',
  cancelButton: 'Vazgeç',
  pathRequired: 'Not yolu gerekli.',

  searchPlaceholder: 'İçerik, başlık veya yolda ara…',
  modeHybrid: 'Hibrit',
  modeText: 'Metin',
  modeSemantic: 'Anlamsal',
  modeTitle: 'Başlık',
  noResults: 'Eşleşen not bulunamadı.',
  searching: 'Aranıyor…',
  paletteHint: '↑↓ gezin · ↵ aç · Esc kapat',

  noNoteSelectedTitle: 'Başlamak için bir not seç',
  noNoteSelectedHint: 'Kenar çubuğundan dosya seç, arama için Ctrl/Cmd+K kullan ya da Graf veya Bakım görünümüne geç.',
  modeEdit: 'Düzenle',
  modeSplit: 'Bölünmüş',
  modePreview: 'Önizleme',
  save: 'Kaydet',
  saving: 'Kaydediliyor…',
  saved: 'Kaydedildi',
  unsaved: 'Kaydedilmemiş değişiklikler',
  discardUnsavedPrompt: 'Kaydedilmemiş değişiklikler kaybolacak. Yine de başka nota geçilsin mi?',
  openNoteFailed: 'Not açılamadı: {err}',
  searchFailed: 'Arama başarısız: {err}',
  dismiss: 'Kapat',
  deleteNote: 'Sil',
  confirmDelete: '{path} silinsin mi? Dosya diskten kaldırılır.',
  conflictBanner: 'Bu not sen açtıktan sonra diskte değişti.',
  reloadDisk: 'Diskten yeniden yükle',
  overwriteDisk: 'Üzerine yaz',
  externalChangeBanner: 'Diskte dışarıdan güncellendi.',
  deletedExternallyBanner: 'Bu not diskte silindi.',
  toggleInspector: 'Denetçi',
  toggleSidebar: 'Menü',

  inspectorTitle: 'Denetçi',
  metadataSection: 'Üstveri',
  outgoingLinks: 'Giden bağlantılar',
  backlinks: 'Gelen bağlantılar',
  gitHistory: 'Git geçmişi',
  noteWarnings: 'Sağlık uyarıları',
  noMetadata: 'Frontmatter üstverisi yok',
  noLinks: 'Yok',
  notGitRepo: 'Kasa bir git deposu değil.',
  noCommits: 'Bu dosya için henüz commit yok.',
  fieldKind: 'Tür',
  fieldStatus: 'Durum',
  fieldVisibility: 'Görünürlük',
  fieldTrust: 'Güven',
  fieldProject: 'Proje',
  fieldReviewAt: 'Gözden geçirme',
  fieldTags: 'Etiketler',

  graphTitle: 'Bilgi grafı',
  filterFolder: 'Klasör',
  filterKind: 'Tür',
  filterTag: 'Etiket',
  allOption: 'Tümü',
  includeOrphans: 'Yetimleri göster',
  resetZoom: 'Görünümü sıfırla',
  graphStats: '{nodes} düğüm · {edges} bağlantı',
  graphEmpty: 'Geçerli süzgeçlerle eşleşen düğüm yok.',
  graphHint: 'Kaydırmak için sürükle · Yakınlaştırmak için tekerlek · Açmak için düğüme tıkla',

  triageTitle: 'Kasa bakımı',
  refresh: 'Yenile',
  summaryNotes: 'Notlar',
  summaryWiki: 'Wiki',
  summaryLinks: 'Bağlantılar',
  summaryEmbeddings: 'Gömüler',
  summaryStubs: 'Taslaklar',
  summaryOrphanRate: 'Yetim oranı',
  tabBrokenLinks: 'Kırık bağlantılar',
  tabSecrets: 'Gizli bilgi',
  tabReviewDue: 'Gözden geçirme',
  tabStale: 'Bayat sayfalar',
  tabSupersedes: 'Yerine geçme',
  tabDuplicates: 'Mükerrer notlar',
  tabContradictions: 'Çelişkiler',
  tabOrphans: 'Yetim sayfalar',
  tabSchema: 'Şema',
  tabUntriagedRaw: 'İşlenmemiş ham',
  tabLowConfidence: 'Düşük güven',
  emptyTriageTab: 'Bu kategoride sorun yok.',
  lineLabel: 'Satır {n}',
  openInEditor: 'Aç',
  triageOpenInbox: 'Gelen kutusunu aç',
  exportBundle: 'AI özeti indir',
  relatedNoteLabel: 'İlgili: {path}',

  tasksTitle: 'Görevler',
  tasksBoardView: 'Pano',
  tasksListView: 'Liste',
  tasksNewTask: 'Yeni görev',
  tasksCreateTitle: 'Görev oluştur',
  tasksTitlePlaceholder: 'Görev başlığı…',
  tasksProjectPlaceholder: 'Proje (isteğe bağlı)',
  tasksDueDateLabel: 'Bitiş tarihi',
  tasksTagsPlaceholder: 'Etiketler (virgülle)',
  tasksBodyPlaceholder: 'Notlar veya kontrol listesi…',
  tasksFilterPlaceholder: 'Görev süz…',
  tasksOverdueOnly: 'Yalnız gecikenler',
  tasksColumnInbox: 'Gelen',
  tasksColumnActive: 'Aktif',
  tasksColumnWaiting: 'Beklemede',
  tasksColumnDone: 'Tamamlandı',
  tasksPriorityNone: 'Yok',
  tasksPriorityLow: 'Düşük',
  tasksPriorityMedium: 'Orta',
  tasksPriorityHigh: 'Yüksek',
  tasksPriorityUrgent: 'Acil',
  tasksOverdueBadge: 'Gecikmiş',
  tasksEmptyColumn: 'Görev yok',
  tasksEmptyList: 'Eşleşen görev yok.',
  tasksStatusLabel: 'Durum',
  tasksPriorityLabel: 'Öncelik',
  tasksProjectLabel: 'Proje',
  tasksDueLabel: 'Tarih',
  tasksActionLabel: 'Not',
  tasksConflictError: 'Bu görev diskte değişti. Liste yenileniyor…',
  tasksLoadFailed: 'Görevler yüklenemedi: {err}',
  tasksUpdateFailed: 'Görev güncellenemedi: {err}',
  tasksTitleRequired: 'Görev başlığı gerekli.',
  tasksCount: '{n} görev',

  inboxTitle: 'Ham gelen kutusu',
  inboxFilterUntriaged: 'İşlenmemiş',
  inboxFilterAll: 'Tümü',
  inboxModeNote: 'Not',
  inboxModeUrl: 'URL kırp',
  inboxModeFile: 'Dosya yükle',
  inboxNoteTitlePlaceholder: 'Başlık (isteğe bağlı)…',
  inboxNoteContentPlaceholder: 'Ham not yaz, alıntı yapıştır veya kenar notu düş…',
  inboxUrlPlaceholder: 'https://example.com/yazi',
  inboxClipNotesPlaceholder: 'Bağlam veya kenar notu (isteğe bağlı)…',
  inboxTagsPlaceholder: 'Etiketler (virgülle)',
  inboxAddNote: 'raw/ içine kaydet',
  inboxClipUrl: 'URL kırp',
  inboxSaving: 'Kaydediliyor…',
  inboxDropHint: 'Dosyayı buraya bırak veya seçmek için tıkla (.png, .jpg, .webp, .gif, .svg, .pdf, .txt, .md · en fazla 10 MB)',
  inboxUploading: 'Yükleniyor…',
  inboxUntrustedBadge: 'Güvenilmeyen ham',
  inboxCompiledBadge: 'Derlendi',
  inboxUntriagedBadge: 'İşlenmemiş',
  inboxCompiledBy: 'Derleyen',
  inboxSourceLink: 'Kaynak',
  inboxEmpty: 'Gelen kutusunda öge yok.',
  inboxLoadFailed: 'Gelen kutusu yüklenemedi: {err}',
  inboxCaptureFailed: 'Kayıt başarısız: {err}',
  inboxUrlRequired: 'Geçerli bir http(s) adresi gir.',
  inboxNoteRequired: 'Başlık veya içerik gir.',
  inboxBookmarkletTitle: 'Tarayıcı yer imi aracı',
  inboxBookmarkletHint: 'Açık sekmeyi kernmd içine kırpmak için yer imi çubuğuna sürükle veya betiği kopyala.',
  inboxBookmarkletLabel: "kernmd'ye kırp",
  inboxBookmarkletCopy: 'Kodu kopyala',
  inboxBookmarkletCopied: 'Kopyalandı',
  inboxBookmarkletPrefill: 'Yer iminden kırpıldı: {title}',
  inboxItemsCount: '{n} öge',
};

const dictionaries: Record<Locale, Dictionary> = { en, tr };

const STORAGE_KEY = 'kernmd.locale';

function detectInitialLocale(): Locale {
  try {
    const saved = localStorage.getItem(STORAGE_KEY);
    if (saved === 'tr' || saved === 'en') {
      return saved;
    }
    if (typeof navigator !== 'undefined' && navigator.language.toLowerCase().startsWith('tr')) {
      return 'tr';
    }
  } catch {
    // Ignore storage errors in restricted contexts.
  }
  return 'en';
}

export function formatString(template: string, vars: Record<string, string | number>): string {
  return template.replace(/\{(\w+)\}/g, (_, key: string) =>
    key in vars ? String(vars[key]) : `{${key}}`,
  );
}

interface I18nContextValue {
  locale: Locale;
  setLocale: (next: Locale) => void;
  toggleLocale: () => void;
  t: Dictionary;
}

const I18nContext = createContext<I18nContextValue | null>(null);

export function I18nProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(detectInitialLocale);

  const setLocale = useCallback((next: Locale) => {
    setLocaleState(next);
    try {
      localStorage.setItem(STORAGE_KEY, next);
    } catch {
      // Ignore storage errors.
    }
  }, []);

  const toggleLocale = useCallback(() => {
    setLocale(locale === 'en' ? 'tr' : 'en');
  }, [locale, setLocale]);

  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);

  const value: I18nContextValue = {
    locale,
    setLocale,
    toggleLocale,
    t: dictionaries[locale],
  };

  return createElement(I18nContext.Provider, { value }, children);
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext);
  if (!ctx) {
    throw new Error('useI18n must be used within I18nProvider');
  }
  return ctx;
}
