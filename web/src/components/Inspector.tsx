import { useEffect, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  GitCommitHorizontal,
  X,
} from 'lucide-react';
import {
  api,
  type GraphContextResult,
  type HistoryResponse,
  type NoteResponse,
  type TriageIssue,
  type TriageReport,
} from '../api/client';
import { formatString, useI18n } from '../i18n/strings';

interface InspectorProps {
  note: NoteResponse | null;
  open: boolean;
  readOnly: boolean;
  triage: TriageReport | null;
  onClose: () => void;
  onOpenNote: (path: string, line?: number) => void;
}

export function Inspector({
  note,
  open,
  readOnly,
  triage,
  onClose,
  onOpenNote,
}: InspectorProps) {
  const { t } = useI18n();
  const [graphCtx, setGraphCtx] = useState<GraphContextResult | null>(null);
  const [history, setHistory] = useState<HistoryResponse | null>(null);

  useEffect(() => {
    if (!open || !note) {
      setGraphCtx(null);
      setHistory(null);
      return;
    }

    let cancelled = false;
    const audience = readOnly ? undefined : 'private';

    void api
      .getGraphContext(note.path, 1, audience)
      .then((res) => {
        if (!cancelled) setGraphCtx(res);
      })
      .catch(() => {
        if (!cancelled) setGraphCtx(null);
      });

    void api
      .getNoteHistory(note.path, 20, audience)
      .then((res) => {
        if (!cancelled) setHistory(res);
      })
      .catch(() => {
        if (!cancelled) setHistory(null);
      });

    return () => {
      cancelled = true;
    };
  }, [open, note?.path, note?.checksum, readOnly]);

  if (!open || !note) return null;

  const nodeTitleMap = new Map<string, string>();
  if (graphCtx) {
    nodeTitleMap.set(graphCtx.center.path, graphCtx.center.title || graphCtx.center.path);
    for (const n of graphCtx.nodes) {
      nodeTitleMap.set(n.path, n.title || n.path);
    }
  }

  const outgoing = (graphCtx?.edges ?? []).filter((e) => e.source === note.path);
  const backlinks = (graphCtx?.edges ?? []).filter((e) => e.target === note.path);

  const noteIssues: TriageIssue[] = [];
  if (triage) {
    for (const iss of triage.errors) {
      if (iss.path === note.path) noteIssues.push(iss);
    }
    for (const iss of triage.warnings) {
      if (iss.path === note.path) noteIssues.push(iss);
    }
  }

  const meta = note.meta;
  const metaRows: { label: string; value: string }[] = [];
  if (meta.kind || meta.type) {
    metaRows.push({ label: t.fieldKind, value: meta.kind || meta.type || '' });
  }
  if (meta.status) metaRows.push({ label: t.fieldStatus, value: meta.status });
  if (note.visibility) metaRows.push({ label: t.fieldVisibility, value: note.visibility });
  if (note.trust) metaRows.push({ label: t.fieldTrust, value: note.trust });
  if (meta.project) metaRows.push({ label: t.fieldProject, value: meta.project });
  if (meta.review_at) metaRows.push({ label: t.fieldReviewAt, value: meta.review_at });

  return (
    <>
      <div className="drawer-scrim mobile-only" onClick={onClose} aria-hidden="true" />
      <aside className="inspector" aria-label={t.inspectorTitle}>
        <div className="inspector-header">
          <h2>{t.inspectorTitle}</h2>
          <button type="button" className="icon-btn" onClick={onClose} aria-label="Close inspector">
            <X size={16} />
          </button>
        </div>

        <div className="inspector-scroll">
          <section className="inspector-section">
            <h3>{t.metadataSection}</h3>
            {metaRows.length === 0 && !(meta.tags && meta.tags.length > 0) ? (
              <p className="muted-text small-text">{t.noMetadata}</p>
            ) : (
              <dl className="meta-grid">
                {metaRows.map((row) => (
                  <div key={row.label} className="meta-row">
                    <dt>{row.label}</dt>
                    <dd className="mono">{row.value}</dd>
                  </div>
                ))}
                {meta.tags && meta.tags.length > 0 && (
                  <div className="meta-row meta-row-tags">
                    <dt>{t.fieldTags}</dt>
                    <dd className="tag-list">
                      {meta.tags.map((tag) => (
                        <span key={tag} className="badge-subtle">
                          #{tag}
                        </span>
                      ))}
                    </dd>
                  </div>
                )}
              </dl>
            )}
          </section>

          {noteIssues.length > 0 && (
            <section className="inspector-section">
              <h3>{t.noteWarnings}</h3>
              <ul className="inspector-list">
                {noteIssues.map((iss, idx) => (
                  <li key={`${iss.category}-${iss.line ?? 0}-${idx}`}>
                    <button
                      type="button"
                      className={`inspector-issue severity-${iss.severity}`}
                      onClick={() => onOpenNote(note.path, iss.line)}
                    >
                      <AlertTriangle size={13} />
                      <div>
                        <div className="issue-msg">{iss.message}</div>
                        <div className="issue-meta mono">
                          {iss.category}
                          {iss.line ? ` · ${formatString(t.lineLabel, { n: iss.line })}` : ''}
                        </div>
                      </div>
                    </button>
                  </li>
                ))}
              </ul>
            </section>
          )}

          <section className="inspector-section">
            <h3>
              {t.outgoingLinks} <span className="count-chip">{outgoing.length}</span>
            </h3>
            {outgoing.length === 0 ? (
              <p className="muted-text small-text">{t.noLinks}</p>
            ) : (
              <ul className="inspector-list">
                {outgoing.map((edge, idx) => (
                  <li key={`${edge.target}-${edge.relation}-${idx}`}>
                    <button
                      type="button"
                      className="inspector-link-btn"
                      onClick={() => onOpenNote(edge.target)}
                    >
                      <ArrowRight size={13} />
                      <span className="link-title">{nodeTitleMap.get(edge.target) ?? edge.target}</span>
                      <span className="badge-subtle">{edge.relation}</span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </section>

          <section className="inspector-section">
            <h3>
              {t.backlinks} <span className="count-chip">{backlinks.length}</span>
            </h3>
            {backlinks.length === 0 ? (
              <p className="muted-text small-text">{t.noLinks}</p>
            ) : (
              <ul className="inspector-list">
                {backlinks.map((edge, idx) => (
                  <li key={`${edge.source}-${edge.relation}-${idx}`}>
                    <button
                      type="button"
                      className="inspector-link-btn"
                      onClick={() => onOpenNote(edge.source)}
                    >
                      <ArrowLeft size={13} />
                      <span className="link-title">{nodeTitleMap.get(edge.source) ?? edge.source}</span>
                      <span className="badge-subtle">{edge.relation}</span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </section>

          <section className="inspector-section">
            <h3>{t.gitHistory}</h3>
            {!history ? (
              <p className="muted-text small-text">…</p>
            ) : !history.is_git_repo ? (
              <p className="muted-text small-text">{t.notGitRepo}</p>
            ) : history.commits.length === 0 ? (
              <p className="muted-text small-text">{t.noCommits}</p>
            ) : (
              <ul className="inspector-list">
                {history.commits.map((c) => (
                  <li key={c.hash} className="commit-item">
                    <div className="commit-top">
                      <GitCommitHorizontal size={13} />
                      <span className="mono commit-hash">{c.hash.slice(0, 7)}</span>
                      <span className="commit-date">{c.date.slice(0, 10)}</span>
                    </div>
                    <div className="commit-msg">{c.message}</div>
                    <div className="commit-author muted-text">{c.author}</div>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </div>
      </aside>
    </>
  );
}
