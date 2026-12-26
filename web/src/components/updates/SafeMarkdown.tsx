import * as React from 'react';

export function isSafeHttpUrl(url: string): boolean {
  if (!url || /[\u0000-\u001f\u007f-\u009f]/.test(url)) {
    return false;
  }
  const trimmed = url.trim();
  if (!trimmed) {
    return false;
  }
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:';
  } catch {
    return false;
  }
}

/**
 * Pure-React safe Markdown renderer (never uses dangerouslySetInnerHTML).
 * Supports headings (##/###), horizontal rules (---, ***, ___), bullet/ordered lists (-, *, 1.),
 * blockquotes (>), fenced code blocks, inline code (`...`), bold (**...**), and http/https links ([label](url)).
 */
function renderInlineMarkdown(text: string, keyPrefix: string): React.ReactNode[] {
  const nodes: React.ReactNode[] = [];
  let remaining = text;
  let idx = 0;

  // Match inline code `...`, bold **...**, or markdown link [text](url)
  const tokenRegex = /(`[^`]+`|\*\*[^*]+\*\*|\[[^\[\]]+\]\([^()\s]+\))/;

  while (remaining.length > 0) {
    const match = tokenRegex.exec(remaining);
    if (!match || match.index === undefined) {
      nodes.push(remaining);
      break;
    }

    if (match.index > 0) {
      nodes.push(remaining.slice(0, match.index));
    }

    const token = match[0];
    const key = `${keyPrefix}-${idx++}`;

    if (token.startsWith('`') && token.endsWith('`') && token.length >= 2) {
      nodes.push(
        <code
          key={key}
          className="rounded bg-muted px-1 py-0.5 font-mono text-[11px] text-foreground"
        >
          {token.slice(1, -1)}
        </code>
      );
    } else if (token.startsWith('**') && token.endsWith('**') && token.length >= 4) {
      nodes.push(
        <strong key={key} className="font-semibold text-foreground">
          {token.slice(2, -2)}
        </strong>
      );
    } else if (token.startsWith('[')) {
      const closeBracket = token.indexOf('](');
      const label = token.slice(1, closeBracket);
      const href = token.slice(closeBracket + 2, -1).trim();
      if (isSafeHttpUrl(href)) {
        nodes.push(
          <a
            key={key}
            href={href}
            target="_blank"
            rel="noopener noreferrer"
            className="text-primary underline underline-offset-2 hover:opacity-80"
          >
            {label}
          </a>
        );
      } else {
        nodes.push(token);
      }
    } else {
      nodes.push(token);
    }

    remaining = remaining.slice(match.index + token.length);
  }

  return nodes;
}

export function SafeMarkdown({ content }: { content: string }) {
  const lines = content.replace(/\r\n/g, '\n').split('\n');
  const blocks: React.ReactNode[] = [];
  let listType: 'ul' | 'ol' | null = null;
  let listItems: string[] = [];
  let quoteLines: string[] = [];
  let inCodeBlock = false;
  let codeLines: string[] = [];

  const flushList = (key: string) => {
    if (listItems.length === 0 || !listType) return;
    const ListTag = listType;
    blocks.push(
      <ListTag
        key={key}
        className={`my-1.5 space-y-1 pl-5 text-xs text-muted-foreground ${
          listType === 'ol' ? 'list-decimal' : 'list-disc'
        }`}
      >
        {listItems.map((item, i) => (
          <li key={`${key}-li-${i}`}>{renderInlineMarkdown(item, `${key}-li-${i}`)}</li>
        ))}
      </ListTag>
    );
    listItems = [];
    listType = null;
  };

  const flushQuote = (key: string) => {
    if (quoteLines.length === 0) return;
    blocks.push(
      <blockquote
        key={key}
        className="my-1.5 border-l-2 border-border pl-3 text-xs italic text-muted-foreground"
      >
        {quoteLines.map((q, i) => (
          <p key={`${key}-q-${i}`}>{renderInlineMarkdown(q, `${key}-q-${i}`)}</p>
        ))}
      </blockquote>
    );
    quoteLines = [];
  };

  const flushCodeBlock = (key: string) => {
    if (!inCodeBlock) return;
    blocks.push(
      <pre
        key={key}
        className="my-1.5 overflow-x-auto rounded-md border border-border bg-muted/60 p-2.5 font-mono text-[11px] leading-relaxed text-foreground"
      >
        <code>{codeLines.join('\n')}</code>
      </pre>
    );
    inCodeBlock = false;
    codeLines = [];
  };

  lines.forEach((rawLine, i) => {
    const trimmed = rawLine.trim();

    if (trimmed.startsWith('```')) {
      if (inCodeBlock) {
        flushCodeBlock(`code-${i}`);
      } else {
        flushList(`l-before-code-${i}`);
        flushQuote(`q-before-code-${i}`);
        inCodeBlock = true;
        codeLines = [];
      }
      return;
    }

    if (inCodeBlock) {
      codeLines.push(rawLine);
      return;
    }

    if (/^(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$/.test(trimmed)) {
      flushList(`l-before-hr-${i}`);
      flushQuote(`q-before-hr-${i}`);
      blocks.push(<hr key={`hr-${i}`} className="my-2 border-border" />);
      return;
    }

    if (/^[-*]\s+/.test(trimmed)) {
      flushQuote(`q-before-${i}`);
      if (listType && listType !== 'ul') {
        flushList(`l-switch-${i}`);
      }
      listType = 'ul';
      listItems.push(trimmed.replace(/^[-*]\s+/, ''));
      return;
    }

    if (/^\d+\.\s+/.test(trimmed)) {
      flushQuote(`q-before-${i}`);
      if (listType && listType !== 'ol') {
        flushList(`l-switch-${i}`);
      }
      listType = 'ol';
      listItems.push(trimmed.replace(/^\d+\.\s+/, ''));
      return;
    }

    if (trimmed.startsWith('>')) {
      flushList(`l-before-${i}`);
      quoteLines.push(trimmed.replace(/^>\s?/, ''));
      return;
    }

    flushList(`l-${i}`);
    flushQuote(`q-${i}`);

    if (!trimmed) {
      return;
    }

    if (trimmed.startsWith('### ')) {
      blocks.push(
        <h4 key={`h3-${i}`} className="mt-2.5 mb-1 text-xs font-semibold text-foreground">
          {renderInlineMarkdown(trimmed.slice(4), `h3-${i}`)}
        </h4>
      );
      return;
    }

    if (trimmed.startsWith('## ')) {
      blocks.push(
        <h3 key={`h2-${i}`} className="mt-3 mb-1 text-xs font-semibold text-foreground">
          {renderInlineMarkdown(trimmed.slice(3), `h2-${i}`)}
        </h3>
      );
      return;
    }

    if (trimmed.startsWith('# ')) {
      blocks.push(
        <h3 key={`h1-${i}`} className="mt-3 mb-1 text-sm font-semibold text-foreground">
          {renderInlineMarkdown(trimmed.slice(2), `h1-${i}`)}
        </h3>
      );
      return;
    }

    blocks.push(
      <p key={`p-${i}`} className="my-1 text-xs leading-relaxed text-muted-foreground">
        {renderInlineMarkdown(trimmed, `p-${i}`)}
      </p>
    );
  });

  flushCodeBlock('code-end');
  flushList('l-end');
  flushQuote('q-end');

  return <div>{blocks}</div>;
}
