import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { MdPreview, config } from 'md-editor-v3'
import {
  createStreamingSanitizer,
  sanitizeMarkdownDom,
  sanitizeMarkdownHtml,
  sanitizingMermaid,
} from './markdownSanitizer'

const parse = (html: string) => {
  const root = document.createElement('div')
  root.innerHTML = html
  return root
}

describe('markdown sanitizer: untrusted HTML', () => {
  it.each([
    ['script tags', '<p>a</p><script>alert(1)</script>', 'script'],
    ['inline style sheets', '<style>body{display:none}</style><p>a</p>', 'style'],
    ['forms', '<form action="https://evil.test"><input name="q"></form>', 'form'],
    ['iframes', '<iframe src="https://evil.test"></iframe>', 'iframe'],
    ['objects', '<object data="x.swf"></object>', 'object'],
  ])('removes %s', (_, html, tag) => {
    expect(parse(sanitizeMarkdownHtml(html)).querySelector(tag)).toBeNull()
  })

  it('strips event handlers but keeps the element and its safe attributes', () => {
    const root = parse(
      sanitizeMarkdownHtml('<img src="https://x.test/a.png" alt="a" onerror="alert(1)">')
    )
    const img = root.querySelector('img')
    expect(img?.getAttribute('src')).toBe('https://x.test/a.png')
    expect(img?.getAttribute('alt')).toBe('a')
    expect(img?.hasAttribute('onerror')).toBe(false)
  })

  it('drops script URLs and keeps ordinary links', () => {
    const root = parse(
      sanitizeMarkdownHtml('<a href="javascript:alert(1)">x</a><a href="https://ok.test/">y</a>')
    )
    const [bad, good] = root.querySelectorAll('a')
    expect(bad?.hasAttribute('href')).toBe(false)
    expect(good?.getAttribute('href')).toBe('https://ok.test/')
  })

  it('drops inline handlers on labels unless they are md-editor code-tab handlers', () => {
    const tab =
      "this.getRootNode().querySelectorAll('.md-editor-codetab-preview-v-0-0-0').forEach(e => e.click())"
    const root = parse(
      sanitizeMarkdownHtml(
        `<label for="a" onclick="${tab}">js</label><label onclick="alert(1)">x</label>` +
          `<span onclick="${tab}">s</span>`
      )
    )
    const [codeTab, injected] = root.querySelectorAll('label')
    expect(codeTab?.getAttribute('onclick')).toBe(tab)
    expect(injected?.hasAttribute('onclick')).toBe(false)
    expect(root.querySelector('span')?.hasAttribute('onclick')).toBe(false)
  })

  it('neutralizes rawtext closing tags smuggled inside attributes', () => {
    const payloads = [
      '<p title="</noscript><img src=x onerror=alert(1)>">a</p>',
      '<noscript><p title="</noscript><img src=x onerror=alert(1)>">a</p></noscript>',
      '<p title="</xmp><img src=x onerror=alert(1)>">a</p>',
      '<xmp><p title="</xmp><img src=x onerror=alert(1)>">a</p></xmp>',
    ]
    for (const html of payloads) {
      const cleaned = sanitizeMarkdownHtml(html)
      const root = parse(cleaned)
      expect(root.querySelector('script, noscript, xmp')).toBeNull()
      expect(root.querySelector('[onerror]')).toBeNull()
      for (const el of root.querySelectorAll('*')) {
        for (const attr of el.attributes) {
          expect(attr.name.toLowerCase()).not.toMatch(/^on/)
          expect(attr.value.toLowerCase()).not.toMatch(/<\/(?:noscript|xmp)/)
        }
      }
    }
  })

  it('drops nested form elements across reassembly and template boundaries', () => {
    const payloads = [
      '<form><div>{</form><form>{evil}</form>}',
      '<form><div><form action="https://evil.test"><input name="q"></form></div></form>',
      '<form><template><form action="https://evil.test"><img src="x" onerror="alert(1)"></form></template></form>',
    ]
    for (const html of payloads) {
      const cleaned = sanitizeMarkdownHtml(html)
      const root = parse(cleaned)
      expect(cleaned.toLowerCase()).not.toContain('<form')
      expect(root.querySelector('form')).toBeNull()
      expect(root.querySelector('[onerror]')).toBeNull()
    }
  })

  it('returns empty output for empty input', () => {
    expect(sanitizeMarkdownHtml('')).toBe('')
  })
})

