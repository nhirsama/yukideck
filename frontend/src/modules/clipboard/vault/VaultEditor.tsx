import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useBlocker, useNavigate, type BlockerFunction } from 'react-router-dom';
import {
  AlertTriangle,
  ArrowLeft,
  Check,
  Clock,
  Columns2,
  Copy,
  Download,
  Eye,
  LockKeyhole,
  Maximize2,
  Minimize2,
  MoreHorizontal,
  Pencil,
  RefreshCw,
  Save,
  Star,
  Trash2,
} from 'lucide-react';
import { useAuth } from '@/core/auth';
import { ApiError } from '@/core/api';
import { LoadingState } from '@/components/LoadingState';
import { Tooltip } from '@/components/Tooltip';
import { useToast } from '@/components/Toast';
import { copyTextToClipboard, formatBytes, utf8ByteLength } from '../api';
import type { VaultPatch } from '../api.gen';
import { CodeMirrorEditor } from '../components/CodeMirrorEditor';
import { ConfirmModal } from '../components/ConfirmModal';
import { ExpiryBadge } from '../components/ExpiryBadge';
import { ExpiryModal } from '../components/ExpiryModal';
import { MarkdownPreview } from '../components/MarkdownPreview';
import { vaultApi } from './api';
import { decryptText, encryptText } from './crypto';
import {
  VAULT_DEFAULT_TTL_MS,
  VAULT_LARGE_DEBOUNCE_BYTES,
  VAULT_ROOT,
  getErrorMessage,
  type VaultWorkspaceProps,
} from './shared';

type EditorViewMode = 'edit' | 'split' | 'preview';
type SyncStatus =
  | 'idle'
  | 'draft'
  | 'dirty'
  | 'saving'
  | 'saved'
  | 'conflict'
  | 'expired'
  | 'oversize'
  | 'error';

const UUID_V4_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

