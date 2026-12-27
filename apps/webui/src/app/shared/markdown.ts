/** Text with its inline marks. */
export interface Inline {
  kind: 'text' | 'code' | 'strong' | 'link';
  text: string;
  /** Of links, always http or https. */
  href?: string;
}

export interface ListItem {
  content: Inline[];
  depth: number;
  marker: string;
  /** Of task list items: whether the box is ticked. */
  done: boolean | null;
}

export type Block =
  | { kind: 'paragraph'; content: Inline[] }
  | { kind: 'heading'; content: Inline[] }
  | { kind: 'quote'; content: Inline[] }
  | { kind: 'code'; text: string }
  | { kind: 'list'; items: ListItem[] };

const fence = /^\s*(`{3,}|~{3,})/;
const heading = /^#{1,6}\s+(.*?)\s*#*$/;
const listItem = /^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$/;
const quote = /^\s*>\s?(.*)$/;
const task = /^\[([ xX])\]\s+(.*)$/;

/**
 * Reads the Markdown that models write: paragraphs, headings, lists, quotes, code, bold and
 * links. Anything else, HTML and images included, stays plain text, so untrusted text can neither
 * run anything nor load anything.
 */
export function parseMarkdown(source: string): Block[] {
  const blocks: Block[] = [];
  const lines = source.replaceAll('\r\n', '\n').split('\n');
  let paragraph: string[] = [];
  const endParagraph = () => {
    if (paragraph.length > 0) {
      blocks.push({ kind: 'paragraph', content: parseInline(paragraph.join('\n')) });
      paragraph = [];
    }
  };

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const last = blocks[blocks.length - 1];
    const open = fence.exec(line);
    if (open) {
      endParagraph();
      const code: string[] = [];
      for (i++; i < lines.length && !lines[i].trimStart().startsWith(open[1]); i++) {
        code.push(lines[i]);
      }
      blocks.push({ kind: 'code', text: code.join('\n') });
      continue;
    }
    if (!line.trim()) {
      endParagraph();
      continue;
    }
    const title = heading.exec(line);
    if (title) {
      endParagraph();
      blocks.push({ kind: 'heading', content: parseInline(title[1]) });
      continue;
    }
    const item = listItem.exec(line);
    if (item) {
      endParagraph();
      const box = task.exec(item[3]);
      const entry: ListItem = {
        content: parseInline(box ? box[2] : item[3]),
        depth: Math.min(Math.floor(item[1].replaceAll('\t', '  ').length / 2), 4),
        marker: /^\d/.test(item[2]) ? item[2] : '•',
        done: box ? box[1] !== ' ' : null,
      };
      if (last?.kind === 'list') {
        last.items.push(entry);
      } else {
        blocks.push({ kind: 'list', items: [entry] });
      }
      continue;
    }
    const quoted = quote.exec(line);
    if (quoted) {
      endParagraph();
      blocks.push({ kind: 'quote', content: parseInline(quoted[1]) });
      continue;
    }
    paragraph.push(line.trim());
  }
  endParagraph();
  return blocks;
}

const inline =
  /(`+)([\s\S]+?)\1(?!`)|\*\*([^*]+)\*\*|\[([^\]\n]+)\]\((https?:\/\/[^\s)]+)\)|(https?:\/\/[^\s<>"'`)\]]+)/g;

function parseInline(source: string): Inline[] {
  const parts: Inline[] = [];
  let from = 0;
  for (const match of source.matchAll(inline)) {
    const [whole, , code, strong, label, href, bare] = match;
    if (match.index > from) {
      parts.push({ kind: 'text', text: source.slice(from, match.index) });
    }
    from = match.index + whole.length;
    if (code !== undefined) {
      parts.push({ kind: 'code', text: code });
    } else if (strong !== undefined) {
      parts.push({ kind: 'strong', text: strong });
    } else if (href !== undefined) {
      parts.push({ kind: 'link', text: label, href });
    } else {
      // A sentence's own punctuation is not part of the address it ends with.
      const url = bare.replace(/[.,;:!?]+$/, '');
      parts.push({ kind: 'link', text: url, href: url });
      from -= bare.length - url.length;
    }
  }
  if (from < source.length) {
    parts.push({ kind: 'text', text: source.slice(from) });
  }
  return parts;
}