describe('markdown sanitizer: rendered Markdown survives', () => {
  it('keeps headings, lists, tables, highlighted code and data attributes intact', () => {
    const html = [
      '<h2 id="intro" data-line="0">Intro</h2>',
      '<ul><li><input type="checkbox" checked disabled> done</li></ul>',
      '<table><thead><tr><th>a</th></tr></thead><tbody><tr><td>1</td></tr></tbody></table>',
      '<div class="md-editor-code" open><pre><code class="language-ts">',
      '<span class="hljs-keyword">const</span> x = 1</code></pre></div>',
      '<p class="md-editor-mermaid" data-closed="true" data-line="9">graph TD; A--&gt;B</p>',
    ].join('')
    expect(sanitizeMarkdownHtml(html)).toBe(parse(html).innerHTML)
  })

  it('keeps KaTeX layout styles and MathML', () => {
    const html =
      '<span class="katex"><span class="katex-mathml"><math xmlns="http://www.w3.org/1998/Math/MathML">' +
      '<mi>x</mi></math></span><span class="katex-html" aria-hidden="true">' +
      '<span class="strut" style="height:0.43em;"></span></span></span>'
    expect(sanitizeMarkdownHtml(html)).toBe(html)
  })
})

// md-editor pastes a cached diagram back into the HTML it sanitizes: mermaid's <svg>, its
// stylesheet scoped to the svg's id, and HTML labels in <foreignObject>.
describe('markdown sanitizer: mermaid diagrams', () => {
  const ID = 'mwxnc1n6rlskgoyp1u'
  const diagram = (css: string, id = ID, body = '') =>
    `<p class="md-editor-mermaid" data-processed=""><svg id="${id}" xmlns="http://www.w3.org/2000/svg">` +
    `<style>${css}</style>${body}</svg></p>`
  const label =
    '<g class="node"><rect></rect><foreignObject width="40" height="20">' +
    '<div xmlns="http://www.w3.org/1999/xhtml"><span class="nodeLabel"><p>A</p></span></div>' +
    '</foreignObject></g>'
  const rules = (html: string) =>
    [...sanitizeMarkdownDom(html).querySelectorAll('style')].map((s) => s.textContent ?? '')

  it("keeps the diagram's own stylesheet, its HTML labels and its text baselines", () => {
    const body = sanitizeMarkdownDom(
      diagram(
        `#${ID} .node rect{fill:#ececff}#${ID}{font-size:16px}`,
        ID,
        `${label}<text dominant-baseline="central">Alice</text>`
      )
    )
    const css = body.querySelector('svg > style')?.textContent ?? ''
    expect(css).toContain(`#${ID} .node rect`)
    expect(css).toContain('font-size: 16px')
    expect(body.querySelector('foreignObject span.nodeLabel p')?.textContent).toBe('A')
    expect(body.querySelector('text')?.getAttribute('dominant-baseline')).toBe('central')
  })

  it('drops every rule that could reach past the diagram and keeps the rest', () => {
    const css = [
      `#${ID} .label{color:red}`,
      `#${ID} > g{opacity:.5}`,
      `#${ID} ~ p{display:none}`,
      `#${ID}+p{display:none}`,
      `#${ID} .a, body{display:none}`,
      `body #${ID}{display:none}`,
      `#${ID}x .a{display:none}`,
      `:is(#${ID}, body) .a{display:none}`,
      `#${ID}{& ~ p{display:none}}`,
      `@media screen{#${ID} .b{fill:blue}}`,
      '@import url(https://evil.test/x.css);',
      '@font-face{font-family:Inter;src:url(https://evil.test/f.woff2)}',
      '@keyframes spin{to{opacity:0}}',
    ].join('\n')
    const [kept = ''] = rules(diagram(css))
    expect(kept).toContain(`#${ID} .label`)
    expect(kept).toContain(`#${ID} > g`)
    expect(kept).not.toMatch(/display|@|blue/)
  })

  it.each([
    ['outside any svg', '<style>p{color:red}</style><p>a</p>'],
    ['in an svg without an id', '<svg><style>svg{color:red}</style></svg>'],
    ['in an svg whose id an app element could carry', diagram('#app *{display:none}', 'app')],
    ['below the svg root', `<svg id="${ID}"><g><style>#${ID} g{fill:red}</style></g></svg>`],
    [
      'in a label',
      diagram(
        '',
        ID,
        `<foreignObject><div><style>#${ID} p{color:red}</style></div></foreignObject>`
      ),
    ],
  ])('removes a <style> %s', (_, html) => {
    expect(rules(html).filter(Boolean)).toEqual([])
  })

  it('sanitizes the HTML inside labels like any other', () => {
    const body = sanitizeMarkdownDom(
      diagram(
        '',
        ID,
        '<foreignObject><div><img src="x" onerror="alert(1)"><script>alert(1)</script></div></foreignObject>'
      )
    )
    expect(body.querySelector('foreignObject img')?.hasAttribute('onerror')).toBe(false)
    expect(body.querySelector('script')).toBeNull()
  })

  it('gives the same diagram back when md-editor sanitizes it again', () => {
    const once = sanitizeMarkdownHtml(
      diagram(`#${ID} .node rect{fill:#ececff;stroke:#9370db}`, ID, label)
    )
    expect(sanitizeMarkdownHtml(once)).toBe(once)
  })
})

