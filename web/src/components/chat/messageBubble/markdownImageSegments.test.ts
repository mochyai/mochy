import { describe, expect, it } from 'vitest'
import {
  messageMarkdownImages,
  splitMarkdownImages,
  type MarkdownSegment,
} from './markdownImageSegments'

// The segments as [kind, text or refs]: keys are checked on their own.
const shape = (segments: MarkdownSegment[]) =>
  segments.map((segment) =>
    segment.kind === 'text'
      ? ['text', segment.markdown]
      : segment.kind === 'images'
        ? ['images', segment.images.map((image) => image.ref).join(' ')]
        : ['files', segment.files.map((file) => file.ref).join(' ')]
  )
const split = (markdown: string) => shape(splitMarkdownImages(markdown).segments)

describe('splitMarkdownImages: what splits', () => {
  it('keeps a reply without attachment references whole, unparsed', () => {
    const markdown = '# 标题\n\n![图](https://x.test/a.png)\n\n正文'
    expect(splitMarkdownImages(markdown)).toEqual({
      segments: [{ kind: 'text', key: 't-0', markdown }],
      textRefs: [],
      textFileRefs: [],
    })
  })

  it('splits text, a picture paragraph and text into three segments', () => {
    expect(split('先看这张：\n\n![图](attachment:/n1/0)\n\n然后是说明。')).toEqual([
      ['text', '先看这张：'],
      ['images', 'attachment:/n1/0'],
      ['text', '然后是说明。'],
    ])
  })

  it('splits a picture written inside a line, keeping the words around it', () => {
    expect(split('前文 ![](attachment:/n1/0) 后文')).toEqual([
      ['text', '前文'],
      ['images', 'attachment:/n1/0'],
      ['text', '后文'],
    ])
    expect(split('第一行\n![](attachment:/n1/0)\n    第三行')).toEqual([
      ['text', '第一行'],
      ['images', 'attachment:/n1/0'],
      ['text', '第三行'],
    ])
  })

  it('makes neighbouring pictures one pile, across lines and paragraphs', () => {
    expect(
      split('![](attachment:/n1/0) ![](attachment:/n1/1)\n\n![](attachment:/n2/0)\n\n结尾')
    ).toEqual([
      ['images', 'attachment:/n1/0 attachment:/n1/1 attachment:/n2/0'],
      ['text', '结尾'],
    ])
  })

  it('shows a picture repeated within one pile once', () => {
    expect(split('![a](attachment:/n1/0)![b](attachment:/n1/0)')).toEqual([
      ['images', 'attachment:/n1/0'],
    ])
  })

  it('keeps pictures with words between them in separate piles', () => {
    expect(split('![](attachment:/n1/0) 和 ![](attachment:/n1/1)')).toEqual([
      ['images', 'attachment:/n1/0'],
      ['text', '和'],
      ['images', 'attachment:/n1/1'],
    ])
  })

  it('splits a picture by reference and keeps the definitions for every text part', () => {
    const markdown =
      '见[文档][doc]：\n\n![架构][fig]\n\n还有[文档][doc]。\n\n[fig]: attachment:/n1/0\n[doc]: https://x.test/doc'
    const definitions = '[fig]: attachment:/n1/0\n[doc]: https://x.test/doc'
    expect(split(markdown)).toEqual([
      ['text', `${definitions}\n\n见[文档][doc]：`],
      ['images', 'attachment:/n1/0'],
      ['text', `${definitions}\n\n还有[文档][doc]。`],
    ])
    expect(split('![fig][]\n\n[fig]: attachment:/n1/2')).toEqual([['images', 'attachment:/n1/2']])
    expect(split('![fig]\n\n[fig]: attachment:/n1/3')).toEqual([['images', 'attachment:/n1/3']])
  })

  it('takes the alt text and writes the reference in canonical form', () => {
    const { segments } = splitMarkdownImages('![一只猫](attachment:/node_1-a/12)')
    expect(segments).toEqual([
      { kind: 'images', key: 'i-0', images: [{ ref: 'attachment:/node_1-a/12', alt: '一只猫' }] },
    ])
  })

  it('keys segments by their place, so earlier ones keep theirs as the reply grows', () => {
    const before = splitMarkdownImages('文字\n\n![](attachment:/n1/0)').segments
    const after = splitMarkdownImages('文字\n\n![](attachment:/n1/0)\n\n更多').segments
    expect(before.map((s) => s.key)).toEqual(['t-0', 'i-1'])
    expect(after.map((s) => s.key)).toEqual(['t-0', 'i-1', 't-2'])
  })

  it('reads the scheme in any case, as a reference is parsed', () => {
    expect(split('前文\n\n![](ATTACHMENT:/n1/0)\n\n![](Attachment:/n1/1)')).toEqual([
      ['text', '前文'],
      ['images', 'attachment:/n1/0 attachment:/n1/1'],
    ])
    expect(splitMarkdownImages('> ![](Attachment:/n1/2)').textRefs).toEqual(['attachment:/n1/2'])
  })

  it('splits beside a span that closes before the picture', () => {
    expect(split('**粗** ![](attachment:/n1/0) 后')).toEqual([
      ['text', '**粗**'],
      ['images', 'attachment:/n1/0'],
      ['text', '后'],
    ])
  })

  it('reads Windows line endings', () => {
    expect(split('a\r\n\r\n![](attachment:/n1/0)\r\n\r\nb')).toEqual([
      ['text', 'a'],
      ['images', 'attachment:/n1/0'],
      ['text', 'b'],
    ])
  })
})

