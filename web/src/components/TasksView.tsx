import { useCallback, useEffect, useMemo, useState, type DragEvent, type FormEvent } from 'react';
import {
  ArrowDown,
  ArrowUp,
  ArrowUpRight,
  Calendar,
  Columns3,
  List,
  Menu,
  Plus,
  RefreshCw,
  X,
} from 'lucide-react';
import {
  api,
  ApiError,
  type TaskItem,
  type TaskPriority,
  type TaskStatus,
} from '../api/client';
import { formatString, useI18n } from '../i18n/strings';

interface TasksViewProps {
  readOnly: boolean;
  refreshKey?: unknown;
  onOpenNote: (path: string) => void;
  onToggleSidebar: () => void;
}

type LayoutMode = 'board' | 'list';
type SortField = 'title' | 'status' | 'priority' | 'project' | 'due_at';

const COLUMNS: TaskStatus[] = ['inbox', 'active', 'waiting', 'done'];
const PRIORITY_RANK: Record<string, number> = {
  urgent: 4,
  high: 3,
  medium: 2,
  low: 1,
  '': 0,
};
const STATUS_RANK: Record<string, number> = {
  inbox: 0,
  active: 1,
  waiting: 2,
  done: 3,
};

function normalizeStatus(raw: string | undefined): TaskStatus {
  const s = (raw ?? '').trim().toLowerCase();
  if (s === 'active' || s === 'waiting' || s === 'done') return s;
  return 'inbox';
}

function parseTags(raw: string): string[] {
  return raw
    .split(',')
    .map((t) => t.trim())
    .filter(Boolean);
}

