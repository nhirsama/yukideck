import { Monitor } from 'lucide-react';

export function formatShortOs(raw?: string): string {
  const s = (raw || '').trim();
  if (!s) return 'Linux';
  // Clean common verbose distro names:
  // "Debian GNU/Linux 12 (bookworm)" -> "Debian 12"
  // "Ubuntu 24.04.1 LTS" -> "Ubuntu 24.04"
  const stripped = s
    .replace(/\s*\([^)]*\)\s*/g, ' ')
    .replace(/\bGNU\/Linux\b/gi, '')
    .replace(/\bLTS\b/gi, '')
    .replace(/\s+/g, ' ')
    .trim();
  return stripped || s;
}

/**
 * Crisp inline SVG OS distro logos inspired by Komari's probe cards.
 */
export function OsIcon({
  distro,
  className = 'h-3.5 w-3.5 shrink-0',
}: {
  distro?: string;
  className?: string;
}) {
  const d = (distro || '').toLowerCase();

  // Arch Linux
  if (d.includes('arch') && !d.includes('manjaro')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="Arch Linux">
        <path
          fill="#1793d1"
          d="M12 1.8c-.9 2.2-1.5 3.6-2.5 5.7.6.7 1.4 1.4 2.7 2.2-1.4-.6-2.3-1.1-3-1.7-1.4 2.8-3.5 6.8-7.8 14.3 3.4-1.9 6-3.1 8.4-3.6-.1-.4-.2-.9-.2-1.4v-.1c.1-1.9 1.1-3.4 2.4-3.3 1.3.1 2.2 1.7 2.1 3.6 0 .4-.1.8-.2 1.2 2.4.5 5 1.7 8.4 3.6-.7-1.2-1.2-2.3-1.8-3.4-.9-.7-1.8-1.5-3.6-2.4 1.3.3 2.2.7 2.9 1.1C14.7 6.8 14.2 5.4 12 1.8z"
        />
      </svg>
    );
  }

  // Debian
  if (d.includes('debian')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="Debian">
        <path
          fill="#d70a53"
          d="M12.6 2.1C7.3 2.1 3.5 6.2 3.5 11.4c0 4.8 3.2 9.1 7.9 10.4.5.1.8-.3.5-.7-2.6-2-4.7-5.1-4.7-9 0-4.2 2.9-7.4 6.8-7.4 3.1 0 5.4 2 5.4 4.8 0 2.6-1.8 4.4-4.1 4.4-1.7 0-2.9-1.1-2.9-2.6 0-1.1.8-2 1.9-2 .7 0 1.2.4 1.4.9.3-.7.2-1.7-.5-2.3-1-.9-2.7-.8-3.8.2-1.4 1.2-1.6 3.5-.4 5.1 1.3 1.8 4.2 2.3 6.3 1.1 2.5-1.4 3.7-4.4 3-7.3-.7-2.9-3.6-4.5-7.7-4.5z"
        />
      </svg>
    );
  }

  // Ubuntu
  if (d.includes('ubuntu')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="Ubuntu">
        <circle cx="12" cy="12" r="10" fill="#e95420" />
        <circle cx="12" cy="12" r="4.6" fill="none" stroke="#ffffff" strokeWidth="2.1" />
        <circle cx="6.2" cy="12" r="1.7" fill="#ffffff" />
        <circle cx="15" cy="7" r="1.7" fill="#ffffff" />
        <circle cx="15" cy="17" r="1.7" fill="#ffffff" />
      </svg>
    );
  }

  // Alpine Linux
  if (d.includes('alpine')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="Alpine Linux">
        <polygon points="12,2 22,12 12,22 2,12" fill="#0d597f" />
        <path
          d="M6.5 15.2L10.3 9.2l2.4 3.5 1.7-2.2 3.1 4.7h-2.3l-1.4-2.1-1.3 1.7-2.2-3.1-1.7 3.5z"
          fill="#ffffff"
        />
      </svg>
    );
  }

  // Fedora
  if (d.includes('fedora')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="Fedora">
        <circle cx="12" cy="12" r="10" fill="#294172" />
        <path
          d="M14.8 7.2a2.6 2.6 0 0 0-2.6 2.6v4.4a2.6 2.6 0 1 1-2.6-2.6h1.2"
          fill="none"
          stroke="#ffffff"
          strokeWidth="2.1"
          strokeLinecap="round"
        />
        <path d="M12.2 11.6h2.6" stroke="#ffffff" strokeWidth="2.1" strokeLinecap="round" />
      </svg>
    );
  }

  // Rocky / Alma / CentOS / RHEL
  if (d.includes('rocky')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="Rocky Linux">
        <circle cx="12" cy="12" r="10" fill="#10b981" />
        <path d="M6.5 16.5L12 8l3 4.5 2.5-2.5 2 6.5z" fill="#ffffff" />
      </svg>
    );
  }

  if (d.includes('centos') || d.includes('alma') || d.includes('red hat') || d.includes('rhel')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="Enterprise Linux">
        <rect x="3" y="3" width="8.2" height="8.2" rx="1.5" fill="#932279" />
        <rect x="12.8" y="3" width="8.2" height="8.2" rx="1.5" fill="#efa724" />
        <rect x="3" y="12.8" width="8.2" height="8.2" rx="1.5" fill="#262577" />
        <rect x="12.8" y="12.8" width="8.2" height="8.2" rx="1.5" fill="#9cca27" />
      </svg>
    );
  }

  // NixOS
  if (d.includes('nixos') || d.includes('nix')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="NixOS">
        <polygon points="12,2.5 20.2,7.2 20.2,16.8 12,21.5 3.8,16.8 3.8,7.2" fill="none" stroke="#5277c3" strokeWidth="2.2" />
        <circle cx="12" cy="12" r="3" fill="#7ebae4" />
      </svg>
    );
  }

  // openSUSE
  if (d.includes('suse')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="openSUSE">
        <circle cx="12" cy="12" r="10" fill="#73ba25" />
        <circle cx="14.5" cy="10.5" r="2.2" fill="#ffffff" />
        <circle cx="15" cy="10.5" r="1" fill="#18181b" />
        <path d="M6.5 14c2.5 1.8 6.8 2 10.5-.5" fill="none" stroke="#ffffff" strokeWidth="1.8" strokeLinecap="round" />
      </svg>
    );
  }

  // OpenWrt
  if (d.includes('openwrt')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="OpenWrt">
        <circle cx="12" cy="12" r="9.5" fill="#00b5e2" />
        <path d="M7.5 14.5a6.4 6.4 0 0 1 9 0M9.8 16.5a3.2 3.2 0 0 1 4.4 0" fill="none" stroke="#ffffff" strokeWidth="1.9" strokeLinecap="round" />
        <circle cx="12" cy="9.2" r="1.6" fill="#ffffff" />
      </svg>
    );
  }

  // Manjaro
  if (d.includes('manjaro')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="Manjaro">
        <rect x="3" y="3" width="18" height="18" rx="3" fill="#35bf5c" />
        <path d="M6.5 6.5h6.8v3H9.5v8H6.5v-11zm4.5 4.5h3v6.5h-3V11zm4.5-4.5h2v11h-2v-11z" fill="#ffffff" />
      </svg>
    );
  }

  // Generic Linux Tux silhouette fallback
  if (d.includes('linux')) {
    return (
      <svg viewBox="0 0 24 24" className={className} aria-label="Linux">
        <ellipse cx="12" cy="13.5" rx="6.2" ry="7.8" fill="#27272a" />
        <ellipse cx="12" cy="14.6" rx="3.9" ry="5.4" fill="#ffffff" />
        <circle cx="10.2" cy="8.2" r="1.1" fill="#ffffff" />
        <circle cx="13.8" cy="8.2" r="1.1" fill="#ffffff" />
        <circle cx="10.4" cy="8.2" r="0.55" fill="#18181b" />
        <circle cx="13.6" cy="8.2" r="0.55" fill="#18181b" />
        <path d="M10.2 10.2c1.2.8 2.4.8 3.6 0-.6 1.2-3 1.2-3.6 0z" fill="#f59e0b" />
        <ellipse cx="8.8" cy="20.7" rx="2.4" ry="1.1" fill="#f59e0b" />
        <ellipse cx="15.2" cy="20.7" rx="2.4" ry="1.1" fill="#f59e0b" />
      </svg>
    );
  }

  return <Monitor className={`${className} text-zinc-400`} aria-label="OS" />;
}
