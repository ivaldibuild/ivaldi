import { parseMarkdown } from './markdown';

describe('parseMarkdown', () => {
  it('reads the blocks models write', () => {
    const blocks = parseMarkdown(
      '# Plan\n\n1. Read `a.ts`\n2. **Fix** it\n\n```ts\n# not a title\n```',
    );
    expect(blocks).toEqual([
      { kind: 'heading', content: [{ kind: 'text', text: 'Plan' }] },
      {
        kind: 'list',
        items: [
          {
            content: [
              { kind: 'text', text: 'Read ' },
              { kind: 'code', text: 'a.ts' },
            ],
            depth: 0,
            marker: '1.',
            done: null,
          },
          {
            content: [
              { kind: 'strong', text: 'Fix' },
              { kind: 'text', text: ' it' },
            ],
            depth: 0,
            marker: '2.',
            done: null,
          },
        ],
      },
      { kind: 'code', text: '# not a title' },
    ]);
  });

  it('links only web addresses, and leaves HTML as text', () => {
    const source = '[run](javascript:alert(1)) <img src=x onerror=alert(1)> https://a.test/b.';
    expect(parseMarkdown(source)).toEqual([
      {
        kind: 'paragraph',
        content: [
          { kind: 'text', text: '[run](javascript:alert(1)) <img src=x onerror=alert(1)> ' },
          { kind: 'link', text: 'https://a.test/b', href: 'https://a.test/b' },
          { kind: 'text', text: '.' },
        ],
      },
    ]);
  });
});
