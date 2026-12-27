import { createElement, useState, type FormEvent } from 'react';
import { Lock } from 'lucide-react';
import { useI18n } from '../i18n/strings';

export type Scope = 'read' | 'readwrite';
export type ServerMode = 'local' | 'server';

export interface AuthSession {
  authenticated: boolean;
  mode: ServerMode;
  scope: Scope;
  csrf_token?: string;
}

export interface TreeNode {
  name: string;
  path: string;
  type: 'dir' | 'file';
  title?: string;
  kind?: string;
  status?: string;
  file_count?: number;
  children?: TreeNode[];
}

export interface TreeResponse {
  root: TreeNode;
  total_files: number;
}

export interface NoteMetadata {
  id?: string;
  title?: string;
  kind?: string;
  type?: string;
  permalink?: string;
  project?: string;
  status?: string;
  visibility?: string;
  trust?: string;
  review_at?: string;
  due_at?: string;
  priority?: string;
  confidence?: string;
  description?: string;
  aliases?: string[];
  tags?: string[];
  supersedes?: string[];
  related?: string[];
  causes?: string[];
  fixes?: string[];
  sources?: string[];
  raw?: Record<string, unknown>;
}

export interface NoteResponse {
  path: string;
  checksum: string;
  visibility: string;
  trust: string;
  raw_content: string;
  body: string;
  meta: NoteMetadata;
  has_frontmatter: boolean;
  mod_time: string;
  size: number;
  sync_warning?: string;
}

export interface GitCommit {
  hash: string;
  author: string;
  date: string;
  message: string;
}

export interface HistoryResponse {
  path: string;
  is_git_repo: boolean;
  commits: GitCommit[];
}

export interface LineMatch {
  line: number;
  text: string;
  context?: string[];
}

export interface SearchHit {
  path: string;
  title: string;
  kind?: string;
  status?: string;
  permalink?: string;
  description?: string;
  snippet?: string;
  score: number;
  updated_at: number;
  matches?: LineMatch[];
}

export interface SearchResponse {
  hits: SearchHit[];
  count: number;
}

export interface GraphNode {
  path: string;
  id?: string;
  title: string;
  kind?: string;
  status?: string;
  visibility: string;
  tags?: string[];
  in_degree: number;
  out_degree: number;
}

export interface GraphEdge {
  source: string;
  target: string;
  relation: string;
  line: number;
}

export interface GraphPayload {
  nodes: GraphNode[];
  edges: GraphEdge[];
  orphans: string[];
}

export interface GraphContextResult {
  center: GraphNode;
  nodes: GraphNode[];
  edges: GraphEdge[];
}

export interface TriageIssue {
  severity: 'error' | 'warning' | string;
  category: string;
  path?: string;
  related_path?: string;
  line?: number;
  message: string;
}

export interface TriageReport {
  note_count: number;
  wiki_count: number;
  link_count: number;
  stub_count?: number;
  orphan_rate?: number;
  untriaged_raw?: string[];
  low_confidence?: TriageIssue[];
  errors: TriageIssue[];
  warnings: TriageIssue[];
  orphans: string[];
  embedding_status: string;
}

export type TaskStatus = 'inbox' | 'active' | 'waiting' | 'done';
export type TaskPriority = 'low' | 'medium' | 'high' | 'urgent';

export interface TaskItem {
  path: string;
  id?: string;
  title: string;
  status: TaskStatus | string;
  priority?: TaskPriority | string;
  project?: string;
  due_at?: string;
  visibility: string;
  checksum: string;
  tags?: string[];
  overdue: boolean;
  updated_at: number;
  body?: string;
}

export interface ListTasksResponse {
  tasks: TaskItem[];
  count: number;
}

export interface ListTasksParams {
  status?: string;
  project?: string;
  priority?: string;
  tag?: string;
  query?: string;
  overdue_only?: boolean;
  include_done?: boolean;
  audience?: 'public' | 'internal' | 'private';
}

export interface CreateTaskRequest {
  path?: string;
  title: string;
  status?: TaskStatus | string;
  priority?: TaskPriority | string;
  project?: string;
  due_at?: string;
  visibility?: string;
  body?: string;
  tags?: string[];
}

export interface PatchTaskRequest {
  status?: TaskStatus | string;
  title?: string;
  priority?: TaskPriority | string;
  project?: string;
  due_at?: string;
  visibility?: string;
  body?: string;
  tags?: string[];
  expected_checksum: string;
}

export interface InboxItem {
  path: string;
  title: string;
  source_url?: string;
  asset_path?: string;
  trust: string;
  visibility: string;
  checksum: string;
  tags?: string[];
  compiled: boolean;
  compiled_by?: string[];
  updated_at: number;
  excerpt?: string;
}