describe('markdown sanitizer: echarts fences', () => {
  const chart = (body: string, closed = 'true') =>
    `<div class="md-editor-echarts" data-closed="${closed}" style="width: 100%;">${body}</div>`
  const chartOf = (html: string) => sanitizeMarkdownDom(html).querySelector('div')

  it('normalizes a JSON5 option object to plain JSON for md-editor to draw', () => {
    const el = chartOf(chart("{ xAxis: { type: 'category' }, series: [{ data: [1, 2], }] }"))
    expect(JSON.parse(el?.textContent ?? '')).toEqual({
      xAxis: { type: 'category' },
      series: [{ data: [1, 2] }],
    })
    expect(el?.hasAttribute('data-processed')).toBe(false)
  })

  it.each([
    ['code', '(() => { window.pwned = 1; return {} })()'],
    ['a function option', '{ formatter: function () { return 1 } }'],
    ['a non-object', '42'],
    ['empty text', ''],
  ])('marks %s as processed so md-editor never evaluates it', (_, body) => {
    const el = chartOf(chart(body.replace(/</g, '&lt;')))
    expect(el?.hasAttribute('data-processed')).toBe(true)
    expect(el?.textContent).toBe(body)
  })

  it('leaves a still-streaming fence for md-editor to skip until it closes', () => {
    const el = chartOf(chart('{ xAxis:', 'false'))
    expect(el?.textContent).toBe('{ xAxis:')
    expect(el?.hasAttribute('data-processed')).toBe(false)
  })
})

