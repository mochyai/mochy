import { describe, expect, it } from 'vitest'
import {
  isAgentsSpacePath,
  mayHoldDeliverableUri,
  parseDeliverableUri,
  resolveEnvAbsolutePath,
} from './deliverableUri'

describe('parseDeliverableUri', () => {
  it('parses valid attachment:/ and space:/ deliverable URIs', () => {
    expect(parseDeliverableUri('attachment:/node_1/0')).toEqual({
      kind: 'attachment',
      canonical: 'attachment:/node_1/0',
      node: 'node_1',
      idx: 0,
    })
    expect(parseDeliverableUri('ATTACHMENT:/n1/2')).toEqual({
      kind: 'attachment',
      canonical: 'attachment:/n1/2',
      node: 'n1',
      idx: 2,
    })
    expect(parseDeliverableUri('space:/Documents/report.pdf')).toEqual({
      kind: 'space',
      canonical: 'space:/Documents/report.pdf',
      path: 'Documents/report.pdf',
      name: 'report.pdf',
    })
    expect(parseDeliverableUri('space:/Reports/%E6%8A%A5%E5%91%8A.pdf')).toEqual({
      kind: 'space',
      canonical: 'space:/Reports/报告.pdf',
      path: 'Reports/报告.pdf',
      name: '报告.pdf',
    })
  })

  it('rejects File Space directories, roots, and protected .agents paths', () => {
    expect(parseDeliverableUri('space:/')).toBeUndefined()
    expect(parseDeliverableUri('space:/Documents/')).toBeUndefined()
    expect(parseDeliverableUri('space:/.agents')).toBeUndefined()
    expect(parseDeliverableUri('space:/.agents/memory.md')).toBeUndefined()
    expect(isAgentsSpacePath('.agents')).toBe(true)
    expect(isAgentsSpacePath('/.agents/skills/demo.md')).toBe(true)
    expect(isAgentsSpacePath('Documents/.agents/note.md')).toBe(false)
  })

  it('accepts POSIX absolute, Windows drive, and valid relative environment paths', () => {
    expect(parseDeliverableUri('/workspace/report.pdf')).toEqual({
      kind: 'env',
      canonical: '/workspace/report.pdf',
      path: '/workspace/report.pdf',
      absolute: true,
      name: 'report.pdf',
    })
    expect(parseDeliverableUri('/Users/alice/chart.png')).toEqual({
      kind: 'env',
      canonical: '/Users/alice/chart.png',
      path: '/Users/alice/chart.png',
      absolute: true,
      name: 'chart.png',
    })
    expect(parseDeliverableUri('/tmp/Makefile')).toEqual({
      kind: 'env',
      canonical: '/tmp/Makefile',
      path: '/tmp/Makefile',
      absolute: true,
      name: 'Makefile',
    })
    expect(parseDeliverableUri('C:\\work\\a.txt')).toEqual({
      kind: 'env',
      canonical: '/C:/work/a.txt',
      path: '/C:/work/a.txt',
      absolute: true,
      name: 'a.txt',
    })
    expect(parseDeliverableUri('C:%5Cwork%5Cb.txt')).toEqual({
      kind: 'env',
      canonical: '/C:/work/b.txt',
      path: '/C:/work/b.txt',
      absolute: true,
      name: 'b.txt',
    })
    expect(parseDeliverableUri('C:%5Cwork%5Csub%5C..%5Ca.txt')).toEqual({
      kind: 'env',
      canonical: '/C:/work/a.txt',
      path: '/C:/work/a.txt',
      absolute: true,
      name: 'a.txt',
    })
    expect(parseDeliverableUri('C:/work/a.txt')).toEqual({
      kind: 'env',
      canonical: '/C:/work/a.txt',
      path: '/C:/work/a.txt',
      absolute: true,
      name: 'a.txt',
    })
    expect(parseDeliverableUri('/C:/work/sub/../a.txt')).toEqual({
      kind: 'env',
      canonical: '/C:/work/a.txt',
      path: '/C:/work/a.txt',
      absolute: true,
      name: 'a.txt',
    })
    expect(parseDeliverableUri('./out/report.pdf')).toEqual({
      kind: 'env',
      canonical: './out/report.pdf',
      path: './out/report.pdf',
      absolute: false,
      name: 'report.pdf',
    })
    expect(parseDeliverableUri('docs/spec.md')).toEqual({
      kind: 'env',
      canonical: 'docs/spec.md',
      path: 'docs/spec.md',
      absolute: false,
      name: 'spec.md',
    })
    expect(parseDeliverableUri('README.md')).toEqual({
      kind: 'env',
      canonical: 'README.md',
      path: 'README.md',
      absolute: false,
      name: 'README.md',
    })
    expect(parseDeliverableUri('Makefile')).toEqual({
      kind: 'env',
      canonical: 'Makefile',
      path: 'Makefile',
      absolute: false,
      name: 'Makefile',
    })
    expect(parseDeliverableUri('main.cc')).toEqual({
      kind: 'env',
      canonical: 'main.cc',
      path: 'main.cc',
      absolute: false,
      name: 'main.cc',
    })
    for (const sourceFile of [
      'main.rs',
      'script.sh',
      'app.py',
      'main.go',
      'lib.rb',
      'app.ts',
      'index.js',
      'Program.cs',
      'Main.kt',
      'script.pl',
      'main.ml',
    ]) {
      expect(parseDeliverableUri(sourceFile)).toEqual({
        kind: 'env',
        canonical: sourceFile,
        path: sourceFile,
        absolute: false,
        name: sourceFile,
      })
    }
    expect(parseDeliverableUri('/workspace/%E6%8A%A5%E5%91%8A.pdf')).toEqual({
      kind: 'env',
      canonical: '/workspace/报告.pdf',
      path: '/workspace/报告.pdf',
      absolute: true,
      name: '报告.pdf',
    })
    expect(parseDeliverableUri('docs/a%23b.md')).toEqual({
      kind: 'env',
      canonical: 'docs/a%23b.md',
      path: 'docs/a#b.md',
      absolute: false,
      name: 'a#b.md',
    })
    expect(parseDeliverableUri('./example.com')).toEqual({
      kind: 'env',
      canonical: './example.com',
      path: './example.com',
      absolute: false,
      name: 'example.com',
    })
  })

  it.each([
    ['empty', ''],
    ['whitespace only', '   '],
    ['leading whitespace', ' /workspace/a.txt'],
    ['hash anchor', '#section-1'],
    ['relative hash fragment', 'docs/spec.md#intro'],
    ['query string', '?tab=1'],
    ['path with query', '/workspace/a.txt?download=1'],
    ['protocol-relative URL', '//example.com/a.pdf'],
    ['UNC path', '\\\\server\\share\\a.txt'],
    ['app api route', '/api/cloud-space/files'],
    ['traversed api route', '/tmp/../api/secret'],
    ['proc pseudo fs', '/proc/self/environ'],
    ['sys pseudo fs', '/sys/kernel/notes'],
    ['dev pseudo fs', '/dev/null'],
    ['root dir', '/'],
    ['dot', '.'],
    ['dotdot', '..'],
    ['trailing slash dir', '/workspace/out/'],
    ['trailing backslash dir', 'C:\\work\\'],
    ['encoded trailing backslash dir', 'C:%5Cwork%5C'],
    ['encoded bare drive root', 'C:%5C'],
    ['encoded UNC path', '%5C%5Cserver%5Cshare%5Ca.txt'],
    ['bare drive', 'C:'],
    ['drive relative without slash', 'C:relative.txt'],
    ['http URL', 'http://example.com/a.pdf'],
    ['https URL', 'https://example.com/a.pdf'],
    ['mailto URL', 'mailto:test@example.com'],
    ['javascript URL', 'javascript:alert(1)'],
    ['data URL', 'data:image/png;base64,AAAA'],
    ['blob URL', 'blob:https://app.test/1'],
    ['file URL', 'file:///etc/hosts'],
    ['bare single word without ext', 'hello'],
    ['bare domain', 'example.com'],
    ['bare multi-segment domain path', 'github.com/org/repo'],
    ['bare version token', 'v1.2'],
    ['bare numeric version token', '2.0.1'],
    ['encoded slash traversal', '/workspace/a%2Fb.txt'],
    ['encoded backslash traversal', '/workspace/a%5Cb.txt'],
    ['control char', '/workspace/a\nb.txt'],
  ])('strictly rejects %s (%s)', (_, input) => {
    expect(parseDeliverableUri(input)).toBeUndefined()
  })

  it('round-trips canonical deliverable URIs cleanly', () => {
    const samples = [
      'attachment:/n1/0',
      'space:/Documents/a.pdf',
      '/workspace/report.pdf',
      'C:\\work\\a.txt',
      './out/report.pdf',
      'docs/spec.md',
      'docs/a%23b.md',
      'README.md',
      'Makefile',
    ]
    for (const sample of samples) {
      const first = parseDeliverableUri(sample)
      expect(first).toBeDefined()
      expect(parseDeliverableUri(first?.canonical)).toEqual(first)
    }
  })
})

