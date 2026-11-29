import { useEffect, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { AlertTriangle, X } from 'lucide-react';

interface ConfirmModalProps {
  open: boolean;
  title: string;
  description: ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  danger?: boolean;
  confirmPhrase?: string;
  busy?: boolean;
  error?: string;
  onClose: () => void;
  onConfirm: () => void;
}

export function ConfirmModal({
  open,
  title,
  description,
  confirmLabel = '确认',
  cancelLabel = '取消',
  danger = false,
  confirmPhrase,
  busy = false,
  error,
  onClose,
  onConfirm,
}: ConfirmModalProps) {
  const [typed, setTyped] = useState('');

  useEffect(() => {
    if (!open) return;
    setTyped('');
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

  const phraseMatched = !confirmPhrase || typed.trim() === confirmPhrase;

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label={title}
      className="fixed inset-0 z-[70] flex items-center justify-center bg-zinc-900/25 p-4 backdrop-blur-[2px] yd-fade-in"
      onClick={() => {
        if (!busy) onClose();
      }}
    >
      <div
        className="yd-card yd-modal-in w-full max-w-md p-5"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0">
            <AlertTriangle
              className={`h-4 w-4 shrink-0 ${danger ? 'text-red-500' : 'text-amber-500'}`}
            />
            <h2 className="text-base font-semibold text-zinc-800 truncate">{title}</h2>
          </div>
          <button
            type="button"
            disabled={busy}
            onClick={onClose}
            className="yd-btn-icon shrink-0"
            aria-label="关闭"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="mt-2.5 text-xs leading-relaxed text-zinc-500">{description}</div>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!busy && phraseMatched) onConfirm();
          }}
          className="mt-4 space-y-4"
        >
          {confirmPhrase && (
            <div className="space-y-1.5">
              <label className="yd-label block" htmlFor="yd-confirm-phrase-input">
                请输入 <code className="yd-code text-red-600">{confirmPhrase}</code> 以确认操作
              </label>
              <input
                id="yd-confirm-phrase-input"
                type="text"
                autoComplete="off"
                autoFocus
                disabled={busy}
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                placeholder={confirmPhrase}
                className="yd-input"
              />
            </div>
          )}

          {error && <div className="yd-notice-error text-xs">{error}</div>}

          <div className="flex items-center justify-end gap-2 pt-1">
            <button type="button" disabled={busy} onClick={onClose} className="yd-btn-secondary">
              {cancelLabel}
            </button>
            <button
              type="submit"
              disabled={busy || !phraseMatched}
              className={
                danger
                  ? 'inline-flex items-center justify-center gap-1.5 rounded-lg bg-red-500 px-3.5 py-2 text-[13px] font-medium text-white shadow-[0_1px_2px_rgba(239,68,68,0.22)] transition-colors hover:bg-red-600 active:bg-red-700 disabled:cursor-not-allowed disabled:opacity-45'
                  : 'yd-btn-primary'
              }
            >
              {busy ? '处理中...' : confirmLabel}
            </button>
          </div>
        </form>
      </div>
    </div>,
    document.body,
  );
}
