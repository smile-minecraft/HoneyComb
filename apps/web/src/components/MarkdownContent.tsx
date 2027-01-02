import { memo, useState, type ReactNode } from 'react';
import { IconCheck, IconCopy } from './Icons';

interface CodeBlockProps {
  language: string;
  code: string;
}

function CodeBlock({ language, code }: CodeBlockProps) {
  const [copied, setCopied] = useState(false);

  async function handleCopy() {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(code);
      } else {
        const ta = document.createElement('textarea');
        ta.value = code;
        ta.style.position = 'fixed';
        ta.style.opacity = '0';
        document.body.appendChild(ta);
        ta.select();
        document.execCommand('copy');
        document.body.removeChild(ta);
      }
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    } catch {
      // Clipboard blocked in restricted context; ignore silently.
    }
  }

  return (
    <div
      className="my-2.5 overflow-hidden rounded-xl border"
      style={{
        backgroundColor: 'var(--code-bg)',
        borderColor: 'var(--border-default)',
      }}
    >
      <div
        className="flex items-center justify-between border-b px-3 py-1.5 text-xs"
        style={{
          borderColor: 'var(--border-hairline)',
          color: 'var(--text-muted)',
        }}
      >
        <span className="font-mono uppercase tracking-wider text-[11px]">
          {language || 'text'}
        </span>
        <button
          type="button"
          onClick={handleCopy}
          data-testid="copy-code-btn"
          className="inline-flex items-center gap-1.5 rounded-md px-2 py-0.5 text-[11px] font-medium transition-colors cursor-pointer"
          style={{
            color: copied ? 'var(--status-success)' : 'var(--text-secondary)',
            backgroundColor: copied ? 'var(--status-success-soft)' : 'transparent',
          }}
          aria-label="Copy code block"
        >
          {copied ? <IconCheck size={13} /> : <IconCopy size={13} />}
          <span>{copied ? 'Copied' : 'Copy'}</span>
        </button>
      </div>
      <pre className="overflow-x-auto p-3 text-[13px] leading-relaxed font-mono m-0">
        <code style={{ color: 'var(--text-primary)' }}>{code}</code>
      </pre>
    </div>
  );
}

