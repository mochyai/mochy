import { describe, expect, it } from 'vitest'
import { decodePreviewText } from './decodeText'
import { inferPreviewKind } from './fileKinds'
import { renderSafeMarkdown } from './safeMarkdown'

describe('file preview text handling', () => {
  it('decodes UTF-8 BOM and GB18030 without changing source bytes', () => {
    const utf8 = new Uint8Array([0xef, 0xbb, 0xbf, 0x68, 0x69])
    expect(decodePreviewText(utf8)).toEqual({ text: 'hi', encoding: 'utf-8' })

    const gb18030 = new Uint8Array([0xd6, 0xd0, 0xce, 0xc4])
    expect(decodePreviewText(gb18030)).toEqual({ text: '中文', encoding: 'gb18030' })

    expect(decodePreviewText(new Uint8Array([0xff]))).toBeNull()
  })

  it('keeps HTML, XML, SVG, and scripts in the plain-text renderer', () => {
    expect(inferPreviewKind('page.html', 'text/html')).toBe('text')
    expect(inferPreviewKind('data.xml', 'application/xml')).toBe('text')
    expect(inferPreviewKind('icon.svg', 'image/svg+xml')).toBe('text')
    expect(inferPreviewKind('run.js', 'application/javascript')).toBe('text')
    expect(inferPreviewKind('report.docx', 'application/octet-stream')).toBe('unsupported')
    for (const codeFile of [
      'main.cpp',
      'main.cc',
      'main.cxx',
      'header.hpp',
      'header.hh',
      'header.h',
      'kernel.c',
      'lib.rs',
      'server.go',
      'Main.java',
      'App.kt',
      'View.swift',
      'app.rb',
      'index.php',
      'schema.sql',
      'Cargo.toml',
      'settings.ini',
    ]) {
      expect(inferPreviewKind(codeFile, 'application/octet-stream')).toBe('text')
    }
  })
})

describe('safe file markdown', () => {
  it('escapes raw HTML and never emits active images, links, scripts, or iframes', () => {
    const html = renderSafeMarkdown(
      '# title\n<img src="https://tracker.invalid/pixel">\n![remote](https://tracker.invalid/a.png)\n[link](https://tracker.invalid)\n<script>alert(1)</script>\n<iframe src="https://tracker.invalid"></iframe>'
    )

    expect(html).toContain('&lt;img')
    expect(html).toContain('[image: remote]')
    expect(html).not.toMatch(/<(img|a|script|iframe)\b/i)
    expect(html).not.toContain('src="https://tracker.invalid')
    expect(html).not.toContain('href="https://tracker.invalid')
  })
})
