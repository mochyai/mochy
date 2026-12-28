import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import { STREAM_REVEAL_DURATION, useSmoothStreamPresentation } from './useSmoothStreamPresentation'

const setup = () => {
  vi.useFakeTimers()
  vi.spyOn(performance, 'now').mockImplementation(() => Date.now())
  const scope = effectScope()
  const displayed = ref('已有文字')
  const live = ref(true)
  const motion = scope.run(() => useSmoothStreamPresentation({ root: ref(), displayed, live }))
  if (!motion) throw Error('missing scope')
  return { scope, displayed, motion, live }
}
afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})
const parse = (html: string) => {
  const root = document.createElement('div')
  root.innerHTML = html
  return root
}

describe('smooth streamed Markdown', () => {
  it('fades only newly rendered text and preserves the age of an in-progress fade', () => {
    const { scope, displayed, motion } = setup()
    expect(motion.renderHtml('<p>已有文字</p>')).toBe('<p>已有文字</p>')
    displayed.value += '甲'
    const first = parse(motion.renderHtml('<p>已有文字甲</p>'))
    expect(first.querySelectorAll('.stream-glyph-enter')).toHaveLength(1)
    expect(first.textContent).toBe('已有文字甲')
    vi.advanceTimersByTime(60)
    displayed.value += '乙'
    const second = parse(motion.renderHtml('<p>已有文字甲乙</p>'))
    const fades = second.querySelectorAll<HTMLElement>('.stream-glyph-enter')
    expect([...fades].map((node) => node.textContent)).toEqual(['甲', '乙'])
    // Rebuilt at the age it has: the older glyph is further into its fade.
    expect(Number(fades[0]?.style.opacity)).toBeCloseTo(
      1 - (1 - 60 / STREAM_REVEAL_DURATION) ** 3,
      5
    )
    expect(fades[1]?.style.opacity).toBe('0')
    expect(motion.pending.value).toBe(true)
    vi.advanceTimersByTime(STREAM_REVEAL_DURATION)
    expect(motion.pending.value).toBe(false)
    expect(motion.renderHtml('<p>已有文字甲乙</p>')).not.toContain('stream-glyph-enter')
    scope.stop()
  })

  it('returns the rendered DOM to plain text once its fades finish', () => {
    vi.useFakeTimers()
    vi.spyOn(performance, 'now').mockImplementation(() => Date.now())
    const root = document.createElement('div')
    const scope = effectScope()
    const displayed = ref('已有')
    const motion = scope.run(() =>
      useSmoothStreamPresentation({ root: ref(root), displayed, live: ref(true) })
    )
    if (!motion) throw Error('missing scope')
    root.innerHTML = motion.renderHtml('<p>已有</p>')
    displayed.value += '新字'
    root.innerHTML = motion.renderHtml('<p>已有<strong>新字</strong></p>')
    expect(root.querySelectorAll('.stream-glyph-enter')).toHaveLength(1)
    vi.advanceTimersByTime(STREAM_REVEAL_DURATION)
    expect(root.querySelector('.stream-glyph-enter')).toBeNull()
    expect(root.innerHTML).toBe('<p>已有<strong>新字</strong></p>')
    expect(root.querySelector('strong')?.childNodes).toHaveLength(1)
    scope.stop()
  })

  it('fades the final chunk even when it renders after the stream ends', () => {
    const { scope, displayed, motion, live } = setup()
    motion.renderHtml('<p>已有文字</p>')
    displayed.value += '尾'
    live.value = false
    const root = parse(motion.renderHtml('<p>已有文字尾</p>'))
    expect(root.querySelector('.stream-glyph-enter')?.textContent).toBe('尾')
    scope.stop()
  })

  it('does not fade a settled message whose content is rewritten in place', () => {
    const { scope, displayed, motion, live } = setup()
    motion.renderHtml('<p>已有文字</p>')
    live.value = false
    displayed.value = '同步后的内容'
    expect(motion.renderHtml('<p>同步后的内容</p>')).toBe('<p>同步后的内容</p>')
    expect(motion.pending.value).toBe(false)
    scope.stop()
  })

  it('keeps existing Markdown content stable when formatting changes and preserves escaping', () => {
    const { scope, displayed, motion } = setup()
    motion.renderHtml('<p>已有文字</p>')
    displayed.value = '**已有文字** `<b>新</b>`'
    const root = parse(motion.renderHtml('<p><strong>已有文字</strong> &lt;b&gt;新&lt;/b&gt;</p>'))
    expect(root.querySelector('strong')?.innerHTML).toBe('已有文字')
    // Escaped markup in new text stays text: the fade must not re-parse it into an element.
    expect(root.textContent).toBe('已有文字 <b>新</b>')
    expect(root.querySelector('b')).toBeNull()
    expect(root.querySelector('.stream-glyph-enter')?.textContent).toBe(' <b>新</b>')
    scope.stop()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('leaves historical content and reduced-motion updates fully visible', () => {
    vi.stubGlobal('matchMedia', () => ({ matches: true }))
    const { scope, displayed, motion } = setup()
    motion.renderHtml('<p>已有文字</p>')
    displayed.value += '新'
    expect(motion.renderHtml('<p>已有文字新</p>')).toBe('<p>已有文字新</p>')
    expect(motion.pending.value).toBe(false)
    scope.stop()
  })
  it('never splits an emoji or a combining mark across the fade boundary', () => {
    const { scope, displayed, motion } = setup()
    motion.renderHtml('<p>已有文字</p>')
    displayed.value += '👩‍💻é'
    const root = parse(motion.renderHtml('<p>已有文字👩‍💻é</p>'))
    expect(root.textContent).toBe('已有文字👩‍💻é')
    expect([...root.querySelectorAll('.stream-glyph-enter')].map((el) => el.textContent)).toEqual([
      '👩‍💻é',
    ])
    // A chunk that ends mid-grapheme: the combining accent arrives after its base letter.
    vi.advanceTimersByTime(STREAM_REVEAL_DURATION)
    motion.renderHtml('<p>已有文字e</p>')
    displayed.value += '\u0301'
    const accent = parse(motion.renderHtml('<p>已有文字e\u0301</p>'))
    expect([...accent.querySelectorAll('.stream-glyph-enter')].map((el) => el.textContent)).toEqual(
      ['e\u0301']
    )
    scope.stop()
  })

  it('keeps every flag whole in a long run streamed one code point at a time', () => {
    const { scope, displayed, motion } = setup()
    motion.renderHtml('<p>已有文字</p>')
    const segmenter = new Intl.Segmenter(undefined, { granularity: 'grapheme' })
    const points = [...'🇨🇳🇯🇵🇰🇷🇺🇸🇫🇷🇩🇪🇮🇹🇪🇸🇬🇧🇨🇦🇧🇷🇮🇳🇦🇺🇲🇽🇳🇱🇸🇪🇨🇭🇳🇴🇫🇮🇩🇰']
    let text = '已有文字'
    for (const point of points) {
      text += point
      displayed.value = text
      const root = parse(motion.renderHtml(`<p>${text}</p>`))
      const boundaries = new Set([...segmenter.segment(text)].map((s) => s.index))
      // Each fade must begin where a grapheme begins in the whole text.
      let offset = 0
      for (const node of root.querySelector('p')?.childNodes ?? []) {
        if (node instanceof HTMLElement) expect(boundaries).toContain(offset)
        offset += node.textContent?.length ?? 0
      }
      vi.advanceTimersByTime(STREAM_REVEAL_DURATION)
    }
    scope.stop()
  })

  it('fades a Markdown rewrite only where text actually changed', () => {
    const { scope, displayed, motion } = setup()
    motion.renderHtml('<p>已有文字</p>')
    displayed.value = '已有**文**字'
    const root = parse(motion.renderHtml('<p>已有<strong>文</strong>字</p>'))
    expect(root.querySelectorAll('.stream-glyph-enter')).toHaveLength(0)
    displayed.value += '\n\n- 新'
    const list = parse(motion.renderHtml('<p>已有<strong>文</strong>字</p>\n<ul><li>新</li></ul>'))
    expect([...list.querySelectorAll('.stream-glyph-enter')].map((el) => el.textContent)).toEqual([
      '新',
    ])
    expect(list.querySelector('ul > span')).toBeNull()
    scope.stop()
  })

  it('leaves code blocks unfaded and returns settled HTML untouched', () => {
    const { scope, displayed, motion } = setup()
    motion.renderHtml('<p>已有文字</p>')
    displayed.value += '\n```\nx\n```'
    const html = '<p>已有文字</p><pre><code>x</code></pre>'
    expect(parse(motion.renderHtml(html)).querySelector('pre .stream-glyph-enter')).toBeNull()
    vi.advanceTimersByTime(STREAM_REVEAL_DURATION)
    expect(motion.renderHtml(html)).toBe(html)
    expect(motion.pending.value).toBe(false)
    scope.stop()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('sanitizes untrusted HTML both while fading and once settled', () => {
    const { scope, displayed, motion } = setup()
    motion.renderHtml('<p>已有文字</p>')
    displayed.value += '新<img src=x onerror=alert(1)>'
    const live = parse(motion.renderHtml('<p>已有文字新<img src="x" onerror="alert(1)"></p>'))
    expect(live.querySelector('.stream-glyph-enter')?.textContent).toBe('新')
    expect(live.querySelector('img')?.hasAttribute('onerror')).toBe(false)
    vi.advanceTimersByTime(STREAM_REVEAL_DURATION)
    const settled = parse(motion.renderHtml('<p>已有文字新<script>alert(1)</script></p>'))
    expect(settled.querySelector('script')).toBeNull()
    expect(settled.innerHTML).toBe('<p>已有文字新</p>')
    scope.stop()
  })

  it('keeps text-only elements free of fade markup', () => {
    const { scope, displayed, motion } = setup()
    motion.renderHtml('<p>已有文字</p>')
    displayed.value += '<textarea>新</textarea>后'
    const root = parse(motion.renderHtml('<p>已有文字<textarea>新</textarea>后</p>'))
    expect(root.querySelector('textarea')?.value).toBe('新')
    expect([...root.querySelectorAll('.stream-glyph-enter')].map((s) => s.textContent)).toEqual([
      '后',
    ])
    scope.stop()
  })

  it('does not fade text inside highlighted code even when it is new', () => {
    const { scope, displayed, motion } = setup()
    motion.renderHtml('<p>已有文字</p>')
    displayed.value += '\n```\nconst x\n```\n后'
    const root = parse(
      motion.renderHtml(
        '<p>已有文字</p><pre><code><span class="hljs-keyword">const</span> x</code></pre><p>后</p>'
      )
    )
    expect(root.querySelector('pre .stream-glyph-enter')).toBeNull()
    expect([...root.querySelectorAll('.stream-glyph-enter')].map((s) => s.textContent)).toEqual([
      '后',
    ])
    scope.stop()
  })

  it('drops settled prefix blocks without re-fading retained tail blocks or clearing active fades', () => {
    const { scope, displayed, motion } = setup()
    motion.syncTailBoundary({ segmentKey: 'lead', settledLength: 0, settledBlockCount: 0 })
    motion.renderHtml('<p>第一段已定稿</p>\n<p>第二段保留</p>\n')
    vi.advanceTimersByTime(60)
    displayed.value += '新增'
    const mid = parse(motion.renderHtml('<p>第一段已定稿</p>\n<p>第二段保留新增</p>\n'))
    expect([...mid.querySelectorAll('[data-reveal]')].map((s) => s.textContent)).toEqual(['新增'])

    // First block settles out of the tail while the retained tail grows and a third block starts streaming.
    motion.syncTailBoundary({ segmentKey: 'lead', settledLength: 20, settledBlockCount: 1 })
    displayed.value += '再长\n\n第三段'
    const afterSettle = parse(motion.renderHtml('<p>第二段保留新增再长</p>\n<p>第三段</p>\n'))
    const spans = [...afterSettle.querySelectorAll('[data-reveal]')].map((s) => s.textContent)
    // "第二段保留" must NOT re-fade; "新增" preserves its in-flight fade and "再长"/"第三段" fade in.
    expect(spans).toEqual(['新增', '再长', '第三段'])
    expect(motion.pending.value).toBe(true)
    scope.stop()
  })

  it('aligns settled prefix by block count when repeated identical paragraphs freeze together', () => {
    const { scope, displayed, motion } = setup()
    motion.syncTailBoundary({ segmentKey: 'lead', settledLength: 0, settledBlockCount: 0 })
    motion.renderHtml('<p>重复段</p>\n<p>重复段</p>\n<p>重复段</p>\n')
    vi.advanceTimersByTime(300)

    // First TWO identical blocks freeze while a fourth identical paragraph streams in.
    motion.syncTailBoundary({ segmentKey: 'lead', settledLength: 30, settledBlockCount: 2 })
    displayed.value += '\n\n重复段'
    const afterSettle = parse(motion.renderHtml('<p>重复段</p>\n<p>重复段</p>\n'))
    const spans = [...afterSettle.querySelectorAll('[data-reveal]')].map((s) => s.textContent)
    // Only the newly arrived fourth paragraph fades in; the retained third paragraph stays opaque.
    expect(spans).toEqual(['重复段'])
    scope.stop()
  })
})

describe('caret placement', () => {
  // jsdom has no layout: every measured glyph sits at x 100..108 of a 300px root.
  const measured: string[] = []
  const glyph = { left: 100, right: 108, top: 4, bottom: 20, width: 8, height: 16 }
  const mountCaret = (html: string) => {
    const root = document.createElement('div')
    root.innerHTML = `<div class="md-editor-preview">${html}</div><span class="stream-cursor"></span>`
    document.body.append(root)
    const scope = effectScope()
    const live = ref(true)
    const rootRef = ref<HTMLElement>()
    const displayed = ref('')
    const motion = scope.run(() => useSmoothStreamPresentation({ root: rootRef, displayed, live }))
    if (!motion) throw Error('missing scope')
    // Like a template ref, the root arrives after setup.
    rootRef.value = root
    const cursor = root.querySelector<HTMLElement>('.stream-cursor')
    return { root, scope, motion, cursor, live, displayed }
  }
  const settle = () => nextTick().then(() => new Promise((resolve) => setTimeout(resolve)))

  beforeEach(() => {
    measured.length = 0
    vi.stubGlobal('matchMedia', () => ({ matches: true }))
    Range.prototype.getClientRects = function (this: Range) {
      measured.push(this.toString())
      return [glyph] as unknown as DOMRectList
    }
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (
      this: Element
    ) {
      if (this.matches('.katex')) {
        measured.push(`atom:${this.textContent}`)
        return { ...glyph, left: 60, right: 140 } as DOMRect
      }
      return { left: 0, top: 0, right: 300, bottom: 200, width: 300, height: 200 } as DOMRect
    })
  })
  afterEach(() => {
    delete (Range.prototype as { getClientRects?: unknown }).getClientRects
    document.body.innerHTML = ''
  })

  it.each([
    ['a paragraph', '<p>第一段</p><p>结尾字</p>', '字'],
    ['the deepest list item', '<ul><li>一</li><li>二<ul><li>深</li></ul></li></ul>', '深'],
    ['a quoted list', '<blockquote><ul><li>引用</li></ul></blockquote>', '用'],
    ['trailing whitespace', '<p>尾 \n</p>', '尾'],
  ])('follows the last glyph of %s', async (_, html, last) => {
    const { scope, motion, cursor } = mountCaret(html)
    await settle()
    expect(measured.at(-1)).toBe(last)
    expect(motion.positioned.value).toBe(true)
    expect(cursor?.style.transform).toBe('translate3d(110px, 6px, 0)')
    scope.stop()
  })

  it.each([
    ['a code block', '<p>前</p><div class="md-editor-code"><pre><code>x</code></pre></div>'],
    ['a list item ending in code', '<ul><li>说明<pre><code>x</code></pre></li></ul>'],
    ['a table', '<p>前</p><table><tr><td>格</td></tr></table>'],
    ['a list item ending in a table', '<ul><li>说明<table><tr><td>格</td></tr></table></li></ul>'],
    ['a mermaid diagram', '<p class="md-editor-mermaid"><svg><text>节点</text></svg></p>'],
    ['display math', '<p class="md-editor-katex-block"><span class="katex">x</span></p>'],
  ])('hides the caret after %s', async (_, html) => {
    const { scope, motion } = mountCaret(html)
    await settle()
    expect(motion.positioned.value).toBe(false)
    scope.stop()
  })

  it.each([
    ['an emoji with a variation selector', '好❤️', '❤️'],
    ['a ZWJ sequence', '码👩‍💻', '👩‍💻'],
    ['a combining accent', 'cafe\u0301', 'e\u0301'],
  ])('measures the whole final grapheme of %s', async (_, text, last) => {
    const { scope } = mountCaret(`<p>${text}</p>`)
    await settle()
    expect(measured.at(-1)).toBe(last)
    scope.stop()
  })

  it('puts the caret after a whole inline formula, not inside it', async () => {
    const { scope, cursor } = mountCaret(
      '<p>设 <span class="katex"><span class="katex-html"><span>a</span><span>b</span></span></span></p>'
    )
    await settle()
    expect(measured.at(-1)).toBe('atom:ab')
    expect(cursor?.style.transform).toBe('translate3d(142px, 6px, 0)')
    scope.stop()
  })

  it('keeps the caret inside the root when the last glyph fills the line', async () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(109)
    const { scope, cursor } = mountCaret('<p>满行</p>')
    await settle()
    // 108 + 2 would clip a 2px caret at 109; it stops flush with the edge.
    expect(cursor?.style.transform).toBe('translate3d(107px, 6px, 0)')
    scope.stop()
  })

  it('trails the last glyph on its left in right-to-left text', async () => {
    const { scope, cursor } = mountCaret('<p dir="rtl" style="direction: rtl">שלום</p>')
    await settle()
    // Glyph spans 100..108; a 2px caret 2px before its left edge starts at 96.
    expect(cursor?.style.transform).toBe('translate3d(96px, 6px, 0)')
    scope.stop()
  })

  it('measures every chunk of a message through one Range', async () => {
    const create = vi.spyOn(document, 'createRange')
    const { scope, root } = mountCaret('<p>一</p>')
    await settle()
    for (const text of ['二', '三', '四']) {
      root.querySelector('p')?.append(text)
      await settle()
    }
    expect(measured.slice(-4)).toEqual(['一', '二', '三', '四'])
    expect(create).toHaveBeenCalledTimes(1)
    scope.stop()
  })

  describe('text waits for the caret', () => {
    // Motion on, frames by hand. The caret rests after 「前」 (glyph 100..108 → x 110);
    // new text then ends at 200..208 (target x 210), and every new run's span measures
    // 140..148: 60px short of the target, 40px past where the caret starts.
    let frames: FrameRequestCallback[]
    let clock: number
    beforeEach(() => {
      frames = []
      clock = 0
      vi.stubGlobal('matchMedia', () => ({ matches: false }))
      vi.spyOn(performance, 'now').mockImplementation(() => clock)
      vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => frames.push(cb))
      vi.stubGlobal('cancelAnimationFrame', () => (frames = []))
      vi.spyOn(Element.prototype, 'getClientRects').mockImplementation(
        () => [{ ...glyph, left: 140, right: 148 }] as unknown as DOMRectList
      )
    })
    afterEach(() => Object.assign(glyph, { left: 100, right: 108 }))
    const frame = () => {
      clock += 16
      const run = frames
      frames = []
      run.forEach((cb) => cb(clock))
    }
    const caretX = (cursor: HTMLElement | null) =>
      parseFloat(cursor?.style.transform.match(/translate3d\(([-\d.]+)px/)?.[1] ?? 'NaN')
    // 「新字」 streams in after the resting caret.
    const stream = async () => {
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
      const mounted = mountCaret('<p>前</p>')
      await nextTick()
      mounted.displayed.value = '前'
      mounted.motion.renderHtml('<p>前</p>')
      mounted.displayed.value = '前新字'
      Object.assign(glyph, { left: 200, right: 208 })
      const html = mounted.motion.renderHtml('<p>前新字</p>')
      mounted.root.querySelector('.md-editor-preview')!.innerHTML = html
      await nextTick()
      return mounted
    }
    const waiting = (root: HTMLElement) => root.querySelector('.stream-glyph-wait')

    it('shows new text once the caret travelling to its end has passed it, before it lands', async () => {
      const { scope, root, cursor } = await stream()
      expect(waiting(root)).not.toBeNull()
      let x = caretX(cursor)
      for (let i = 0; i < 40 && waiting(root); i++) {
        frame()
        x = caretX(cursor)
      }
      expect(waiting(root)).toBeNull()
      // Released on the way, while the caret was still short of its target.
      expect(x).toBeGreaterThan(110)
      expect(x).toBeLessThan(209)
      expect(root.querySelector('.stream-glyph-enter')).not.toBeNull()
      scope.stop()
    })

    it('shows new text anyway once it has waited too long for a caret that does not move', async () => {
      const { scope, root } = await stream()
      expect(waiting(root)).not.toBeNull()
      // No frame runs: the caret never moves.
      clock += 200
      vi.advanceTimersByTime(200)
      expect(waiting(root)).toBeNull()
      scope.stop()
    })
  })

  it('leaves a message that is not live unmeasured', async () => {
    const { scope, motion, live, root } = mountCaret('<p>a</p>')
    await settle()
    live.value = false
    measured.length = 0
    root.querySelector('p')?.append('b')
    await settle()
    expect(measured).toEqual([])
    expect(motion.positioned.value).toBe(true)
    scope.stop()
  })
})

describe('several lines appearing at once come in a line at a time', () => {
  // jsdom has no layout: each <p> is one 22px line box, the root as tall as its lines.
  const LINE = 22
  let frames: FrameRequestCallback[]
  let clock: number
  beforeEach(() => {
    frames = []
    clock = 0
    vi.stubGlobal('matchMedia', () => ({ matches: false }))
    vi.spyOn(performance, 'now').mockImplementation(() => clock)
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => frames.push(cb))
    vi.stubGlobal('cancelAnimationFrame', () => (frames = []))
    const lineOf = (node: Node | null) => {
      const element = node instanceof Element ? node : node?.parentElement
      const p = element?.closest('p')
      const bottom = (p ? [...document.querySelectorAll('p')].indexOf(p) + 1 : 0) * LINE
      return [
        { left: 0, right: 80, top: bottom - LINE, bottom, width: 80, height: LINE },
      ] as unknown as DOMRectList
    }
    Range.prototype.getClientRects = function (this: Range) {
      return lineOf(this.startContainer)
    }
    vi.spyOn(Element.prototype, 'getClientRects').mockImplementation(function (this: Element) {
      return lineOf(this)
    })
    vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockImplementation(function (
      this: HTMLElement
    ) {
      return this.querySelectorAll('p').length * LINE
    })
  })
  afterEach(() => {
    delete (Range.prototype as { getClientRects?: unknown }).getClientRects
    document.body.innerHTML = ''
  })
  const frame = (ms = 16) => {
    clock += ms
    const run = frames
    frames = []
    run.forEach((cb) => cb(clock))
  }
  const paragraphs = (count: number) =>
    Array.from({ length: count }, (_, i) => `<p>第${i + 1}行</p>`).join('')
  const mount = async (html: string, { land = true, catchUp = false } = {}) => {
    const root = document.createElement('div')
    document.body.append(root)
    const scope = effectScope()
    const rootRef = ref<HTMLElement>()
    let source = html
    const displayed = ref(source)
    // A landing row is past streaming; one streaming on is live.
    const live = ref(!land)
    const motion = scope.run(() =>
      useSmoothStreamPresentation({ root: rootRef, displayed, live, land, catchUp: () => catchUp })
    )
    if (!motion) throw Error('missing scope')
    root.innerHTML = motion.renderHtml(source)
    // Like a template ref, the root arrives after setup.
    rootRef.value = root
    await nextTick()
    // Text streams on: `lines` more lines are released in one go.
    const release = async (lines: number) => {
      source += paragraphs(lines)
      displayed.value = source
      root.innerHTML = motion.renderHtml(source)
      await nextTick()
    }
    return { root, scope, release }
  }
  const mask = (root: HTMLElement) => root.style.getPropertyValue('mask-image')
  // The mask's shade at y: its stops are each `rgb(0 0 0 / a) Ypx`, a unit one shade.
  const shade = (root: HTMLElement, y: number) => {
    const stops = [...mask(root).matchAll(/\/ ([\d.]+)\) ([\d.]+)px/g)].map((m) => [+m[2]!, +m[1]!])
    let at = stops[0]?.[1] ?? 1
    for (const [top = 0, alpha = 1] of stops) if (top <= y) at = alpha
    return at
  }
  const fade = (age: number) =>
    1 - (1 - Math.min(1, Math.max(0, age / STREAM_REVEAL_DURATION))) ** 3

  it('sweeps several lines in top to bottom, a stagger slot apart, then unmasks', async () => {
    const { root, scope } = await mount(paragraphs(3))
    // Each line one shade; the first starts at once, the next 30ms later.
    const mid = (line: number) => line * LINE + LINE / 2
    expect(shade(root, mid(0))).toBe(0)
    frame(30)
    expect(shade(root, mid(0))).toBeCloseTo(fade(30), 3)
    expect(shade(root, mid(1))).toBe(0)
    frame(60)
    expect(shade(root, mid(1))).toBeCloseTo(fade(60), 3)
    expect(shade(root, mid(2))).toBeCloseTo(fade(30), 3)
    for (let i = 0; i < 20 && mask(root); i++) frame()
    expect(mask(root)).toBe('')
    expect(root.style.getPropertyValue('-webkit-mask-image')).toBe('')
    scope.stop()
  })

  it('caps the stagger as rows entering together do: lines past the cap come in together', async () => {
    const { root, scope } = await mount(paragraphs(40))
    frame(200)
    // Line 6 (150ms) and line 40 (capped at 150ms) are as far in.
    expect(shade(root, 5 * LINE + 1)).toBeCloseTo(fade(50), 3)
    expect(shade(root, 39 * LINE + 1)).toBeCloseTo(fade(50), 3)
    frame(150 + STREAM_REVEAL_DURATION - 200 - 16)
    expect(mask(root)).not.toBe('')
    frame()
    expect(mask(root)).toBe('')
    scope.stop()
  })

  it('brings a code block in whole, as one line', async () => {
    // jsdom lays nothing out: the block spans the two lines inside it.
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
      this: HTMLElement
    ) {
      return (
        this.matches('pre') ? { top: LINE, bottom: 3 * LINE } : { top: 0, bottom: 0 }
      ) as DOMRect
    })
    const { root, scope } = await mount('<p>前一行</p><pre><p>代码一</p><p>代码二</p></pre>')
    expect(root.querySelectorAll('pre p')).toHaveLength(2)
    frame(40)
    // The block (lines 2 and 3) is one shade, a slot after the line above.
    expect(shade(root, LINE + 1)).toBeCloseTo(fade(10), 3)
    expect(shade(root, 2 * LINE + 1)).toBeCloseTo(fade(10), 3)
    scope.stop()
  })

  it('leaves a single line to the glyph fade', async () => {
    const { root, scope } = await mount(paragraphs(1))
    expect(mask(root)).toBe('')
    expect(frames).toHaveLength(0)
    scope.stop()
  })

  it('sweeps text released to catch up on a step already over from the line it starts on', async () => {
    const { root, scope, release } = await mount(paragraphs(1), { land: false, catchUp: true })
    frame(STREAM_REVEAL_DURATION)
    // The step is over and its rest comes at once: the line the new text starts on fades
    // as usual (here a line of its own), the lines below it follow.
    await release(3)
    // Shown above where it starts; the line it starts on is slot 0, the one below slot 1.
    expect(shade(root, LINE / 2)).toBe(1)
    frame(60)
    // The line below starts a slot (30ms) in, the next one a slot after it.
    expect(shade(root, 2 * LINE + 1)).toBeCloseTo(fade(30), 3)
    expect(shade(root, 3 * LINE + 1)).toBeCloseTo(fade(0), 3)
    for (let i = 0; i < 30 && mask(root); i++) frame()
    expect(mask(root)).toBe('')
    scope.stop()
  })

  it('leaves a burst that streams on to the caret', async () => {
    const { root, scope, release } = await mount(paragraphs(1), { land: false })
    await release(3)
    expect(mask(root)).toBe('')
    scope.stop()
  })

  it('does not sweep text a row already showed, nor with reduced motion', async () => {
    const shown = await mount(paragraphs(3), { land: false })
    expect(mask(shown.root)).toBe('')
    shown.scope.stop()
    vi.stubGlobal('matchMedia', () => ({ matches: true }))
    const reduced = await mount(paragraphs(3))
    expect(mask(reduced.root)).toBe('')
    reduced.scope.stop()
  })
})