export interface ListInboxResponse {
  items: InboxItem[];
  count: number;
}

export interface AddInboxNoteRequest {
  title?: string;
  content: string;
  source_url?: string;
  visibility?: string;
  tags?: string[];
}

export interface ClipInboxURLRequest {
  url: string;
  notes?: string;
  tags?: string[];
}

export interface SyncResponse {
  added: number;
  updated: number;
  deleted: number;
  skipped: number;
  errors: number;
  embedded: number;
  skipped_private: number;
  embed_warning?: string;
}

export interface VaultEvent {
  type: 'added' | 'updated' | 'deleted' | string;
  path: string;
  ts: number;
}

export class ApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
  }
}

function encodeNotePath(relPath: string): string {
  return relPath
    .replace(/^\/+/, '')
    .split('/')
    .map((seg) => encodeURIComponent(seg))
    .join('/');
}

class KernmdClient {
  private csrfToken = '';
  private onUnauthorized: (() => void) | null = null;

  setCSRFToken(token: string | undefined) {
    this.csrfToken = token ?? '';
  }

  setUnauthorizedHandler(handler: (() => void) | null) {
    this.onUnauthorized = handler;
  }

  private async request<T>(
    url: string,
    init: RequestInit = {},
    opts: { skipUnauthorizedCallback?: boolean } = {},
  ): Promise<T> {
    const method = (init.method ?? 'GET').toUpperCase();
    const headers = new Headers(init.headers);

    if (init.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }
    if (
      (method === 'POST' || method === 'PUT' || method === 'PATCH' || method === 'DELETE') &&
      this.csrfToken &&
      !headers.has('X-CSRF-Token')
    ) {
      headers.set('X-CSRF-Token', this.csrfToken);
    }

    const res = await fetch(url, {
      ...init,
      method,
      headers,
      credentials: 'same-origin',
    });

    const text = await res.text();
    let data: unknown = null;
    if (text) {
      try {
        data = JSON.parse(text);
      } catch {
        data = null;
      }
    }

    if (!res.ok) {
      if (res.status === 401 && !opts.skipUnauthorizedCallback && this.onUnauthorized) {
        this.onUnauthorized();
      }
      const errMsg =
        data && typeof data === 'object' && 'error' in data && typeof (data as { error: unknown }).error === 'string'
          ? (data as { error: string }).error
          : res.statusText || `HTTP ${res.status}`;
      throw new ApiError(res.status, errMsg);
    }

    return data as T;
  }

  async getSession(): Promise<AuthSession> {
    const res = await this.request<AuthSession>(
      '/api/v1/auth/session',
      {},
      { skipUnauthorizedCallback: true },
    );
    this.setCSRFToken(res.csrf_token);
    return {
      authenticated: res.authenticated,
      mode: res.mode === 'local' ? 'local' : 'server',
      scope: res.scope === 'readwrite' ? 'readwrite' : 'read',
      csrf_token: res.csrf_token,
    };
  }

  async login(token: string): Promise<AuthSession> {
    const res = await this.request<AuthSession>(
      '/api/v1/auth/login',
      {
        method: 'POST',
        body: JSON.stringify({ token }),
      },
      { skipUnauthorizedCallback: true },
    );
    this.setCSRFToken(res.csrf_token);
    return {
      authenticated: res.authenticated,
      mode: res.mode === 'local' ? 'local' : 'server',
      scope: res.scope === 'readwrite' ? 'readwrite' : 'read',
      csrf_token: res.csrf_token,
    };
  }

  async logout(): Promise<void> {
    try {
      await this.request<{ authenticated: boolean }>('/api/v1/auth/logout', {
        method: 'POST',
      });
    } finally {
      this.setCSRFToken('');
    }
  }

  async getTree(audience?: 'public' | 'internal' | 'private'): Promise<TreeResponse> {
    const qs = new URLSearchParams();
    if (audience) qs.set('audience', audience);
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    return this.request<TreeResponse>(`/api/v1/tree${suffix}`);
  }

  async getNote(path: string, audience?: 'public' | 'internal' | 'private'): Promise<NoteResponse> {
    const qs = new URLSearchParams();
    if (audience) qs.set('audience', audience);
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    return this.request<NoteResponse>(`/api/v1/notes/${encodeNotePath(path)}${suffix}`);
  }

  async saveNote(path: string, content: string, expectedChecksum: string): Promise<NoteResponse> {
    return this.request<NoteResponse>(`/api/v1/notes/${encodeNotePath(path)}`, {
      method: 'PUT',
      headers: {
        'If-Match': `"${expectedChecksum}"`,
      },
      body: JSON.stringify({
        content,
        expected_checksum: expectedChecksum,
      }),
    });
  }