export function VaultEditor({
  box,
  secret,
  id: rawId,
  maxBytes,
}: VaultWorkspaceProps & { id: string }) {
  const navigate = useNavigate();
  const { guardLogout } = useAuth();
  const { showToast } = useToast();

  const isNewRoute = rawId === 'new';
  const validItemId = !isNewRoute && UUID_V4_RE.test(rawId) ? rawId : null;

  const [itemId, setItemId] = useState<string | null>(validItemId);
  const [content, setContent] = useState('');
  const [externalSyncKey, setExternalSyncKey] = useState(0);
  const [starred, setStarred] = useState(false);
  const [expiresAt, setExpiresAt] = useState<string>(() =>
    new Date(Date.now() + VAULT_DEFAULT_TTL_MS).toISOString(),
  );
  const [viewMode, setViewMode] = useState<EditorViewMode>('edit');
  const [isFullscreen, setIsFullscreen] = useState(false);
  const [syncStatus, setSyncStatus] = useState<SyncStatus>(isNewRoute ? 'draft' : 'idle');
  const [errorMessage, setErrorMessage] = useState('');
  const [copied, setCopied] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const [expiryOpen, setExpiryOpen] = useState(false);
  const [metaSaving, setMetaSaving] = useState(false);
  const [initialLoading, setInitialLoading] = useState(!isNewRoute);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [reloadTick, setReloadTick] = useState(0);
  const [copyingDraft, setCopyingDraft] = useState(false);
  const [leaving, setLeaving] = useState(false);

  // Clean YukiDeck confirmation modals (replacing native confirm dialogs)
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [cloudReloadConfirmOpen, setCloudReloadConfirmOpen] = useState(false);
  const [cloudReloading, setCloudReloading] = useState(false);
  const [leaveConfirmOpen, setLeaveConfirmOpen] = useState(false);

  // Refs for race-free serialized encrypted autosave
  const itemIdRef = useRef<string | null>(validItemId);
  const draftRef = useRef('');
  const savedRef = useRef('');
  const versionRef = useRef(0);
  const starredRef = useRef(false);
  const expiresAtRef = useRef(expiresAt);
  const customExpiryPendingRef = useRef(false);
  const liveRef = useRef(false);
  const blockedRef = useRef(false);
  const inFlightRef = useRef<Promise<boolean> | null>(null);
  const timerRef = useRef<number | null>(null);
  const menuRef = useRef<HTMLDivElement | null>(null);

  itemIdRef.current = itemId;
  starredRef.current = starred;
  expiresAtRef.current = expiresAt;

  useEffect(() => {
    liveRef.current = true;
    return () => {
      liveRef.current = false;
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };
  }, []);

  // Close more menu on outside click.
  useEffect(() => {
    const onDocClick = (e: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        setMenuOpen(false);
      }
    };
    document.addEventListener('mousedown', onDocClick);
    return () => document.removeEventListener('mousedown', onDocClick);
  }, []);

  // Lock page scroll while web-fullscreen overlay is active; Esc exits when no modal/search panel is open.
  useEffect(() => {
    if (!isFullscreen) return;
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      if (expiryOpen || deleteConfirmOpen || cloudReloadConfirmOpen || leaveConfirmOpen) return;
      if (document.querySelector('.cm-search')) return;
      setIsFullscreen(false);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      document.body.style.overflow = prevOverflow;
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [isFullscreen, expiryOpen, deleteConfirmOpen, cloudReloadConfirmOpen, leaveConfirmOpen]);

  // Load existing encrypted item or initialize draft on route change.
  useEffect(() => {
    if (isNewRoute) {
      setItemId(null);
      itemIdRef.current = null;
      setContent('');
      draftRef.current = '';
      savedRef.current = '';
      versionRef.current = 0;
      setStarred(false);
      starredRef.current = false;
      const defExp = new Date(Date.now() + VAULT_DEFAULT_TTL_MS).toISOString();
      setExpiresAt(defExp);
      expiresAtRef.current = defExp;
      customExpiryPendingRef.current = false;
      blockedRef.current = false;
      setSyncStatus('draft');
      setErrorMessage('');
      setLoadError(null);
      setReloadTick(0);
      setInitialLoading(false);
      setExternalSyncKey((k) => k + 1);
      return;
    }

    // If we just created this item in-place from /clipboard/vault/new, keep live state without flicker.
    if (validItemId !== null && itemIdRef.current === validItemId && versionRef.current > 0 && reloadTick === 0) {
      setInitialLoading(false);
      return;
    }

    if (validItemId === null) {
      setLoadError('无效的末影箱条目标识');
      setInitialLoading(false);
      return;
    }

    let current = true;
    setInitialLoading(true);
    setLoadError(null);
    setErrorMessage('');

    void (async () => {
      const item = await vaultApi.get(box, validItemId);
      const plain = await decryptText(secret, box, validItemId, item.sealed);
      if (!current) return;
      setItemId(item.id);
      itemIdRef.current = item.id;
      versionRef.current = item.version;
      draftRef.current = plain;
      savedRef.current = plain;
      blockedRef.current = false;
      customExpiryPendingRef.current = false;
      setContent(plain);
      setStarred(item.starred);
      starredRef.current = item.starred;
      setExpiresAt(item.expires_at);
      expiresAtRef.current = item.expires_at;
      setSyncStatus('saved');
      setExternalSyncKey((k) => k + 1);
      setInitialLoading(false);
    })().catch((err) => {
      if (!current) return;
      setLoadError(err instanceof ApiError ? err.message : '密文校验失败，无法解密打开该条目');
      setInitialLoading(false);
    });

    return () => {
      current = false;
    };
  }, [box, secret, isNewRoute, validItemId, reloadTick]);

  const flush = useCallback((): Promise<boolean> => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    if (inFlightRef.current) return inFlightRef.current;
    if (blockedRef.current) return Promise.resolve(false);

    const run = async (): Promise<boolean> => {
      try {
        while (liveRef.current) {
          const snapshot = draftRef.current;
          const curId = itemIdRef.current;

          if (curId === null && snapshot.length === 0) {
            setSyncStatus('draft');
            return true;
          }
          if (curId !== null && snapshot === savedRef.current) {
            break;
          }

          if (utf8ByteLength(snapshot) > maxBytes) {
            setSyncStatus('oversize');
            return false;
          }

          setSyncStatus('saving');
          setErrorMessage('');

          if (curId === null) {
            const nextId = crypto.randomUUID();
            const sealed = await encryptText(secret, box, nextId, snapshot);
            if (!liveRef.current) return false;
            let row = await vaultApi.save(box, nextId, sealed, 0);
            if (!liveRef.current) return false;

            // Apply starred / custom expiry chosen before initial save.
            const pendingPatch: VaultPatch = {};
            if (starredRef.current) pendingPatch.starred = true;
            if (customExpiryPendingRef.current) pendingPatch.expires_at = expiresAtRef.current;
            if (pendingPatch.starred !== undefined || pendingPatch.expires_at !== undefined) {
              try {
                row = await vaultApi.patch(box, nextId, pendingPatch);
              } catch {
                // Keep saved item even if optional metadata patch fails.
              }
            }
            if (!liveRef.current) return false;

            setItemId(row.id);
            itemIdRef.current = row.id;
            versionRef.current = row.version;
            savedRef.current = snapshot;
            customExpiryPendingRef.current = false;
            setStarred(row.starred);
            setExpiresAt(row.expires_at);
            expiresAtRef.current = row.expires_at;
            navigate(`${VAULT_ROOT}/${row.id}`, { replace: true });
          } else {
            const sealed = await encryptText(secret, box, curId, snapshot);
            if (!liveRef.current) return false;
            const row = await vaultApi.save(box, curId, sealed, versionRef.current);
            if (!liveRef.current) return false;
            versionRef.current = row.version;
            savedRef.current = snapshot;
            setStarred(row.starred);
            setExpiresAt(row.expires_at);
            expiresAtRef.current = row.expires_at;
          }
        }

        if (liveRef.current) {
          setSyncStatus(itemIdRef.current === null ? 'draft' : 'saved');
        }
        return true;
      } catch (err) {
        if (liveRef.current) {
          if (err instanceof ApiError && err.status === 409) {
            blockedRef.current = true;
            setSyncStatus('conflict');
          } else {
            const msg = getErrorMessage(err);
            setErrorMessage(msg);
            setSyncStatus('error');
            showToast(msg, 'error');
          }
        }
        return false;
      }
    };

    const promise = run().finally(() => {
      inFlightRef.current = null;
    });
    inFlightRef.current = promise;
    return promise;
  }, [box, secret, maxBytes, navigate, showToast]);

  const hasUnsaved = useCallback(() => {
    if (inFlightRef.current !== null) return true;
    if (itemIdRef.current === null) return draftRef.current.length > 0;
    return draftRef.current !== savedRef.current;
  }, []);

  // Guard logout: attempt encrypted flush before logging out.
  useEffect(
    () =>
      guardLogout(async () => {
        if (!hasUnsaved()) return true;
        return (await flush()) || window.confirm('修改尚未加密保存，确定放弃修改并退出账号？');
      }),
    [guardLogout, hasUnsaved, flush],
  );

  // Guard in-app navigation (sidebar / Back / header link): flush first, fallback to clean modal.
  const blocker = useBlocker(
    useCallback<BlockerFunction>(
      ({ currentLocation, nextLocation }) => {
        if (currentLocation.pathname === nextLocation.pathname) return false;
        // Allow in-place replacement from /clipboard/vault/new -> /clipboard/vault/<created-id>.
        if (
          currentLocation.pathname === `${VAULT_ROOT}/new` &&
          itemIdRef.current !== null &&
          nextLocation.pathname === `${VAULT_ROOT}/${itemIdRef.current}`
        ) {
          return false;
        }
        return hasUnsaved();
      },
      [hasUnsaved],
    ),
  );

  useEffect(() => {
    if (blocker.state !== 'blocked') return;
    let active = true;
    setLeaving(true);
    void flush().then((ok) => {
      if (!active) return;
      if (ok) {
        blocker.proceed();
      } else {
        setLeaving(false);
        setLeaveConfirmOpen(true);
      }
    });
    return () => {
      active = false;
    };
  }, [blocker, flush]);

  // Warn before closing browser tab if unsaved changes exist.
  useEffect(() => {
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      if (hasUnsaved()) {
        e.preventDefault();
        e.returnValue = '';
      }
    };
    window.addEventListener('beforeunload', onBeforeUnload);
    return () => window.removeEventListener('beforeunload', onBeforeUnload);
  }, [hasUnsaved]);

  // Live expiry countdown while item is open.
  useEffect(() => {
    if (!itemId) return;
    const deadline = Date.parse(expiresAt);
    if (!Number.isFinite(deadline)) return;
    let timeout: number | null = null;

    const check = () => {
      const remaining = deadline - Date.now();
      if (remaining > 0) {
        timeout = window.setTimeout(check, Math.min(remaining + 1, 2_147_483_647));
        return;
      }
      if (hasUnsaved()) {
        if (timerRef.current !== null) {
          window.clearTimeout(timerRef.current);
          timerRef.current = null;
        }
        blockedRef.current = true;
        setSyncStatus('expired');
      } else {
        showToast('该末影箱条目已到期');
        navigate(VAULT_ROOT, { replace: true });
      }
    };

    check();
    return () => {
      if (timeout !== null) window.clearTimeout(timeout);
    };
  }, [itemId, expiresAt, hasUnsaved, navigate, showToast]);

  const handleEditorChange = useCallback(
    (nextText: string) => {
      setContent(nextText);
      draftRef.current = nextText;

      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }

      const bytes = utf8ByteLength(nextText);
      if (bytes > maxBytes) {
        setSyncStatus('oversize');
        return;
      }

      if (itemIdRef.current === null && nextText.length === 0) {
        setSyncStatus('draft');
        return;
      }

      if (blockedRef.current) return;

      setSyncStatus('dirty');
      const debounceMs = bytes > VAULT_LARGE_DEBOUNCE_BYTES ? 800 : 350;
      timerRef.current = window.setTimeout(() => {
        timerRef.current = null;
        void flush();
      }, debounceMs);
    },
    [flush, maxBytes],
  );

  const handleSaveAsNew = async () => {
    const snapshot = draftRef.current;
    if (utf8ByteLength(snapshot) > maxBytes) {
      showToast('文本超过服务器大小上限', 'error');
      return;
    }
    setCopyingDraft(true);
    try {
      const nextId = crypto.randomUUID();
      const sealed = await encryptText(secret, box, nextId, snapshot);
      if (!liveRef.current) return;
      const row = await vaultApi.save(box, nextId, sealed, 0);
      if (!liveRef.current) return;
      setItemId(row.id);
      itemIdRef.current = row.id;
      versionRef.current = row.version;
      savedRef.current = snapshot;
      blockedRef.current = false;
      setStarred(row.starred);
      setExpiresAt(row.expires_at);
      expiresAtRef.current = row.expires_at;
      setReloadTick(0);
      setSyncStatus('saved');
      showToast('已另存为新的加密条目');
      navigate(`${VAULT_ROOT}/${row.id}`, { replace: true });
    } catch (err) {
      if (liveRef.current) showToast(getErrorMessage(err), 'error');
    } finally {
      if (liveRef.current) setCopyingDraft(false);
    }
  };

  const handleConfirmCloudReload = async () => {
    const curId = itemIdRef.current;
    if (!curId || cloudReloading) return;
    setCloudReloading(true);
    try {
      const row = await vaultApi.get(box, curId);
      const plain = await decryptText(secret, box, curId, row.sealed);
      if (!liveRef.current) return;
      versionRef.current = row.version;
      draftRef.current = plain;
      savedRef.current = plain;
      blockedRef.current = false;
      setContent(plain);
      setStarred(row.starred);
      setExpiresAt(row.expires_at);
      expiresAtRef.current = row.expires_at;
      setSyncStatus('saved');
      setExternalSyncKey((k) => k + 1);
      setCloudReloadConfirmOpen(false);
      showToast('已加载云端最新版本');
    } catch (err) {
      if (liveRef.current) showToast(getErrorMessage(err), 'error');
    } finally {
      if (liveRef.current) setCloudReloading(false);
    }
  };

  const handleToggleStar = async () => {
    const prev = starred;
    const next = !prev;
    setStarred(next);
    starredRef.current = next;
    if (!itemIdRef.current) return;
    try {
      const row = await vaultApi.patch(box, itemIdRef.current, { starred: next });
      if (liveRef.current) setStarred(row.starred);
    } catch (err) {
      if (liveRef.current) {
        setStarred(prev);
        starredRef.current = prev;
        showToast(getErrorMessage(err), 'error');
      }
    }
  };

  const handleUpdateExpiry = async (iso: string) => {
    const prev = expiresAt;
    setExpiresAt(iso);
    expiresAtRef.current = iso;
    setExpiryOpen(false);
    if (!itemIdRef.current) {
      customExpiryPendingRef.current = true;
      showToast('已设置到期时间（保存文本后生效）');
      return;
    }
    setMetaSaving(true);
    try {
      const row = await vaultApi.patch(box, itemIdRef.current, { expires_at: iso });
      if (liveRef.current) {
        setExpiresAt(row.expires_at);
        expiresAtRef.current = row.expires_at;
        showToast('已更新到期时间');
      }
    } catch (err) {
      if (liveRef.current) {
        setExpiresAt(prev);
        expiresAtRef.current = prev;
        showToast(getErrorMessage(err), 'error');
      }
    } finally {
      if (liveRef.current) setMetaSaving(false);
    }
  };

  const handleConfirmDelete = async () => {
    const curId = itemIdRef.current;
    if (!curId) {
      setDeleteConfirmOpen(false);
      navigate(VAULT_ROOT, { replace: true });
      return;
    }
    setDeleting(true);
    try {
      await vaultApi.remove(box, curId);
      if (!liveRef.current) return;
      // Mark clean before leaving so navigation blocker does not trigger.
      savedRef.current = draftRef.current;
      setDeleteConfirmOpen(false);
      showToast('已删除');
      navigate(VAULT_ROOT, { replace: true });
    } catch (err) {
      if (liveRef.current) showToast(getErrorMessage(err), 'error');
    } finally {
      if (liveRef.current) setDeleting(false);
    }
  };

  const handleCopy = async () => {
    try {
      await copyTextToClipboard(draftRef.current);
      setCopied(true);
      showToast('已复制到剪贴板');
      window.setTimeout(() => setCopied(false), 1500);
    } catch (err) {
      showToast(getErrorMessage(err), 'error');
    }
  };

  const handleDownload = () => {
    const blob = new Blob([draftRef.current], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `vault-${itemId ? itemId.slice(0, 8) : 'draft'}.txt`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  };

  const stats = useMemo(() => {
    const bytes = utf8ByteLength(content);
    const chars = Array.from(content).length;
    const lines = content === '' ? 0 : content.split('\n').length;
    return { bytes, chars, lines, overLimit: bytes > maxBytes };
  }, [content, maxBytes]);

  const statusMeta = useMemo(() => {
    switch (syncStatus) {
      case 'saving':
        return { text: '加密保存中...', dot: 'bg-sky-500 animate-pulse', textCls: 'text-sky-600' };
      case 'saved':
        return { text: '已加密保存', dot: 'bg-emerald-500', textCls: 'text-zinc-500' };
      case 'dirty':
        return { text: '未保存', dot: 'bg-amber-400', textCls: 'text-amber-600' };
      case 'conflict':
        return { text: '版本冲突', dot: 'bg-red-500', textCls: 'text-red-600' };
      case 'expired':
        return { text: '已过期', dot: 'bg-red-500', textCls: 'text-red-600' };
      case 'oversize':
        return { text: '超出上限', dot: 'bg-red-500', textCls: 'text-red-600' };
      case 'error':
        return { text: errorMessage || '保存失败', dot: 'bg-red-500', textCls: 'text-red-600' };
      case 'draft':
        return { text: '输入即自动加密保存', dot: 'bg-zinc-300', textCls: 'text-zinc-400' };
      default:
        return { text: '就绪', dot: 'bg-zinc-300', textCls: 'text-zinc-400' };
    }
  }, [syncStatus, errorMessage]);

  if (initialLoading) {
    return <LoadingState label="正在解密并加载编辑器..." variant="section" />;
  }

  if (loadError) {
    return (
      <div className="space-y-4">
        <button
          type="button"
          onClick={() => navigate(VAULT_ROOT)}
          className="yd-btn-ghost"
        >
          <ArrowLeft className="h-4 w-4" />
          返回末影箱
        </button>
        <div className="yd-empty p-10 space-y-3">
          <p className="text-sm text-zinc-600">{loadError}</p>
          <div className="flex items-center justify-center gap-2 pt-1">
            {validItemId && (
              <button
                type="button"
                onClick={() => setReloadTick((n) => n + 1)}
                className="yd-btn-secondary"
              >
                <RefreshCw className="h-3.5 w-3.5" />
                重新加载
              </button>
            )}
            <button
              type="button"
              onClick={() => navigate(VAULT_ROOT)}
              className="yd-btn-primary"
            >
              回到末影箱列表
            </button>
          </div>
        </div>
      </div>
    );
  }

  const iconModeBtnClass = (active: boolean) =>
    `inline-flex items-center justify-center rounded-lg p-1.5 transition-colors ${
      active
        ? 'bg-sky-50 text-sky-600'
        : 'text-zinc-400 hover:bg-zinc-100/80 hover:text-zinc-700'
    }`;

  const isBlockedBanner = syncStatus === 'conflict' || syncStatus === 'expired';

  return (
    <div
      className={
        isFullscreen
          ? 'fixed inset-0 z-40 flex flex-col bg-white'
          : 'yd-card flex flex-col overflow-hidden h-[calc(100dvh-6rem)] lg:h-[calc(100dvh-3.5rem)] min-h-[480px]'
      }
    >
      {/* Unified Integrated Header Bar (exact twin of ClipboardEditorPage) */}
      <div className="flex items-center justify-between gap-2 border-b border-zinc-200/75 bg-[#fbfcfe] px-2.5 sm:px-3.5 h-12 shrink-0">
        {/* Left: Back + Quiet Status + Expiry */}
        <div className="flex items-center gap-1.5 sm:gap-2 min-w-0">
          <Tooltip content="返回末影箱列表">
            <button
              type="button"
              onClick={() => {
                setIsFullscreen(false);
                navigate(VAULT_ROOT);
              }}
              className="yd-btn-icon text-zinc-600"
              aria-label="返回末影箱列表"
            >
              <ArrowLeft className="h-4 w-4" />
            </button>
          </Tooltip>

          <div className="h-4 w-px bg-zinc-200/80 shrink-0" />

          <span
            role="status"
            className={`inline-flex items-center gap-1.5 text-xs whitespace-nowrap min-w-0 ${statusMeta.textCls}`}
          >
            <span className={`h-1.5 w-1.5 rounded-full shrink-0 ${statusMeta.dot}`} />
            <span className="truncate max-w-[140px] sm:max-w-[240px]">{statusMeta.text}</span>
          </span>

          <Tooltip content="点击修改或延长到期时间">
            <ExpiryBadge
              expiresAt={expiresAt}
              truncate
              onClick={() => setExpiryOpen(true)}
            />
          </Tooltip>
        </div>

        {/* Right: Unified Icon-Only Action Strip */}
        <div className="flex items-center gap-0.5 shrink-0">
          <Tooltip content="编辑模式">
            <button
              type="button"
              onClick={() => setViewMode('edit')}
              className={iconModeBtnClass(viewMode === 'edit')}
              aria-label="编辑模式"
            >
              <Pencil className="h-4 w-4" />
            </button>
          </Tooltip>

          <Tooltip content="分栏预览">
            <button
              type="button"
              onClick={() => setViewMode('split')}
              className={`hidden md:inline-flex ${iconModeBtnClass(viewMode === 'split')}`}
              aria-label="分栏预览"
            >
              <Columns2 className="h-4 w-4" />
            </button>
          </Tooltip>

          <Tooltip content="Markdown 预览（已屏蔽外链图片与原始 HTML）">
            <button
              type="button"
              onClick={() => setViewMode('preview')}
              className={iconModeBtnClass(viewMode === 'preview')}
              aria-label="Markdown 预览"
            >
              <Eye className="h-4 w-4" />
            </button>
          </Tooltip>

          <div className="h-4 w-px bg-zinc-200/80 mx-1 shrink-0" />

          <Tooltip content={starred ? '取消星标' : '星标置顶'}>
            <button
              type="button"
              onClick={() => void handleToggleStar()}
              className={`yd-btn-icon ${
                starred ? 'text-amber-500 hover:bg-amber-50 hover:text-amber-600' : ''
              }`}
              aria-label={starred ? '取消星标' : '星标置顶'}
            >
              <Star className={`h-4 w-4 ${starred ? 'fill-amber-400' : ''}`} />
            </button>
          </Tooltip>

          <Tooltip content={copied ? '已复制' : '复制全文'}>
            <button
              type="button"
              onClick={() => void handleCopy()}
              className={`yd-btn-icon ${
                copied ? 'text-emerald-600 hover:bg-emerald-50 hover:text-emerald-700' : ''
              }`}
              aria-label="复制全文"
            >
              {copied ? <Check className="h-4 w-4" /> : <Copy className="h-4 w-4" />}
            </button>
          </Tooltip>

          <Tooltip content={isFullscreen ? '退出网页全屏 (Esc)' : '网页全屏'}>
            <button
              type="button"
              onClick={() => setIsFullscreen((v) => !v)}
              className={iconModeBtnClass(isFullscreen)}
              aria-label={isFullscreen ? '退出网页全屏' : '网页全屏'}
            >
              {isFullscreen ? (
                <Minimize2 className="h-4 w-4" />
              ) : (
                <Maximize2 className="h-4 w-4" />
              )}
            </button>
          </Tooltip>

          <div className="relative" ref={menuRef}>
            <Tooltip content="更多操作" disabled={menuOpen}>
              <button
                type="button"
                onClick={() => setMenuOpen((v) => !v)}
                className="yd-btn-icon"
                aria-label="更多操作"
              >
                <MoreHorizontal className="h-4 w-4" />
              </button>
            </Tooltip>

            {menuOpen && (
              <div className="absolute right-0 mt-1.5 w-44 rounded-xl border border-zinc-200/90 bg-white py-1 shadow-lg z-30">
                <button
                  type="button"
                  disabled={isBlockedBanner || leaving || stats.overLimit}
                  onClick={() => {
                    setMenuOpen(false);
                    void flush();
                  }}
                  className="w-full px-3 py-1.5 text-left text-xs text-zinc-700 hover:bg-zinc-50 flex items-center gap-2 disabled:opacity-45"
                >
                  <Save className="h-3.5 w-3.5 text-sky-500 shrink-0" />
                  立即加密保存
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setMenuOpen(false);
                    setExpiryOpen(true);
                  }}
                  className="w-full px-3 py-1.5 text-left text-xs text-zinc-700 hover:bg-zinc-50 flex items-center gap-2"
                >
                  <Clock className="h-3.5 w-3.5 text-sky-500 shrink-0" />
                  更改到期时间
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setMenuOpen(false);
                    handleDownload();
                  }}
                  className="w-full px-3 py-1.5 text-left text-xs text-zinc-700 hover:bg-zinc-50 flex items-center gap-2"
                >
                  <Download className="h-3.5 w-3.5 text-zinc-400 shrink-0" />
                  下载为 .txt
                </button>
                {itemId !== null && (
                  <>
                    <div className="my-1 border-t border-zinc-100" />
                    <button
                      type="button"
                      onClick={() => {
                        setMenuOpen(false);
                        setDeleteConfirmOpen(true);
                      }}
                      className="w-full px-3 py-1.5 text-left text-xs text-red-600 hover:bg-red-50 flex items-center gap-2"
                    >
                      <Trash2 className="h-3.5 w-3.5 shrink-0" />
                      删除条目
                    </button>
                  </>
                )}
              </div>
            )}
          </div>
        </div>
      </div>

      {/* Inline Conflict / Expired Banner */}
      {isBlockedBanner && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 border-b border-red-200/80 bg-red-50/75 px-3.5 py-2 text-xs text-red-600 shrink-0"
        >
          <div className="flex items-center gap-2">
            <AlertTriangle className="h-4 w-4 shrink-0" />
            <span>
              {syncStatus === 'expired'
                ? '该条目已到期，未保存的本地草稿仍保留，可另存为新条目。'
                : '该条目已在其他设备更新、删除或到期，自动保存已暂停，你的本地草稿仍保留。'}
            </span>
          </div>
          <div className="flex items-center gap-2">
            {syncStatus === 'conflict' && itemId !== null && (
              <button
                type="button"
                disabled={copyingDraft}
                onClick={() => setCloudReloadConfirmOpen(true)}
                className="yd-btn-secondary py-1 text-xs"
              >
                <RefreshCw className="h-3 w-3" />
                加载云端版本
              </button>
            )}
            <button
              type="button"
              disabled={copyingDraft || stats.overLimit}
              onClick={() => void handleSaveAsNew()}
              className="yd-btn-primary py-1 text-xs"
            >
              {copyingDraft ? '另存中...' : '另存为新条目'}
            </button>
          </div>
        </div>
      )}

      {/* Inline Oversize Banner */}
      {stats.overLimit && (
        <div className="flex items-center gap-2 border-b border-red-200/80 bg-red-50/75 px-3.5 py-2 text-xs text-red-600 shrink-0">
          <AlertTriangle className="h-4 w-4 shrink-0" />
          <span>
            当前文本大小 {formatBytes(stats.bytes)} 超出服务器上限 {formatBytes(maxBytes)}
            ，请删减内容后自动恢复加密保存。
          </span>
        </div>
      )}

      {/* Main Editor / Private Markdown Preview Surface */}
      <div
        inert={leaving || copyingDraft}
        className={`flex-1 min-h-0 grid bg-white ${
          viewMode === 'split'
            ? 'grid-cols-1 md:grid-cols-2 divide-y md:divide-y-0 md:divide-x divide-zinc-200/80'
            : 'grid-cols-1'
        }`}
      >
        {(viewMode === 'edit' || viewMode === 'split') && (
          <div className="min-h-0 h-full overflow-hidden">
            <CodeMirrorEditor
              value={content}
              externalSyncKey={externalSyncKey}
              autoFocus={isNewRoute}
              placeholder="在此输入或粘贴私密文本，内容将在浏览器端加密后自动保存..."
              onChange={handleEditorChange}
              onSaveShortcut={() => void flush()}
            />
          </div>
        )}

        {(viewMode === 'preview' || viewMode === 'split') && (
          <div className="min-h-0 h-full overflow-y-auto bg-white">
            <MarkdownPreview privateMode content={content} />
          </div>
        )}
      </div>

      {/* Integrated Footer Status Bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-zinc-200/75 bg-[#fbfcfe] px-3.5 py-1.5 text-[11px] text-zinc-400 shrink-0 tabular-nums">
        <div className="flex items-center gap-3">
          <span>{stats.lines} 行</span>
          <span>{stats.chars} 字</span>
          <span className={stats.overLimit ? 'font-semibold text-red-600' : ''}>
            {formatBytes(stats.bytes)} / {formatBytes(maxBytes)}
          </span>
        </div>
        <div className="flex items-center gap-3">
          <span className="inline-flex items-center gap-1.5 text-zinc-500">
            <LockKeyhole className="h-3 w-3 text-emerald-500" />
            端到端加密 · 仅在本机解密
          </span>
          <span className="hidden sm:inline">Ctrl/Cmd + S 保存 · Ctrl/Cmd + F 查找</span>
        </div>
      </div>

      {/* Expiry Modal */}
      <ExpiryModal
        open={expiryOpen}
        currentExpiresAt={expiresAt}
        saving={metaSaving}
        onClose={() => setExpiryOpen(false)}
        onConfirm={(iso) => void handleUpdateExpiry(iso)}
      />

      {/* Delete Confirmation Modal */}
      <ConfirmModal
        open={deleteConfirmOpen}
        title="删除末影箱文本"
        description="删除后该条密文将从服务器永久移除且无法恢复，确定继续吗？"
        confirmLabel="确认删除"
        danger
        busy={deleting}
        onClose={() => setDeleteConfirmOpen(false)}
        onConfirm={() => void handleConfirmDelete()}
      />

      {/* Cloud Reload Confirmation Modal */}
      <ConfirmModal
        open={cloudReloadConfirmOpen}
        title="加载云端版本"
        description="用云端最新版本替换当前编辑器中的本地草稿？未保存的本地修改将会丢失。"
        confirmLabel="替换并加载"
        danger
        busy={cloudReloading}
        onClose={() => setCloudReloadConfirmOpen(false)}
        onConfirm={() => void handleConfirmCloudReload()}
      />

      {/* Unsaved Leave Confirmation Modal */}
      <ConfirmModal
        open={leaveConfirmOpen}
        title="修改尚未保存"
        description="当前修改未能加密保存到云端。若现在离开，未保存的本地草稿将丢失。"
        confirmLabel="放弃修改并离开"
        cancelLabel="留在当前页"
        danger
        onClose={() => {
          setLeaveConfirmOpen(false);
          if (blocker.state === 'blocked') blocker.reset();
        }}
        onConfirm={() => {
          setLeaveConfirmOpen(false);
          if (blocker.state === 'blocked') blocker.proceed();
        }}
      />
    </div>
  );
}