describe('splitMarkdownImages: what never splits', () => {
  it.each([
    ['a fenced code block', '```md\n![](attachment:/n1/0)\n```'],
    ['a tilde fence', '~~~\n![](attachment:/n1/0)\n~~~'],
    ['an indented code block', '说明\n\n    ![](attachment:/n1/0)'],
    ['inline code', '写成 `![](attachment:/n1/0)` 即可'],
  ])('leaves %s as text with no references', (_, markdown) => {
    expect(splitMarkdownImages(markdown)).toEqual({
      segments: [{ kind: 'text', key: 't-0', markdown }],
      textRefs: [],
      textFileRefs: [],
    })
  })

  it.each([
    ['a quote', '> ![](attachment:/n1/0)'],
    ['a list', '- ![](attachment:/n1/0)'],
    ['a table', '| a |\n| - |\n| ![](attachment:/n1/0) |'],
    ['a link', '[![](attachment:/n1/0)](https://x.test)'],
    ['bold text', '**先看 ![](attachment:/n1/0) 再比较**'],
    ['emphasis', '*先看 ![](attachment:/n1/0)* 再比较'],
    ['a strikethrough', '~~旧图 ![](attachment:/n1/0)~~'],
    ['a heading', '# ![](attachment:/n1/0)'],
  ])('keeps a picture in %s in the text, to resolve there', (_, markdown) => {
    expect(splitMarkdownImages(markdown)).toEqual({
      segments: [{ kind: 'text', key: 't-0', markdown }],
      textRefs: ['attachment:/n1/0'],
      textFileRefs: [],
    })
  })

  it('splits top-level pictures and keeps nested ones in their text', () => {
    const result = splitMarkdownImages('> ![](attachment:/n1/0)\n\n![](attachment:/n1/1)')
    expect(shape(result.segments)).toEqual([
      ['text', '> ![](attachment:/n1/0)'],
      ['images', 'attachment:/n1/1'],
    ])
    expect(result.textRefs).toEqual(['attachment:/n1/0'])
  })

  it('splits standalone file links and space images into independent bubbles while keeping inline prose links intact', () => {
    expect(
      split(
        '报告已整理好。\n\n[报告.pdf](space:/Documents/报告.pdf)\n\n![架构](space:/Pictures/架构.png)\n\n细节见 [config.json](space:/Projects/config.json)。'
      )
    ).toEqual([
      ['text', '报告已整理好。'],
      ['files', 'space:/Documents/报告.pdf'],
      ['images', 'space:/Pictures/架构.png'],
      ['text', '细节见 [config.json](space:/Projects/config.json)。'],
    ])
    expect(
      splitMarkdownImages('细节见 [config.json](space:/Projects/config.json)。').textFileRefs
    ).toEqual(['space:/Projects/config.json'])
    expect(
      splitMarkdownImages('细节见 [config.json](space:/Projects/config.json)。').textRefs
    ).toEqual([])
  })

  it('splits single-newline standalone file links and env images into independent bubbles', () => {
    expect(split('报告已生成：\n[report](space:/report.pdf)\n请查收。')).toEqual([
      ['text', '报告已生成：'],
      ['files', 'space:/report.pdf'],
      ['text', '请查收。'],
    ])
    expect(split('前文\n![chart](/workspace/chart.png)\n后文')).toEqual([
      ['text', '前文'],
      ['images', '/workspace/chart.png'],
      ['text', '后文'],
    ])
    expect(split('前文\n[a.pdf](space:/a.pdf)\n[b.txt](C:\\work\\b.txt)\n后文')).toEqual([
      ['text', '前文'],
      ['files', 'space:/a.pdf /C:/work/b.txt'],
      ['text', '后文'],
    ])
    expect(
      split('细节见 [config.json](./config.json)：\n[report.pdf](/workspace/report.pdf)\n完成。')
    ).toEqual([
      ['text', '细节见 [config.json](./config.json)：'],
      ['files', '/workspace/report.pdf'],
      ['text', '完成。'],
    ])
    expect(
      splitMarkdownImages(
        '细节见 [config.json](./config.json)：\n[report.pdf](/workspace/report.pdf)\n完成。'
      ).textFileRefs
    ).toEqual(['./config.json'])
  })

  it.each([
    ['a fenced code block with file link', '```md\n[report](space:/report.pdf)\n```'],
    ['an indented code block with file link', '说明\n\n    [report](/workspace/report.pdf)'],
    ['inline code with file link', '写成 `[report](/workspace/report.pdf)` 即可'],
  ])('never splits %s', (_, markdown) => {
    expect(splitMarkdownImages(markdown)).toEqual({
      segments: [{ kind: 'text', key: 't-0', markdown }],
      textRefs: [],
      textFileRefs: [],
    })
  })

  it.each([
    ['a blockquote', '> 前文\n> [report](space:/report.pdf)\n> 后文', ['space:/report.pdf']],
    ['a list item', '- 项目\n  [report](/workspace/report.pdf)', ['/workspace/report.pdf']],
    ['a table cell', '| 文件 |\n| - |\n| [report](docs/spec.md) |', ['docs/spec.md']],
    ['bold span', '**[report](space:/report.pdf)**', ['space:/report.pdf']],
    ['multiline emphasis span', '*开始\n[report](space:/report.pdf)\n结束*', ['space:/report.pdf']],
  ])('keeps standalone-looking file link inside %s inline', (_, markdown, expectedRefs) => {
    expect(splitMarkdownImages(markdown)).toEqual({
      segments: [{ kind: 'text', key: 't-0', markdown }],
      textRefs: [],
      textFileRefs: expectedRefs,
    })
  })

  it.each([
    ['a malformed reference', '![](attachment:/n1/01)'],
    ['a reference with authority', '![](attachment://n1/0)'],
    ['an image from elsewhere', '![](https://x.test/attachment:/n1/0)'],
    ['raw HTML', '<img src="attachment:/n1/0">'],
    ['a protected .agents link', '[secret](space:/.agents/memory.md)'],
    ['an anchor link', '[top](#section)'],
    ['a query link', '[tab](?tab=1)'],
    ['a protocol-relative link', '[cdn](//example.com/a.pdf)'],
    ['an api path link', '[api](/api/cloud-space/files)'],
    ['a directory link', '[dir](/workspace/out/)'],
  ])('does not split %s', (_, markdown) => {
    expect(splitMarkdownImages(markdown)).toEqual({
      segments: [{ kind: 'text', key: 't-0', markdown }],
      textRefs: [],
      textFileRefs: [],
    })
  })
})

it('reuses a message split until the streamed text changes', () => {
  const message = {}
  const first = messageMarkdownImages(message, 'intro')
  expect(messageMarkdownImages(message, 'intro')).toBe(first)
  const full = messageMarkdownImages(message, 'intro\n\n![pic](attachment:/n1/0)')
  expect(full).not.toBe(first)
  expect(full.segments.at(-1)?.kind).toBe('images')
})