  async createNote(params: {
    path: string;
    content?: string;
    template?: string;
    title?: string;
    kind?: string;
  }): Promise<NoteResponse> {
    return this.request<NoteResponse>('/api/v1/notes', {
      method: 'POST',
      body: JSON.stringify(params),
    });
  }

  async deleteNote(path: string, expectedChecksum: string): Promise<{ path: string; deleted: boolean }> {
    return this.request<{ path: string; deleted: boolean }>(
      `/api/v1/notes/${encodeNotePath(path)}`,
      {
        method: 'DELETE',
        headers: {
          'If-Match': `"${expectedChecksum}"`,
        },
        body: JSON.stringify({ expected_checksum: expectedChecksum }),
      },
    );
  }

  async getNoteHistory(
    path: string,
    limit = 20,
    audience?: 'public' | 'internal' | 'private',
  ): Promise<HistoryResponse> {
    const qs = new URLSearchParams({ limit: String(limit) });
    if (audience) qs.set('audience', audience);
    return this.request<HistoryResponse>(
      `/api/v1/notes-history/${encodeNotePath(path)}?${qs.toString()}`,
    );
  }

  async search(params: {
    q: string;
    mode?: 'hybrid' | 'text' | 'semantic' | 'title' | 'permalink';
    audience?: 'public' | 'internal' | 'private';
    kind?: string;
    status?: string;
    tags?: string[];
    lines?: number;
    page?: number;
    page_size?: number;
  }): Promise<SearchResponse> {
    const qs = new URLSearchParams();
    if (params.q) qs.set('q', params.q);
    if (params.mode) qs.set('mode', params.mode);
    if (params.audience) qs.set('audience', params.audience);
    if (params.kind) qs.set('kind', params.kind);
    if (params.status) qs.set('status', params.status);
    if (params.tags?.length) qs.set('tags', params.tags.join(','));
    if (params.lines) qs.set('lines', String(params.lines));
    if (params.page) qs.set('page', String(params.page));
    if (params.page_size) qs.set('page_size', String(params.page_size));
    return this.request<SearchResponse>(`/api/v1/search?${qs.toString()}`);
  }

  async getGraph(params: {
    folder?: string;
    kind?: string;
    tag?: string;
    include_orphans?: boolean;
    audience?: 'public' | 'internal' | 'private';
  }): Promise<GraphPayload> {
    const qs = new URLSearchParams();
    if (params.folder) qs.set('folder', params.folder);
    if (params.kind) qs.set('kind', params.kind);
    if (params.tag) qs.set('tag', params.tag);
    if (params.include_orphans !== undefined) {
      qs.set('include_orphans', params.include_orphans ? 'true' : 'false');
    }
    if (params.audience) qs.set('audience', params.audience);
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    return this.request<GraphPayload>(`/api/v1/graph${suffix}`);
  }

  async getGraphContext(
    path: string,
    depth = 1,
    audience?: 'public' | 'internal' | 'private',
  ): Promise<GraphContextResult> {
    const qs = new URLSearchParams({ path, depth: String(depth) });
    if (audience) qs.set('audience', audience);
    return this.request<GraphContextResult>(`/api/v1/graph?${qs.toString()}`);
  }

  async getTriage(): Promise<TriageReport> {
    return this.request<TriageReport>('/api/v1/triage');
  }

