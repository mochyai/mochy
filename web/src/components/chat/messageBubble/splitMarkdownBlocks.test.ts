import MarkdownIt from 'markdown-it'
import { describe, expect, it } from 'vitest'
import {
  createMarkdownBlockSplitter,
  DEFAULT_CHUNK_TARGET_CHARS,
  splitMarkdownBlocks,
} from './splitMarkdownBlocks'

const md = new MarkdownIt('default', { html: true, linkify: false })

const normalizeHtml = (html: string) => html.replace(/>\n+</g, '><').trim()

const renderJoined = (split: ReturnType<typeof splitMarkdownBlocks>) =>
  normalizeHtml(
    [...split.settled.map((b) => b.markdown), split.tail].map((part) => md.render(part)).join('')
  )

const renderWhole = (doc: string) => normalizeHtml(md.render(doc))

describe('splitMarkdownBlocks', () => {
  it('leaves short or single-block documents unsplit', () => {
    expect(splitMarkdownBlocks('')).toEqual({
      settled: [],
      tail: '',
      settledCount: 0,
      settledLength: 0,
      settledBlockCount: 0,
    })
    expect(splitMarkdownBlocks('First paragraph.\n\nSecond paragraph.')).toMatchObject({
      settled: [],
      settledCount: 0,
      tail: 'First paragraph.\n\nSecond paragraph.',
    })
  })

  it('coalesces short prose blocks until reaching the chunk threshold and preserves HTML parity', () => {
    const shortPara = (i: number) => `Paragraph ${i}: ${'word '.repeat(25).trim()}.`
    const doc = Array.from({ length: 10 }, (_, i) => shortPara(i + 1)).join('\n\n')
    const split = splitMarkdownBlocks(doc)
    expect(split.settled.length).toBeGreaterThanOrEqual(1)
    expect(split.settled.length).toBeLessThan(5)
    expect(split.settled[0]!.markdown.length).toBeGreaterThanOrEqual(DEFAULT_CHUNK_TARGET_CHARS)
    expect(renderJoined(split)).toBe(renderWhole(doc))
  })

  it('freezes immediately after a heavy block once separated by a complete penultimate block', () => {
    const doc = [
      '```ts\nconst answer = 42\n```',
      'Explanation paragraph after the code block.',
      'Streaming frontier paragraph still growing',
    ].join('\n\n')
    const split = splitMarkdownBlocks(doc)
    expect(split.settled).toHaveLength(1)
    expect(split.settled[0]!.markdown).toBe('```ts\nconst answer = 42\n```')
    expect(split.tail).toBe(
      'Explanation paragraph after the code block.\n\nStreaming frontier paragraph still growing'
    )
    expect(renderJoined(split)).toBe(renderWhole(doc))
  })

  it('keeps settled chunk keys and object identities immutable during append-only streaming', () => {
    const splitter = createMarkdownBlockSplitter(80)
    const p1 = 'A'.repeat(90)
    const p2 = 'B'.repeat(90)
    const p3 = 'C'.repeat(30)

    const first = splitter(`${p1}\n\n${p2}\n\n${p3}`)
    expect(first.settled).toHaveLength(1)
    const chunk0 = first.settled[0]!

    const second = splitter(`${p1}\n\n${p2}\n\n${p3} more tokens`)
    expect(second.settled).toHaveLength(1)
    expect(second.settled[0]).toBe(chunk0)
    expect(second.settled[0]!.key).toBe('b-0')

    const third = splitter(`${p1}\n\n${p2}\n\n${p3} more tokens\n\n${'D'.repeat(40)}`)
    expect(third.settled).toHaveLength(2)
    expect(third.settled[0]).toBe(chunk0)
    expect(third.settled[1]!.key).toBe('b-1')
    expect(renderJoined(third)).toBe(
      renderWhole(`${p1}\n\n${p2}\n\n${p3} more tokens\n\n${'D'.repeat(40)}`)
    )
  })

  it('never splits inside nested fences, display math, admonitions, or multi-paragraph HTML containers', () => {
    const cases = [
      // Nested 4-backtick fence wrapping 3-backtick fences with blank lines
      '````md\n```ts\nconst x = 1\n```\n\n```ts\nconst y = 2\n```\n````\n\nAfter.\n\nTail.',
      // Multi-line $$ display math with blank lines
      '$$\na + b = c\n\nd + e = f\n$$\n\nAfter.\n\nTail.',
      // Multi-line \[ ... \] display math with blank lines
      '\\[\nx^2 + y^2 = z^2\n\nE = mc^2\n\\]\n\nAfter.\n\nTail.',
      // md-editor-v3 admonition with blank lines
      '!!! note Important\nFirst line.\n\nSecond line.\n!!!\n\nAfter.\n\nTail.',
      // Multi-paragraph <details> and <section> containers
      '<details>\n<summary>More</summary>\n\nHidden para 1.\n\nHidden para 2.\n\n</details>\n\nAfter.\n\nTail.',
      '<section>\n\nInner para 1.\n\nInner para 2.\n\n</section>\n\nAfter.\n\nTail.',
    ]

    for (const doc of cases) {
      const split = splitMarkdownBlocks(doc, { chunkTargetChars: 10 })
      expect(split.settled.length).toBeGreaterThanOrEqual(1)
      // The first settled chunk must hold the entire construct intact, never split mid-container.
      const first = split.settled[0]!.markdown
      expect(first).not.toContain('Tail.')
      if (doc.startsWith('````md')) expect(first.endsWith('````')).toBe(true)
      if (doc.startsWith('$$')) expect(first.endsWith('$$')).toBe(true)
      if (doc.startsWith('\\[')) expect(first.endsWith('\\]')).toBe(true)
      if (doc.startsWith('!!!')) expect(first.endsWith('!!!')).toBe(true)
      if (doc.startsWith('<details>')) expect(first).toContain('</details>')
      if (doc.startsWith('<section>')) expect(first).toContain('</section>')
      expect(renderJoined(split)).toBe(renderWhole(doc))
    }
  })

  it('does not treat inline code mentioning HTML tags as an unclosed HTML block', () => {
    const doc = [
      'Avoid clickable `<div>` elements in interactive UI.',
      'Use `<button>` or `<details>` instead for semantics.',
      'Third paragraph keeps streaming cleanly.',
    ].join('\n\n')
    const split = splitMarkdownBlocks(doc, { chunkTargetChars: 40 })
    expect(split.settled).toHaveLength(1)
    expect(renderJoined(split)).toBe(renderWhole(doc))
  })

  it('never splits loose lists or streaming list continuations (`1. a\\n\\n2` -> `1. a\\n\\n2. b`)', () => {
    const splitter = createMarkdownBlockSplitter(10)
    const partial = '1. First item\n\n   Continuation paragraph.\n\n2'
    expect(splitter(partial).settled).toHaveLength(0)

    const completed = `${partial}. Second item\n\nParagraph after list.\n\nFinal frontier.`
    const split = splitter(completed)
    expect(split.settled).toHaveLength(1)
    expect(split.settled[0]!.markdown).toContain('1. First item')
    expect(split.settled[0]!.markdown).toContain('2. Second item')
    expect(renderJoined(split)).toBe(renderWhole(completed))
  })

  it('never splits adjacent code-tab fences', () => {
    const doc = [
      '```js [demo:js]\nconsole.log(1)\n```',
      '```ts [demo:ts]\nconsole.log(2)\n```',
      'Paragraph after code tabs.',
      'Frontier line.',
    ].join('\n\n')
    const split = splitMarkdownBlocks(doc, { chunkTargetChars: 10 })
    expect(split.settled).toHaveLength(1)
    expect(split.settled[0]!.markdown).toContain('[demo:js]')
    expect(split.settled[0]!.markdown).toContain('[demo:ts]')
    expect(renderJoined(split)).toBe(renderWhole(doc))
  })

  it('falls back to a single preview when a reference-style link definition arrives at the bottom', () => {
    const splitter = createMarkdownBlockSplitter(40)
    const prefix = [
      'See the [architecture guide][arch] for details.',
      'Middle explanation paragraph of sufficient length.',
      'Third paragraph before definitions arrive.',
    ].join('\n\n')

    const beforeDef = splitter(prefix)
    expect(beforeDef.settled.length).toBeGreaterThanOrEqual(1)

    const withDef = `${prefix}\n\n[arch]: https://example.com/arch`
    const afterDef = splitter(withDef)
    expect(afterDef.settled).toHaveLength(0)
    expect(afterDef.tail).toBe(withDef)
    expect(renderJoined(afterDef)).toContain('href="https://example.com/arch"')

    // Also verify fallback when the active tail has NO `\n\n` (e.g. heading + hr + refDef or blockquote refDef).
    const splitterNoBlank = createMarkdownBlockSplitter(40)
    const prefixNoBlank = 'See the [architecture guide][arch] for details.\n\n### Notes\n---'
    expect(splitterNoBlank(prefixNoBlank).settled.length).toBe(1)
    const withTightDef = `${prefixNoBlank}\n[arch]: https://example.com/arch`
    const afterTightDef = splitterNoBlank(withTightDef)
    expect(afterTightDef.settled).toHaveLength(0)
    expect(afterTightDef.tail).toBe(withTightDef)
    expect(renderJoined(afterTightDef)).toContain('href="https://example.com/arch"')

    const splitterQuoted = createMarkdownBlockSplitter(40)
    expect(splitterQuoted(prefixNoBlank).settled.length).toBe(1)
    const withQuotedDef = `${prefixNoBlank}\n> [arch]: https://example.com/arch`
    const afterQuotedDef = splitterQuoted(withQuotedDef)
    expect(afterQuotedDef.settled).toHaveLength(0)
    expect(afterQuotedDef.tail).toBe(withQuotedDef)
    expect(renderJoined(afterQuotedDef)).toContain('href="https://example.com/arch"')
  })

  it('pins settled chunks while holdFreeze is true and never leaves an HTML-comment-only tail', () => {
    const splitter = createMarkdownBlockSplitter(20)
    const held = splitter('Para 1 is definitely long enough.\n\nPara 2.\n\nPara 3.', {
      holdFreeze: true,
    })
    expect(held.settled).toHaveLength(0)

    const commentTail = splitMarkdownBlocks(
      '```ts\nconst a = 1\n```\n\n<!-- hidden comment only -->\n\n<!-- second comment -->',
      { chunkTargetChars: 10 }
    )
    expect(commentTail.settled).toHaveLength(0)
  })

  it('resets cleanly on non-append replacement', () => {
    const splitter = createMarkdownBlockSplitter(20)
    const a = splitter('First long paragraph block.\n\nSecond block.\n\nThird block.')
    expect(a.settled).toHaveLength(1)

    const replaced = splitter('Completely rewritten short text')
    expect(replaced.settled).toHaveLength(0)
    expect(replaced.tail).toBe('Completely rewritten short text')
  })

  it('preserves meaningful trailing spaces inside settled chunks', () => {
    const doc = [
      '    const lineWithTrailingSpaces = 1   ',
      'Middle paragraph separating from frontier.',
      'Frontier paragraph.',
    ].join('\n\n')
    const split = splitMarkdownBlocks(doc, { chunkTargetChars: 10 })
    expect(split.settled).toHaveLength(1)
    expect(split.settled[0]!.markdown.endsWith('   ')).toBe(true)
    expect(split.settled[0]!.blockCount).toBe(1)
    expect(split.settled[0]!.hasAttachment).toBe(false)
    expect(split.settledBlockCount).toBe(1)
    expect(renderJoined(split)).toBe(renderWhole(doc))
  })

  it('normalizes split CRLF boundaries incrementally across streaming chunks', () => {
    const splitter = createMarkdownBlockSplitter(20)
    const chunk1 = 'First long paragraph block.\r'
    splitter(chunk1)
    const chunk2 = `${chunk1}\n\r\nSecond block.\r\n\r\nThird block.`
    const split = splitter(chunk2)
    expect(split.settled).toHaveLength(1)
    expect(split.settled[0]!.markdown).toBe('First long paragraph block.')
    expect(split.tail).toBe('Second block.\n\nThird block.')
    expect(renderJoined(split)).toBe(renderWhole(chunk2.replace(/\r\n?/g, '\n')))
  })
})
