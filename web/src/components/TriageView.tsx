import { useMemo, useState } from 'react';
import {
  AlertCircle,
  AlertTriangle,
  ArrowUpRight,
  Download,
  Menu,
  RefreshCw,
} from 'lucide-react';
import { api, type TriageIssue, type TriageReport } from '../api/client';
import { formatString, useI18n } from '../i18n/strings';

interface TriageViewProps {
  report: TriageReport | null;
  loading: boolean;
  onRefresh: () => void;
  onOpenNote: (path: string, line?: number) => void;
  onOpenInbox?: () => void;
  onToggleSidebar: () => void;
}

type TriageTab =
  | 'broken_link'
  | 'secret'
  | 'review_due'
  | 'stale'
  | 'supersedes'
  | 'duplicate'
  | 'contradiction'
  | 'orphans'
  | 'untriaged_raw'
  | 'low_confidence'
  | 'schema';

export function TriageView({
  report,
  loading,
  onRefresh,
  onOpenNote,
  onOpenInbox,
  onToggleSidebar,
}: TriageViewProps) {
  const { t } = useI18n();
  const [activeTab, setActiveTab] = useState<TriageTab>('broken_link');

  const grouped = useMemo(() => {
    const map: Record<
      Exclude<TriageTab, 'orphans' | 'untriaged_raw' | 'low_confidence'>,
      TriageIssue[]
    > & { confidence: TriageIssue[] } = {
      broken_link: [],
      secret: [],
      review_due: [],
      stale: [],
      supersedes: [],
      duplicate: [],
      contradiction: [],
      schema: [],
      confidence: [],
    };
    if (!report) return map;

    const all = [...(report.errors ?? []), ...(report.warnings ?? [])];
    for (const iss of all) {
      if (iss.category === 'broken_link') map.broken_link.push(iss);
      else if (iss.category === 'secret') map.secret.push(iss);
      else if (iss.category === 'review_due') map.review_due.push(iss);
      else if (iss.category === 'stale') map.stale.push(iss);
      else if (iss.category === 'supersedes') map.supersedes.push(iss);
      else if (iss.category === 'duplicate') map.duplicate.push(iss);
      else if (iss.category === 'contradiction') map.contradiction.push(iss);
      else if (iss.category === 'confidence') map.confidence.push(iss);
      else map.schema.push(iss);
    }
    return map;
  }, [report]);

  const untriagedRaw = report?.untriaged_raw ?? [];
  const lowConfidence = report?.low_confidence ?? grouped.confidence;

  const tabs: { id: TriageTab; label: string; count: number }[] = [
    { id: 'broken_link', label: t.tabBrokenLinks, count: grouped.broken_link.length },
    { id: 'secret', label: t.tabSecrets, count: grouped.secret.length },
    { id: 'review_due', label: t.tabReviewDue, count: grouped.review_due.length },
    { id: 'stale', label: t.tabStale, count: grouped.stale.length },
    { id: 'supersedes', label: t.tabSupersedes, count: grouped.supersedes.length },
    { id: 'duplicate', label: t.tabDuplicates, count: grouped.duplicate.length },
    { id: 'contradiction', label: t.tabContradictions, count: grouped.contradiction.length },
    { id: 'orphans', label: t.tabOrphans, count: report?.orphans.length ?? 0 },
    { id: 'untriaged_raw', label: t.tabUntriagedRaw, count: untriagedRaw.length },
    { id: 'low_confidence', label: t.tabLowConfidence, count: lowConfidence.length },
    { id: 'schema', label: t.tabSchema, count: grouped.schema.length },
  ];

  const activeIssues =
    activeTab === 'orphans' || activeTab === 'untriaged_raw'
      ? []
      : activeTab === 'low_confidence'
        ? lowConfidence
        : grouped[activeTab];
  const orphans = report?.orphans ?? [];

  return (
    <section className="triage-shell">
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
          <h1 className="view-title">{t.triageTitle}</h1>
        </div>
        <div className="topbar-right" style={{ display: 'flex', gap: '8px' }}>
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => {
              api.downloadBundle().catch((err: unknown) => {
                window.alert(err instanceof Error ? err.message : String(err));
              });
            }}
          >
            <Download size={13} />
            <span>{t.exportBundle}</span>
          </button>
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={onRefresh}
            disabled={loading}
          >
            <RefreshCw size={13} className={loading ? 'spin' : ''} />
            <span>{t.refresh}</span>
          </button>
        </div>
      </header>

      {report && (
        <div className="triage-summary-strip">
          <div className="summary-metric">
            <span className="summary-label">{t.summaryNotes}</span>
            <strong className="summary-value mono">{report.note_count}</strong>
          </div>
          <div className="summary-metric">
            <span className="summary-label">{t.summaryWiki}</span>
            <strong className="summary-value mono">{report.wiki_count}</strong>
          </div>
          <div className="summary-metric">
            <span className="summary-label">{t.summaryLinks}</span>
            <strong className="summary-value mono">{report.link_count}</strong>
          </div>
          <div className="summary-metric">
            <span className="summary-label">{t.summaryStubs}</span>
            <strong className="summary-value mono">{report.stub_count ?? 0}</strong>
          </div>
          <div className="summary-metric">
            <span className="summary-label">{t.summaryOrphanRate}</span>
            <strong className="summary-value mono">
              {(report.orphan_rate ?? 0).toFixed(1)}%
            </strong>
          </div>
          <div className="summary-metric">
            <span className="summary-label">{t.summaryEmbeddings}</span>
            <strong className="summary-value mono">{report.embedding_status || 'disabled'}</strong>
          </div>
        </div>
      )}

      <div className="triage-tabs" role="tablist" aria-label={t.triageTitle}>
        {tabs.map((tab) => (
          <button
            key={tab.id}
            type="button"
            role="tab"
            aria-selected={activeTab === tab.id}
            className={`triage-tab${activeTab === tab.id ? ' active' : ''}`}
            onClick={() => setActiveTab(tab.id)}
          >
            <span>{tab.label}</span>
            <span className={`count-chip${tab.count > 0 ? ' has-items' : ''}`}>{tab.count}</span>
          </button>
        ))}
      </div>

      <div className="triage-list-wrap">
        {activeTab === 'orphans' ? (
          orphans.length === 0 ? (
            <div className="empty-state-inline muted-text">{t.emptyTriageTab}</div>
          ) : (
            <ul className="triage-list">
              {orphans.map((path) => (
                <li key={path}>
                  <button
                    type="button"
                    className="triage-row"
                    onClick={() => onOpenNote(path)}
                  >
                    <span className="triage-row-main">
                      <span className="mono triage-path">{path}</span>
                    </span>
                    <span className="triage-open-hint">
                      {t.openInEditor}
                      <ArrowUpRight size={14} />
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )
        ) : activeTab === 'untriaged_raw' ? (
          untriagedRaw.length === 0 ? (
            <div className="empty-state-inline muted-text">{t.emptyTriageTab}</div>
          ) : (
            <>
              {onOpenInbox && (
                <div className="triage-inline-action">
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={onOpenInbox}
                  >
                    <span>{t.triageOpenInbox}</span>
                    <ArrowUpRight size={13} />
                  </button>
                </div>
              )}
              <ul className="triage-list">
                {untriagedRaw.map((path) => (
                  <li key={path}>
                    <button
                      type="button"
                      className="triage-row"
                      onClick={() => onOpenNote(path)}
                    >
                      <span className="triage-row-main">
                        <span className="mono triage-path">{path}</span>
                      </span>
                      <span className="triage-open-hint">
                        {t.openInEditor}
                        <ArrowUpRight size={14} />
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            </>
          )
        ) : activeIssues.length === 0 ? (
          <div className="empty-state-inline muted-text">{t.emptyTriageTab}</div>
        ) : (
          <ul className="triage-list">
            {activeIssues.map((iss, idx) => (
              <li key={`${iss.path ?? 'vault'}-${iss.line ?? 0}-${iss.category}-${idx}`} className="triage-row-wrap" style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                <button
                  type="button"
                  className="triage-row"
                  style={{ flex: 1 }}
                  disabled={!iss.path}
                  onClick={() => {
                    if (iss.path) onOpenNote(iss.path, iss.line);
                  }}
                >
                  <span className="triage-row-icon">
                    {iss.severity === 'error' ? (
                      <AlertCircle size={15} className="sev-error" />
                    ) : (
                      <AlertTriangle size={15} className="sev-warning" />
                    )}
                  </span>
                  <span className="triage-row-main">
                    <span className="triage-row-header">
                      <span className="mono triage-path">{iss.path || 'vault'}</span>
                      {iss.line ? (
                        <span className="badge-subtle">
                          {formatString(t.lineLabel, { n: iss.line })}
                        </span>
                      ) : null}
                    </span>
                    <span className="triage-msg">{iss.message}</span>
                  </span>
                  {iss.path && (
                    <span className="triage-open-hint">
                      {t.openInEditor}
                      <ArrowUpRight size={14} />
                    </span>
                  )}
                </button>
                {iss.related_path && (
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm mono"
                    onClick={() => onOpenNote(iss.related_path!)}
                  >
                    {formatString(t.relatedNoteLabel, { path: iss.related_path })}
                  </button>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  );
}