  async downloadBundle(): Promise<void> {
    const res = await fetch('/api/v1/export/bundle', {
      credentials: 'same-origin',
    });
    if (!res.ok) {
      throw new ApiError(res.status, `Export failed (${res.status})`);
    }
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'kernmd-bundle.md';
    document.body.appendChild(a);
    a.click();
    a.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  async syncVault(): Promise<SyncResponse> {
    return this.request<SyncResponse>('/api/v1/sync', { method: 'POST' });
  }

  async listTasks(params: ListTasksParams = {}): Promise<TaskItem[]> {
    const qs = new URLSearchParams();
    if (params.status) qs.set('status', params.status);
    if (params.project) qs.set('project', params.project);
    if (params.priority) qs.set('priority', params.priority);
    if (params.tag) qs.set('tag', params.tag);
    if (params.query) qs.set('q', params.query);
    if (params.overdue_only !== undefined) {
      qs.set('overdue_only', params.overdue_only ? 'true' : 'false');
    }
    if (params.include_done !== undefined) {
      qs.set('include_done', params.include_done ? 'true' : 'false');
    }
    if (params.audience) qs.set('audience', params.audience);
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    const res = await this.request<ListTasksResponse>(`/api/v1/tasks${suffix}`);
    return res.tasks ?? [];
  }

  async createTask(req: CreateTaskRequest): Promise<TaskItem> {
    return this.request<TaskItem>('/api/v1/tasks', {
      method: 'POST',
      body: JSON.stringify(req),
    });
  }

  async patchTask(path: string, req: PatchTaskRequest): Promise<TaskItem> {
    return this.request<TaskItem>(`/api/v1/tasks/${encodeNotePath(path)}`, {
      method: 'PATCH',
      headers: {
        'If-Match': `"${req.expected_checksum}"`,
      },
      body: JSON.stringify(req),
    });
  }

  async listInbox(params: {
    include_compiled?: boolean;
    audience?: 'public' | 'internal' | 'private';
  } = {}): Promise<InboxItem[]> {
    const qs = new URLSearchParams();
    if (params.include_compiled !== undefined) {
      qs.set('include_compiled', params.include_compiled ? 'true' : 'false');
    }
    if (params.audience) qs.set('audience', params.audience);
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    const res = await this.request<ListInboxResponse>(`/api/v1/inbox${suffix}`);
    return res.items ?? [];
  }

  async addInboxNote(req: AddInboxNoteRequest): Promise<InboxItem> {
    return this.request<InboxItem>('/api/v1/inbox', {
      method: 'POST',
      body: JSON.stringify({ mode: 'note', ...req }),
    });
  }

  async clipInboxURL(req: ClipInboxURLRequest): Promise<InboxItem> {
    return this.request<InboxItem>('/api/v1/inbox', {
      method: 'POST',
      body: JSON.stringify({ mode: 'clip', ...req }),
    });
  }

  async uploadInboxAsset(
    file: File,
    opts?: { notes?: string; tags?: string[] },
  ): Promise<InboxItem> {
    const formData = new FormData();
    formData.append('file', file);
    if (opts?.notes?.trim()) {
      formData.append('notes', opts.notes.trim());
    }
    if (opts?.tags?.length) {
      formData.append('tags', opts.tags.join(','));
    }
    return this.request<InboxItem>('/api/v1/inbox', {
      method: 'POST',
      body: formData,
    });
  }

  rawAssetUrl(assetPath: string): string {
    const name = assetPath.split('/').pop() ?? assetPath;
    return `/api/v1/raw-assets/${encodeURIComponent(name)}`;
  }

  subscribeEvents(onEvent: (ev: VaultEvent) => void): () => void {
    const es = new EventSource('/api/v1/events', { withCredentials: true });
    es.onmessage = (msg) => {
      if (!msg.data) return;
      try {
        const parsed = JSON.parse(msg.data) as VaultEvent;
        if (parsed && parsed.type && parsed.path) {
          onEvent(parsed);
        }
      } catch {
        // Ignore malformed SSE payload.
      }
    };
    return () => {
      es.close();
    };
  }
}

export const api = new KernmdClient();

interface LoginModalProps {
  onSuccess: (session: AuthSession) => void;
}

export function LoginModal({ onSuccess }: LoginModalProps) {
  const { t } = useI18n();
  const [token, setToken] = useState('');
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (!token.trim()) return;
    setError('');
    setSubmitting(true);
    try {
      const session = await api.login(token.trim());
      setToken('');
      onSuccess(session);
    } catch (err) {
      setError(err instanceof ApiError && err.status === 401 ? t.invalidToken : String(err));
    } finally {
      setSubmitting(false);
    }
  }

  return createElement(
    'div',
    {
      className: 'modal-backdrop',
      role: 'dialog',
      'aria-modal': 'true',
      'aria-labelledby': 'login-title',
    },
    createElement(
      'form',
      { className: 'modal-card login-card', onSubmit: handleSubmit },
      createElement(
        'div',
        { className: 'login-header' },
        createElement(
          'span',
          { className: 'login-icon', 'aria-hidden': 'true' },
          createElement(Lock, { size: 18 }),
        ),
        createElement(
          'div',
          null,
          createElement('h2', { id: 'login-title' }, t.loginTitle),
          createElement('p', { className: 'muted-text' }, t.loginSubtitle),
        ),
      ),
      createElement('input', {
        type: 'password',
        className: 'text-input',
        placeholder: t.tokenPlaceholder,
        value: token,
        onChange: (e: { target: HTMLInputElement }) => setToken(e.target.value),
        autoFocus: true,
        autoComplete: 'current-password',
      }),
      error ? createElement('div', { className: 'error-banner' }, error) : null,
      createElement(
        'div',
        { className: 'modal-actions' },
        createElement(
          'button',
          {
            type: 'submit',
            className: 'btn btn-primary',
            disabled: submitting || !token.trim(),
          },
          submitting ? t.signingIn : t.signIn,
        ),
      ),
    ),
  );
}
