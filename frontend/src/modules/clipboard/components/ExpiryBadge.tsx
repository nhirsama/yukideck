import { Clock } from 'lucide-react';
import { formatExpiryBadge } from '../api';

interface ExpiryBadgeProps {
  expiresAt: string;
  onClick?: () => void;
  truncate?: boolean;
  className?: string;
}

export function ExpiryBadge({
  expiresAt,
  onClick,
  truncate = false,
  className = '',
}: ExpiryBadgeProps) {
  const info = formatExpiryBadge(expiresAt);
  const toneCls =
    info.tone === 'red'
      ? 'yd-badge-red'
      : info.tone === 'amber'
        ? 'yd-badge-amber'
        : 'yd-badge-neutral';

  if (onClick) {
    return (
      <button
        type="button"
        onClick={onClick}
        className={`yd-badge ${toneCls} cursor-pointer tabular-nums transition-opacity hover:opacity-80 shrink-0 ${className}`}
      >
        <Clock className="h-3 w-3 shrink-0" />
        <span className={truncate ? 'truncate max-w-[110px] sm:max-w-none' : ''}>{info.text}</span>
      </button>
    );
  }

  return (
    <span className={`yd-badge ${toneCls} tabular-nums ${className}`}>
      <Clock className="h-3 w-3 shrink-0" />
      <span className={truncate ? 'truncate max-w-[110px] sm:max-w-none' : ''}>{info.text}</span>
    </span>
  );
}
