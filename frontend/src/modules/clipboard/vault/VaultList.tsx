import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import {
  ArrowDownWideNarrow,
  ArrowLeft,
  ArrowUpNarrowWide,
  KeyRound,
  LayoutGrid,
  List,
  LockKeyhole,
  MoreHorizontal,
  Plus,
  RefreshCw,
  Search,
  Star,
  X,
} from 'lucide-react';
import { LoadingState } from '@/components/LoadingState';
import { Select } from '@/components/Select';
import { Tooltip } from '@/components/Tooltip';
import { useToast } from '@/components/Toast';
import { useIsTouchDevice } from '@/core/responsive';
import { renderDragOverlay, useLiveReorder, useSerialReorder } from '@/core/useLiveReorder';
import {
  SORT_OPTIONS,
  copyTextToClipboard,
  formatBytes,
  utf8ByteLength,
  type SortBy,
  type SortDir,
  type ViewMode,
} from '../api';
import type { VaultItem } from '../api.gen';
import {
  ClipboardDragPreview,
  ClipboardItemActionBar,
  ClipboardItemCard,
  ClipboardItemListRow,
  type ClipboardDisplayItem,
} from '../components/ClipboardItemViews';
import { ConfirmModal } from '../components/ConfirmModal';
import { ExpiryModal } from '../components/ExpiryModal';
import {
  reconcilePinnedColumns,
  serializeHorizontalWaterfall,
  useWaterfallColumns,
} from '../components/waterfall';
import { vaultApi } from './api';
import { decryptText, encryptText } from './crypto';
import { VAULT_ROOT, getErrorMessage, type VaultWorkspaceProps } from './shared';

const SORT_SELECT_OPTIONS = SORT_OPTIONS.map((o) => ({
  value: o.value,
  label: `排序：${o.label}`,
}));

interface VaultEntry extends Omit<VaultItem, 'sealed'> {
  text: string | null;
  preview: string;
  charCount: number | null;
  byteSize: number | null;
}

function buildEntry(meta: Omit<VaultItem, 'sealed'>, text: string | null): VaultEntry {
  if (text === null) {
    return {
      ...meta,
      text: null,
      preview: '',
      charCount: null,
      byteSize: null,
    };
  }
  return {
    ...meta,
    text,
    preview: text.length > 600 ? text.slice(0, 600) : text,
    charCount: Array.from(text).length,
    byteSize: utf8ByteLength(text),
  };
}

function toDisplayItem(entry: VaultEntry): ClipboardDisplayItem<string> {
  return {
    id: entry.id,
    preview: entry.preview,
    charCount: entry.charCount,
    byteSize: entry.byteSize,
    starred: entry.starred,
    updatedAt: entry.updated_at,
    expiresAt: entry.expires_at,
    corrupted: entry.text === null,
  };
}

function sortEntries(entries: VaultEntry[], sortBy: SortBy, sortDir: SortDir): VaultEntry[] {
  const asc = sortDir === 'asc';
  return [...entries].sort((a, b) => {
    if (a.starred !== b.starred) return a.starred ? -1 : 1;
    let cmp = 0;
    if (sortBy === 'manual') {
      cmp = a.sort_order - b.sort_order;
    } else if (sortBy === 'created_at') {
      cmp = Date.parse(a.created_at) - Date.parse(b.created_at);
    } else if (sortBy === 'expires_at') {
      cmp = Date.parse(a.expires_at) - Date.parse(b.expires_at);
    } else {
      cmp = Date.parse(a.updated_at) - Date.parse(b.updated_at);
    }
    if (cmp !== 0) return asc ? cmp : -cmp;
    const createdCmp = Date.parse(b.created_at) - Date.parse(a.created_at);
    if (createdCmp !== 0) return createdCmp;
    return a.id.localeCompare(b.id);
  });
}

interface VaultListProps extends VaultWorkspaceProps {
  onChangePassword: () => void;
  onLock: () => void;
}

