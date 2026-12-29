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
              { kind: 'strong', content: [{ kind: 'text', text: 'Fix' }] },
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

  it('reads a table, filling in missing cells and dropping extra ones', () => {
    const source =
      'Behaviour:\n| Case | Tab |\n|:--|---|\n| `a \\| b` | **Shown** |\n| Upcoming |\n| x | y | z |\nAfter\n\nEnd';
    const text = (value: string) => [{ kind: 'text', text: value }];
    expect(parseMarkdown(source)).toEqual([
      { kind: 'paragraph', content: text('Behaviour:') },
      {
        kind: 'table',
        header: [text('Case'), text('Tab')],
        rows: [
          [[{ kind: 'code', text: 'a | b' }], [{ kind: 'strong', content: text('Shown') }]],
          [text('Upcoming'), []],
          [text('x'), text('y')],
          [text('After'), []],
        ],
      },
      { kind: 'paragraph', content: text('End') },
    ]);
  });

  it('leaves pipes that make no table as text', () => {
    for (const source of ['a | b\nc | d', 'a | b\n---', 'a | b']) {
      expect(parseMarkdown(source)).toEqual([
        { kind: 'paragraph', content: [{ kind: 'text', text: source }] },
      ]);
    }
  });

  it('reads code inside bold', () => {
    expect(parseMarkdown('**`src/**/a.ts`:** use `b`')).toEqual([
      {
        kind: 'paragraph',
        content: [
          {
            kind: 'strong',
            content: [
              { kind: 'code', text: 'src/**/a.ts' },
              { kind: 'text', text: ':' },
            ],
          },
          { kind: 'text', text: ' use ' },
          { kind: 'code', text: 'b' },
        ],
      },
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
