import type React from 'react';
import {
  AlertTriangle,
  Check,
  Clock,
  Copy,
  GripVertical,
  MoreHorizontal,
  Pencil,
  Star,
  Trash2,
} from 'lucide-react';
import { Tooltip } from '@/components/Tooltip';
import type { LiveReorderItemProps, ReorderId } from '@/core/useLiveReorder';
import { formatBytes, formatRelativeTime, type ViewMode } from '../api';
import { ExpiryBadge } from './ExpiryBadge';

export interface ClipboardDisplayItem<Id extends ReorderId = ReorderId> {
  id: Id;
  preview: string;
  charCount: number | null;
  byteSize: number | null;
  starred: boolean;
  updatedAt: string;
  expiresAt: string;
  pending?: boolean;
  corrupted?: boolean;
}

interface ActionBarProps<Id extends ReorderId> {
  item: ClipboardDisplayItem<Id>;
  compact?: boolean;
  isCopied: boolean;
  menuOpen: boolean;
  menuRef?: React.Ref<HTMLDivElement>;
  disabled?: boolean;
  onToggleStar: () => void;
  onCopy: () => void;
  onEdit: () => void;
  onToggleMenu: () => void;
  onOpenExpiry: () => void;
  onDelete: () => void;
}

export function ClipboardItemActionBar<Id extends ReorderId>({
  item,
  compact = false,
  isCopied,
  menuOpen,
  menuRef,
  disabled = false,
  onToggleStar,
  onCopy,
  onEdit,
  onToggleMenu,
  onOpenExpiry,
  onDelete,
}: ActionBarProps<Id>) {
  const isPending = Boolean(item.pending) || disabled;
  const isCorrupted = Boolean(item.corrupted);

  return (
    <div
      className={`flex items-center gap-0.5 shrink-0 ${compact ? '' : 'justify-end'}`}
      onClick={(e) => e.stopPropagation()}
    >
      <Tooltip content={item.starred ? '取消星标' : '星标置顶'}>
        <button
          type="button"
          disabled={isPending}
          onClick={onToggleStar}
          className={`yd-btn-icon ${
            item.starred ? 'text-amber-500 hover:bg-amber-50 hover:text-amber-600' : ''
          }`}
          aria-label={item.starred ? '取消星标' : '星标置顶'}
        >
          <Star className={`h-3.5 w-3.5 ${item.starred ? 'fill-amber-400' : ''}`} />
        </button>
      </Tooltip>

      <Tooltip content={isCorrupted ? '密文无法解密' : isCopied ? '已复制' : '复制全文'}>
        <button
          type="button"
          disabled={isCorrupted}
          onClick={onCopy}
          className={`yd-btn-icon ${
            isCopied ? 'text-emerald-600 hover:bg-emerald-50 hover:text-emerald-700' : ''
          }`}
          aria-label="复制全文"
        >
          {isCopied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
        </button>
      </Tooltip>

      <Tooltip content={isCorrupted ? '密文损坏无法编辑' : '编辑'}>
        <button
          type="button"
          disabled={isPending || isCorrupted}
          onClick={onEdit}
          className="yd-btn-icon"
          aria-label="编辑"
        >
          <Pencil className="h-3.5 w-3.5" />
        </button>
      </Tooltip>

      <div className="relative" ref={menuOpen ? menuRef : undefined}>
        <Tooltip content="更多操作" disabled={menuOpen || isPending}>
          <button
            type="button"
            disabled={isPending}
            onClick={onToggleMenu}
            className="yd-btn-icon"
            aria-label="更多操作"
          >
            <MoreHorizontal className="h-3.5 w-3.5" />
          </button>
        </Tooltip>

        {menuOpen && (
          <div className="absolute right-0 mt-1.5 w-36 rounded-xl border border-zinc-200/90 bg-white py-1 shadow-lg z-30">
            <button
              type="button"
              onClick={onOpenExpiry}
              className="w-full px-3 py-1.5 text-left text-xs text-zinc-700 hover:bg-zinc-50 flex items-center gap-2"
            >
              <Clock className="h-3.5 w-3.5 text-sky-500 shrink-0" />
              更改到期时间
            </button>
            <div className="my-1 border-t border-zinc-100" />
            <button
              type="button"
              onClick={onDelete}
              className="w-full px-3 py-1.5 text-left text-xs text-red-600 hover:bg-red-50 flex items-center gap-2"
            >
              <Trash2 className="h-3.5 w-3.5 shrink-0" />
              删除
            </button>
          </div>
        )}
      </div>
    </div>
  );
}

function formatSizeMeta(charCount: number | null, byteSize: number | null): string {
  if (charCount === null || byteSize === null) return '密文损坏';
  return `${charCount} 字 · ${formatBytes(byteSize)}`;
}

interface ItemCardProps<Id extends ReorderId> {
  item: ClipboardDisplayItem<Id>;
  itemProps: LiveReorderItemProps;
  canDrag: boolean;
  isDragging: boolean;
  isPlaceholder: boolean;
  isOtherGroup: boolean;
  onOpen: () => void;
  actionBar: React.ReactNode;
}

export function ClipboardItemCard<Id extends ReorderId>({
  item,
  itemProps,
  canDrag,
  isDragging,
  isPlaceholder,
  isOtherGroup,
  onOpen,
  actionBar,
}: ItemCardProps<Id>) {
  return (
    <div
      {...itemProps}
      onClick={() => {
        if (!item.corrupted) onOpen();
      }}
      className={`relative flex flex-col justify-between gap-3 p-4 ${
        isPlaceholder
          ? 'rounded-xl border-2 border-dashed border-sky-300 bg-sky-50/50 shadow-none'
          : `${isDragging ? 'yd-card' : 'yd-card-interactive'} ${
              item.corrupted ? 'cursor-default' : 'cursor-pointer'
            } ${isOtherGroup ? 'opacity-55' : ''}`
      }`}
    >
      <div
        className={`flex flex-col justify-between gap-3 ${
          isPlaceholder ? 'pointer-events-none select-none opacity-20' : ''
        }`}
      >
        {/* Preview Body */}
        <div className="space-y-2 min-w-0">
          <div className="flex items-center justify-between gap-2 text-[11px] text-zinc-400">
            <div className="flex items-center gap-1.5 min-w-0">
              {canDrag && (
                <Tooltip content="拖拽调整顺序" disabled={isDragging}>
                  <div
                    data-drag-handle="true"
                    className="cursor-grab text-zinc-300 hover:text-zinc-500 active:cursor-grabbing shrink-0"
                    onClick={(e) => e.stopPropagation()}
                  >
                    <GripVertical className="h-3.5 w-3.5" />
                  </div>
                </Tooltip>
              )}
              {item.starred && <span className="yd-badge yd-badge-amber">星标</span>}
              <span className="truncate">{formatRelativeTime(item.updatedAt)}</span>
            </div>
            <span className={`font-mono shrink-0 ${item.corrupted ? 'text-red-500' : ''}`}>
              {formatSizeMeta(item.charCount, item.byteSize)}
            </span>
          </div>

          {item.corrupted ? (
            <div className="flex items-start gap-2 rounded-lg border border-red-200/75 bg-red-50/60 px-3 py-2.5 text-xs text-red-600">
              <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>密文校验失败，无法解密该条目。你可通过右下角菜单删除此条记录。</span>
            </div>
          ) : (
            <pre className="line-clamp-10 whitespace-pre-wrap break-words font-mono text-[13px] leading-relaxed text-zinc-800">
              {item.preview || '（空白文本）'}
            </pre>
          )}
        </div>

        {/* Card Footer */}
        <div className="flex items-center justify-between gap-2 border-t border-zinc-100 pt-2.5">
          <ExpiryBadge expiresAt={item.expiresAt} />
          {actionBar}
        </div>
      </div>
    </div>
  );
}

export function ClipboardItemListRow<Id extends ReorderId>({
  item,
  itemProps,
  canDrag,
  isDragging,
  isPlaceholder,
  isOtherGroup,
  onOpen,
  actionBar,
}: ItemCardProps<Id>) {
  return (
    <div
      {...itemProps}
      onClick={() => {
        if (!item.corrupted) onOpen();
      }}
      className={`p-3.5 sm:p-4 flex flex-col sm:flex-row sm:items-start justify-between gap-2.5 sm:gap-4 ${
        isPlaceholder
          ? 'rounded-xl border-2 border-dashed border-sky-300 bg-sky-50/50 shadow-none'
          : `${isDragging ? 'yd-card' : 'yd-card-interactive'} ${
              item.corrupted ? 'cursor-default' : 'cursor-pointer'
            } ${isOtherGroup ? 'opacity-55' : ''}`
      }`}
    >
      <div
        className={`min-w-0 flex-1 space-y-1.5 ${
          isPlaceholder ? 'pointer-events-none select-none opacity-20' : ''
        }`}
      >
        <div className="flex items-start gap-2">
          {canDrag && (
            <Tooltip content="拖拽调整顺序" disabled={isDragging}>
              <div
                data-drag-handle="true"
                className="mt-0.5 cursor-grab text-zinc-300 hover:text-zinc-500 active:cursor-grabbing shrink-0"
                onClick={(e) => e.stopPropagation()}
              >
                <GripVertical className="h-4 w-4" />
              </div>
            </Tooltip>
          )}
          {item.corrupted ? (
            <div className="flex items-center gap-1.5 text-xs text-red-600 flex-1 min-w-0 py-0.5">
              <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
              <span>密文校验失败，无法解密（可删除清理）</span>
            </div>
          ) : (
            <pre className="line-clamp-3 whitespace-pre-wrap break-words font-mono text-[13px] leading-relaxed text-zinc-800 flex-1 min-w-0">
              {item.preview || '（空白文本）'}
            </pre>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-zinc-500">
          {item.starred && <span className="yd-badge yd-badge-amber">星标</span>}
          <ExpiryBadge expiresAt={item.expiresAt} />
          <span
            className={`yd-badge font-mono ${
              item.corrupted ? 'yd-badge-red' : 'yd-badge-neutral'
            }`}
          >
            {formatSizeMeta(item.charCount, item.byteSize)}
          </span>
          <span className="text-zinc-400 ml-0.5">
            更新于 {formatRelativeTime(item.updatedAt)}
          </span>
        </div>
      </div>

      <div
        className={`flex items-center justify-end sm:justify-start shrink-0 pt-2 border-t border-zinc-100 sm:pt-0 sm:border-0 ${
          isPlaceholder ? 'pointer-events-none select-none opacity-20' : ''
        }`}
      >
        {actionBar}
      </div>
    </div>
  );
}

export function ClipboardDragPreview<Id extends ReorderId>({
  item,
  viewMode,
}: {
  item: ClipboardDisplayItem<Id>;
  viewMode: ViewMode;
}) {
  if (viewMode === 'card') {
    return (
      <div className="flex flex-col justify-between gap-3 rounded-xl border border-sky-300 bg-white p-4 shadow-[0_14px_34px_rgba(14,165,233,0.18)] ring-2 ring-sky-200/80 scale-[1.015]">
        <div className="space-y-2 min-w-0">
          <div className="flex items-center justify-between gap-2 text-[11px] text-zinc-400">
            <div className="flex items-center gap-1.5 min-w-0">
              <GripVertical className="h-3.5 w-3.5 shrink-0 text-sky-500" />
              {item.starred && <span className="yd-badge yd-badge-amber">星标</span>}
              <span className="truncate">{formatRelativeTime(item.updatedAt)}</span>
            </div>
            <span className="font-mono shrink-0">
              {formatSizeMeta(item.charCount, item.byteSize)}
            </span>
          </div>
          <pre className="line-clamp-10 whitespace-pre-wrap break-words font-mono text-[13px] leading-relaxed text-zinc-800">
            {item.corrupted ? '（密文校验失败）' : item.preview || '（空白文本）'}
          </pre>
        </div>
        <div className="flex items-center justify-between gap-2 border-t border-zinc-100 pt-2.5">
          <ExpiryBadge expiresAt={item.expiresAt} />
          <span className="text-[11px] font-medium text-sky-500">松手放置</span>
        </div>
      </div>
    );
  }

  return (
    <div className="flex items-start justify-between gap-4 rounded-xl border border-sky-300 bg-white/95 p-3.5 sm:p-4 shadow-[0_14px_34px_rgba(14,165,233,0.18)] ring-2 ring-sky-200/80 backdrop-blur scale-[1.01]">
      <div className="min-w-0 flex-1 space-y-1.5">
        <div className="flex items-start gap-2">
          <GripVertical className="mt-0.5 h-4 w-4 shrink-0 text-sky-500" />
          <pre className="line-clamp-3 whitespace-pre-wrap break-words font-mono text-[13px] leading-relaxed text-zinc-800 flex-1 min-w-0">
            {item.corrupted ? '（密文校验失败）' : item.preview || '（空白文本）'}
          </pre>
        </div>
        <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-zinc-500">
          {item.starred && <span className="yd-badge yd-badge-amber">星标</span>}
          <ExpiryBadge expiresAt={item.expiresAt} />
          <span className="yd-badge yd-badge-neutral font-mono">
            {formatSizeMeta(item.charCount, item.byteSize)}
          </span>
        </div>
      </div>
      <span className="shrink-0 text-[11px] font-medium text-sky-500">松手放置</span>
    </div>
  );
}