export function VaultList({
  box,
  secret,
  maxBytes,
  onChangePassword,
  onLock,
}: VaultListProps) {
  const navigate = useNavigate();
  const { showToast } = useToast();
  const isTouch = useIsTouchDevice();
  const colCount = useWaterfallColumns();

  const [entries, setEntries] = useState<VaultEntry[]>([]);
  const [searchInput, setSearchInput] = useState('');
  const [starredOnly, setStarredOnly] = useState(false);
  const [sortBy, setSortBy] = useState<SortBy>('manual');
  const [sortDir, setSortDir] = useState<SortDir>('asc');
  const [viewMode, setViewMode] = useState<ViewMode>('card');
  const [refreshTick, setRefreshTick] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [openMenuId, setOpenMenuId] = useState<string | null>(null);
  const [headerMenuOpen, setHeaderMenuOpen] = useState(false);
  const [expiryTarget, setExpiryTarget] = useState<VaultEntry | null>(null);
  const [expirySaving, setExpirySaving] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<VaultEntry | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [pasting, setPasting] = useState(false);
  const [pinnedColIds, setPinnedColIds] = useState<string[][] | null>(null);

  const liveRef = useRef(false);
  const menuRef = useRef<HTMLDivElement | null>(null);
  const headerMenuRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    liveRef.current = true;
    return () => {
      liveRef.current = false;
    };
  }, []);

  // Close popovers on outside click.
  useEffect(() => {
    const onDocClick = (e: MouseEvent) => {
      const target = e.target as Node;
      if (menuRef.current && !menuRef.current.contains(target)) {
        setOpenMenuId(null);
      }
      if (headerMenuRef.current && !headerMenuRef.current.contains(target)) {
        setHeaderMenuOpen(false);
      }
    };
    document.addEventListener('mousedown', onDocClick);
    return () => document.removeEventListener('mousedown', onDocClick);
  }, []);

  // Fetch cursor-paginated ciphertext and decrypt progressively in-memory.
  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError('');
    setEntries([]);

    void (async () => {
      let cursor = '';
      while (!controller.signal.aborted) {
        const page = await vaultApi.page(box, cursor, controller.signal);
        if (page.items.length === 0) break;
        const rows = await Promise.all(
          page.items.map(async ({ sealed, ...meta }) => {
            // Keep damaged entries independently deletable instead of aborting the whole list.
            const plain = await decryptText(secret, box, meta.id, sealed).catch(() => null);
            return buildEntry(meta, plain);
          }),
        );
        if (controller.signal.aborted) return;
        setEntries((prev) => [...prev, ...rows]);
        cursor = rows[rows.length - 1].id;
      }
    })()
      .catch((err) => {
        if (!controller.signal.aborted) setError(getErrorMessage(err));
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });

    return () => controller.abort();
  }, [box, secret, refreshTick]);

  // Automatically remove expired entries from in-memory state when their deadline passes.
  useEffect(() => {
    if (entries.length === 0) return;
    const earliest = entries.reduce((min, row) => Math.min(min, Date.parse(row.expires_at)), Infinity);
    if (!Number.isFinite(earliest)) return;
    const delay = Math.min(2_147_483_647, Math.max(0, earliest - Date.now() + 1));
    const timer = window.setTimeout(() => {
      const now = Date.now();
      setEntries((prev) => prev.filter((row) => Date.parse(row.expires_at) > now));
    }, delay);
    return () => window.clearTimeout(timer);
  }, [entries]);

  const orderedEntries = useMemo(
    () => sortEntries(entries, sortBy, sortDir),
    [entries, sortBy, sortDir],
  );

  const normalizedQuery = searchInput.trim().toLowerCase();
  const hasFilters = Boolean(normalizedQuery) || starredOnly;

  const visibleEntries = useMemo(
    () =>
      orderedEntries.filter(
        (row) =>
          (!starredOnly || row.starred) &&
          (!normalizedQuery || (row.text !== null && row.text.toLowerCase().includes(normalizedQuery))),
      ),
    [orderedEntries, starredOnly, normalizedQuery],
  );

  const canDrag = !isTouch && sortBy === 'manual' && sortDir === 'asc' && !hasFilters && !loading;

  // Reset pinned columns whenever filter, sort, or column count changes.
  useEffect(() => {
    setPinnedColIds(null);
  }, [normalizedQuery, starredOnly, sortBy, sortDir, colCount]);

  const handleReorder = useSerialReorder<string>(
    (ids) => vaultApi.reorder(box, ids),
    {
      onOptimistic: (ids) => {
        const orderMap = new Map(ids.map((id, idx) => [id, idx]));
        setEntries((prev) =>
          prev.map((it) =>
            orderMap.has(it.id) ? { ...it, sort_order: orderMap.get(it.id)! } : it,
          ),
        );
      },
      onError: (err) => {
        showToast(err.message, 'error');
        setRefreshTick((n) => n + 1);
      },
      onDrained: () => {},
    },
  );

  const baseWaterfallColumns = useMemo(
    () => reconcilePinnedColumns(visibleEntries, pinnedColIds, colCount, (it) => it.preview),
    [visibleEntries, colCount, pinnedColIds],
  );

  const serializeColumns = useCallback(
    (cols: string[][]): string[] =>
      serializeHorizontalWaterfall(visibleEntries, cols, (it) => it.preview),
    [visibleEntries],
  );

  const handleCommitWaterfall = useCallback(
    (cols: string[][], orderedIds: string[], orderChanged: boolean) => {
      setPinnedColIds(cols);
      if (orderChanged) {
        handleReorder(orderedIds);
      }
    },
    [handleReorder],
  );

  const reorder = useLiveReorder({
    items: visibleEntries,
    enabled: canDrag,
    layout: viewMode === 'card' ? 'waterfall' : 'list',
    columns: baseWaterfallColumns,
    serializeColumns,
    onCommitColumns: handleCommitWaterfall,
    getGroup: (item) => item.starred,
    onCommit: handleReorder,
  });

  const waterfallColumns = reorder.orderedColumns;

  const handleCopyEntry = useCallback(
    async (entry: VaultEntry, toastText = '已复制到剪贴板') => {
      if (entry.text === null) return;
      try {
        await copyTextToClipboard(entry.text);
        setCopiedId(entry.id);
        showToast(toastText);
        window.setTimeout(() => {
          setCopiedId((cur) => (cur === entry.id ? null : cur));
        }, 1500);
      } catch (err) {
        showToast(getErrorMessage(err), 'error');
      }
    },
    [showToast],
  );

  const handleToggleStar = async (entry: VaultEntry) => {
    const nextStarred = !entry.starred;
    setPinnedColIds(null);
    setEntries((prev) =>
      prev.map((it) => (it.id === entry.id ? { ...it, starred: nextStarred } : it)),
    );
    try {
      const updated = await vaultApi.patch(box, entry.id, { starred: nextStarred });
      if (!liveRef.current) return;
      setEntries((prev) =>
        prev.map((it) =>
          it.id === entry.id
            ? { ...it, starred: updated.starred, expires_at: updated.expires_at }
            : it,
        ),
      );
    } catch (err) {
      if (!liveRef.current) return;
      setEntries((prev) =>
        prev.map((it) => (it.id === entry.id ? { ...it, starred: entry.starred } : it)),
      );
      showToast(getErrorMessage(err), 'error');
    }
  };

  const handleUpdateExpiry = async (iso: string) => {
    if (!expiryTarget) return;
    setExpirySaving(true);
    try {
      const updated = await vaultApi.patch(box, expiryTarget.id, { expires_at: iso });
      if (!liveRef.current) return;
      setEntries((prev) =>
        prev.map((it) =>
          it.id === expiryTarget.id ? { ...it, expires_at: updated.expires_at } : it,
        ),
      );
      setExpiryTarget(null);
      showToast('已更新到期时间');
    } catch (err) {
      if (liveRef.current) showToast(getErrorMessage(err), 'error');
    } finally {
      if (liveRef.current) setExpirySaving(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget || deleting) return;
    setDeleting(true);
    try {
      await vaultApi.remove(box, deleteTarget.id);
      if (!liveRef.current) return;
      setEntries((prev) => prev.filter((it) => it.id !== deleteTarget.id));
      setDeleteTarget(null);
      showToast('已删除');
    } catch (err) {
      if (liveRef.current) showToast(getErrorMessage(err), 'error');
    } finally {
      if (liveRef.current) setDeleting(false);
    }
  };

  // Global Ctrl/Cmd+V quick encrypted create when not typing in an input or modal.
  const handlePasteCreate = useCallback(
    async (text: string) => {
      if (pasting) return;
      const bytes = utf8ByteLength(text);
      if (bytes > maxBytes) {
        showToast(
          `粘贴内容超出限制（当前 ${formatBytes(bytes)}，上限 ${formatBytes(maxBytes)}）`,
          'error',
        );
        return;
      }
      setPasting(true);
      try {
        const id = crypto.randomUUID();
        const sealed = await encryptText(secret, box, id, text);
        if (!liveRef.current) return;
        const saved = await vaultApi.save(box, id, sealed, 0);
        if (!liveRef.current) return;
        const { sealed: _discard, ...meta } = saved;
        setEntries((prev) => [buildEntry(meta, text), ...prev]);
        showToast('已加密保存至末影箱');
      } catch (err) {
        if (liveRef.current) showToast(getErrorMessage(err), 'error');
      } finally {
        if (liveRef.current) setPasting(false);
      }
    },
    [pasting, maxBytes, secret, box, showToast],
  );

  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (expiryTarget || deleteTarget) return;
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.isContentEditable)
      ) {
        return;
      }
      const text = e.clipboardData?.getData('text/plain');
      if (!text) return;
      e.preventDefault();
      void handlePasteCreate(text);
    };
    window.addEventListener('paste', onPaste);
    return () => window.removeEventListener('paste', onPaste);
  }, [expiryTarget, deleteTarget, handlePasteCreate]);

  // Global Ctrl/Cmd+C copies the most recently updated decrypted entry when nothing is selected.
  const latestEntriesRef = useRef<VaultEntry[]>(visibleEntries);
  latestEntriesRef.current = visibleEntries;

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (expiryTarget || deleteTarget) return;
      if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey) return;
      if (e.key.toLowerCase() !== 'c') return;

      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.tagName === 'SELECT' ||
          target.isContentEditable)
      ) {
        return;
      }

      const selection = window.getSelection()?.toString();
      if (selection && selection.length > 0) return;

      const candidates = latestEntriesRef.current.filter((it) => it.text !== null && it.text !== '');
      if (candidates.length === 0) return;

      let latest = candidates[0];
      let latestTs = Date.parse(latest.updated_at);
      for (let i = 1; i < candidates.length; i++) {
        const ts = Date.parse(candidates[i].updated_at);
        if (ts > latestTs) {
          latest = candidates[i];
          latestTs = ts;
        }
      }

      e.preventDefault();
      void handleCopyEntry(latest, '已复制最新末影箱内容');
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [expiryTarget, deleteTarget, handleCopyEntry]);

  const renderActionBar = (entry: VaultEntry, compact = false) => (
    <ClipboardItemActionBar
      item={toDisplayItem(entry)}
      compact={compact}
      isCopied={copiedId === entry.id}
      menuOpen={openMenuId === entry.id}
      menuRef={menuRef}
      onToggleStar={() => void handleToggleStar(entry)}
      onCopy={() => void handleCopyEntry(entry)}
      onEdit={() => navigate(`${VAULT_ROOT}/${entry.id}`)}
      onToggleMenu={() => setOpenMenuId(openMenuId === entry.id ? null : entry.id)}
      onOpenExpiry={() => {
        setOpenMenuId(null);
        setExpiryTarget(entry);
      }}
      onDelete={() => {
        setOpenMenuId(null);
        setDeleteTarget(entry);
      }}
    />
  );

  return (
    <div className="space-y-5 pb-16">
      {/* Header (mirrors ClipboardPage) */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <h1 className="yd-page-title">末影箱</h1>
          <Tooltip content="端到端加密已解锁，正文仅在当前标签页解密，离开或刷新后自动锁定">
            <span className="inline-flex items-center gap-1.5 rounded-full border border-zinc-200/80 bg-white px-2.5 py-0.5 text-[11px] text-zinc-500">
              <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
              端到端加密
            </span>
          </Tooltip>
        </div>

        <div className="flex items-center gap-2">
          <span className="hidden xl:inline text-xs text-zinc-400">
            Ctrl+V 粘贴加密 · Ctrl+C 复制最新 · 上限 {formatBytes(maxBytes)}
          </span>

          <Tooltip content="锁定并返回普通剪切板">
            <Link to="/clipboard" className="yd-btn-secondary h-9 px-3.5">
              <ArrowLeft className="h-3.5 w-3.5" />
              返回剪切板
            </Link>
          </Tooltip>

          <div className="relative" ref={headerMenuRef}>
            <Tooltip content="安全设置" disabled={headerMenuOpen}>
              <button
                type="button"
                onClick={() => setHeaderMenuOpen((v) => !v)}
                className="yd-btn-secondary h-9 px-2.5"
                aria-label="末影箱安全设置"
              >
                <MoreHorizontal className="h-4 w-4" />
              </button>
            </Tooltip>

            {headerMenuOpen && (
              <div className="absolute right-0 mt-1.5 w-40 rounded-xl border border-zinc-200/90 bg-white py-1 shadow-lg z-30">
                <button
                  type="button"
                  onClick={() => {
                    setHeaderMenuOpen(false);
                    onChangePassword();
                  }}
                  className="w-full px-3 py-1.5 text-left text-xs text-zinc-700 hover:bg-zinc-50 flex items-center gap-2"
                >
                  <KeyRound className="h-3.5 w-3.5 text-sky-500 shrink-0" />
                  修改主密码
                </button>
                <div className="my-1 border-t border-zinc-100" />
                <button
                  type="button"
                  onClick={() => {
                    setHeaderMenuOpen(false);
                    onLock();
                  }}
                  className="w-full px-3 py-1.5 text-left text-xs text-zinc-700 hover:bg-zinc-50 flex items-center gap-2"
                >
                  <LockKeyhole className="h-3.5 w-3.5 text-zinc-400 shrink-0" />
                  立即锁定
                </button>
              </div>
            )}
          </div>

          <button
            type="button"
            onClick={() => navigate(`${VAULT_ROOT}/new`)}
            className="yd-btn-primary h-9 px-3.5"
          >
            <Plus className="h-3.5 w-3.5" />
            新建文本
          </button>
        </div>
      </div>

      {/* Filter & Sort Toolbar (exact twin of ClipboardPage) */}
      <div className="yd-card p-3 flex flex-wrap items-center gap-2.5">
        {/* Local-only Search Input (no persistent search history) */}
        <div className="relative flex-1 min-w-[200px]">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-zinc-400" />
          <input
            type="text"
            value={searchInput}
            autoComplete="off"
            onChange={(e) => setSearchInput(e.target.value)}
            placeholder="在本机搜索正文关键词..."
            className="yd-input-sm w-full pl-8 pr-7"
          />
          {searchInput && (
            <button
              type="button"
              onClick={() => setSearchInput('')}
              className="absolute right-1.5 top-1/2 -translate-y-1/2 rounded p-1 text-zinc-400 hover:text-zinc-600"
              aria-label="清空搜索"
            >
              <X className="h-3 w-3" />
            </button>
          )}
        </div>

        {/* All / Starred segment */}
        <div className="yd-segment">
          <button
            type="button"
            onClick={() => setStarredOnly(false)}
            className={`yd-segment-btn ${!starredOnly ? 'yd-segment-active' : 'yd-segment-idle'}`}
          >
            全部
          </button>
          <button
            type="button"
            onClick={() => setStarredOnly(true)}
            className={`yd-segment-btn inline-flex items-center gap-1 ${
              starredOnly ? 'yd-segment-active' : 'yd-segment-idle'
            }`}
          >
            <Star className="h-3 w-3" />
            星标
          </button>
        </div>

        {/* Sort selector + direction */}
        <div className="flex items-center gap-1">
          <div className="w-36">
            <Select
              value={sortBy}
              onChange={(val) => {
                const nextSort = val as SortBy;
                const defaultDir: SortDir =
                  nextSort === 'manual' || nextSort === 'expires_at' ? 'asc' : 'desc';
                setSortBy(nextSort);
                setSortDir(defaultDir);
              }}
              options={SORT_SELECT_OPTIONS}
              size="sm"
            />
          </div>
          <Tooltip content={sortDir === 'asc' ? '当前升序，点击切换降序' : '当前降序，点击切换升序'}>
            <button
              type="button"
              onClick={() => setSortDir((d) => (d === 'asc' ? 'desc' : 'asc'))}
              className="yd-btn-secondary px-2 py-1.5"
              aria-label="切换排序方向"
            >
              {sortDir === 'asc' ? (
                <ArrowUpNarrowWide className="h-3.5 w-3.5" />
              ) : (
                <ArrowDownWideNarrow className="h-3.5 w-3.5" />
              )}
            </button>
          </Tooltip>
        </div>

        {/* Card / List view switch */}
        <div className="yd-segment">
          <Tooltip content="卡片视图">
            <button
              type="button"
              onClick={() => setViewMode('card')}
              className={`yd-segment-btn px-2 ${viewMode === 'card' ? 'yd-segment-active' : 'yd-segment-idle'}`}
              aria-label="卡片视图"
            >
              <LayoutGrid className="h-3.5 w-3.5" />
            </button>
          </Tooltip>
          <Tooltip content="列表视图">
            <button
              type="button"
              onClick={() => setViewMode('list')}
              className={`yd-segment-btn px-2 ${viewMode === 'list' ? 'yd-segment-active' : 'yd-segment-idle'}`}
              aria-label="列表视图"
            >
              <List className="h-3.5 w-3.5" />
            </button>
          </Tooltip>
        </div>

        {/* Manual refresh (Vault does not subscribe to SSE) */}
        <Tooltip content="刷新密文列表">
          <button
            type="button"
            disabled={loading}
            onClick={() => setRefreshTick((n) => n + 1)}
            className="yd-btn-secondary px-2 py-1.5"
            aria-label="刷新密文列表"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </button>
        </Tooltip>
      </div>

      {error && (
        <div role="alert" className="yd-notice-error flex items-center justify-between gap-2">
          <span>{error}</span>
          <button
            type="button"
            onClick={() => setRefreshTick((n) => n + 1)}
            className="yd-btn-secondary py-1 text-xs shrink-0"
          >
            重试
          </button>
        </div>
      )}

      {/* Content List / Cards */}
      {loading && entries.length === 0 ? (
        <LoadingState label="正在加载并解密末影箱..." variant="section" />
      ) : visibleEntries.length === 0 ? (
        <div className="yd-empty p-10 space-y-2">
          <p className="text-sm text-zinc-500">
            {hasFilters ? '当前筛选下没有匹配的私密文本。' : '末影箱还是空的。'}
          </p>
          <p className="text-xs text-zinc-400">
            {hasFilters
              ? '尝试调整搜索关键词或切换回「全部」。'
              : '点击右上角「新建文本」，或直接按 Ctrl+V 粘贴文字即可端到端加密保存（默认保留 30 天）。'}
          </p>
          {hasFilters && (
            <button
              type="button"
              onClick={() => {
                setSearchInput('');
                setStarredOnly(false);
              }}
              className="yd-btn-secondary mt-2"
            >
              清除筛选
            </button>
          )}
        </div>
      ) : viewMode === 'card' ? (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3 items-start">
          {waterfallColumns.map((colItems, colIdx) => (
            <div
              key={colIdx}
              {...reorder.getColumnProps(colIdx)}
              className="flex flex-col gap-3 min-w-0 min-h-[120px]"
            >
              {colItems.map((entry) => (
                <ClipboardItemCard
                  key={entry.id}
                  item={toDisplayItem(entry)}
                  itemProps={reorder.getItemProps(entry)}
                  canDrag={canDrag}
                  isDragging={reorder.isDragging}
                  isPlaceholder={reorder.activeId === entry.id}
                  isOtherGroup={
                    reorder.isDragging &&
                    reorder.activeGroup !== null &&
                    entry.starred !== reorder.activeGroup
                  }
                  onOpen={() => navigate(`${VAULT_ROOT}/${entry.id}`)}
                  actionBar={renderActionBar(entry)}
                />
              ))}
            </div>
          ))}
        </div>
      ) : (
        <div className="space-y-2">
          {reorder.orderedItems.map((entry) => (
            <ClipboardItemListRow
              key={entry.id}
              item={toDisplayItem(entry)}
              itemProps={reorder.getItemProps(entry)}
              canDrag={canDrag}
              isDragging={reorder.isDragging}
              isPlaceholder={reorder.activeId === entry.id}
              isOtherGroup={
                reorder.isDragging &&
                reorder.activeGroup !== null &&
                entry.starred !== reorder.activeGroup
              }
              onOpen={() => navigate(`${VAULT_ROOT}/${entry.id}`)}
              actionBar={renderActionBar(entry, true)}
            />
          ))}
        </div>
      )}

      {/* Live Drag Overlay */}
      {renderDragOverlay(reorder.overlay, reorder.overlayRef, (entry) => (
        <ClipboardDragPreview item={toDisplayItem(entry)} viewMode={viewMode} />
      ))}

      {/* Expiry Modal */}
      <ExpiryModal
        open={expiryTarget !== null}
        currentExpiresAt={expiryTarget?.expires_at ?? ''}
        saving={expirySaving}
        onClose={() => setExpiryTarget(null)}
        onConfirm={(iso) => void handleUpdateExpiry(iso)}
      />

      {/* Delete Confirmation Modal */}
      <ConfirmModal
        open={deleteTarget !== null}
        title="删除末影箱文本"
        description="删除后该条密文将从服务器永久移除且无法恢复，确定继续吗？"
        confirmLabel="确认删除"
        danger
        busy={deleting}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => void handleConfirmDelete()}
      />
    </div>
  );
}
