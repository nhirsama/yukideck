import { useEffect, useState } from 'react';
import type { ReorderId } from '@/core/useLiveReorder';

export function useWaterfallColumns(): number {
  const getCols = () => {
    if (typeof window === 'undefined') return 3;
    if (window.innerWidth >= 1024) return 3;
    if (window.innerWidth >= 640) return 2;
    return 1;
  };
  const [cols, setCols] = useState(getCols);
  useEffect(() => {
    const onResize = () => setCols(getCols());
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, []);
  return cols;
}

export function estimateCardWeight(preview: string): number {
  const rawLines = preview.split('\n');
  let visualLines = 0;
  for (const line of rawLines) {
    visualLines += Math.max(1, Math.ceil(line.length / 36));
    if (visualLines >= 10) {
      visualLines = 10;
      break;
    }
  }
  // Base chrome (header + padding + footer) + estimated preview lines
  return 4 + Math.max(1, visualLines);
}

/**
 * Horizontal shortest-column-first waterfall distribution (left-to-right across the top,
 * matching natural reading order). Used on initial load / re-entry / filter or column changes.
 */
export function distributeWaterfallHorizontal<T>(
  items: T[],
  colCount: number,
  getPreview: (item: T) => string,
): T[][] {
  const cols: T[][] = Array.from({ length: colCount }, () => []);
  const heights: number[] = Array.from({ length: colCount }, () => 0);

  for (const item of items) {
    let minIdx = 0;
    for (let i = 1; i < colCount; i++) {
      if (heights[i] < heights[minIdx]) minIdx = i;
    }
    cols[minIdx].push(item);
    heights[minIdx] += estimateCardWeight(getPreview(item));
  }
  return cols;
}

/**
 * Reconciles session-pinned column assignments after drag-drop so cards stay right where dropped
 * without forced cross-column rebalancing until the user re-enters or changes view/sort/filter.
 */
export function reconcilePinnedColumns<
  T extends { id: Id; starred: boolean },
  Id extends ReorderId = T['id'],
>(
  items: T[],
  pinnedColIds: Id[][] | null,
  colCount: number,
  getPreview: (item: T) => string,
): T[][] {
  if (!pinnedColIds || pinnedColIds.length !== colCount) {
    return distributeWaterfallHorizontal(items, colCount, getPreview);
  }
  const byId = new Map(items.map((it) => [it.id, it]));
  const seen = new Set<Id>();
  const cols: T[][] = pinnedColIds.map((colIds) => {
    const col: T[] = [];
    for (const id of colIds) {
      const it = byId.get(id);
      if (it) {
        col.push(it);
        seen.add(id);
      }
    }
    return col;
  });
  const extras = items.filter((it) => !seen.has(it.id));
  if (extras.length > 0 && cols.length > 0) {
    for (const extra of extras.reverse()) {
      if (extra.starred) {
        cols[0].unshift(extra);
      } else {
        const insertAt = cols[0].findIndex((c) => !c.starred);
        if (insertAt === -1) cols[0].push(extra);
        else cols[0].splice(insertAt, 0, extra);
      }
    }
  }
  return cols;
}

/**
 * Exact inverse of horizontal shortest-column-first: sort by (starred DESC, cumulative Y ASC, colIdx ASC).
 */
export function serializeHorizontalWaterfall<
  T extends { id: Id; starred: boolean },
  Id extends ReorderId = T['id'],
>(items: T[], cols: Id[][], getPreview: (item: T) => string): Id[] {
  const byId = new Map(items.map((it) => [it.id, it]));
  const entries: Array<{
    id: Id;
    starred: boolean;
    y: number;
    colIdx: number;
    rowIdx: number;
  }> = [];
  for (let colIdx = 0; colIdx < cols.length; colIdx++) {
    let y = 0;
    const col = cols[colIdx];
    for (let rowIdx = 0; rowIdx < col.length; rowIdx++) {
      const id = col[rowIdx];
      const item = byId.get(id);
      if (!item) continue;
      entries.push({ id, starred: item.starred, y, colIdx, rowIdx });
      y += estimateCardWeight(getPreview(item));
    }
  }
  entries.sort((a, b) => {
    if (a.starred !== b.starred) return a.starred ? -1 : 1;
    if (a.y !== b.y) return a.y - b.y;
    if (a.colIdx !== b.colIdx) return a.colIdx - b.colIdx;
    return a.rowIdx - b.rowIdx;
  });
  return entries.map((e) => e.id);
}
