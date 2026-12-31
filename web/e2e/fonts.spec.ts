import { test, expect, type Page } from './fixtures/cdp'
import { installAgentApi } from './fixtures/agent-api'

// The font rules in docs/design-system.md, checked in a real browser.

const WINDOWS_UA =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36'
const MAC_UA =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36'

// Advance width shows the fi and ffi ligatures and the digit alternates; the ff, fl and ffl
// ligatures advance exactly as their letters, so width cannot see them. Each width comes from a
// fresh element: Chromium can reuse a shaped run when only font-variant-ligatures changes.
type Widths = Record<string, { normal: number; off: number }>

const widths = (page: Page, texts: string[], off: string): Promise<Widths> =>
  page.evaluate(
    async ({ texts, off }) => {
      const family = getComputedStyle(document.body).fontFamily
      await document.fonts.load(`64px ${family}`, texts.join(' '))
      const measure = (text: string, ligatures: string) => {
        const span = document.createElement('span')
        span.style.cssText = `position:absolute;white-space:nowrap;font:400 64px ${family};font-variant-ligatures:${ligatures}`
        span.textContent = text
        document.body.append(span)
        const width = span.getBoundingClientRect().width
        span.remove()
        return width
      }
      return Object.fromEntries(
        texts.map((text) => [text, { normal: measure(text, 'normal'), off: measure(text, off) }])
      )
    },
    { texts, off }
  )

const hasNotoSansSc = (page: Page) =>
  page.evaluate(() => [...document.fonts].some((face) => face.family === 'Noto Sans SC Variable'))

test.describe('Plus Jakarta Sans', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto('/')
  })

  test('fi and ffi are drawn as separate letters, so the i keeps its dot', async ({ page }) => {
    for (const [text, { normal, off }] of Object.entries(
      await widths(page, ['fi', 'ffi'], 'no-common-ligatures')
    )) {
      expect(normal, text).toBe(off)
    }
  })

  test('an x or a hyphen after a digit still takes its contextual form', async ({ page }) => {
    for (const [text, { normal, off }] of Object.entries(
      await widths(page, ['3x', '2026-11'], 'no-contextual')
    )) {
      expect(normal, text).not.toBe(off)
    }
  })

  test('italic text uses the font’s own italic rather than a slanted upright', async ({ page }) => {
    const faces = await page.evaluate(async () => {
      const family = getComputedStyle(document.body).fontFamily
      const loaded = await document.fonts.load(`italic 16px ${family}`, 'file')
      return loaded.map((face) => `${face.family} ${face.style}`)
    })
    expect(faces).toContain('Plus Jakarta Sans Variable italic')
  })
})

test.describe('Chinese web font on Windows', () => {
  test.use({ userAgent: WINDOWS_UA })

  test.beforeEach(async ({ page }) => {
    const api = await installAgentApi(page)
    // Keep the time separator Latin too. On another day zh-CN adds 月 and 日 to the export.
    const now = new Date().toISOString()
    for (const row of api.histories.get('tree-a')!) row.created_at = now
    await page.goto('/chat/c/tree-a')
    await expect.poll(() => hasNotoSansSc(page)).toBe(true)
  })

  // The UI stack fetches, for a Chinese character, the Noto Sans SC slice that holds it. This
  // runner has PingFang installed ahead of it, so which face paints the text is not checked.
  test('Chinese text loads its Noto Sans SC slice', async ({ page }) => {
    const faces = await page.evaluate(async () => {
      const stack = getComputedStyle(document.body).fontFamily
      const loaded = await document.fonts.load(`16px ${stack}`, '中')
      return loaded.map((face) => `${face.family} ${face.status}`)
    })
    expect(faces).toContain('Noto Sans SC Variable loaded')
  })

  // The conversation's text is Latin, which Jakarta draws, so the image takes Jakarta and no Noto
  // Sans SC slice. modern-screenshot alone fetches all 101; matching by unicode-range alone fetches
  // the ones that also hold ASCII. Which slices Chinese text takes is in embeddedFonts.test.ts.
  test('a share image fetches only the Noto Sans SC slices its text uses', async ({ page }) => {
    await expect(page.locator('[data-message-surface="assistant"]')).toContainText('Answer tree-a')
    await page.getByRole('button', { name: /会话面板/ }).click()
    await page.getByRole('button', { name: /分享对话|截图分享/ }).click()
    // The exporter fetches each font it inlines; the page's own font loads are not fetch requests.
    const fetched: string[] = []
    page.on('request', (request) => {
      if (request.resourceType() === 'fetch' && request.url().includes('.woff2')) {
        fetched.push(request.url())
      }
    })
    const download = page.waitForEvent('download')
    await page.getByTestId('share-download').click()
    await download
    expect(fetched.some((url) => /plus-jakarta-sans-latin-wght-normal/.test(url))).toBe(true)
    expect(fetched.filter((url) => /noto-sans-sc-/.test(url))).toEqual([])
  })
})

test.describe('Chinese web font elsewhere', () => {
  test.use({ userAgent: MAC_UA })

  test('other systems use their installed Chinese font and never load Noto Sans SC', async ({
    page,
  }) => {
    await page.goto('/')
    await page.waitForLoadState('networkidle')
    expect(await hasNotoSansSc(page)).toBe(false)
  })
})
