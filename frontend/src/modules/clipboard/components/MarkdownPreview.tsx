import { useMemo } from 'react';
import { Marked, marked } from 'marked';
import DOMPurify from 'dompurify';

marked.setOptions({
  gfm: true,
  breaks: true,
});

// Drop raw HTML and images during parsing, before any markup reaches a DOM parser.
const privateMarkdown = new Marked({ gfm: true, breaks: true, renderer: {
  html: () => '', image: () => '[图片已屏蔽]',
} });

interface MarkdownPreviewProps {
  content: string;
  privateMode?: boolean;
  className?: string;
}

export function MarkdownPreview({ content, privateMode = false, className = '' }: MarkdownPreviewProps) {
  const html = useMemo(() => {
    if (!content.trim()) return '';
    const rendered = (privateMode ? privateMarkdown : marked).parse(content, { async: false });
    const clean = DOMPurify.sanitize(typeof rendered === 'string' ? rendered : '', {
      USE_PROFILES: { html: true },
    });
    // Ensure external links open safely in a new tab.
    return clean.replace(/<a\s+/gi, '<a target="_blank" rel="noopener noreferrer" ');
  }, [content, privateMode]);

  if (!content.trim()) {
    return (
      <div className={`flex items-center justify-center p-8 text-xs text-zinc-400 ${className}`}>
        暂无内容可预览
      </div>
    );
  }

  return (
    <div
      className={`yd-md-preview p-4 sm:p-5 text-sm leading-7 text-zinc-800 ${className}`}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
