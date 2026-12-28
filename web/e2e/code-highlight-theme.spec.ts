import { expect, test, type Page } from './fixtures/cdp'
import { installAgentApi } from './fixtures/agent-api'
import { nativeAssistantRow, nativeUserRow } from './fixtures/entries'

// highlight.js and KaTeX are self-hosted; abort any accidental unpkg.com request so
// a regression back to external CDN injection fails immediately.
const DARK_SHEET_KEYWORD = 'rgb(255, 123, 114)'

async function blockExternalCdn(page: Page) {
  const blocked: string[] = []
  await page.route('https://unpkg.com/**', (route) => {
    blocked.push(route.request().url())
    return route.abort()
  })
  return blocked
}

const history = [
  nativeUserRow('code-a', 1, 'Show code', { parentNo: 0, createdAt: '2026-10-19T00:00:00Z' }),
  nativeAssistantRow('code-a', 2, '', {
    parentNo: 1,
    createdAt: '2026-10-19T00:00:01Z',
    model: 'model-a',
    mode: 'agent',
    parts: [
      { t: 'reasoning', text: 'Weighing it:\n\n```ts\nconst thought = 1\n```' },
      { t: 'text', text: 'Here:\n\n```ts\nconst answer = 42\n```' },
    ],
  }),
]

async function openCode(page: Page) {
  const api = await installAgentApi(page)
  api.histories.set('code-a', history)
  const blocked = await blockExternalCdn(page)
  await page.goto('/chat/c/code-a')
  const keyword = page.locator('.md-editor-preview .hljs-keyword').first()
  await expect(keyword).toHaveText('const')
  expect(blocked).toEqual([])
  return keyword
}

const tags = (page: Page) =>
  page.evaluate(() =>
    ['md-editor-hlCss', 'md-editor-hljs', 'md-editor-katexCss', 'md-editor-katex'].map(
      (id) => document.querySelectorAll(`#${id}`).length
    )
  )

// md-editor loads one highlight sheet for the page, github-dark, in both themes. Light previews
// repaint its classes with the light --code-* tokens; dark previews keep the sheet.
const keywordIn = (page: Page, scheme: 'light' | 'dark') =>
  scheme === 'dark'
    ? Promise.resolve(DARK_SHEET_KEYWORD)
    : page.evaluate(() => {
        const probe = document.body.appendChild(document.createElement('span'))
        probe.style.color = 'var(--code-keyword)'
        const color = getComputedStyle(probe).color
        probe.remove()
        return color
      })

for (const scheme of ['light', 'dark'] as const) {
  test(`code takes the light syntax colours in light mode and the dark sheet in dark, from ${scheme} and after switching`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme: scheme })
    const keyword = await openCode(page)
    await expect(keyword).toHaveText('const')
    await expect(keyword).toHaveCSS('color', await keywordIn(page, scheme))
    expect(await tags(page)).toEqual([1, 1, 1, 1])

    const other = scheme === 'light' ? 'dark' : 'light'
    await page.emulateMedia({ colorScheme: other })
    await expect(keyword).toHaveCSS('color', await keywordIn(page, other))
    expect(await tags(page)).toEqual([1, 1, 1, 1])
  })
}

// Every code block in a light preview sits on the fill-1 well, the reply's and a thought's alike;
// a dark preview keeps md-editor's own wells.
test('code blocks sit on the light well in light mode and keep their wells in dark', async ({
  page,
}) => {
  await page.emulateMedia({ colorScheme: 'light' })
  await expect((await openCode(page)).first()).toHaveText('const')
  const wells = () =>
    page.evaluate(() => {
      const probe = document.body.appendChild(document.createElement('span'))
      probe.style.backgroundColor = 'var(--fill-1)'
      const fill = getComputedStyle(probe).backgroundColor
      probe.remove()
      const well = (text: string) => {
        const code = [...document.querySelectorAll('pre code')].find((c) =>
          c.textContent?.includes(text)
        )
        return code ? getComputedStyle(code).backgroundColor : null
      }
      return { fill, reply: well('answer'), thought: well('thought') }
    })
  await expect
    .poll(async () => {
      const w = await wells()
      return [w.reply === w.fill, w.thought === w.fill]
    })
    .toEqual([true, true])

  await page.emulateMedia({ colorScheme: 'dark' })
  // md-editor's own dark well under a thought
  await expect.poll(async () => (await wells()).thought).toBe('rgb(26, 26, 26)')
})
