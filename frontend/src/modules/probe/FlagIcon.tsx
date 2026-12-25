import { Globe, Network } from 'lucide-react';
import type { NodeLocation } from './api';

const REGION_KEYWORDS: [string, string][] = [
  ['香港', 'HK'],
  ['hong kong', 'HK'],
  ['澳门', 'MO'],
  ['macau', 'MO'],
  ['台湾', 'TW'],
  ['台北', 'TW'],
  ['taiwan', 'TW'],
  ['日本', 'JP'],
  ['东京', 'JP'],
  ['大阪', 'JP'],
  ['tokyo', 'JP'],
  ['osaka', 'JP'],
  ['japan', 'JP'],
  ['新加坡', 'SG'],
  ['singapore', 'SG'],
  ['韩国', 'KR'],
  ['首尔', 'KR'],
  ['korea', 'KR'],
  ['seoul', 'KR'],
  ['美国', 'US'],
  ['洛杉矶', 'US'],
  ['圣何塞', 'US'],
  ['纽约', 'US'],
  ['西雅图', 'US'],
  ['硅谷', 'US'],
  ['united states', 'US'],
  ['los angeles', 'US'],
  ['san jose', 'US'],
  ['new york', 'US'],
  ['seattle', 'US'],
  ['德国', 'DE'],
  ['法兰克福', 'DE'],
  ['germany', 'DE'],
  ['frankfurt', 'DE'],
  ['英国', 'GB'],
  ['伦敦', 'GB'],
  ['united kingdom', 'GB'],
  ['london', 'GB'],
  ['荷兰', 'NL'],
  ['阿姆斯特丹', 'NL'],
  ['netherlands', 'NL'],
  ['法国', 'FR'],
  ['巴黎', 'FR'],
  ['france', 'FR'],
  ['俄罗斯', 'RU'],
  ['莫斯科', 'RU'],
  ['russia', 'RU'],
  ['加拿大', 'CA'],
  ['多伦多', 'CA'],
  ['canada', 'CA'],
  ['澳大利亚', 'AU'],
  ['悉尼', 'AU'],
  ['australia', 'AU'],
  ['瑞士', 'CH'],
  ['switzerland', 'CH'],
  ['瑞典', 'SE'],
  ['芬兰', 'FI'],
  ['挪威', 'NO'],
  ['意大利', 'IT'],
  ['西班牙', 'ES'],
  ['波兰', 'PL'],
  ['爱尔兰', 'IE'],
  ['卢森堡', 'LU'],
  ['印度', 'IN'],
  ['马来西亚', 'MY'],
  ['泰国', 'TH'],
  ['越南', 'VN'],
  ['土耳其', 'TR'],
  ['阿联酋', 'AE'],
  ['巴西', 'BR'],
  ['中国', 'CN'],
  ['北京', 'CN'],
  ['上海', 'CN'],
  ['广州', 'CN'],
  ['深圳', 'CN'],
  ['杭州', 'CN'],
  ['成都', 'CN'],
  ['南京', 'CN'],
  ['武汉', 'CN'],
  ['苏州', 'CN'],
  ['china', 'CN'],
];

const LAN_KEYWORDS = ['内网', '局域网', '家里', '家庭', 'nas', 'lan'];

export function resolveFlagCode(loc: NodeLocation): string {
  const regionLower = (loc.region || '').trim().toLowerCase();
  if (loc.is_custom && regionLower) {
    for (const kw of LAN_KEYWORDS) {
      if (regionLower.includes(kw)) return 'LAN';
    }
    for (const [kw, cc] of REGION_KEYWORDS) {
      if (regionLower.includes(kw)) return cc;
    }
  }
  if (loc.country_code) {
    return loc.country_code.toUpperCase();
  }
  if (regionLower) {
    for (const [kw, cc] of REGION_KEYWORDS) {
      if (regionLower.includes(kw)) return cc;
    }
  }
  if (loc.is_lan) {
    return 'LAN';
  }
  return '';
}

/**
 * Strips redundant country name prefix when a national flag is already rendered:
 * - "日本 · Tokyo" -> "Tokyo"
 * - "中国香港" -> "" (flag alone is unambiguous)
 * - "香港 BGP" (custom) -> "香港 BGP"
 */
export function formatRegionWithoutCountry(loc: NodeLocation): string {
  const raw = (loc.region || '').trim();
  const code = resolveFlagCode(loc);
  if (code === 'LAN') {
    return raw || '局域网';
  }
  if (!code) {
    return raw || '未知地区';
  }
  if (!raw) {
    return '';
  }
  if (loc.is_custom) {
    return raw;
  }
  const idx = raw.indexOf('·');
  if (idx !== -1) {
    return raw.slice(idx + 1).trim();
  }
  // Plain country-only auto label (e.g. "中国香港", "新加坡", "日本"): flag already communicates the country
  return '';
}

