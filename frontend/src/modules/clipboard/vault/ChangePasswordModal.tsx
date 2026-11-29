import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { Eye, EyeOff, KeyRound, Loader2, X } from 'lucide-react';
import type { VaultEnvelope } from '../api.gen';
import { vaultApi } from './api';
import { sessionKey, unwrapBox, wrapBox } from './crypto';
import { VAULT_MIN_PASSWORD_LENGTH, getErrorMessage } from './shared';

interface ChangePasswordModalProps {
  open: boolean;
  box: VaultEnvelope;
  onClose: () => void;
  onChanged: (nextEnvelope: VaultEnvelope, nextKey: CryptoKey) => void;
}

export function ChangePasswordModal({
  open,
  box,
  onClose,
  onChanged,
}: ChangePasswordModalProps) {
  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [showCurrent, setShowCurrent] = useState(false);
  const [showNew, setShowNew] = useState(false);
  const [showConfirm, setShowConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const activeRef = useRef(false);

  useEffect(() => {
    activeRef.current = true;
    return () => {
      activeRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (!open) return;
    setCurrentPassword('');
    setNewPassword('');
    setConfirmPassword('');
    setShowCurrent(false);
    setShowNew(false);
    setShowConfirm(false);
    setError('');
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busy) {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, busy, onClose]);

  if (!open || typeof document === 'undefined') return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (busy) return;
    setError('');

    if (newPassword.length < VAULT_MIN_PASSWORD_LENGTH) {
      setError(`新主密码至少需要 ${VAULT_MIN_PASSWORD_LENGTH} 个字符`);
      return;
    }
    if (newPassword !== confirmPassword) {
      setError('两次输入的新主密码不一致');
      return;
    }

    setBusy(true);
    let raw: Uint8Array<ArrayBuffer> | undefined;
    try {
      raw = await unwrapBox(box, currentPassword);
      const nextKey = await sessionKey(raw);
      const wrapped = await wrapBox(raw, box.vault_id, newPassword, box.revision);
      if (!activeRef.current) return;
      const saved = await vaultApi.configure(wrapped);
      if (activeRef.current) {
        onChanged(saved, nextKey);
      }
    } catch (err) {
      if (activeRef.current) {
        setError(getErrorMessage(err));
      }
    } finally {
      raw?.fill(0);
      if (activeRef.current) {
        setBusy(false);
      }
    }
  };

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label="修改主密码"
      className="fixed inset-0 z-50 flex items-center justify-center bg-zinc-900/25 p-4 backdrop-blur-[2px] yd-fade-in"
      onClick={() => {
        if (!busy) onClose();
      }}
    >
      <div
        className="yd-card yd-modal-in w-full max-w-md p-5"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-sky-500" />
            <h2 className="text-base font-semibold text-zinc-800">修改主密码</h2>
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

        <p className="mt-1.5 text-xs leading-relaxed text-zinc-500">
          仅重新封装箱钥匙并更新加密盐，箱内已有密文与原离线恢复包继续有效。
        </p>

        <form onSubmit={(e) => void handleSubmit(e)} className="mt-4 space-y-3.5">
          <div className="space-y-1.5">
            <label htmlFor="vault-cur-pass" className="yd-label block">
              当前主密码
            </label>
            <div className="relative">
              <input
                id="vault-cur-pass"
                type={showCurrent ? 'text' : 'password'}
                autoComplete="current-password"
                autoFocus
                required
                disabled={busy}
                value={currentPassword}
                onChange={(e) => {
                  setCurrentPassword(e.target.value);
                  setError('');
                }}
                placeholder="输入当前主密码"
                className="yd-input pr-9"
              />
              <button
                type="button"
                tabIndex={-1}
                disabled={busy}
                onClick={() => setShowCurrent((v) => !v)}
                className="absolute right-2 top-1/2 -translate-y-1/2 rounded-md p-1 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-600"
                aria-label={showCurrent ? '隐藏密码' : '显示密码'}
              >
                {showCurrent ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
          </div>

          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <label htmlFor="vault-next-pass" className="yd-label">
                新主密码
              </label>
              {newPassword.length > 0 && (
                <span
                  className={`text-[11px] tabular-nums ${
                    newPassword.length >= VAULT_MIN_PASSWORD_LENGTH
                      ? 'text-emerald-600'
                      : 'text-zinc-400'
                  }`}
                >
                  {newPassword.length} / {VAULT_MIN_PASSWORD_LENGTH}+ 字符
                </span>
              )}
            </div>
            <div className="relative">
              <input
                id="vault-next-pass"
                type={showNew ? 'text' : 'password'}
                autoComplete="new-password"
                required
                disabled={busy}
                value={newPassword}
                onChange={(e) => {
                  setNewPassword(e.target.value);
                  setError('');
                }}
                placeholder={`至少 ${VAULT_MIN_PASSWORD_LENGTH} 个字符`}
                className="yd-input pr-9"
              />
              <button
                type="button"
                tabIndex={-1}
                disabled={busy}
                onClick={() => setShowNew((v) => !v)}
                className="absolute right-2 top-1/2 -translate-y-1/2 rounded-md p-1 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-600"
                aria-label={showNew ? '隐藏密码' : '显示密码'}
              >
                {showNew ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
          </div>

          <div className="space-y-1.5">
            <label htmlFor="vault-confirm-next-pass" className="yd-label block">
              确认新主密码
            </label>
            <div className="relative">
              <input
                id="vault-confirm-next-pass"
                type={showConfirm ? 'text' : 'password'}
                autoComplete="new-password"
                required
                disabled={busy}
                value={confirmPassword}
                onChange={(e) => {
                  setConfirmPassword(e.target.value);
                  setError('');
                }}
                placeholder="再次输入新主密码"
                className="yd-input pr-9"
              />
              <button
                type="button"
                tabIndex={-1}
                disabled={busy}
                onClick={() => setShowConfirm((v) => !v)}
                className="absolute right-2 top-1/2 -translate-y-1/2 rounded-md p-1 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-600"
                aria-label={showConfirm ? '隐藏密码' : '显示密码'}
              >
                {showConfirm ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
          </div>

          {error && (
            <div role="alert" className="yd-notice-error text-xs">
              {error}
            </div>
          )}

          <div className="flex items-center justify-end gap-2 pt-1">
            <button type="button" disabled={busy} onClick={onClose} className="yd-btn-secondary">
              取消
            </button>
            <button type="submit" disabled={busy} className="yd-btn-primary">
              {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {busy ? '正在重新封装...' : '确认修改'}
            </button>
          </div>
        </form>
      </div>
    </div>,
    document.body,
  );
}
