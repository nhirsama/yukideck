import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  Check,
  Download,
  Eye,
  EyeOff,
  FileJson,
  KeyRound,
  Loader2,
  LockKeyhole,
  RefreshCw,
  Upload,
  X,
} from 'lucide-react';
import { useToast } from '@/components/Toast';
import type { VaultEnvelope, VaultState } from '../api.gen';
import { ConfirmModal } from '../components/ConfirmModal';
import { vaultApi } from './api';
import { readRecovery, recoveryFile, sessionKey, unwrapBox, wrapBox } from './crypto';
import { VAULT_MIN_PASSWORD_LENGTH, getErrorMessage } from './shared';

type ModalMode = 'unlock' | 'recover';

interface VaultUnlockModalProps {
  open: boolean;
  initialState?: VaultState | null;
  onClose: () => void;
  onUnlocked: (state: VaultState, key: CryptoKey) => void;
}

function downloadRecoveryFile(vaultId: string, content: string) {
  const blob = new Blob([content], { type: 'application/json' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = `yukideck-vault-${vaultId}.recovery.json`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function PasswordInput({
  id,
  value,
  onChange,
  placeholder,
  autoComplete,
  autoFocus,
  disabled,
}: {
  id: string;
  value: string;
  onChange: (v: string) => void;
  placeholder: string;
  autoComplete: string;
  autoFocus?: boolean;
  disabled?: boolean;
}) {
  const [visible, setVisible] = useState(false);

  return (
    <div className="relative">
      <input
        id={id}
        type={visible ? 'text' : 'password'}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        autoComplete={autoComplete}
        autoFocus={autoFocus}
        disabled={disabled}
        required
        className="yd-input pr-9"
      />
      <button
        type="button"
        tabIndex={-1}
        disabled={disabled}
        onClick={() => setVisible((v) => !v)}
        className="absolute right-2 top-1/2 -translate-y-1/2 rounded-md p-1 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-600"
        aria-label={visible ? '隐藏密码' : '显示密码'}
      >
        {visible ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
      </button>
    </div>
  );
}

export function VaultUnlockModal({
  open,
  initialState = null,
  onClose,
  onUnlocked,
}: VaultUnlockModalProps) {
  const { showToast } = useToast();
  const [state, setState] = useState<VaultState | null>(initialState);
  const [loadingState, setLoadingState] = useState(false);
  const [loadErr, setLoadErr] = useState('');
  const [retryTick, setRetryTick] = useState(0);

  const [mode, setMode] = useState<ModalMode>('unlock');
  const [password, setPassword] = useState('');
  const [newPass, setNewPass] = useState('');
  const [confirm, setConfirm] = useState('');
  const [file, setFile] = useState<File | null>(null);
  const [pending, setPending] = useState<{
    env: VaultEnvelope;
    key: CryptoKey;
    recovery: string;
  } | null>(null);
  const [downloaded, setDownloaded] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const [resetOpen, setResetOpen] = useState(false);
  const [resetBusy, setResetBusy] = useState(false);
  const [resetError, setResetError] = useState('');

  const activeRef = useRef(false);
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    activeRef.current = true;
    return () => {
      activeRef.current = false;
    };
  }, []);

  // Reset modal form state whenever opened/closed.
  useEffect(() => {
    if (!open) return;
    setMode('unlock');
    setPassword('');
    setNewPass('');
    setConfirm('');
    setFile(null);
    setPending(null);
    setDownloaded(false);
    setError('');
    setLoadErr('');
    if (initialState) {
      setState(initialState);
    }
  }, [open, initialState]);

  // Fetch vault envelope metadata when opened without initialState.
  useEffect(() => {
    if (!open) return;
    if (initialState && retryTick === 0) {
      setState(initialState);
      setLoadingState(false);
      return;
    }
    let live = true;
    setLoadingState(true);
    setLoadErr('');
    vaultApi
      .state()
      .then((res) => {
        if (live) {
          setState(res);
          setLoadingState(false);
        }
      })
      .catch((err) => {
        if (live) {
          setLoadErr(getErrorMessage(err));
          setLoadingState(false);
        }
      });
    return () => {
      live = false;
    };
  }, [open, initialState, retryTick]);

  // Close on Escape when idle.
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busy && !resetOpen) {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, busy, resetOpen, onClose]);

  if (!open || typeof document === 'undefined') return null;

  const hasWebCrypto = typeof crypto !== 'undefined' && Boolean(crypto.subtle);
  const box = state?.vault ?? null;
  const isCreate = Boolean(state) && !box;
  const isRecover = Boolean(box) && mode === 'recover';

  const switchMode = (next: ModalMode) => {
    setMode(next);
    setPassword('');
    setNewPass('');
    setConfirm('');
    setFile(null);
    setError('');
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (busy || !state) return;
    setError('');
    setBusy(true);

    let raw: Uint8Array<ArrayBuffer> | undefined;
    try {
      if (pending) {
        if (!downloaded) throw new Error('请先下载离线恢复包');
        const saved = await vaultApi.configure(pending.env);
        if (activeRef.current) {
          showToast('末影箱已创建');
          onUnlocked({ ...state, vault: saved }, pending.key);
        }
        return;
      }

      if (isCreate || isRecover) {
        if (newPass.length < VAULT_MIN_PASSWORD_LENGTH) {
          throw new Error(`主密码至少 ${VAULT_MIN_PASSWORD_LENGTH} 个字符`);
        }
        if (newPass !== confirm) {
          throw new Error('两次输入的主密码不一致');
        }
      }

      if (!box) {
        raw = crypto.getRandomValues(new Uint8Array(32));
        const vaultId = crypto.randomUUID();
        const env = await wrapBox(raw, vaultId, newPass, 0);
        const key = await sessionKey(raw);
        if (activeRef.current) {
          setPending({ env, key, recovery: recoveryFile(vaultId, raw) });
          setDownloaded(false);
          setNewPass('');
          setConfirm('');
        }
        return;
      }

      if (isRecover) {
        if (!file || file.size > 4096) throw new Error('请选择有效的离线恢复包文件');
        raw = await readRecovery(await file.text(), box);
        const key = await sessionKey(raw);
        const wrapped = await wrapBox(raw, box.vault_id, newPass, box.revision);
        if (!activeRef.current) return;
        const saved = await vaultApi.configure(wrapped);
        if (activeRef.current) {
          showToast('主密码已重设');
          onUnlocked({ ...state, vault: saved }, key);
        }
        return;
      }

      raw = await unwrapBox(box, password);
      const key = await sessionKey(raw);
      if (activeRef.current) {
        onUnlocked(state, key);
      }
    } catch (err) {
      if (activeRef.current) setError(getErrorMessage(err));
    } finally {
      raw?.fill(0);
      if (activeRef.current) setBusy(false);
    }
  };

  const handleConfirmReset = async () => {
    if (!box || !state || resetBusy) return;
    setResetError('');
    setResetBusy(true);
    try {
      await vaultApi.reset(box);
      if (activeRef.current) {
        setResetOpen(false);
        setState({ ...state, vault: null });
        switchMode('unlock');
        showToast('末影箱已清空，请设置新密码');
      }
    } catch (err) {
      if (activeRef.current) setResetError(getErrorMessage(err));
    } finally {
      if (activeRef.current) setResetBusy(false);
    }
  };

  const title = pending
    ? '保存恢复包'
    : isCreate
      ? '创建末影箱'
      : isRecover
        ? '恢复末影箱'
        : '解锁末影箱';

  const HeaderIcon = isRecover ? KeyRound : LockKeyhole;

  return createPortal(
    <>
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        className="fixed inset-0 z-50 flex items-center justify-center bg-zinc-900/25 p-4 backdrop-blur-[2px] yd-fade-in"
        onClick={() => {
          if (!busy) onClose();
        }}
      >
        <div
          className="yd-card yd-modal-in w-full max-w-sm p-5"
          onClick={(e) => e.stopPropagation()}
        >
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <HeaderIcon className="h-4 w-4 text-sky-500" />
              <h2 className="text-base font-semibold text-zinc-800">{title}</h2>
            </div>
            <button
              type="button"
              disabled={busy}
              onClick={onClose}
              className="yd-btn-icon"
              aria-label="关闭"
            >
              <X className="h-4 w-4" />
            </button>
          </div>

          {!hasWebCrypto ? (
            <div className="mt-4 space-y-4">
              <div role="alert" className="yd-notice-error text-xs">
                末影箱需要 WebCrypto 支持，请使用 HTTPS 或 localhost 访问。
              </div>
              <div className="flex justify-end">
                <button type="button" onClick={onClose} className="yd-btn-secondary">
                  关闭
                </button>
              </div>
            </div>
          ) : loadingState ? (
            <div className="py-8 flex items-center justify-center gap-2 text-xs text-zinc-400">
              <Loader2 className="h-4 w-4 animate-spin text-sky-500" />
              <span>正在连接末影箱...</span>
            </div>
          ) : loadErr ? (
            <div className="mt-4 space-y-4">
              <div role="alert" className="yd-notice-error text-xs">
                {loadErr}
              </div>
              <div className="flex justify-end gap-2">
                <button type="button" onClick={onClose} className="yd-btn-secondary">
                  取消
                </button>
                <button
                  type="button"
                  onClick={() => setRetryTick((n) => n + 1)}
                  className="yd-btn-primary"
                >
                  <RefreshCw className="h-3.5 w-3.5" />
                  重试
                </button>
              </div>
            </div>
          ) : (
            <form onSubmit={(e) => void handleSubmit(e)} className="mt-3.5 space-y-3.5">
              {pending ? (
                <>
                  <p className="text-xs leading-relaxed text-zinc-500">
                    恢复包是忘记主密码时找回末影箱的唯一凭据，请离线妥善保存。
                  </p>
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => {
                      downloadRecoveryFile(pending.env.vault_id, pending.recovery);
                      setDownloaded(true);
                      setError('');
                    }}
                    className={`w-full inline-flex items-center justify-center gap-1.5 rounded-lg border px-3 py-2 text-[13px] font-medium transition-colors ${
                      downloaded
                        ? 'border-emerald-200 bg-emerald-50/70 text-emerald-700 hover:bg-emerald-50'
                        : 'border-zinc-200/90 bg-white text-zinc-700 hover:border-zinc-300 hover:bg-zinc-50'
                    }`}
                  >
                    {downloaded ? (
                      <>
                        <Check className="h-3.5 w-3.5 text-emerald-600" />
                        已下载恢复包（可再次下载）
                      </>
                    ) : (
                      <>
                        <Download className="h-3.5 w-3.5 text-sky-500" />
                        下载离线恢复包 (.recovery.json)
                      </>
                    )}
                  </button>
                </>
              ) : (
                <fieldset disabled={busy} className="space-y-3">
                  {isCreate && (
                    <p className="text-xs text-zinc-500">
                      设置独立主密码（至少 {VAULT_MIN_PASSWORD_LENGTH} 位），正文仅在本机解密。
                    </p>
                  )}

                  {box && !isRecover && (
                    <PasswordInput
                      id="vault-modal-password"
                      value={password}
                      onChange={(v) => {
                        setPassword(v);
                        setError('');
                      }}
                      placeholder="输入主密码"
                      autoComplete="current-password"
                      autoFocus
                    />
                  )}

                  {isRecover && (
                    <div>
                      <input
                        ref={fileInputRef}
                        type="file"
                        accept=".json,application/json"
                        className="sr-only"
                        onChange={(e) => {
                          const picked = e.target.files?.[0] ?? null;
                          setError('');
                          if (picked && picked.size > 4096) {
                            setError('请选择有效的离线恢复包文件');
                            return;
                          }
                          setFile(picked);
                        }}
                      />
                      {file ? (
                        <div className="flex items-center justify-between gap-2 rounded-lg border border-sky-200/80 bg-sky-50/50 px-3 py-2 text-xs text-sky-800">
                          <div className="flex items-center gap-1.5 min-w-0">
                            <FileJson className="h-3.5 w-3.5 shrink-0 text-sky-600" />
                            <span className="truncate font-mono">{file.name}</span>
                          </div>
                          <button
                            type="button"
                            onClick={() => {
                              setFile(null);
                              if (fileInputRef.current) fileInputRef.current.value = '';
                            }}
                            className="rounded p-0.5 text-sky-600 hover:bg-sky-100"
                            aria-label="移除文件"
                          >
                            <X className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      ) : (
                        <button
                          type="button"
                          onClick={() => fileInputRef.current?.click()}
                          className="yd-btn-secondary w-full justify-center py-2 text-xs"
                        >
                          <Upload className="h-3.5 w-3.5 text-zinc-400" />
                          选择离线恢复包 (.recovery.json)
                        </button>
                      )}
                    </div>
                  )}

                  {(isCreate || isRecover) && (
                    <>
                      <PasswordInput
                        id="vault-modal-new-pass"
                        value={newPass}
                        onChange={(v) => {
                          setNewPass(v);
                          setError('');
                        }}
                        placeholder={
                          isCreate
                            ? `主密码（至少 ${VAULT_MIN_PASSWORD_LENGTH} 个字符）`
                            : `新主密码（至少 ${VAULT_MIN_PASSWORD_LENGTH} 个字符）`
                        }
                        autoComplete="new-password"
                        autoFocus={isCreate}
                      />
                      <PasswordInput
                        id="vault-modal-confirm-pass"
                        value={confirm}
                        onChange={(v) => {
                          setConfirm(v);
                          setError('');
                        }}
                        placeholder="确认主密码"
                        autoComplete="new-password"
                      />
                    </>
                  )}
                </fieldset>
              )}

              {error && (
                <div role="alert" className="yd-notice-error text-xs">
                  {error}
                </div>
              )}

              <div className="flex items-center justify-between gap-2 pt-1">
                <div>
                  {pending ? (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => {
                        setPending(null);
                        setDownloaded(false);
                        setError('');
                      }}
                      className="text-xs text-zinc-400 hover:text-zinc-700 transition-colors"
                    >
                      返回重设
                    </button>
                  ) : box && !isRecover ? (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => switchMode('recover')}
                      className="text-xs text-zinc-400 hover:text-zinc-700 transition-colors"
                    >
                      忘记密码？
                    </button>
                  ) : isRecover ? (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => {
                        setResetError('');
                        setResetOpen(true);
                      }}
                      className="text-xs text-red-500 hover:text-red-600 transition-colors"
                    >
                      清空重建
                    </button>
                  ) : null}
                </div>

                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => {
                      if (isRecover) switchMode('unlock');
                      else onClose();
                    }}
                    className="yd-btn-secondary"
                  >
                    {isRecover ? '返回' : '取消'}
                  </button>
                  <button
                    type="submit"
                    disabled={busy || (Boolean(pending) && !downloaded)}
                    className="yd-btn-primary"
                  >
                    {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                    {busy
                      ? '处理中...'
                      : pending
                        ? '完成建箱'
                        : isCreate
                          ? '下一步'
                          : isRecover
                            ? '重设并进入'
                            : '解锁'}
                  </button>
                </div>
              </div>
            </form>
          )}
        </div>
      </div>

      <ConfirmModal
        open={resetOpen}
        title="清空并重建末影箱"
        description="此操作将永久删除箱内全部加密文本与旧箱钥匙，且无法撤销。重建后旧恢复包将失效。"
        confirmLabel="永久清空"
        danger
        confirmPhrase="清空末影箱"
        busy={resetBusy}
        error={resetError}
        onClose={() => setResetOpen(false)}
        onConfirm={() => void handleConfirmReset()}
      />
    </>,
    document.body,
  );
}