/**
 * Crisp inline SVG national flags (18x12 / 3:2) so Windows / Linux / macOS
 * all render consistent flags instead of raw two-letter emoji fallbacks.
 */
export function FlagIcon({
  location,
  className = 'h-3.5 w-5 shrink-0',
}: {
  location: NodeLocation;
  className?: string;
}) {
  const code = resolveFlagCode(location);

  if (code === 'LAN') {
    return <Network className="h-3.5 w-3.5 shrink-0 text-sky-500" aria-label="局域网" />;
  }

  const svgProps = {
    viewBox: '0 0 18 12',
    className: `${className} rounded-[2px] ring-1 ring-black/10 overflow-hidden`,
    role: 'img' as const,
    'aria-label': code || '地区',
  };

  switch (code) {
    case 'CN':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#de2910" />
          <polygon fill="#ffde00" points="3.2,1.6 3.7,3.1 5.2,3.1 4,4 4.4,5.4 3.2,4.5 2,5.4 2.4,4 1.2,3.1 2.7,3.1" />
          <circle cx="6.5" cy="1.8" r="0.55" fill="#ffde00" />
          <circle cx="7.4" cy="3" r="0.55" fill="#ffde00" />
          <circle cx="7.4" cy="4.6" r="0.55" fill="#ffde00" />
          <circle cx="6.4" cy="5.7" r="0.55" fill="#ffde00" />
        </svg>
      );
    case 'HK':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#de2910" />
          <g transform="translate(9,6)" fill="#ffffff">
            <ellipse rx="1.1" ry="2.6" transform="rotate(0) translate(0,-1.8)" />
            <ellipse rx="1.1" ry="2.6" transform="rotate(72) translate(0,-1.8)" />
            <ellipse rx="1.1" ry="2.6" transform="rotate(144) translate(0,-1.8)" />
            <ellipse rx="1.1" ry="2.6" transform="rotate(216) translate(0,-1.8)" />
            <ellipse rx="1.1" ry="2.6" transform="rotate(288) translate(0,-1.8)" />
          </g>
        </svg>
      );
    case 'MO':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#00785e" />
          <ellipse cx="9" cy="6.5" rx="3.2" ry="1.8" fill="#ffffff" />
          <circle cx="9" cy="3" r="0.7" fill="#ffde00" />
          <circle cx="6.8" cy="3.6" r="0.5" fill="#ffde00" />
          <circle cx="11.2" cy="3.6" r="0.5" fill="#ffde00" />
        </svg>
      );
    case 'TW':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#fe0000" />
          <rect width="9" height="6" fill="#000095" />
          <circle cx="4.5" cy="3" r="1.6" fill="#ffffff" />
        </svg>
      );
    case 'JP':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#ffffff" />
          <circle cx="9" cy="6" r="3.4" fill="#bc002d" />
        </svg>
      );
    case 'KR':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#ffffff" />
          <circle cx="9" cy="6" r="3" fill="#cd2e3a" />
          <path d="M6,6 A3,3 0 0,0 12,6 A1.5,1.5 0 0,0 9,6 A1.5,1.5 0 0,1 6,6 Z" fill="#0047a0" />
          <path d="M3,2.5 L4.8,3.7 M15,2.5 L13.2,3.7 M3,9.5 L4.8,8.3 M15,9.5 L13.2,8.3" stroke="#18181b" strokeWidth="1" />
        </svg>
      );
    case 'SG':
      return (
        <svg {...svgProps}>
          <rect width="18" height="6" fill="#ef3340" />
          <rect y="6" width="18" height="6" fill="#ffffff" />
          <circle cx="4.2" cy="3" r="2" fill="#ffffff" />
          <circle cx="4.9" cy="3" r="1.7" fill="#ef3340" />
          <circle cx="6.3" cy="2.2" r="0.45" fill="#ffffff" />
          <circle cx="7.2" cy="3" r="0.45" fill="#ffffff" />
          <circle cx="6.3" cy="3.8" r="0.45" fill="#ffffff" />
        </svg>
      );
    case 'US':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#ffffff" />
          <rect y="0" width="18" height="1.2" fill="#b22234" />
          <rect y="2.4" width="18" height="1.2" fill="#b22234" />
          <rect y="4.8" width="18" height="1.2" fill="#b22234" />
          <rect y="7.2" width="18" height="1.2" fill="#b22234" />
          <rect y="9.6" width="18" height="1.2" fill="#b22234" />
          <rect y="11.2" width="18" height="0.8" fill="#b22234" />
          <rect width="8" height="6.4" fill="#3c3b6e" />
          <circle cx="2" cy="1.8" r="0.45" fill="#ffffff" />
          <circle cx="4" cy="1.8" r="0.45" fill="#ffffff" />
          <circle cx="6" cy="1.8" r="0.45" fill="#ffffff" />
          <circle cx="3" cy="3.2" r="0.45" fill="#ffffff" />
          <circle cx="5" cy="3.2" r="0.45" fill="#ffffff" />
          <circle cx="2" cy="4.6" r="0.45" fill="#ffffff" />
          <circle cx="4" cy="4.6" r="0.45" fill="#ffffff" />
          <circle cx="6" cy="4.6" r="0.45" fill="#ffffff" />
        </svg>
      );
    case 'GB':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#012169" />
          <path d="M0,0 L18,12 M18,0 L0,12" stroke="#ffffff" strokeWidth="2.4" />
          <path d="M0,0 L18,12 M18,0 L0,12" stroke="#c8102e" strokeWidth="1" />
          <path d="M9,0 V12 M0,6 H18" stroke="#ffffff" strokeWidth="3.4" />
          <path d="M9,0 V12 M0,6 H18" stroke="#c8102e" strokeWidth="2" />
        </svg>
      );
    case 'DE':
      return (
        <svg {...svgProps}>
          <rect y="0" width="18" height="4" fill="#18181b" />
          <rect y="4" width="18" height="4" fill="#dd0000" />
          <rect y="8" width="18" height="4" fill="#ffce00" />
        </svg>
      );
    case 'FR':
      return (
        <svg {...svgProps}>
          <rect x="0" width="6" height="12" fill="#002395" />
          <rect x="6" width="6" height="12" fill="#ffffff" />
          <rect x="12" width="6" height="12" fill="#ed2939" />
        </svg>
      );
    case 'NL':
      return (
        <svg {...svgProps}>
          <rect y="0" width="18" height="4" fill="#ae1c28" />
          <rect y="4" width="18" height="4" fill="#ffffff" />
          <rect y="8" width="18" height="4" fill="#21468b" />
        </svg>
      );
    case 'LU':
      return (
        <svg {...svgProps}>
          <rect y="0" width="18" height="4" fill="#ed2939" />
          <rect y="4" width="18" height="4" fill="#ffffff" />
          <rect y="8" width="18" height="4" fill="#00a1de" />
        </svg>
      );
    case 'RU':
      return (
        <svg {...svgProps}>
          <rect y="0" width="18" height="4" fill="#ffffff" />
          <rect y="4" width="18" height="4" fill="#0039a6" />
          <rect y="8" width="18" height="4" fill="#d52b1e" />
        </svg>
      );
    case 'CA':
      return (
        <svg {...svgProps}>
          <rect x="0" width="4.5" height="12" fill="#ff0000" />
          <rect x="4.5" width="9" height="12" fill="#ffffff" />
          <rect x="13.5" width="4.5" height="12" fill="#ff0000" />
          <polygon fill="#ff0000" points="9,2.5 10.2,5.2 12,4.8 10.8,7 11.4,8 9.4,7.6 9.4,9.5 8.6,9.5 8.6,7.6 6.6,8 7.2,7 6,4.8 7.8,5.2" />
        </svg>
      );
    case 'AU':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#012169" />
          <path d="M0,0 L9,6 M9,0 L0,6" stroke="#ffffff" strokeWidth="1.2" />
          <path d="M4.5,0 V6 M0,3 H9" stroke="#ffffff" strokeWidth="1.8" />
          <path d="M4.5,0 V6 M0,3 H9" stroke="#c8102e" strokeWidth="1" />
          <circle cx="13.5" cy="3" r="0.7" fill="#ffffff" />
          <circle cx="15" cy="5.5" r="0.6" fill="#ffffff" />
          <circle cx="12.5" cy="6.2" r="0.6" fill="#ffffff" />
          <circle cx="13.8" cy="9" r="0.8" fill="#ffffff" />
          <circle cx="4.5" cy="9" r="1" fill="#ffffff" />
        </svg>
      );
    case 'CH':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#d52b1e" />
          <rect x="7.5" y="2.5" width="3" height="7" fill="#ffffff" />
          <rect x="5.5" y="4.5" width="7" height="3" fill="#ffffff" />
        </svg>
      );
    case 'SE':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#006aa7" />
          <rect x="5" y="0" width="2.4" height="12" fill="#fecc00" />
          <rect x="0" y="4.8" width="18" height="2.4" fill="#fecc00" />
        </svg>
      );
    case 'FI':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#ffffff" />
          <rect x="5" y="0" width="2.8" height="12" fill="#003580" />
          <rect x="0" y="4.6" width="18" height="2.8" fill="#003580" />
        </svg>
      );
    case 'NO':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#ba0c2f" />
          <rect x="4.8" y="0" width="3.2" height="12" fill="#ffffff" />
          <rect x="0" y="4.4" width="18" height="3.2" fill="#ffffff" />
          <rect x="5.6" y="0" width="1.6" height="12" fill="#00205b" />
          <rect x="0" y="5.2" width="18" height="1.6" fill="#00205b" />
        </svg>
      );
    case 'IT':
      return (
        <svg {...svgProps}>
          <rect x="0" width="6" height="12" fill="#009246" />
          <rect x="6" width="6" height="12" fill="#ffffff" />
          <rect x="12" width="6" height="12" fill="#ce2b37" />
        </svg>
      );
    case 'ES':
      return (
        <svg {...svgProps}>
          <rect y="0" width="18" height="3" fill="#aa151b" />
          <rect y="3" width="18" height="6" fill="#f1bf00" />
          <rect y="9" width="18" height="3" fill="#aa151b" />
        </svg>
      );
    case 'PL':
      return (
        <svg {...svgProps}>
          <rect y="0" width="18" height="6" fill="#ffffff" />
          <rect y="6" width="18" height="6" fill="#dc143c" />
        </svg>
      );
    case 'IE':
      return (
        <svg {...svgProps}>
          <rect x="0" width="6" height="12" fill="#169b62" />
          <rect x="6" width="6" height="12" fill="#ffffff" />
          <rect x="12" width="6" height="12" fill="#ff883e" />
        </svg>
      );
    case 'IN':
      return (
        <svg {...svgProps}>
          <rect y="0" width="18" height="4" fill="#ff9933" />
          <rect y="4" width="18" height="4" fill="#ffffff" />
          <rect y="8" width="18" height="4" fill="#138808" />
          <circle cx="9" cy="6" r="1.4" fill="none" stroke="#000080" strokeWidth="0.6" />
        </svg>
      );
    case 'MY':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#ffffff" />
          <rect y="0" width="18" height="1.7" fill="#cc0001" />
          <rect y="3.4" width="18" height="1.7" fill="#cc0001" />
          <rect y="6.8" width="18" height="1.7" fill="#cc0001" />
          <rect y="10.2" width="18" height="1.8" fill="#cc0001" />
          <rect width="9" height="6.8" fill="#010066" />
          <circle cx="4.2" cy="3.4" r="1.8" fill="#ffcc00" />
          <circle cx="4.9" cy="3.4" r="1.45" fill="#010066" />
        </svg>
      );
    case 'TH':
      return (
        <svg {...svgProps}>
          <rect y="0" width="18" height="2" fill="#a51931" />
          <rect y="2" width="18" height="2" fill="#ffffff" />
          <rect y="4" width="18" height="4" fill="#2d2a4a" />
          <rect y="8" width="18" height="2" fill="#ffffff" />
          <rect y="10" width="18" height="2" fill="#a51931" />
        </svg>
      );
    case 'VN':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#da251d" />
          <polygon fill="#ffff00" points="9,2.4 9.9,5.2 12.8,5.2 10.5,6.9 11.4,9.6 9,7.9 6.6,9.6 7.5,6.9 5.2,5.2 8.1,5.2" />
        </svg>
      );
    case 'TR':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#e30a17" />
          <circle cx="7.2" cy="6" r="3" fill="#ffffff" />
          <circle cx="8.1" cy="6" r="2.4" fill="#e30a17" />
          <circle cx="11.2" cy="6" r="0.9" fill="#ffffff" />
        </svg>
      );
    case 'AE':
      return (
        <svg {...svgProps}>
          <rect x="4.5" y="0" width="13.5" height="4" fill="#00732f" />
          <rect x="4.5" y="4" width="13.5" height="4" fill="#ffffff" />
          <rect x="4.5" y="8" width="13.5" height="4" fill="#18181b" />
          <rect x="0" y="0" width="4.5" height="12" fill="#ff0000" />
        </svg>
      );
    case 'BR':
      return (
        <svg {...svgProps}>
          <rect width="18" height="12" fill="#009c3b" />
          <polygon fill="#ffdf00" points="9,1.5 16,6 9,10.5 2,6" />
          <circle cx="9" cy="6" r="2.4" fill="#002776" />
        </svg>
      );
    default:
      return <Globe className="h-3.5 w-3.5 shrink-0 text-zinc-400" aria-label="地区" />;
  }
}