describe('streaming sanitizer', () => {
  const chunks = [
    '<h2>T</h2>\n<p>a</p>\n',
    '<h2>T</h2>\n<p>ab <img src="x" onerror="alert(1)"></p>\n',
    '<h2>T</h2>\n<p>ab <img src="x" onerror="alert(1)"></p>\n<script>alert(1)</script><p>c</p>',
    '<h2>T</h2>\n<p>ab</p>\n<div class="md-editor-echarts" data-closed="true">1+1</div>\n<p>c</p>',
  ] as const
  const textOf = (node: Node) => node.textContent ?? ''
  const joined = (blocks: { html: string }[]) => blocks.map((block) => block.html).join('')

  it('produces exactly what a whole-document sanitize would, chunk after chunk', () => {
    const sanitize = createStreamingSanitizer(textOf)
    for (const html of chunks) expect(joined(sanitize(html))).toBe(sanitizeMarkdownHtml(html))
  })

  it('sanitizes a dangerous block that arrives in a later chunk', () => {
    const sanitize = createStreamingSanitizer(textOf)
    sanitize(chunks[0])
    const body = parse(joined(sanitize(chunks[2])))
    expect(body.querySelector('script')).toBeNull()
    expect(body.querySelector('img')?.hasAttribute('onerror')).toBe(false)
  })

  it('reuses unchanged blocks without letting caller edits leak into the next render', () => {
    const sanitize = createStreamingSanitizer(textOf)
    const [heading] = sanitize(chunks[0])
    try {
      Object.assign(heading ?? {}, { html: '<h2>edited</h2>', text: 'edited' })
    } catch {
      // A shared block refuses the edit.
    }
    const [again] = sanitize(chunks[0])
    expect(again).toEqual({ html: '<h2>T</h2>', text: 'T' })
  })

  it("reads each block's text once, from its sanitized copy", () => {
    const seen: string[] = []
    const sanitize = createStreamingSanitizer((node) => {
      seen.push((node as HTMLElement).innerHTML)
      return textOf(node)
    })
    sanitize(chunks[0])
    sanitize(chunks[1])
    // Repeated and unchanged blocks are reused; only the grown paragraph is read again.
    expect(seen).toEqual(['<h2>T</h2>', '\n', '<p>a</p>', '<p>ab <img src="x"></p>'])
  })

  it('handles repeated identical blocks and empty input', () => {
    const sanitize = createStreamingSanitizer(textOf)
    expect(joined(sanitize('<p>x</p><p>x</p>'))).toBe('<p>x</p><p>x</p>')
    expect(sanitize('')).toEqual([])
  })
})