describe('resolveEnvAbsolutePath', () => {
  it('resolves relative POSIX and Windows paths against work_dir', () => {
    expect(resolveEnvAbsolutePath('./out/report.pdf', '/workspace')).toBe(
      '/workspace/out/report.pdf'
    )
    expect(resolveEnvAbsolutePath('docs/spec.md', '/tmp/work')).toBe('/tmp/work/docs/spec.md')
    expect(resolveEnvAbsolutePath('../shared/a.txt', '/workspace/app')).toBe(
      '/workspace/shared/a.txt'
    )
    expect(resolveEnvAbsolutePath('Makefile')).toBe('/workspace/Makefile')
    expect(resolveEnvAbsolutePath('docs/spec.md', 'C:\\Users\\alice\\repo')).toBe(
      '/C:/Users/alice/repo/docs/spec.md'
    )
    expect(resolveEnvAbsolutePath('C:\\work\\a.txt', '/workspace')).toBe('/C:/work/a.txt')
    expect(resolveEnvAbsolutePath('/var/data/b.png', '/workspace')).toBe('/var/data/b.png')
  })
})

describe('mayHoldDeliverableUri', () => {
  it('matches scheme refs, markdown links/images, reference definitions, and HTML anchors/imgs', () => {
    expect(mayHoldDeliverableUri('plain text without links')).toBe(false)
    expect(mayHoldDeliverableUri('<p>plain paragraph</p>')).toBe(false)
    expect(mayHoldDeliverableUri('see space:/report.pdf')).toBe(true)
    expect(mayHoldDeliverableUri('see attachment:/n1/0')).toBe(true)
    expect(mayHoldDeliverableUri('[report](/workspace/report.pdf)')).toBe(true)
    expect(mayHoldDeliverableUri('![chart](out/chart.png)')).toBe(true)
    expect(mayHoldDeliverableUri('[fig]: /workspace/chart.png')).toBe(true)
    expect(mayHoldDeliverableUri('<p><a href="/workspace/report.pdf">report</a></p>')).toBe(true)
    expect(mayHoldDeliverableUri('<p><img src="/workspace/chart.png"></p>')).toBe(true)
  })
})