describe('segment handoff across split bubbles', () => {
  it('unwraps in-flight fades and clears line masks on the outgoing bubble when splitting', async () => {
    vi.useFakeTimers()
    vi.spyOn(performance, 'now').mockImplementation(() => Date.now())
    const firstRoot = document.createElement('div')
    const secondRoot = document.createElement('div')
    const rootRef = ref<HTMLElement | undefined>(firstRoot)
    const displayed = ref('第一段')
    const live = ref(true)
    const segment = ref('lead')
    const scope = effectScope()
    const motion = scope.run(() =>
      useSmoothStreamPresentation({ root: rootRef, displayed, live, segment })
    )
    if (!motion) throw Error('missing scope')

    firstRoot.innerHTML = motion.renderHtml('<p>第一段</p>')
    displayed.value = '第一段尾巴'
    firstRoot.innerHTML = motion.renderHtml('<p>第一段尾巴</p>')
    firstRoot.style.setProperty('mask-image', 'linear-gradient(to bottom, rgb(0 0 0 / 0.2) 0px)')
    firstRoot.style.setProperty(
      '-webkit-mask-image',
      'linear-gradient(to bottom, rgb(0 0 0 / 0.2) 0px)'
    )
    expect(firstRoot.querySelectorAll('[data-reveal]')).toHaveLength(1)

    // Mid-fade, a standalone deliverable splits the reply into a new text bubble.
    // Even if the new bubble starts with the same prefix as the previous one, it
    // starts from a clean slate while the previous bubble settles to plain text.
    displayed.value = '第一段尾巴\n\n[a.md](space:/a.md)\n\n第一段新气泡'
    segment.value = 't-2'
    expect(firstRoot.querySelector('[data-reveal]')).toBeNull()
    expect(firstRoot.textContent).toBe('第一段尾巴')
    expect(firstRoot.style.getPropertyValue('mask-image')).toBe('')
    expect(firstRoot.style.getPropertyValue('-webkit-mask-image')).toBe('')

    secondRoot.innerHTML = motion.renderHtml('<p>第一段新气泡</p>')
    rootRef.value = secondRoot
    await nextTick()
    expect(secondRoot.querySelector('[data-reveal]')?.textContent).toBe('第一段新气泡')

    vi.advanceTimersByTime(STREAM_REVEAL_DURATION)
    expect(secondRoot.querySelector('[data-reveal]')).toBeNull()
    expect(secondRoot.textContent).toBe('第一段新气泡')
    scope.stop()
  })

  it('also unwraps the outgoing root when root switches without a segment key', async () => {
    vi.useFakeTimers()
    vi.spyOn(performance, 'now').mockImplementation(() => Date.now())
    const firstRoot = document.createElement('div')
    const secondRoot = document.createElement('div')
    const rootRef = ref<HTMLElement | undefined>(firstRoot)
    const displayed = ref('前')
    const live = ref(true)
    const scope = effectScope()
    const motion = scope.run(() => useSmoothStreamPresentation({ root: rootRef, displayed, live }))
    if (!motion) throw Error('missing scope')

    firstRoot.innerHTML = motion.renderHtml('<p>前</p>')
    displayed.value = '前后'
    firstRoot.innerHTML = motion.renderHtml('<p>前后</p>')
    expect(firstRoot.querySelectorAll('[data-reveal]')).toHaveLength(1)

    rootRef.value = secondRoot
    await nextTick()
    expect(firstRoot.querySelector('[data-reveal]')).toBeNull()
    expect(firstRoot.textContent).toBe('前后')
    scope.stop()
  })
})
