import { useEffect, useMemo, useRef, useState } from 'react';
import { Menu, RotateCcw } from 'lucide-react';
import { api, type GraphNode, type GraphPayload } from '../api/client';
import { formatString, useI18n } from '../i18n/strings';

interface GraphViewProps {
  readOnly: boolean;
  theme: 'light' | 'dark';
  selectedPath: string | null;
  refreshKey?: unknown;
  onOpenNote: (path: string) => void;
  onToggleSidebar: () => void;
}

interface SimNode extends GraphNode {
  x: number;
  y: number;
  vx: number;
  vy: number;
  radius: number;
}

interface Camera {
  x: number;
  y: number;
  scale: number;
}

function folderOf(p: string): string {
  const idx = p.indexOf('/');
  return idx === -1 ? '' : p.slice(0, idx);
}

function nodeColor(kind: string | undefined, selected: boolean, hovered: boolean, dark: boolean): string {
  if (selected || hovered) return dark ? '#2dd4bf' : '#0f766e';
  switch (kind) {
    case 'dc':
    case 'cluster':
    case 'network':
      return dark ? '#60a5fa' : '#2563eb';
    case 'host':
    case 'firewall':
    case 'service':
      return dark ? '#34d399' : '#059669';
    case 'incident':
      return dark ? '#f87171' : '#dc2626';
    case 'decision':
    case 'runbook':
      return dark ? '#fbbf24' : '#d97706';
    default:
      return dark ? '#a8a29e' : '#57534e';
  }
}