function renderInline(text: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  // Matches `code`, **bold**, *italic*, or [label](https://...)
  const pattern =
    /(`[^`\n]+`|\*\*[^*\n]+\*\*|\*[^*\n]+\*|\[[^\]]+\]\(https?:\/\/[^)\s]+\))/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let key = 0;

  while ((match = pattern.exec(text)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }
    const token = match[0];
    if (token.startsWith('`') && token.endsWith('`')) {
      nodes.push(
        <code
          key={key++}
          className="rounded px-1.5 py-0.5 text-[0.88em] font-mono"
          style={{
            backgroundColor: 'var(--code-bg)',
            color: 'var(--accent-honey)',
          }}
        >
          {token.slice(1, -1)}
        </code>,
      );
    } else if (token.startsWith('**') && token.endsWith('**')) {
      nodes.push(
        <strong key={key++} className="font-semibold">
          {token.slice(2, -2)}
        </strong>,
      );
    } else if (token.startsWith('*') && token.endsWith('*')) {
      nodes.push(
        <em key={key++} className="italic">
          {token.slice(1, -1)}
        </em>,
      );
    } else if (token.startsWith('[')) {
      const linkMatch = /^\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)$/.exec(token);
      if (linkMatch) {
        nodes.push(
          <a
            key={key++}
            href={linkMatch[2]}
            target="_blank"
            rel="noopener noreferrer"
            className="underline decoration-dotted underline-offset-2"
            style={{ color: 'var(--status-review)' }}
          >
            {linkMatch[1]}
          </a>,
        );
      } else {
        nodes.push(token);
      }
    }
    lastIndex = pattern.lastIndex;
  }

  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }
  return nodes;
}

function renderProseBlock(block: string, blockKey: number): ReactNode {
  const lines = block.split('\n');
  const elements: ReactNode[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) {
      i += 1;
      continue;
    }

    const headingMatch = /^(#{1,3})\s+(.+)$/.exec(line);
    if (headingMatch) {
      const level = headingMatch[1].length;
      const cls =
        level === 1
          ? 'text-base font-semibold mt-2 mb-1'
          : level === 2
            ? 'text-[15px] font-semibold mt-2 mb-1'
            : 'text-sm font-semibold mt-1.5 mb-0.5';
      elements.push(
        <div key={`${blockKey}-h-${i}`} className={cls}>
          {renderInline(headingMatch[2])}
        </div>,
      );
      i += 1;
      continue;
    }

    if (/^\s*[-*]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*]\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*[-*]\s+/, ''));
        i += 1;
      }
      elements.push(
        <ul
          key={`${blockKey}-ul-${i}`}
          className="my-1.5 list-disc space-y-1 pl-5 text-sm leading-relaxed"
        >
          {items.map((item, idx) => (
            <li key={idx}>{renderInline(item)}</li>
          ))}
        </ul>,
      );
      continue;
    }

    if (/^\s*\d+\.\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*\d+\.\s+/, ''));
        i += 1;
      }
      elements.push(
        <ol
          key={`${blockKey}-ol-${i}`}
          className="my-1.5 list-decimal space-y-1 pl-5 text-sm leading-relaxed"
        >
          {items.map((item, idx) => (
            <li key={idx}>{renderInline(item)}</li>
          ))}
        </ol>,
      );
      continue;
    }

    if (line.startsWith('> ')) {
      const quoteLines: string[] = [];
      while (i < lines.length && lines[i].startsWith('> ')) {
        quoteLines.push(lines[i].slice(2));
        i += 1;
      }
      elements.push(
        <blockquote
          key={`${blockKey}-bq-${i}`}
          className="my-1.5 border-l-2 pl-3 text-sm italic"
          style={{
            borderColor: 'var(--accent-honey)',
            color: 'var(--text-secondary)',
          }}
        >
          {renderInline(quoteLines.join(' '))}
        </blockquote>,
      );
      continue;
    }

    const paraLines: string[] = [line];
    i += 1;
    while (
      i < lines.length &&
      lines[i].trim() !== '' &&
      !/^(#{1,3})\s+/.test(lines[i]) &&
      !/^\s*[-*]\s+/.test(lines[i]) &&
      !/^\s*\d+\.\s+/.test(lines[i]) &&
      !lines[i].startsWith('> ')
    ) {
      paraLines.push(lines[i]);
      i += 1;
    }
    elements.push(
      <p
        key={`${blockKey}-p-${i}`}
        className="my-1 whitespace-pre-wrap break-words text-sm leading-relaxed"
      >
        {renderInline(paraLines.join('\n'))}
      </p>,
    );
  }

  return elements;
}

export const MarkdownContent = memo(function MarkdownContent({
  text,
}: {
  text: string;
}) {
  if (!text) return null;

  const segments: Array<
    | { kind: 'prose'; content: string }
    | { kind: 'code'; language: string; content: string }
  > = [];

  const fenceRegex = /```([a-zA-Z0-9_+-]*)\n([\s\S]*?)```/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;

  while ((match = fenceRegex.exec(text)) !== null) {
    if (match.index > lastIndex) {
      segments.push({
        kind: 'prose',
        content: text.slice(lastIndex, match.index),
      });
    }
    segments.push({
      kind: 'code',
      language: match[1] || '',
      content: match[2].replace(/\n$/, ''),
    });
    lastIndex = fenceRegex.lastIndex;
  }

  if (lastIndex < text.length) {
    segments.push({
      kind: 'prose',
      content: text.slice(lastIndex),
    });
  }

  return (
    <div className="min-w-0 break-words">
      {segments.map((seg, idx) =>
        seg.kind === 'code' ? (
          <CodeBlock key={idx} language={seg.language} code={seg.content} />
        ) : (
          <div key={idx}>{renderProseBlock(seg.content, idx)}</div>
        ),
      )}
    </div>
  );
});