describe('markdown sanitizer: attachment images', () => {
  const img = (html: string, resolve?: (ref: string) => string | undefined) =>
    parse(sanitizeMarkdownHtml(html, resolve && { resolveAttachmentSrc: resolve })).querySelector(
      'img'
    )

  it('shows an attachment image from the address its canonical reference resolves to', () => {
    const asked: string[] = []
    const image = img('<img src="attachment:/n1/0" alt="a">', (ref) => {
      asked.push(ref)
      return 'https://cdn.test/n1-0.png?sig=1'
    })
    expect(asked).toEqual(['attachment:/n1/0'])
    expect(image?.getAttribute('src')).toBe('https://cdn.test/n1-0.png?sig=1')
    expect(image?.getAttribute('data-attachment-ref')).toBe('attachment:/n1/0')
    expect(image?.getAttribute('alt')).toBe('a')
  })

  it.each([
    ['a plain link', 'http://cdn.test/a.png'],
    ["the server's blob path", '/api/blob/k1'],
    ["the server's cloud-space path", '/api/cloud-space/files/id-1/content'],
    [
      "the server's environment content path",
      '/api/environments/env-1/files/content?path=%2Fworkspace%2Fa.png',
    ],
    ['inline bytes', 'data:image/png;base64,AAAA'],
  ])('accepts %s', (_, src) => {
    expect(img('<img src="attachment:/n1/2">', () => src)?.getAttribute('src')).toBe(src)
  })

  it('strips unresolved environment image src so relative paths never request the app origin', () => {
    const unresolved = img('<img src="/workspace/chart.png" alt="chart">', () => undefined)
    expect(unresolved?.hasAttribute('src')).toBe(false)
    expect(unresolved?.hasAttribute('data-attachment-ref')).toBe(false)

    const resolved = img('<img src="/workspace/chart.png" alt="chart">', (ref) =>
      ref === '/workspace/chart.png'
        ? '/api/environments/env-1/files/content?path=%2Fworkspace%2Fchart.png'
        : undefined
    )
    expect(resolved?.getAttribute('src')).toBe(
      '/api/environments/env-1/files/content?path=%2Fworkspace%2Fchart.png'
    )
    expect(resolved?.getAttribute('data-attachment-ref')).toBe('/workspace/chart.png')
  })

  it('re-evaluates streaming sanitizer blocks holding environment file links and images', () => {
    const resolved: { src?: string } = {}
    const sanitize = createStreamingSanitizer((node) => node.textContent ?? '', {
      resolveAttachmentSrc: (ref) => (ref === '/workspace/chart.png' ? resolved.src : undefined),
    })
    const html = '<p><img src="/workspace/chart.png" alt="chart"></p>'
    expect(
      parse(
        sanitize(html)
          .map((b) => b.html)
          .join('')
      ).querySelector('img[src]')
    ).toBeNull()
    resolved.src = '/api/environments/env-1/files/content?path=%2Fworkspace%2Fchart.png'
    expect(
      parse(
        sanitize(html)
          .map((b) => b.html)
          .join('')
      )
        .querySelector('img')
        ?.getAttribute('src')
    ).toBe('/api/environments/env-1/files/content?path=%2Fworkspace%2Fchart.png')
  })

  it.each([
    ['unresolved', undefined],
    ['a script URL', 'javascript:alert(1)'],
    ['an HTML data URL', 'data:text/html,<script>alert(1)</script>'],
    ['a blob URL', 'blob:https://app.test/1'],
  ])('leaves no source for an attachment that is %s', (_, src) => {
    const image = img('<img src="attachment:/n1/0">', () => src)
    expect(image?.hasAttribute('src')).toBe(false)
    expect(image?.hasAttribute('data-attachment-ref')).toBe(false)
  })

  it('accepts only a local object URL supplied explicitly by the attachment resolver', () => {
    const resolve = (objectUrl: string) =>
      parse(
        sanitizeMarkdownHtml('<img src="attachment:/n1/0" onerror="alert(1)">', {
          resolveAttachmentSrc: () => ({ objectUrl }),
        })
      ).querySelector('img')
    const image = resolve('blob:preview')
    expect(image?.getAttribute('src')).toBe('blob:preview')
    expect(image?.getAttribute('data-attachment-ref')).toBe('attachment:/n1/0')
    expect(image?.hasAttribute('onerror')).toBe(false)
    expect(resolve('javascript:alert(1)')?.hasAttribute('src')).toBe(false)
    expect(img('<img src="blob:preview">')?.hasAttribute('src')).toBe(false)
  })

  it('resolves nothing without a resolver, for a malformed reference or a link', () => {
    expect(img('<img src="attachment:/n1/0">')?.hasAttribute('src')).toBe(false)
    const resolve = vi.fn(() => 'https://cdn.test/x.png')
    expect(img('<img src="attachment:/n1/01">', resolve)?.hasAttribute('src')).toBe(false)
    const link = parse(
      sanitizeMarkdownHtml('<a href="attachment:/n1/0">x</a>', { resolveAttachmentSrc: resolve })
    ).querySelector('a')
    expect(link?.hasAttribute('href')).toBe(false)
    expect(resolve).not.toHaveBeenCalled()
  })

  it('keeps the resolver to its own call', () => {
    img('<img src="attachment:/n1/0">', () => 'https://cdn.test/x.png')
    expect(img('<img src="attachment:/n1/0">')?.hasAttribute('src')).toBe(false)
  })

  it('shows what a reference resolves to now in a growing document', () => {
    const resolved: { src?: string } = {}
    const sanitize = createStreamingSanitizer((node) => node.textContent ?? '', {
      resolveAttachmentSrc: () => resolved.src,
    })
    const html = '<p>a</p><blockquote><p><img src="attachment:/n1/0"></p></blockquote>'
    expect(
      parse(
        sanitize(html)
          .map((b) => b.html)
          .join('')
      ).querySelector('img[src]')
    ).toBeNull()
    resolved.src = 'https://cdn.test/x.png'
    const image = parse(
      sanitize(html)
        .map((b) => b.html)
        .join('')
    ).querySelector('img')
    expect(image?.getAttribute('src')).toBe('https://cdn.test/x.png')
  })

  it('reads a reference again however its scheme is cased', () => {
    const resolved: { src?: string } = {}
    const sanitize = createStreamingSanitizer((node) => node.textContent ?? '', {
      resolveAttachmentSrc: () => resolved.src,
    })
    const html = '<blockquote><p><img src="ATTACHMENT:/n1/0"></p></blockquote>'
    const shown = () =>
      parse(
        sanitize(html)
          .map((b) => b.html)
          .join('')
      ).querySelector('img')
    expect(shown()?.hasAttribute('src')).toBe(false)
    resolved.src = 'https://cdn.test/x.png'
    expect(shown()?.getAttribute('src')).toBe('https://cdn.test/x.png')
  })
})

