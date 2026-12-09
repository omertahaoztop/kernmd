import { useEffect, useRef, useState, type KeyboardEvent } from 'react';
import { FileText, Search, X } from 'lucide-react';
import { api, ApiError, type SearchHit } from '../api/client';
import { formatString, useI18n } from '../i18n/strings';

type SearchMode = 'hybrid' | 'text' | 'semantic' | 'title';

interface CommandPaletteProps {
  open: boolean;
  readOnly: boolean;
  onClose: () => void;
  onSelect: (path: string, line?: number) => void;
}

export function CommandPalette({ open, readOnly, onClose, onSelect }: CommandPaletteProps) {
  const { t } = useI18n();
  const [query, setQuery] = useState('');
  const [mode, setMode] = useState<SearchMode>('hybrid');
  const [hits, setHits] = useState<SearchHit[]>([]);
  const [loading, setLoading] = useState(false);
  const [searchError, setSearchError] = useState('');
  const [activeIdx, setActiveIdx] = useState(0);
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (open) {
      setActiveIdx(0);
      setTimeout(() => inputRef.current?.focus(), 0);
    }
  }, [open]);

  useEffect(() => {
    if (!open) return;

    let cancelled = false;
    const timer = window.setTimeout(async () => {
      setLoading(true);
      setSearchError('');
      try {
        const res = await api.search({
          q: query.trim(),
          mode,
          audience: readOnly ? undefined : 'private',
          lines: 1,
          page_size: 25,
        });
        if (!cancelled) {
          setHits(res.hits ?? []);
          setActiveIdx(0);
        }
      } catch (err) {
        if (!cancelled) {
          setHits([]);
          const msg = err instanceof ApiError ? err.message : String(err);
          setSearchError(formatString(t.searchFailed, { err: msg }));
        }
      } finally {
        if (!cancelled) {
          setLoading(false);
        }
      }
    }, 140);

    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [open, query, mode, readOnly, t.searchFailed]);

  if (!open) return null;

  function openHit(hit: SearchHit) {
    const firstLine = hit.matches && hit.matches.length > 0 ? hit.matches[0].line : undefined;
    onSelect(hit.path, firstLine);
    onClose();
  }

  function handleKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    if (e.key === 'Escape') {
      e.preventDefault();
      onClose();
      return;
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setActiveIdx((idx) => (hits.length === 0 ? 0 : Math.min(idx + 1, hits.length - 1)));
      return;
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault();
      setActiveIdx((idx) => Math.max(0, idx - 1));
      return;
    }
    if (e.key === 'Enter' && hits[activeIdx]) {
      e.preventDefault();
      openHit(hits[activeIdx]);
    }
  }

  const modes: { id: SearchMode; label: string }[] = [
    { id: 'hybrid', label: t.modeHybrid },
    { id: 'text', label: t.modeText },
    { id: 'semantic', label: t.modeSemantic },
    { id: 'title', label: t.modeTitle },
  ];

  return (
    <div
      className="modal-backdrop palette-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={t.searchShortcut}
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
      onKeyDown={handleKeyDown}
    >
      <div className="palette-card">
        <div className="palette-input-row">
          <Search size={16} className="palette-search-icon" />
          <input
            ref={inputRef}
            type="text"
            className="palette-input"
            placeholder={t.searchPlaceholder}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          <button type="button" className="icon-btn" onClick={onClose} aria-label="Close">
            <X size={16} />
          </button>
        </div>

        <div className="palette-mode-bar">
          {modes.map((m) => (
            <button
              key={m.id}
              type="button"
              className={`mode-pill${mode === m.id ? ' active' : ''}`}
              onClick={() => setMode(m.id)}
            >
              {m.label}
            </button>
          ))}
          <span className="palette-hint">{t.paletteHint}</span>
        </div>

        <div className="palette-results" role="listbox">
          {searchError && <div className="error-banner palette-error">{searchError}</div>}
          {loading && !searchError && hits.length === 0 && <div className="palette-empty">{t.searching}</div>}
          {!loading && !searchError && hits.length === 0 && <div className="palette-empty">{t.noResults}</div>}
          {hits.map((hit, idx) => {
            const firstMatch = hit.matches?.[0];
            return (
              <button
                key={hit.path}
                type="button"
                role="option"
                aria-selected={idx === activeIdx}
                className={`palette-hit${idx === activeIdx ? ' active' : ''}`}
                onMouseEnter={() => setActiveIdx(idx)}
                onClick={() => openHit(hit)}
              >
                <div className="palette-hit-top">
                  <FileText size={14} className="tree-file-icon" />
                  <span className="palette-hit-title">{hit.title || hit.path}</span>
                  <span className="palette-hit-path mono">{hit.path}</span>
                  {hit.kind && <span className="badge-subtle">{hit.kind}</span>}
                  {firstMatch && (
                    <span className="badge-subtle">
                      {formatString(t.lineLabel, { n: firstMatch.line })}
                    </span>
                  )}
                </div>
                {(hit.snippet || firstMatch?.text) && (
                  <p className="palette-hit-snippet">
                    {firstMatch?.text || hit.snippet}
                  </p>
                )}
              </button>
            );
          })}
        </div>
      </div>
    </div>
  );
}