export function TasksView({
  readOnly,
  refreshKey,
  onOpenNote,
  onToggleSidebar,
}: TasksViewProps) {
  const { t } = useI18n();
  const [tasks, setTasks] = useState<TaskItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [layout, setLayout] = useState<LayoutMode>('board');
  const [filterText, setFilterText] = useState('');
  const [overdueOnly, setOverdueOnly] = useState(false);

  const [sortField, setSortField] = useState<SortField>('due_at');
  const [sortAsc, setSortAsc] = useState(true);

  const [draggedPath, setDraggedPath] = useState<string | null>(null);
  const [dragOverCol, setDragOverCol] = useState<TaskStatus | null>(null);
  const [updatingPath, setUpdatingPath] = useState<string | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [newTitle, setNewTitle] = useState('');
  const [newStatus, setNewStatus] = useState<TaskStatus>('inbox');
  const [newPriority, setNewPriority] = useState<TaskPriority | ''>('');
  const [newProject, setNewProject] = useState('');
  const [newDueAt, setNewDueAt] = useState('');
  const [newTags, setNewTags] = useState('');
  const [newBody, setNewBody] = useState('');
  const [creating, setCreating] = useState(false);

  const loadTasks = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const list = await api.listTasks({
        include_done: true,
        audience: readOnly ? undefined : 'private',
      });
      setTasks(list);
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setError(formatString(t.tasksLoadFailed, { err: msg }));
    } finally {
      setLoading(false);
    }
  }, [readOnly, t.tasksLoadFailed]);

  useEffect(() => {
    void loadTasks();
  }, [loadTasks, refreshKey]);

  const statusLabels: Record<TaskStatus, string> = {
    inbox: t.tasksColumnInbox,
    active: t.tasksColumnActive,
    waiting: t.tasksColumnWaiting,
    done: t.tasksColumnDone,
  };

  function priorityLabel(p: string | undefined): string {
    switch ((p ?? '').toLowerCase()) {
      case 'urgent':
        return t.tasksPriorityUrgent;
      case 'high':
        return t.tasksPriorityHigh;
      case 'medium':
        return t.tasksPriorityMedium;
      case 'low':
        return t.tasksPriorityLow;
      default:
        return '';
    }
  }

  const filteredTasks = useMemo(() => {
    const q = filterText.trim().toLowerCase();
    return tasks.filter((task) => {
      if (overdueOnly && !task.overdue) return false;
      if (!q) return true;
      const hay = [
        task.title,
        task.project ?? '',
        task.path,
        task.priority ?? '',
        ...(task.tags ?? []),
      ]
        .join(' ')
        .toLowerCase();
      return hay.includes(q);
    });
  }, [tasks, filterText, overdueOnly]);

  const groupedByStatus = useMemo(() => {
    const map: Record<TaskStatus, TaskItem[]> = {
      inbox: [],
      active: [],
      waiting: [],
      done: [],
    };
    for (const task of filteredTasks) {
      map[normalizeStatus(task.status)].push(task);
    }
    return map;
  }, [filteredTasks]);

  const sortedList = useMemo(() => {
    const copy = [...filteredTasks];
    copy.sort((a, b) => {
      let cmp = 0;
      switch (sortField) {
        case 'title':
          cmp = (a.title || a.path).localeCompare(b.title || b.path);
          break;
        case 'status':
          cmp =
            (STATUS_RANK[normalizeStatus(a.status)] ?? 0) -
            (STATUS_RANK[normalizeStatus(b.status)] ?? 0);
          break;
        case 'priority':
          cmp =
            (PRIORITY_RANK[(a.priority ?? '').toLowerCase()] ?? 0) -
            (PRIORITY_RANK[(b.priority ?? '').toLowerCase()] ?? 0);
          break;
        case 'project':
          cmp = (a.project ?? '').localeCompare(b.project ?? '');
          break;
        case 'due_at': {
          const da = a.due_at || '9999-12-31';
          const db = b.due_at || '9999-12-31';
          cmp = da.localeCompare(db);
          break;
        }
      }
      if (cmp === 0) {
        cmp = a.path.localeCompare(b.path);
      }
      return sortAsc ? cmp : -cmp;
    });
    return copy;
  }, [filteredTasks, sortField, sortAsc]);

  function toggleSort(field: SortField) {
    if (sortField === field) {
      setSortAsc((prev) => !prev);
    } else {
      setSortField(field);
      setSortAsc(field !== 'priority');
    }
  }

  async function handleStatusChange(task: TaskItem, nextStatus: TaskStatus) {
    if (readOnly) return;
    const current = normalizeStatus(task.status);
    if (current === nextStatus) return;

    setError('');
    setUpdatingPath(task.path);
    try {
      const updated = await api.patchTask(task.path, {
        status: nextStatus,
        expected_checksum: task.checksum,
      });
      setTasks((prev) => prev.map((item) => (item.path === task.path ? updated : item)));
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        setError(t.tasksConflictError);
        void loadTasks();
      } else {
        const msg = err instanceof ApiError ? err.message : String(err);
        setError(formatString(t.tasksUpdateFailed, { err: msg }));
      }
    } finally {
      setUpdatingPath(null);
    }
  }

  async function handleCreateSubmit(e: FormEvent) {
    e.preventDefault();
    if (readOnly) return;
    const title = newTitle.trim();
    if (!title) {
      setError(t.tasksTitleRequired);
      return;
    }

    setError('');
    setCreating(true);
    try {
      const created = await api.createTask({
        title,
        status: newStatus,
        priority: newPriority || undefined,
        project: newProject.trim() || undefined,
        due_at: newDueAt || undefined,
        tags: parseTags(newTags),
        body: newBody.trim() || undefined,
      });
      setTasks((prev) => [created, ...prev]);
      setNewTitle('');
      setNewStatus('inbox');
      setNewPriority('');
      setNewProject('');
      setNewDueAt('');
      setNewTags('');
      setNewBody('');
      setCreateOpen(false);
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : String(err);
      setError(formatString(t.tasksUpdateFailed, { err: msg }));
    } finally {
      setCreating(false);
    }
  }

  function handleColumnDrop(e: DragEvent<HTMLDivElement>, colStatus: TaskStatus) {
    e.preventDefault();
    setDragOverCol(null);
    if (readOnly) return;
    const path = e.dataTransfer.getData('text/plain') || draggedPath;
    setDraggedPath(null);
    if (!path) return;
    const targetTask = tasks.find((item) => item.path === path);
    if (!targetTask) return;
    void handleStatusChange(targetTask, colStatus);
  }

  function renderSortIndicator(field: SortField) {
    if (sortField !== field) return null;
    return sortAsc ? <ArrowUp size={12} /> : <ArrowDown size={12} />;
  }

  return (
    <section className="tasks-shell">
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
          <h1 className="view-title">{t.tasksTitle}</h1>
          <span className="badge-subtle mono">
            {formatString(t.tasksCount, { n: filteredTasks.length })}
          </span>
        </div>

        <div className="topbar-right">
          <div className="segmented-control" role="group" aria-label={t.tasksTitle}>
            <button
              type="button"
              className={`seg-btn${layout === 'board' ? ' active' : ''}`}
              onClick={() => setLayout('board')}
            >
              <Columns3 size={13} />
              <span>{t.tasksBoardView}</span>
            </button>
            <button
              type="button"
              className={`seg-btn${layout === 'list' ? ' active' : ''}`}
              onClick={() => setLayout('list')}
            >
              <List size={13} />
              <span>{t.tasksListView}</span>
            </button>
          </div>

          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void loadTasks()}
            disabled={loading}
          >
            <RefreshCw size={13} className={loading ? 'spin' : ''} />
            <span className="hide-sm">{t.refresh}</span>
          </button>

          {!readOnly && (
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => setCreateOpen((v) => !v)}
            >
              {createOpen ? <X size={13} /> : <Plus size={13} />}
              <span>{t.tasksNewTask}</span>
            </button>
          )}
        </div>
      </header>

      <div className="subtoolbar">
        <input
          type="search"
          className="text-input subtoolbar-search"
          placeholder={t.tasksFilterPlaceholder}
          value={filterText}
          onChange={(e) => setFilterText(e.target.value)}
          aria-label={t.tasksFilterPlaceholder}
        />
        <label className="checkbox-inline">
          <input
            type="checkbox"
            checked={overdueOnly}
            onChange={(e) => setOverdueOnly(e.target.checked)}
          />
          <span>{t.tasksOverdueOnly}</span>
        </label>
      </div>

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

      {createOpen && !readOnly && (
        <form className="quick-form-panel" onSubmit={handleCreateSubmit}>
          <div className="quick-form-grid">
            <input
              type="text"
              className="text-input quick-form-title"
              placeholder={t.tasksTitlePlaceholder}
              value={newTitle}
              onChange={(e) => setNewTitle(e.target.value)}
              autoFocus
            />
            <select
              className="select-sm"
              value={newStatus}
              onChange={(e) => setNewStatus(e.target.value as TaskStatus)}
              aria-label={t.tasksStatusLabel}
            >
              {COLUMNS.map((st) => (
                <option key={st} value={st}>
                  {statusLabels[st]}
                </option>
              ))}
            </select>
            <select
              className="select-sm"
              value={newPriority}
              onChange={(e) => setNewPriority(e.target.value as TaskPriority | '')}
              aria-label={t.tasksPriorityLabel}
            >
              <option value="">{t.tasksPriorityNone}</option>
              <option value="low">{t.tasksPriorityLow}</option>
              <option value="medium">{t.tasksPriorityMedium}</option>
              <option value="high">{t.tasksPriorityHigh}</option>
              <option value="urgent">{t.tasksPriorityUrgent}</option>
            </select>
            <input
              type="text"
              className="text-input"
              placeholder={t.tasksProjectPlaceholder}
              value={newProject}
              onChange={(e) => setNewProject(e.target.value)}
            />
            <input
              type="date"
              className="text-input mono"
              value={newDueAt}
              onChange={(e) => setNewDueAt(e.target.value)}
              aria-label={t.tasksDueDateLabel}
            />
            <input
              type="text"
              className="text-input"
              placeholder={t.tasksTagsPlaceholder}
              value={newTags}
              onChange={(e) => setNewTags(e.target.value)}
            />
          </div>
          <div className="quick-form-footer">
            <textarea
              className="text-input quick-form-textarea"
              rows={2}
              placeholder={t.tasksBodyPlaceholder}
              value={newBody}
              onChange={(e) => setNewBody(e.target.value)}
            />
            <div className="quick-form-actions">
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setCreateOpen(false)}
              >
                {t.cancelButton}
              </button>
              <button type="submit" className="btn btn-primary btn-sm" disabled={creating}>
                {creating ? t.saving : t.createButton}
              </button>
            </div>
          </div>
        </form>
      )}

      {layout === 'board' ? (
        <div className="kanban-board">
          {COLUMNS.map((col) => {
            const colTasks = groupedByStatus[col];
            const isOver = dragOverCol === col;
            return (
              <div
                key={col}
                className={`kanban-column${isOver ? ' drag-over' : ''}`}
                onDragOver={(e) => {
                  if (readOnly) return;
                  e.preventDefault();
                  e.dataTransfer.dropEffect = 'move';
                  if (dragOverCol !== col) setDragOverCol(col);
                }}
                onDragLeave={(e) => {
                  if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                    setDragOverCol((prev) => (prev === col ? null : prev));
                  }
                }}
                onDrop={(e) => handleColumnDrop(e, col)}
              >
                <div className="kanban-col-header">
                  <span className="kanban-col-title">{statusLabels[col]}</span>
                  <span className={`count-chip${colTasks.length > 0 ? ' has-items' : ''}`}>
                    {colTasks.length}
                  </span>
                </div>

                <div className="kanban-col-body">
                  {colTasks.length === 0 ? (
                    <div className="kanban-empty muted-text">{t.tasksEmptyColumn}</div>
                  ) : (
                    colTasks.map((task) => {
                      const prio = (task.priority ?? '').toLowerCase();
                      const prioText = priorityLabel(prio);
                      const isDragging = draggedPath === task.path;
                      const isUpdating = updatingPath === task.path;
                      return (
                        <article
                          key={task.path}
                          className={`task-card${isDragging ? ' dragging' : ''}${task.overdue ? ' overdue' : ''}`}
                          draggable={!readOnly && !isUpdating}
                          onDragStart={(e) => {
                            if (readOnly) return;
                            e.dataTransfer.setData('text/plain', task.path);
                            e.dataTransfer.effectAllowed = 'move';
                            setDraggedPath(task.path);
                          }}
                          onDragEnd={() => {
                            setDraggedPath(null);
                            setDragOverCol(null);
                          }}
                        >
                          <div className="task-card-top">
                            <button
                              type="button"
                              className="task-card-title"
                              onClick={() => onOpenNote(task.path)}
                              title={task.path}
                            >
                              {task.title || task.path}
                            </button>
                            <button
                              type="button"
                              className="icon-btn task-open-btn"
                              onClick={() => onOpenNote(task.path)}
                              aria-label={`${t.openInEditor}: ${task.title || task.path}`}
                              title={t.openInEditor}
                            >
                              <ArrowUpRight size={14} />
                            </button>
                          </div>

                          <div className="task-badges">
                            {prioText && (
                              <span className={`task-badge priority-${prio}`}>{prioText}</span>
                            )}
                            {task.project && (
                              <span className="task-badge project-badge">{task.project}</span>
                            )}
                            {task.due_at && (
                              <span
                                className={`task-badge mono${task.overdue ? ' badge-overdue' : ''}`}
                              >
                                <Calendar size={11} />
                                <span>{task.due_at}</span>
                                {task.overdue && <span>· {t.tasksOverdueBadge}</span>}
                              </span>
                            )}
                          </div>

                          {(task.tags?.length ?? 0) > 0 && (
                            <div className="task-tags">
                              {(task.tags ?? []).map((tag) => (
                                <span key={tag} className="badge-subtle">
                                  #{tag}
                                </span>
                              ))}
                            </div>
                          )}

                          <div className="task-card-footer">
                            <span className="task-path mono" title={task.path}>
                              {task.path}
                            </span>
                            <select
                              className="select-sm task-status-select"
                              value={normalizeStatus(task.status)}
                              disabled={readOnly || isUpdating}
                              aria-label={`${t.tasksStatusLabel}: ${task.title || task.path}`}
                              onChange={(e) =>
                                void handleStatusChange(task, e.target.value as TaskStatus)
                              }
                            >
                              {COLUMNS.map((st) => (
                                <option key={st} value={st}>
                                  {statusLabels[st]}
                                </option>
                              ))}
                            </select>
                          </div>
                        </article>
                      );
                    })
                  )}
                </div>
              </div>
            );
          })}
        </div>
      ) : (
        <div className="tasks-list-wrap">
          {sortedList.length === 0 ? (
            <div className="empty-state-inline muted-text">{t.tasksEmptyList}</div>
          ) : (
            <table className="tasks-table">
              <thead>
                <tr>
                  <th>
                    <button
                      type="button"
                      className="table-sort-btn"
                      onClick={() => toggleSort('title')}
                    >
                      <span>{t.noteTitleLabel}</span>
                      {renderSortIndicator('title')}
                    </button>
                  </th>
                  <th>
                    <button
                      type="button"
                      className="table-sort-btn"
                      onClick={() => toggleSort('status')}
                    >
                      <span>{t.tasksStatusLabel}</span>
                      {renderSortIndicator('status')}
                    </button>
                  </th>
                  <th>
                    <button
                      type="button"
                      className="table-sort-btn"
                      onClick={() => toggleSort('priority')}
                    >
                      <span>{t.tasksPriorityLabel}</span>
                      {renderSortIndicator('priority')}
                    </button>
                  </th>
                  <th className="hide-sm">
                    <button
                      type="button"
                      className="table-sort-btn"
                      onClick={() => toggleSort('project')}
                    >
                      <span>{t.tasksProjectLabel}</span>
                      {renderSortIndicator('project')}
                    </button>
                  </th>
                  <th>
                    <button
                      type="button"
                      className="table-sort-btn"
                      onClick={() => toggleSort('due_at')}
                    >
                      <span>{t.tasksDueLabel}</span>
                      {renderSortIndicator('due_at')}
                    </button>
                  </th>
                  <th>{t.tasksActionLabel}</th>
                </tr>
              </thead>
              <tbody>
                {sortedList.map((task) => {
                  const prio = (task.priority ?? '').toLowerCase();
                  const prioText = priorityLabel(prio);
                  const isUpdating = updatingPath === task.path;
                  return (
                    <tr key={task.path} className={task.overdue ? 'row-overdue' : undefined}>
                      <td>
                        <button
                          type="button"
                          className="task-list-title"
                          onClick={() => onOpenNote(task.path)}
                        >
                          <span>{task.title || task.path}</span>
                          <span className="task-list-subpath mono">{task.path}</span>
                        </button>
                      </td>
                      <td>
                        <select
                          className="select-sm"
                          value={normalizeStatus(task.status)}
                          disabled={readOnly || isUpdating}
                          aria-label={`${t.tasksStatusLabel}: ${task.title || task.path}`}
                          onChange={(e) =>
                            void handleStatusChange(task, e.target.value as TaskStatus)
                          }
                        >
                          {COLUMNS.map((st) => (
                            <option key={st} value={st}>
                              {statusLabels[st]}
                            </option>
                          ))}
                        </select>
                      </td>
                      <td>
                        {prioText ? (
                          <span className={`task-badge priority-${prio}`}>{prioText}</span>
                        ) : (
                          <span className="muted-text">—</span>
                        )}
                      </td>
                      <td className="hide-sm">
                        {task.project ? (
                          <span className="task-badge project-badge">{task.project}</span>
                        ) : (
                          <span className="muted-text">—</span>
                        )}
                      </td>
                      <td>
                        {task.due_at ? (
                          <span
                            className={`task-badge mono${task.overdue ? ' badge-overdue' : ''}`}
                          >
                            {task.due_at}
                            {task.overdue ? ` · ${t.tasksOverdueBadge}` : ''}
                          </span>
                        ) : (
                          <span className="muted-text">—</span>
                        )}
                      </td>
                      <td>
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          onClick={() => onOpenNote(task.path)}
                        >
                          <span>{t.openInEditor}</span>
                          <ArrowUpRight size={13} />
                        </button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </div>
      )}
    </section>
  );
}