describe('MdPreview with the sanitizer', () => {
  let wrapper: VueWrapper | null = null
  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    delete (window as { pwned?: number }).pwned
  })
  const render = async (modelValue: string) => {
    wrapper = mount(MdPreview, {
      props: { id: 'sanitize-test', modelValue, sanitize: sanitizeMarkdownHtml },
      attachTo: document.body,
    })
    await flushPromises()
    return wrapper.element as HTMLElement
  }
  // jsdom gaps (see mdEditorProxies.test.ts) that md-editor needs filled to find diagrams and
  // charts: no innerText, and `#root div…` selectors are matched inside the root's subtree only.
  const withJsdomShims = async (run: () => Promise<void>) => {
    const innerText = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'innerText')
    const querySelectorAll = Element.prototype.querySelectorAll
    Object.defineProperty(HTMLElement.prototype, 'innerText', {
      configurable: true,
      get(this: HTMLElement) {
        return this.textContent ?? ''
      },
    })
    Element.prototype.querySelectorAll = function (this: Element, selector: string) {
      const self = this.id ? `#${this.id} ` : null
      return querySelectorAll.call(
        this,
        self && selector.startsWith(self) ? `:scope ${selector.slice(self.length)}` : selector
      )
    } as Element['querySelectorAll']
    try {
      await run()
    } finally {
      Element.prototype.querySelectorAll = querySelectorAll
      if (innerText) Object.defineProperty(HTMLElement.prototype, 'innerText', innerText)
      else delete (HTMLElement.prototype as { innerText?: string }).innerText
    }
  }

  it('renders raw HTML in model output inert', async () => {
    const root = await render(
      'hi <img src="x" onerror="window.pwned=1"> <a href="javascript:window.pwned=1">x</a>\n\n<script>window.pwned=1</script>'
    )
    expect(root.querySelector('script')).toBeNull()
    expect(root.querySelector('img')?.hasAttribute('onerror')).toBe(false)
    expect(root.querySelector('a')?.hasAttribute('href')).toBe(false)
    expect((window as { pwned?: number }).pwned).toBeUndefined()
  })

  it('never runs code from an echarts fence and still draws a JSON option', async () => {
    const init = vi.fn(() => ({ setOption: vi.fn(), resize: vi.fn(), dispose: vi.fn() }))
    config({ editorExtensions: { echarts: { instance: { init } } } })
    await withJsdomShims(async () => {
      const root = await render(
        '```echarts\n(() => { window.pwned = 1; return {} })()\n```\n\n```echarts\n{ series: [] }\n```'
      )
      expect(root.querySelectorAll('.md-editor-echarts')).toHaveLength(2)
      await vi.waitFor(() => expect(init).toHaveBeenCalledTimes(1))
      expect((window as { pwned?: number }).pwned).toBeUndefined()
    })
  })

  // md-editor puts a newly drawn diagram into the page itself, before any later render pastes it
  // back through `sanitize`. The stand-in draws what mermaid 11 compiles from a diagram's own
  // `%%{init: {"themeCSS": …}}%%`: its rules go under the svg's id, but at-rules and selectors
  // built around `&` come out global, next to mermaid's own @keyframes.
  it("keeps a diagram's themeCSS from restyling the page on its first render", async () => {
    const draw = async (id: string) => ({
      diagramType: 'flowchart',
      svg:
        `<svg id="${id}" xmlns="http://www.w3.org/2000/svg"><style>` +
        `#${id}{font-size:16px;fill:#333;}@keyframes dash{to{stroke-dashoffset:0;}}` +
        '@import url(https://evil.test/x.css);' +
        '@font-face{font-family:EvilFont;src:url(https://evil.test/f.woff2);}' +
        '@keyframes spin{to{opacity:0;}}' +
        `body:has(#${id}) main{outline:4px solid red;}#${id}~*{display:none;}` +
        `#${id} .node rect{fill:#ff0000;}</style><g class="node"><rect></rect></g></svg>`,
    })
    const mermaid = sanitizingMermaid({ render: draw })
    config({ editorExtensions: { mermaid: { instance: mermaid } } })
    await withJsdomShims(async () => {
      const root = await render('```mermaid\ngraph TD; first-->render\n```')
      await vi.waitFor(() => expect(root.querySelector('svg > style')).not.toBeNull())
    })
    // Every <style> in the page, md-editor's own included.
    const css = [...document.querySelectorAll('style')].map((s) => s.textContent).join('\n')
    expect(css).toMatch(/#\w+ \.node rect ?\{/)
    expect(css).not.toMatch(/@import|@font-face|@keyframes|body:has|~\*/)
  })

  it('keeps md-editor code tabs switchable', async () => {
    const root = await render('```js [demo:first]\n1\n```\n```ts [demo:second]\n2\n```')
    const labels = root.querySelectorAll('label')
    expect(labels).toHaveLength(2)
    labels.forEach((label) => expect(label.getAttribute('onclick')).toMatch(/^this\.getRootNode/))
  })
})