export function GraphView({
  readOnly,
  theme,
  selectedPath,
  refreshKey,
  onOpenNote,
  onToggleSidebar,
}: GraphViewProps) {
  const { t } = useI18n();
  const [folder, setFolder] = useState('');
  const [kind, setKind] = useState('');
  const [tag, setTag] = useState('');
  const [includeOrphans, setIncludeOrphans] = useState(true);
  const [payload, setPayload] = useState<GraphPayload | null>(null);
  const [allNodes, setAllNodes] = useState<GraphNode[]>([]);
  const [hoveredPath, setHoveredPath] = useState<string | null>(null);

  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const simNodesRef = useRef<SimNode[]>([]);
  const cameraRef = useRef<Camera>({ x: 0, y: 0, scale: 1 });
  const hoveredRef = useRef<string | null>(null);
  hoveredRef.current = hoveredPath;
  const selectedRef = useRef<string | null>(selectedPath);
  selectedRef.current = selectedPath;
  const themeRef = useRef(theme);
  themeRef.current = theme;
  const onOpenNoteRef = useRef(onOpenNote);
  onOpenNoteRef.current = onOpenNote;
  const drawRef = useRef<(() => void) | null>(null);

  // Load graph data and refresh filter facets whenever the graph reloads.
  useEffect(() => {
    let cancelled = false;
    const audience = readOnly ? undefined : 'private';
    const isUnfiltered = !folder && !kind && !tag && includeOrphans;

    void api
      .getGraph({
        folder: folder || undefined,
        kind: kind || undefined,
        tag: tag || undefined,
        include_orphans: includeOrphans,
        audience,
      })
      .then((res) => {
        if (cancelled) return;
        setPayload(res);
        if (isUnfiltered) {
          setAllNodes(res.nodes ?? []);
        }
      })
      .catch(() => {
        if (!cancelled) setPayload({ nodes: [], edges: [], orphans: [] });
      });

    if (!isUnfiltered) {
      void api
        .getGraph({
          include_orphans: true,
          audience,
        })
        .then((res) => {
          if (!cancelled) setAllNodes(res.nodes ?? []);
        })
        .catch(() => {
          // Ignore facet load errors so filtered graph still renders.
        });
    }

    return () => {
      cancelled = true;
    };
  }, [folder, kind, tag, includeOrphans, readOnly, refreshKey]);

  const facets = useMemo(() => {
    const folders = new Set<string>();
    const kinds = new Set<string>();
    const tags = new Set<string>();
    for (const n of allNodes) {
      const f = folderOf(n.path);
      if (f) folders.add(f);
      if (n.kind) kinds.add(n.kind);
      for (const tg of n.tags ?? []) {
        if (tg) tags.add(tg);
      }
    }
    return {
      folders: Array.from(folders).sort(),
      kinds: Array.from(kinds).sort(),
      tags: Array.from(tags).sort(),
    };
  }, [allNodes]);

  // Simulation + canvas rendering loop.
  useEffect(() => {
    const canvas = canvasRef.current;
    const container = containerRef.current;
    if (!canvas || !container || !payload) return;

    const nodes: SimNode[] = payload.nodes.map((n, idx) => {
      const angle = (idx / Math.max(1, payload.nodes.length)) * Math.PI * 2;
      const spread = 80 + Math.sqrt(idx + 1) * 28;
      const deg = n.in_degree + n.out_degree;
      return {
        ...n,
        x: Math.cos(angle) * spread,
        y: Math.sin(angle) * spread,
        vx: 0,
        vy: 0,
        radius: Math.min(13, 5.5 + Math.sqrt(deg) * 1.6),
      };
    });
    simNodesRef.current = nodes;

    const nodeByPath = new Map<string, SimNode>();
    for (const n of nodes) nodeByPath.set(n.path, n);

    const edges = payload.edges
      .map((e) => ({
        source: nodeByPath.get(e.source),
        target: nodeByPath.get(e.target),
      }))
      .filter((e): e is { source: SimNode; target: SimNode } => Boolean(e.source && e.target));

    let width = container.clientWidth || 800;
    let height = container.clientHeight || 500;
    let draggedNode: SimNode | null = null;
    let isPanning = false;
    let pointerDownPos = { x: 0, y: 0 };
    let lastPointerPos = { x: 0, y: 0 };
    let movedDuringDrag = false;
    let alpha = 1;
    let rafId = 0;

    function screenToWorld(sx: number, sy: number) {
      const cam = cameraRef.current;
      return {
        x: (sx - width / 2 - cam.x) / cam.scale,
        y: (sy - height / 2 - cam.y) / cam.scale,
      };
    }

    function pickNode(sx: number, sy: number): SimNode | null {
      const world = screenToWorld(sx, sy);
      const hitPad = 6 / cameraRef.current.scale;
      for (let i = nodes.length - 1; i >= 0; i--) {
        const n = nodes[i];
        const dx = world.x - n.x;
        const dy = world.y - n.y;
        const r = n.radius + hitPad;
        if (dx * dx + dy * dy <= r * r) {
          return n;
        }
      }
      return null;
    }

    const drawFrame = () => {
      const ctx = canvas.getContext('2d');
      if (!ctx) return;

      const dpr = window.devicePixelRatio || 1;
      const dark = themeRef.current === 'dark';
      const cam = cameraRef.current;
      const hover = hoveredRef.current;
      const selected = selectedRef.current;

      ctx.save();
      ctx.scale(dpr, dpr);
      ctx.fillStyle = dark ? '#111315' : '#f8f7f4';
      ctx.fillRect(0, 0, width, height);

      ctx.translate(width / 2 + cam.x, height / 2 + cam.y);
      ctx.scale(cam.scale, cam.scale);

      // Draw edges
      for (const edge of edges) {
        const highlight =
          hover !== null && (edge.source.path === hover || edge.target.path === hover);
        ctx.beginPath();
        ctx.moveTo(edge.source.x, edge.source.y);
        ctx.lineTo(edge.target.x, edge.target.y);
        ctx.lineWidth = (highlight ? 1.8 : 1) / Math.max(0.6, cam.scale);
        ctx.strokeStyle = highlight
          ? dark
            ? 'rgba(45, 212, 191, 0.85)'
            : 'rgba(15, 118, 110, 0.85)'
          : dark
            ? 'rgba(231, 229, 228, 0.16)'
            : 'rgba(28, 25, 23, 0.16)';
        ctx.stroke();
      }

      // Draw nodes
      for (const n of nodes) {
        const isHover = n.path === hover;
        const isSelected = n.path === selected;
        ctx.beginPath();
        ctx.arc(n.x, n.y, n.radius, 0, Math.PI * 2);
        ctx.fillStyle = nodeColor(n.kind, isSelected, isHover, dark);
        ctx.fill();

        if (isHover || isSelected) {
          ctx.lineWidth = 2 / cam.scale;
          ctx.strokeStyle = dark ? '#e7e5e4' : '#1c1917';
          ctx.stroke();
        }

        if (cam.scale >= 0.72 || isHover || isSelected) {
          ctx.font = `${11 / Math.min(1.3, Math.max(0.8, cam.scale))}px sans-serif`;
          ctx.textAlign = 'center';
          ctx.textBaseline = 'top';
          ctx.fillStyle =
            isHover || isSelected
              ? dark
                ? '#f5f5f4'
                : '#1c1917'
              : dark
                ? 'rgba(231, 229, 228, 0.78)'
                : 'rgba(28, 25, 23, 0.78)';
          ctx.fillText(n.title || n.path, n.x, n.y + n.radius + 4);
        }
      }

      ctx.restore();
    };

    const tick = () => {
      rafId = 0;
      if (alpha > 0.01 && nodes.length > 0) {
        const repulsion = 2200;
        const springK = 0.035;
        const restLen = 96;
        const centerPull = 0.012;

        for (let i = 0; i < nodes.length; i++) {
          const a = nodes[i];
          a.vx += -a.x * centerPull * alpha;
          a.vy += -a.y * centerPull * alpha;
          for (let j = i + 1; j < nodes.length; j++) {
            const b = nodes[j];
            let dx = b.x - a.x;
            let dy = b.y - a.y;
            let distSq = dx * dx + dy * dy;
            if (distSq < 1) {
              dx = 0.5;
              dy = 0.5;
              distSq = 1;
            }
            if (distSq > 90000) continue;
            const force = (repulsion / distSq) * alpha;
            const dist = Math.sqrt(distSq);
            const fx = (dx / dist) * force;
            const fy = (dy / dist) * force;
            a.vx -= fx;
            a.vy -= fy;
            b.vx += fx;
            b.vy += fy;
          }
        }

        for (const edge of edges) {
          const dx = edge.target.x - edge.source.x;
          const dy = edge.target.y - edge.source.y;
          const dist = Math.max(1, Math.sqrt(dx * dx + dy * dy));
          const disp = (dist - restLen) * springK * alpha;
          const fx = (dx / dist) * disp;
          const fy = (dy / dist) * disp;
          edge.source.vx += fx;
          edge.source.vy += fy;
          edge.target.vx -= fx;
          edge.target.vy -= fy;
        }

        for (const n of nodes) {
          if (n === draggedNode) continue;
          n.vx *= 0.84;
          n.vy *= 0.84;
          n.x += n.vx;
          n.y += n.vy;
        }

        alpha *= 0.985;
      }

      drawFrame();

      if ((alpha > 0.01 && nodes.length > 0) || draggedNode !== null || isPanning) {
        rafId = window.requestAnimationFrame(tick);
      }
    };

    const scheduleDraw = () => {
      if (rafId === 0) {
        rafId = window.requestAnimationFrame(tick);
      }
    };
    drawRef.current = scheduleDraw;

    const resize = () => {
      width = container.clientWidth || 800;
      height = container.clientHeight || 500;
      const dpr = window.devicePixelRatio || 1;
      canvas.width = Math.floor(width * dpr);
      canvas.height = Math.floor(height * dpr);
      canvas.style.width = `${width}px`;
      canvas.style.height = `${height}px`;
      scheduleDraw();
    };
    resize();

    const ro = new ResizeObserver(resize);
    ro.observe(container);

    const onPointerDown = (e: PointerEvent) => {
      const rect = canvas.getBoundingClientRect();
      const sx = e.clientX - rect.left;
      const sy = e.clientY - rect.top;
      pointerDownPos = { x: sx, y: sy };
      lastPointerPos = { x: sx, y: sy };
      movedDuringDrag = false;

      const hit = pickNode(sx, sy);
      if (hit) {
        draggedNode = hit;
        alpha = Math.max(alpha, 0.35);
      } else {
        isPanning = true;
      }
      canvas.setPointerCapture(e.pointerId);
      scheduleDraw();
    };

    const onPointerMove = (e: PointerEvent) => {
      const rect = canvas.getBoundingClientRect();
      const sx = e.clientX - rect.left;
      const sy = e.clientY - rect.top;
      const dx = sx - lastPointerPos.x;
      const dy = sy - lastPointerPos.y;
      lastPointerPos = { x: sx, y: sy };

      if (Math.hypot(sx - pointerDownPos.x, sy - pointerDownPos.y) > 4) {
        movedDuringDrag = true;
      }

      if (draggedNode) {
        const cam = cameraRef.current;
        draggedNode.x += dx / cam.scale;
        draggedNode.y += dy / cam.scale;
        draggedNode.vx = 0;
        draggedNode.vy = 0;
        alpha = Math.max(alpha, 0.2);
        scheduleDraw();
      } else if (isPanning) {
        cameraRef.current.x += dx;
        cameraRef.current.y += dy;
        scheduleDraw();
      } else {
        const hit = pickNode(sx, sy);
        const nextHover = hit ? hit.path : null;
        if (nextHover !== hoveredRef.current) {
          setHoveredPath(nextHover);
          scheduleDraw();
        }
        canvas.style.cursor = hit ? 'pointer' : 'grab';
      }
    };

    const resetInteraction = (e: PointerEvent) => {
      draggedNode = null;
      isPanning = false;
      try {
        if (canvas.hasPointerCapture(e.pointerId)) {
          canvas.releasePointerCapture(e.pointerId);
        }
      } catch {
        // Ignore if not captured.
      }
      scheduleDraw();
    };

    const onPointerUp = (e: PointerEvent) => {
      const rect = canvas.getBoundingClientRect();
      const sx = e.clientX - rect.left;
      const sy = e.clientY - rect.top;
      if (!movedDuringDrag) {
        const hit = pickNode(sx, sy);
        if (hit) {
          onOpenNoteRef.current(hit.path);
        }
      }
      resetInteraction(e);
    };

    const onPointerCancel = (e: PointerEvent) => {
      resetInteraction(e);
    };

    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const rect = canvas.getBoundingClientRect();
      const sx = e.clientX - rect.left;
      const sy = e.clientY - rect.top;
      const cam = cameraRef.current;
      const factor = e.deltaY < 0 ? 1.12 : 0.89;
      const nextScale = Math.min(4, Math.max(0.2, cam.scale * factor));
      const worldX = (sx - width / 2 - cam.x) / cam.scale;
      const worldY = (sy - height / 2 - cam.y) / cam.scale;
      cam.scale = nextScale;
      cam.x = sx - width / 2 - worldX * nextScale;
      cam.y = sy - height / 2 - worldY * nextScale;
      scheduleDraw();
    };

    canvas.addEventListener('pointerdown', onPointerDown);
    canvas.addEventListener('pointermove', onPointerMove);
    canvas.addEventListener('pointerup', onPointerUp);
    canvas.addEventListener('pointercancel', onPointerCancel);
    canvas.addEventListener('wheel', onWheel, { passive: false });

    scheduleDraw();

    return () => {
      drawRef.current = null;
      if (rafId !== 0) {
        window.cancelAnimationFrame(rafId);
      }
      ro.disconnect();
      canvas.removeEventListener('pointerdown', onPointerDown);
      canvas.removeEventListener('pointermove', onPointerMove);
      canvas.removeEventListener('pointerup', onPointerUp);
      canvas.removeEventListener('pointercancel', onPointerCancel);
      canvas.removeEventListener('wheel', onWheel);
    };
  }, [payload]);

  useEffect(() => {
    drawRef.current?.();
  }, [theme, selectedPath, hoveredPath]);

  function resetCamera() {
    cameraRef.current = { x: 0, y: 0, scale: 1 };
    drawRef.current?.();
  }

  return (
    <section className="graph-shell">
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
          <h1 className="view-title">{t.graphTitle}</h1>
          {payload && (
            <span className="badge-subtle">
              {formatString(t.graphStats, {
                nodes: payload.nodes.length,
                edges: payload.edges.length,
              })}
            </span>
          )}
        </div>

        <div className="graph-filters">
          <select
            className="select-sm"
            aria-label={t.filterFolder}
            value={folder}
            onChange={(e) => setFolder(e.target.value)}
          >
            <option value="">{`${t.filterFolder}: ${t.allOption}`}</option>
            {facets.folders.map((f) => (
              <option key={f} value={f}>
                {f}
              </option>
            ))}
          </select>

          <select
            className="select-sm"
            aria-label={t.filterKind}
            value={kind}
            onChange={(e) => setKind(e.target.value)}
          >
            <option value="">{`${t.filterKind}: ${t.allOption}`}</option>
            {facets.kinds.map((k) => (
              <option key={k} value={k}>
                {k}
              </option>
            ))}
          </select>

          <select
            className="select-sm"
            aria-label={t.filterTag}
            value={tag}
            onChange={(e) => setTag(e.target.value)}
          >
            <option value="">{`${t.filterTag}: ${t.allOption}`}</option>
            {facets.tags.map((tg) => (
              <option key={tg} value={tg}>
                #{tg}
              </option>
            ))}
          </select>

          <label className="checkbox-inline">
            <input
              type="checkbox"
              checked={includeOrphans}
              onChange={(e) => setIncludeOrphans(e.target.checked)}
            />
            <span>{t.includeOrphans}</span>
          </label>

          <button type="button" className="btn btn-secondary btn-sm" onClick={resetCamera}>
            <RotateCcw size={13} />
            <span>{t.resetZoom}</span>
          </button>
        </div>
      </header>

      <div className="graph-stage" ref={containerRef}>
        <canvas ref={canvasRef} className="graph-canvas" />
        {payload && payload.nodes.length === 0 && (
          <div className="graph-empty-overlay muted-text">{t.graphEmpty}</div>
        )}
        <div className="graph-hint-bar">
          <span>{hoveredPath ? hoveredPath : t.graphHint}</span>
        </div>
      </div>
    </section>
  );
}
