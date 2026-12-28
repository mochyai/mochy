import { describe, expect, it } from 'vitest'
import { formatMarkdownQuote, mergeQuotedMarkdown } from './formatMarkdownQuote'

describe('formatMarkdownQuote', () => {
  it('formats a single trimmed line with > prefix', () => {
    expect(formatMarkdownQuote('  需要先做一次压测  ')).toBe('> 需要先做一次压测')
    expect(formatMarkdownQuote('   \n  \t  ')).toBe('')
  })

  it('preserves blank lines inside multi-paragraph quotes so the blockquote stays intact', () => {
    expect(formatMarkdownQuote('\n第一段结论\n\n第二段建议\n')).toBe(
      '> 第一段结论\n>\n> 第二段建议'
    )
  })

  it('wraps multi-line code selections in a fenced block inside > and dedents common spaces', () => {
    const code = '    const a = 1\n    const b = ```x```\n'
    expect(formatMarkdownQuote(code, { code: true })).toBe(
      '> ````\n> const a = 1\n> const b = ```x```\n> ````'
    )
  })

  it('keeps single-line code selections lightweight without fences', () => {
    expect(formatMarkdownQuote('  npm run verify  ', { code: true })).toBe('> npm run verify')
  })
})

describe('mergeQuotedMarkdown', () => {
  it('inserts into an empty composer with a trailing blank line and caret at the end', () => {
    const res = mergeQuotedMarkdown('', '> 一句引用')
    expect(res).toEqual({ value: '> 一句引用\n\n', caret: '> 一句引用\n\n'.length })
  })

  it('chains sequential quotes cleanly with paragraph separation', () => {
    const first = mergeQuotedMarkdown('', '> 第一句')
    const second = mergeQuotedMarkdown(first.value, '> 第二句', first.caret)
    expect(second).toEqual({
      value: '> 第一句\n\n> 第二句\n\n',
      caret: '> 第一句\n\n> 第二句\n\n'.length,
    })
  })

  it('inserts at the start or end of existing draft text without swallowing subsequent text', () => {
    const atEnd = mergeQuotedMarkdown('这句怎么改？', '> 原文', 6)
    expect(atEnd).toEqual({
      value: '这句怎么改？\n\n> 原文\n\n',
      caret: '这句怎么改？\n\n> 原文\n\n'.length,
    })

    const atStart = mergeQuotedMarkdown('这句怎么改？', '> 原文', 0)
    expect(atStart).toEqual({
      value: '> 原文\n\n这句怎么改？',
      caret: '> 原文\n\n'.length,
    })
  })

  it('places caret after existing paragraph breaks following the insertion point', () => {
    const doubleBreak = mergeQuotedMarkdown('前文\n\n后文', '> 引用', 2)
    expect(doubleBreak.value).toBe('前文\n\n> 引用\n\n后文')
    expect(doubleBreak.value.slice(0, doubleBreak.caret)).toBe('前文\n\n> 引用\n\n')

    const singleBreak = mergeQuotedMarkdown('前文\n后文', '> 引用', 2)
    expect(singleBreak.value).toBe('前文\n\n> 引用\n\n后文')
    expect(singleBreak.value.slice(0, singleBreak.caret)).toBe('前文\n\n> 引用\n\n')
  })
})