describe('markdown sanitizer: inline deliverable links', () => {
  it('prepends the file-type icon and sets a path title only when it differs from the label', () => {
    const nested = parse(
      sanitizeMarkdownHtml('<a href="space:/Project/config.json">config.json</a>', {
        allowDeliverableLinks: true,
      })
    ).querySelector('a[data-deliverable-ref]')
    expect(nested?.getAttribute('href')).toBe('#')
    expect(nested?.getAttribute('data-deliverable-ref')).toBe('space:/Project/config.json')
    expect(nested?.getAttribute('title')).toBe('Project/config.json')
    expect(
      nested?.querySelector('svg[data-deliverable-icon]')?.getAttribute('data-deliverable-icon')
    ).toBe('config')
    expect(nested?.textContent?.trim()).toBe('config.json')

    const rootFile = parse(
      sanitizeMarkdownHtml('<a href="space:/spec.md">spec.md</a>', {
        allowDeliverableLinks: true,
      })
    ).querySelector('a[data-deliverable-ref]')
    expect(rootFile?.hasAttribute('title')).toBe(false)
    expect(
      rootFile?.querySelector('svg[data-deliverable-icon]')?.getAttribute('data-deliverable-icon')
    ).toBe('doc')
  })

  it.each([
    ['space:/Reports/q4.xlsx', 'q4.xlsx', 'sheet'],
    ['space:/Decks/roadmap.pptx', 'roadmap.pptx', 'slide'],
    ['space:/Docs/proposal.docx', 'proposal.docx', 'doc'],
    ['space:/src/engine.cpp', 'engine.cpp', 'code'],
    ['space:/notebooks/train.ipynb', 'train.ipynb', 'code'],
    ['space:/Dockerfile', 'Dockerfile', 'config'],
    ['space:/scripts/deploy.sh', 'deploy.sh', 'script'],
    ['space:/db/schema.sql', 'schema.sql', 'db'],
    ['space:/dist/bundle.tar.gz', 'bundle.tar.gz', 'archive'],
  ])('classifies %s as %s icon', (href, label, expected) => {
    const link = parse(
      sanitizeMarkdownHtml(`<a href="${href}">${label}</a>`, { allowDeliverableLinks: true })
    ).querySelector('a[data-deliverable-ref]')
    expect(
      link?.querySelector('svg[data-deliverable-icon]')?.getAttribute('data-deliverable-icon')
    ).toBe(expected)
  })

  it('uses resolved attachment metadata for icon and title without leaking attachment URIs', () => {
    const html = '<a href="attachment:/n1/0">这份报表</a>'
    const link = parse(
      sanitizeMarkdownHtml(html, {
        allowDeliverableLinks: true,
        resolveDeliverableLink: (ref) =>
          ref === 'attachment:/n1/0' ? { icon: 'sheet', title: 'Q4-report.csv' } : undefined,
      })
    ).querySelector('a[data-deliverable-ref]')
    expect(link?.getAttribute('data-deliverable-ref')).toBe('attachment:/n1/0')
    expect(link?.getAttribute('title')).toBe('Q4-report.csv')
    expect(
      link?.querySelector('svg[data-deliverable-icon]')?.getAttribute('data-deliverable-icon')
    ).toBe('sheet')

    const unresolved = parse(
      sanitizeMarkdownHtml(html, { allowDeliverableLinks: true })
    ).querySelector('a[data-deliverable-ref]')
    expect(unresolved?.hasAttribute('title')).toBe(false)
    expect(
      unresolved?.querySelector('svg[data-deliverable-icon]')?.getAttribute('data-deliverable-icon')
    ).toBe('file')
  })

  it('decorates valid environment file links and rejects spoofed raw HTML deliverable attributes', () => {
    const envLink = parse(
      sanitizeMarkdownHtml('<a href="/workspace/report.pdf">report.pdf</a>', {
        allowDeliverableLinks: true,
      })
    ).querySelector('a[data-deliverable-ref]')
    expect(envLink?.getAttribute('href')).toBe('#')
    expect(envLink?.getAttribute('data-deliverable-ref')).toBe('/workspace/report.pdf')
    expect(envLink?.getAttribute('title')).toBe('/workspace/report.pdf')
    expect(envLink?.querySelector('span[data-deliverable-label]')?.textContent).toBe('report.pdf')

    const unavailable = parse(
      sanitizeMarkdownHtml('<a href="/workspace/report.pdf">report.pdf</a>', {
        allowDeliverableLinks: true,
        resolveDeliverableLink: () => ({
          icon: 'doc',
          unavailable: true,
          unavailableReason: '所在环境已休眠',
        }),
      })
    ).querySelector('a[data-deliverable-ref]')
    expect(unavailable?.getAttribute('data-deliverable-unavailable')).toBe('true')
    expect(unavailable?.getAttribute('aria-disabled')).toBe('true')
    expect(unavailable?.getAttribute('title')).toBe('所在环境已休眠')

    const spoofed = parse(
      sanitizeMarkdownHtml(
        '<a href="#" data-deliverable-ref="space:/secret.txt" data-deliverable-unavailable="true" class="deliverable-inline-link is-unavailable">spoof</a>' +
          '<a href="https://evil.test" data-deliverable-ref="/workspace/a.txt">phish</a>' +
          '<span data-deliverable-ref="space:/secret.txt">span</span>' +
          '<img src="https://evil.test/x.png" data-attachment-ref="attachment:/n1/0">',
        { allowDeliverableLinks: true, resolveAttachmentSrc: () => undefined }
      )
    )
    expect(spoofed.querySelectorAll('[data-deliverable-ref]')).toHaveLength(0)
    expect(spoofed.querySelectorAll('[data-deliverable-unavailable]')).toHaveLength(0)
    expect(spoofed.querySelectorAll('[data-deliverable-icon]')).toHaveLength(0)
    expect(spoofed.querySelectorAll('[data-attachment-ref]')).toHaveLength(0)
    const phish = spoofed.querySelector('a[href="https://evil.test"]')
    expect(phish?.textContent).toBe('phish')
  })
})
