// Copyright (c) 2022 The Jaeger Authors.
// SPDX-License-Identifier: Apache-2.0
// Based on jaeger-ui v2.22.0 TracePage/TraceFlamegraph/index.tsx.
// Local extension: duration/call-count layout and navigation to every matched frame.
// Compiled by tools/build/build-jaeger-flamegraph.mjs; upstream dependencies are reused.
export default function createTraceFlamegraph(bindings: any) {
const { React, Tooltip, Button, Radio, flamegraph, select, IoHelp, OtelTraceFacade,
  colorGenerator, formatDuration, formatDurationCompact, convertOtelTraceToFlameData,
  generateTableData, FlamegraphToolbar, FlamegraphTable, FlamegraphContextMenu,
  FlamegraphTooltip, VerticalResizer } = bindings;
const { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } = React;
type Microseconds = number;
type ViewMode = 'both' | 'table' | 'flamegraph';

interface ContextMenuState {
  x: number;
  y: number;
  name: string;
}

interface TooltipState {
  x: number;
  y: number;
  name: string;
  value: number;
  count: number;
}

const HIGHLIGHT_COLOR = '#E600E6';

// Smallest gap (px) to leave to the right of the fixed first column when the table is at its
// minimum width, so a sliver of the scrollable columns stays visible.
const TABLE_MIN_GUTTER_PX = 16;

// Layout weights are separate from recorded durations. The virtual total node
// represents no span; every other node contributes its grouped call count.
function layoutTree(node: any, mode: string, id = '0') : any {
  const children = (node.children || []).map((child: any, i: number) => layoutTree(child, mode, `${id}.${i}`));
  const subtreeCount = (id === '0' ? 0 : node.count) + children.reduce((n: number, child: any) => n + child.subtreeCount, 0);
  return { ...node, children, frameId: id, subtreeCount, value: mode === 'calls' ? subtreeCount : node.value };
}

// d3 stores its zoom visibility flags on our input data. Never reuse those flags
// when mounting the complete tree again after collapse or a view-mode change.
function clearZoomFlags(node: any) {
  node.hide = false;
  node.fade = false;
  node.children.forEach(clearZoomFlags);
}

const TraceFlamegraph = ({ trace }: any) => {
  const containerRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<ReturnType<typeof flamegraph> | null>(null);
  const searchActiveRef = useRef(false);
  const zoomedNodeRef = useRef<any>(null);
  const hoveredFrameRef = useRef<Element | null>(null);
  const [widthMode, setWidthMode] = useState('duration');
  const [focusedFrame, setFocusedFrame] = useState<string | null>(null);

  const [viewMode, setViewMode] = useState<ViewMode>('both');
  // Fraction of the content width allotted to the table in "both" mode (rest goes to the chart).
  const [tableWidth, setTableWidth] = useState(0.5);
  // Lower bound for the table fraction, derived from the (fixed) first column's width so the
  // resizer can't shrink the table narrower than the Service & Operation column.
  const [tableMinFraction, setTableMinFraction] = useState(0.2);
  const [searchQuery, setSearchQuery] = useState('');
  const [selectedItem, setSelectedItem] = useState<string | null>(null);
  const [chartZoomed, setChartZoomed] = useState(false);
  const [collapsedRoot, setCollapsedRoot] = useState<any>(null);
  const [contextMenu, setContextMenu] = useState<ContextMenuState | null>(null);
  const [tooltip, setTooltip] = useState<TooltipState | null>(null);

  const otelTrace = trace instanceof OtelTraceFacade ? trace : null;

  const originalFlameData = useMemo(
    () => (otelTrace ? convertOtelTraceToFlameData(otelTrace) : null),
    [otelTrace]
  );
  const fullFlameData = useMemo(() => originalFlameData ? layoutTree(originalFlameData, widthMode) : null,
    [originalFlameData, widthMode]);
  const flameData = collapsedRoot || fullFlameData;
  const nodesById = useMemo(() => {
    const nodes = new Map<string, any>();
    const visit = (node: any) => { nodes.set(node.frameId, node); node.children.forEach(visit); };
    if (fullFlameData) visit(fullFlameData);
    return nodes;
  }, [fullFlameData]);
  const focusedData = (focusedFrame ? nodesById.get(focusedFrame) : null) || collapsedRoot;
  const query = selectedItem || searchQuery;
  const matches = useMemo(() => {
    const result: any[] = [];
    const visit = (node: any) => {
      if (node.frameId !== '0' && query && node.name.toLowerCase().includes(query.toLowerCase())) result.push(node);
      node.children.forEach(visit);
    };
    if (fullFlameData) visit(fullFlameData);
    return result;
  }, [fullFlameData, query]);
  const matchIndex = matches.findIndex((node: any) => node.frameId === focusedFrame);
  const tableData = useMemo(() => (otelTrace ? generateTableData(otelTrace) : []), [otelTrace]);
  const maxSelf = useMemo(() => Math.max(...tableData.map(r => r.self), 1), [tableData]);
  const maxTotal = useMemo(() => Math.max(...tableData.map(r => r.total), 1), [tableData]);

  const isDirty = searchQuery !== '' || selectedItem !== null || chartZoomed || collapsedRoot !== null;
  const showChart = viewMode === 'flamegraph' || viewMode === 'both';
  const showTable = viewMode === 'table' || viewMode === 'both';

  useEffect(() => {
    if (!showChart) {
      setContextMenu(null);
      setTooltip(null);
    }
  }, [showChart]);

  useEffect(() => {
    if (!containerRef.current || !flameData || !showChart) return;

    setChartZoomed(false);
    zoomedNodeRef.current = null;
    hoveredFrameRef.current = null;
    setTooltip(null);

    const container = containerRef.current;
    container.innerHTML = '';
    clearZoomFlags(flameData);

    const rootFrameColor =
      getComputedStyle(container).getPropertyValue('--border-strongest').trim() || '#ccc';
    const rootValue = flameData.duration ?? flameData.value;
    const chart = flamegraph()
      .width(container.clientWidth || 800)
      .cellHeight(18)
      .inverted(true)
      .sort(false)
      .selfValue(false)
      .transitionDuration(300)
      .onClick((d: any) => {
        const isRoot = !d.parent;
        setChartZoomed(!isRoot);
        zoomedNodeRef.current = isRoot ? null : d.data;
        setFocusedFrame(isRoot ? null : d.data.frameId);
      })
      .setColorMapper((d: any, _originalColor: string) => {
        if (d.highlight) return HIGHLIGHT_COLOR;
        if (!d || !d.data || !d.data.serviceName) return rootFrameColor;
        const { serviceName } = d.data;
        if (searchActiveRef.current) {
          // Dim via color-mix over the token rather than resolving to numbers: the
          // chart only redraws when its own data or search changes, so a resolved
          // value would keep the previous theme's color after a theme switch.
          return `color-mix(in srgb, ${colorGenerator.getColorByKey(serviceName)} 30%, transparent)`;
        }
        return colorGenerator.getColorByKey(serviceName);
      })
      .getName((d: any) => {
        if (!d || !d.data) return '';
        const duration = d.data.duration ?? d.data.value;
        const pct = rootValue > 0 ? ((duration / rootValue) * 100).toFixed(2) : '0';
        const dur = formatDurationCompact(duration as Microseconds);
        const count = d.data.frameId === '0' ? `${d.data.subtreeCount} spans` : `${d.data.count} calls`;
        return widthMode === 'calls' ? `${d.data.name} (${count}; ${dur})` : `${d.data.name} (${pct}%, ${dur})`;
      })
      .setLabelHandler((d: any) => {
        if (!d || !d.data) return '';
        const duration = d.data.duration ?? d.data.value;
        const pct = rootValue > 0 ? ((duration / rootValue) * 100).toFixed(2) : '0';
        const dur = formatDuration(duration as Microseconds);
        const count = d.data.frameId === '0' ? `${d.data.subtreeCount} spans` : `${d.data.count} calls`;
        return widthMode === 'calls' ? `${d.data.name} (${count}; ${dur})` : `${d.data.name} (${pct}%, ${dur})`;
      })
      .setSearchMatch((d: any, term: string) => {
        if (!term || !d?.data?.name) return false;
        return d.data.name.toLowerCase().includes(term.toLowerCase());
      });

    chartRef.current = chart;
    select(container).datum(flameData).call(chart);

    const svgEl = container.querySelector('svg');
    if (svgEl) {
      svgEl.addEventListener('contextmenu', (e: MouseEvent) => {
        const target = (e.target as Element).closest('g.frame');
        if (!target) return;
        e.preventDefault();
        const name = (target as any).__data__?.data?.name || '';
        setContextMenu({ x: e.clientX, y: e.clientY, name });
        setTooltip(null);
      });
      svgEl.addEventListener('mousemove', (e: MouseEvent) => {
        const target = (e.target as Element).closest('g.frame');
        if (!target) {
          if (hoveredFrameRef.current) {
            hoveredFrameRef.current = null;
            setTooltip(null);
          }
          return;
        }
        if (target === hoveredFrameRef.current) return;
        hoveredFrameRef.current = target;
        const d3Data = (target as any).__data__;
        const name = d3Data?.data?.name || '';
        const value = d3Data?.data?.duration ?? d3Data?.data?.value ?? 0;
        const count = d3Data?.data?.frameId === '0' ? d3Data.data.subtreeCount : d3Data?.data?.count || 1;
        setTooltip({ x: e.clientX, y: e.clientY, name, value, count });
      });
      svgEl.addEventListener('mouseleave', () => {
        hoveredFrameRef.current = null;
        setTooltip(null);
      });
    }

    return () => {
      chartRef.current = null;
      chart.destroy();
    };
  }, [flameData, showChart, viewMode]);

  // Re-fit the chart to its new width after the split is dragged (onChange fires once, on drag end).
  useEffect(() => {
    if (!showChart || !chartRef.current || !containerRef.current || !flameData) return;
    chartRef.current.width(containerRef.current.clientWidth || 800);
    select(containerRef.current).datum(flameData).call(chartRef.current);
  }, [tableWidth, showChart, flameData]);

  useEffect(() => {
    const query = selectedItem || searchQuery;
    searchActiveRef.current = Boolean(query);
    if (!chartRef.current) return;
    if (query) {
      chartRef.current.search(query);
    } else {
      chartRef.current.clear();
    }
  }, [searchQuery, selectedItem, viewMode, flameData, tableWidth]);

  // Navigate the hierarchy, including frames culled by d3 because their time
  // width is <1px or zero. Reapply focus after resizing/rebuilding the chart.
  useEffect(() => {
    if (!focusedFrame || !chartRef.current || !containerRef.current) return;
    const root = select(containerRef.current).datum();
    const node = root?.descendants?.().find((d: any) => d.data.frameId === focusedFrame);
    if (!node || node.data.value <= 0) return;
    // d3 sets hidden branches' computed value to zero after zoom. Reset the
    // full tree before crossing branches; recorded/layout values stay intact.
    chartRef.current.resetZoom();
    chartRef.current.zoomTo(node);
    zoomedNodeRef.current = node.data;
    setChartZoomed(Boolean(node.parent));
  }, [focusedFrame, flameData, viewMode, tableWidth]);

  const navigateMatch = (direction: number) => {
    if (!matches.length) return;
    const index = matchIndex < 0 ? (direction > 0 ? 0 : matches.length - 1)
      : (matchIndex + direction + matches.length) % matches.length;
    const node = matches[index];
    setCollapsedRoot(null);
    // A zero-time frame has no area in a time graph. Show its calls without
    // manufacturing a duration, and visibly update the selected width mode.
    if (node.value <= 0) setWidthMode('calls');
    setFocusedFrame(node.frameId);
  };

  const changeWidthMode = (mode: string) => {
    setCollapsedRoot(null);
    setFocusedFrame(null);
    setWidthMode(mode);
  };

  // Keep the resizer's minimum tied to the fixed first column's width, recomputing on layout
  // changes (mode switch, data change, window resize). Without this the table could be dragged
  // narrower than the pinned column, making the horizontal scroll behave erratically.
  useLayoutEffect(() => {
    if (viewMode !== 'both') return undefined;
    const measure = () => {
      const content = contentRef.current;
      if (!content) return;
      const contentW = content.clientWidth;
      const firstCol = content.querySelector<HTMLElement>('.Flamegraph-content--table thead th');
      const colW = firstCol ? firstCol.getBoundingClientRect().width : 0;
      if (contentW > 0 && colW > 0) {
        setTableMinFraction(Math.min(0.6, (colW + TABLE_MIN_GUTTER_PX) / contentW));
      }
    };
    measure();
    window.addEventListener('resize', measure);
    return () => window.removeEventListener('resize', measure);
  }, [viewMode, tableData]);

  // Clamp the current split into the allowed range whenever the minimum changes.
  useEffect(() => {
    setTableWidth(w => Math.min(0.8, Math.max(tableMinFraction, w)));
  }, [tableMinFraction]);

  const showFullTrace = useCallback(() => {
    setFocusedFrame(null);
    setChartZoomed(false);
    setCollapsedRoot(null);
    zoomedNodeRef.current = null;
    if (chartRef.current) chartRef.current.resetZoom();
  }, []);

  const handleReset = useCallback(() => {
    showFullTrace();
    setSearchQuery('');
    setSelectedItem(null);
    if (chartRef.current) {
      chartRef.current.clear();
    }
  }, [showFullTrace]);

  const handleCollapseAbove = useCallback(() => {
    setFocusedFrame(null);
    if (zoomedNodeRef.current) {
      setCollapsedRoot(zoomedNodeRef.current);
      zoomedNodeRef.current = null;
    }
    setChartZoomed(false);
  }, []);

  const handleRowClick = useCallback((name: string) => {
    showFullTrace();
    setSelectedItem(prev => (prev === name ? null : name));
  }, [showFullTrace]);

  const handleSearchChange = useCallback((query: string) => {
    showFullTrace();
    setSearchQuery(query);
    setSelectedItem(null);
  }, [showFullTrace]);

  const handleContextMenuClose = useCallback(() => {
    setContextMenu(null);
  }, []);

  const handleCopyName = useCallback(() => {
    if (contextMenu) {
      const rawName = contextMenu.name.replace(/\s*\([^)]*%,\s*[^)]*\)\s*$/, '');
      navigator.clipboard?.writeText(rawName).catch(() => {});
    }
    setContextMenu(null);
  }, [contextMenu]);

  const handleHighlightSimilar = useCallback(() => {
    showFullTrace();
    if (contextMenu) {
      const rawName = contextMenu.name.replace(/\s*\([^)]*%,\s*[^)]*\)\s*$/, '');
      setSelectedItem(rawName);
      setSearchQuery('');
    }
    setContextMenu(null);
  }, [contextMenu, showFullTrace]);

  if (!otelTrace) {
    return (
      <div className="Flamegraph-wrapper" data-testid="flamegraph-wrapper">
        <div data-testid="flamegraph-empty">No data</div>
      </div>
    );
  }

  return (
    <div className="Flamegraph-wrapper" data-testid="flamegraph-wrapper">
      <FlamegraphToolbar
        viewMode={viewMode}
        onViewModeChange={setViewMode}
        searchQuery={searchQuery}
        onSearchChange={handleSearchChange}
        onReset={handleReset}
        isDirty={isDirty}
        chartZoomed={chartZoomed}
        onCollapseAbove={handleCollapseAbove}
        showChart={showChart}
      />
      {showChart && (
        <div data-testid="flamegraph-navigation" style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 12, padding: '8px 16px', borderBottom: '1px solid var(--border-strong)' }}>
          <span>Width:</span>
          <Radio.Group size="small" value={widthMode} onChange={(event: any) => changeWidthMode(event.target.value)} aria-label="Flamegraph width">
            <Radio.Button value="duration" data-testid="flamegraph-width-duration">Duration</Radio.Button>
            <Radio.Button value="calls" data-testid="flamegraph-width-calls">Calls</Radio.Button>
          </Radio.Group>
          <Button size="small" disabled={!matches.length} onClick={() => navigateMatch(-1)} data-testid="flamegraph-previous-match">Previous match</Button>
          <Button size="small" disabled={!matches.length} onClick={() => navigateMatch(1)} data-testid="flamegraph-next-match">Next match</Button>
          <output aria-live="polite" data-testid="flamegraph-match-position">
            {query ? `${matchIndex < 0 ? 0 : matchIndex + 1} / ${matches.length} matching groups` : 'Search or select an operation to zoom to its calls'}
          </output>
          <Button size="small" disabled={!chartZoomed && !collapsedRoot} onClick={showFullTrace} data-testid="flamegraph-show-full">Show full trace</Button>
          <output aria-live="polite" data-testid="flamegraph-scope">
            {focusedData
              ? `Focused branch · ${focusedData.subtreeCount.toLocaleString()} / ${fullFlameData.subtreeCount.toLocaleString()} recorded spans`
              : `Full trace · ${fullFlameData?.subtreeCount.toLocaleString()} recorded spans`}
          </output>
        </div>
      )}
      <div className="Flamegraph-content" data-view-mode={viewMode} ref={contentRef}>
        {showTable && (
          <div
            className="Flamegraph-content--table"
            style={
              viewMode === 'both'
                ? { flex: `0 0 ${tableWidth * 100}%`, maxWidth: `${tableWidth * 100}%` }
                : undefined
            }
          >
            <FlamegraphTable
              data={tableData}
              searchQuery={searchQuery}
              selectedItem={selectedItem}
              onRowClick={handleRowClick}
              maxSelf={maxSelf}
              maxTotal={maxTotal}
            />
          </div>
        )}
        {viewMode === 'both' && (
          <VerticalResizer min={tableMinFraction} max={0.8} position={tableWidth} onChange={setTableWidth} />
        )}
        {showChart && (
          <div className="Flamegraph-content--chart-wrapper">
            <div className="Flamegraph-content--chart-caption">
              {widthMode === 'calls'
                ? 'Width = calls in each subtree. Parents also count as calls, so children need not fill their width.'
                : 'Width = aggregate duration. Blank areas can be time without recorded child spans; short calls may be subpixel.'}
              <Tooltip
                trigger={['hover', 'focus']}
                title={
                  <span>
                    {widthMode === 'calls' && <p>Calls includes zero-duration spans. Every recorded span contributes one count, including parents; the remaining width below a parent represents its own calls. Table and tooltip durations are unchanged.</p>}
                    This flamegraph aggregates spans by service and operation, summing their durations. It
                    answers &quot;how much total work does this request generate?&quot; — useful for spotting
                    N+1 calls, redundant operations, and disproportionately expensive subtrees.
                    <br />
                    <br />
                    Parallel spans are summed, so frame widths may exceed the parent span&apos;s wall-clock
                    duration. For latency analysis (&quot;why is this request slow?&quot;), use the Timeline
                    view with critical path highlighting.
                    <br />
                    <br />
                    A branch ends where no child spans were recorded. Time without child spans can include
                    application code, waiting, or uninstrumented libraries; the trace cannot identify those
                    missing details. This is not a complete PHP function profile.
                  </span>
                }
              >
                <span
                  className="Flamegraph-content--chart-help"
                  role="button"
                  tabIndex={0}
                  aria-label="Flamegraph explanation"
                >
                  <IoHelp />
                </span>
              </Tooltip>
            </div>
            <div className="Flamegraph-content--chart" ref={containerRef} data-testid="flamegraph-chart" />
          </div>
        )}
      </div>
      {contextMenu && (
        <FlamegraphContextMenu
          x={contextMenu.x}
          y={contextMenu.y}
          onReset={() => {
            handleReset();
            setContextMenu(null);
          }}
          onCollapseAbove={() => {
            handleCollapseAbove();
            setContextMenu(null);
          }}
          onCopyName={handleCopyName}
          onHighlightSimilar={handleHighlightSimilar}
          onClose={handleContextMenuClose}
          isDirty={isDirty}
          chartZoomed={chartZoomed}
        />
      )}
      {tooltip && !contextMenu && (
        <FlamegraphTooltip
          x={tooltip.x}
          y={tooltip.y}
          name={tooltip.name}
          value={tooltip.value}
          count={tooltip.count}
          rootValue={flameData?.duration ?? flameData?.value ?? 1}
        />
      )}
    </div>
  );
};

return TraceFlamegraph;
}
