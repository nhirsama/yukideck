import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { File as FileIcon, Info, RefreshCw, Upload, X } from 'lucide-react';
import { storageApi, type FileEntry, type StorageConfig } from '../api';
import { isTransparentCapableImage } from '../justifiedLayout';
import {
  buildAcceptAttribute,
  extractImageDimensions,
  formatExpectedExtensionLabel,
  validateSameReplacementFormat,
} from '../metadata';

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export interface ReplaceFileModalProps {
  file: FileEntry;
  previewUrl: string;
  dims?: [number, number];
  cfg: StorageConfig;
  onClose: () => void;
  onReplaced: (updated: FileEntry) => void;
}

export function ReplaceFileModal({
  file,
  previewUrl,
  dims,
  cfg,
  onClose,
  onReplaced,
}: ReplaceFileModalProps) {
  const [nextFile, setNextFile] = useState<File | null>(null);
  const [nextPreviewUrl, setNextPreviewUrl] = useState<string | null>(null);
  const [nextDims, setNextDims] = useState<[number, number] | null>(null);
  const [dragOver, setDragOver] = useState(false);
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const inputRef = useRef<HTMLInputElement | null>(null);
  const expectedFormatLabel = useMemo(
    () => formatExpectedExtensionLabel(file.name, file.content_type),
    [file.name, file.content_type],
  );
  const acceptAttr = useMemo(
    () => buildAcceptAttribute(file.name, file.content_type),
    [file.name, file.content_type],
  );
  const isTransparent = isTransparentCapableImage(file);

  const selectCandidate = useCallback(
    async (candidate: File | null | undefined) => {
      if (!candidate) return;
      setError('');

      const check = validateSameReplacementFormat(file.name, file.content_type, candidate);
      if (!check.ok) {
        setError(check.reason);
        return;
      }
      if (cfg.upload_mode === 'proxy' && candidate.size > cfg.proxy_max_mb * 1024 * 1024) {
        setError(
          `中转模式下单文件不能超过服务器安全上限 (${cfg.proxy_max_mb} MB)，大文件请切换为直传模式`,
        );
        return;
      }

      setNextFile(candidate);
      setNextDims(null);
      if (file.is_image) {
        try {
          const bytes = new Uint8Array(await candidate.arrayBuffer());
          const parsed = extractImageDimensions(bytes);
          if (parsed) {
            setNextDims([parsed.width, parsed.height]);
          }
        } catch {
          // Non-fatal: browser <img> onLoad will still display the image.
        }
      }
    },
    [cfg.proxy_max_mb, cfg.upload_mode, file.content_type, file.is_image, file.name],
  );

  // Manage local ObjectURL lifecycle for previewing the candidate file.
  useEffect(() => {
    if (!nextFile || !file.is_image) {
      setNextPreviewUrl(null);
      return;
    }
    const url = URL.createObjectURL(nextFile);
    setNextPreviewUrl(url);
    return () => {
      URL.revokeObjectURL(url);
    };
  }, [nextFile, file.is_image]);

  // Support Ctrl+V paste directly inside the replace modal.
  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      if (submitting) return;
      const files = e.clipboardData?.files;
      if (files && files.length > 0) {
        e.preventDefault();
        e.stopPropagation();
        void selectCandidate(files[0]);
      }
    };
    window.addEventListener('paste', onPaste);
    return () => window.removeEventListener('paste', onPaste);
  }, [selectCandidate, submitting]);

  // Escape closes modal unless currently submitting.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !submitting) {
        e.preventDefault();
        e.stopPropagation();
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown, true);
    return () => window.removeEventListener('keydown', onKeyDown, true);
  }, [onClose, submitting]);

  const handleSubmit = async () => {
    if (!nextFile || submitting) return;
    setError('');
    setSubmitting(true);
    try {
      const updated = await storageApi.replaceFile(file, nextFile, cfg);
      onReplaced(updated);
    } catch (err) {
      setError(err instanceof Error ? err.message : '替换失败');
      setSubmitting(false);
    }
  };

  return (
    <div
      onClick={() => {
        if (!submitting) onClose();
      }}
      className="fixed inset-0 z-[60] bg-slate-900/20 backdrop-blur-[2px] flex items-end sm:items-center justify-center p-0 sm:p-4 yd-fade-in"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="w-full max-w-xl max-h-[90dvh] overflow-y-auto rounded-t-2xl sm:rounded-2xl border border-zinc-200/90 bg-white p-4 pb-[max(1rem,env(safe-area-inset-bottom))] sm:p-5 space-y-4 shadow-xl"
      >
        {/* Header */}
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-zinc-900">替换文件内容</h3>
            <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-zinc-500">
              <span className="yd-code truncate max-w-full">/{file.key}</span>
              <span className="rounded-full bg-zinc-100 px-2 py-0.5 text-[11px] font-medium text-zinc-600 shrink-0">
                仅支持 {expectedFormatLabel}
              </span>
            </div>
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            aria-label="关闭"
            className="yd-btn-icon shrink-0"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Concise effective delay notice */}
        <div className="flex items-center gap-2 rounded-xl border border-sky-200/70 bg-sky-50/60 px-3 py-2 text-xs text-sky-800">
          <Info className="h-3.5 w-3.5 text-sky-500 shrink-0" />
          <span>更改可能需要一段时间才能生效。</span>
        </div>

        {error && <div className="yd-notice-error">{error}</div>}

        <input
          ref={inputRef}
          type="file"
          accept={acceptAttr || undefined}
          className="hidden"
          onChange={(e) => {
            void selectCandidate(e.target.files?.[0]);
            e.target.value = '';
          }}
        />

        {/* Old vs New Side-by-Side Comparison */}
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          {/* Original file */}
          <div className="rounded-xl border border-zinc-200/80 bg-zinc-50/60 p-3 flex flex-col gap-2">
            <div className="text-[11px] font-medium text-zinc-500">当前文件</div>
            <div
              className={`h-36 rounded-lg border border-zinc-200/70 overflow-hidden flex items-center justify-center ${
                file.is_image && isTransparent ? 'yd-checkerboard' : 'bg-white'
              }`}
            >
              {file.is_image ? (
                <img
                  src={previewUrl}
                  alt={file.name}
                  className="max-h-full max-w-full object-contain"
                />
              ) : (
                <FileIcon className="h-9 w-9 text-zinc-300" />
              )}
            </div>
            <div className="space-y-0.5 min-w-0">
              <div className="text-xs font-medium text-zinc-800 truncate">{file.name}</div>
              <div className="text-[11px] font-mono text-zinc-400 tabular-nums">
                {dims ? `${dims[0]}×${dims[1]} · ` : ''}
                {formatBytes(file.size)}
              </div>
            </div>
          </div>

          {/* Replacement file picker / preview */}
          <div className="rounded-xl border border-zinc-200/80 bg-zinc-50/60 p-3 flex flex-col gap-2">
            <div className="flex items-center justify-between">
              <span className="text-[11px] font-medium text-zinc-500">新文件</span>
              {nextFile && !submitting && (
                <button
                  type="button"
                  onClick={() => inputRef.current?.click()}
                  className="text-[11px] font-medium text-sky-600 hover:text-sky-700"
                >
                  重新选择
                </button>
              )}
            </div>

            {nextFile ? (
              <>
                <div
                  onDragOver={(e) => {
                    e.preventDefault();
                    setDragOver(true);
                  }}
                  onDragLeave={() => setDragOver(false)}
                  onDrop={(e) => {
                    e.preventDefault();
                    setDragOver(false);
                    if (!submitting) void selectCandidate(e.dataTransfer.files?.[0]);
                  }}
                  className={`h-36 rounded-lg border overflow-hidden flex items-center justify-center transition-colors ${
                    dragOver ? 'border-sky-400 ring-2 ring-sky-200/70' : 'border-zinc-200/70'
                  } ${file.is_image && isTransparent ? 'yd-checkerboard' : 'bg-white'}`}
                >
                  {file.is_image && nextPreviewUrl ? (
                    <img
                      src={nextPreviewUrl}
                      alt={nextFile.name}
                      onLoad={(e) => {
                        const img = e.currentTarget;
                        if (img.naturalWidth > 0 && img.naturalHeight > 0) {
                          setNextDims([img.naturalWidth, img.naturalHeight]);
                        }
                      }}
                      className="max-h-full max-w-full object-contain"
                    />
                  ) : (
                    <FileIcon className="h-9 w-9 text-sky-400" />
                  )}
                </div>
                <div className="space-y-0.5 min-w-0">
                  <div className="text-xs font-medium text-zinc-800 truncate">
                    {nextFile.name || '剪贴板文件'}
                  </div>
                  <div className="text-[11px] font-mono text-zinc-400 tabular-nums">
                    {nextDims ? `${nextDims[0]}×${nextDims[1]} · ` : ''}
                    {formatBytes(nextFile.size)}
                  </div>
                </div>
              </>
            ) : (
              <button
                type="button"
                disabled={submitting}
                onClick={() => inputRef.current?.click()}
                onDragOver={(e) => {
                  e.preventDefault();
                  setDragOver(true);
                }}
                onDragLeave={() => setDragOver(false)}
                onDrop={(e) => {
                  e.preventDefault();
                  setDragOver(false);
                  if (!submitting) void selectCandidate(e.dataTransfer.files?.[0]);
                }}
                className={`flex-1 min-h-[176px] rounded-lg border border-dashed flex flex-col items-center justify-center gap-1.5 px-3 text-center transition-colors cursor-pointer ${
                  dragOver
                    ? 'border-sky-400 bg-sky-50/70 text-sky-700'
                    : 'border-zinc-300 bg-white hover:border-sky-300 hover:bg-sky-50/30 text-zinc-500'
                }`}
              >
                <Upload className="h-5 w-5 text-sky-500" />
                <span className="text-xs font-medium text-zinc-700">点击选择或拖入新文件</span>
                <span className="text-[11px] text-zinc-400">
                  支持 Ctrl+V 粘贴 · 仅限 {expectedFormatLabel}
                </span>
              </button>
            )}
          </div>
        </div>

        {/* Footer */}
        <div className="flex justify-end gap-2 pt-1">
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            className="yd-btn-secondary"
          >
            取消
          </button>
          <button
            type="button"
            disabled={!nextFile || submitting}
            onClick={() => void handleSubmit()}
            className="yd-btn-primary"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${submitting ? 'animate-spin' : ''}`} />
            {submitting ? '正在替换...' : '确认替换'}
          </button>
        </div>
      </div>
    </div>
  );
}
