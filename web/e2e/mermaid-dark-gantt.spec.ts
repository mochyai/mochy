import { expect, test } from './fixtures/cdp'
import { installAgentApi } from './fixtures/agent-api'
import { nativeAssistantRow, nativeUserRow } from './fixtures/entries'

// A done or active task's label sits on its bar when it fits and beside it when it does not. Under
// the dark theme the bar is light and the chart behind it dark, so the two need opposite inks.
const GANTT = [
  '```mermaid',
  'gantt',
  '  dateFormat YYYY-MM-DD',
  '  section Work',
  '  Done task with a long label :done, d1, 2026-01-01, 2d',
  '  Active task with a long label :active, a1, after d1, 2d',
  '  Long done bar :done, d2, 2026-01-01, 20d',
  '```',
].join('\n')

const history = [
  nativeUserRow('gantt-a', 1, 'Plan it', { parentNo: 0, createdAt: '2026-10-19T00:00:00Z' }),
  nativeAssistantRow('gantt-a', 2, GANTT, {
    parentNo: 1,
    createdAt: '2026-10-19T00:00:01Z',
    model: 'model-a',
    mode: 'agent',
  }),
]

test('dark gantt labels: dark on a done or active bar, light beside it', async ({ page }) => {
  const api = await installAgentApi(page)
  api.histories.set('gantt-a', history)
  // Self-hosted assets must not trigger external unpkg requests.
  await page.route('https://unpkg.com/**', (route) => route.abort())
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.goto('/chat/c/gantt-a')

  const labels = () =>
    page.evaluate(() => {
      const luminance = (color: string) => {
        const [r = 0, g = 0, b = 0] = (color.match(/[\d.]+/g) ?? []).map(Number)
        const lin = (c: number) =>
          c / 255 <= 0.04045 ? c / 255 / 12.92 : ((c / 255 + 0.055) / 1.055) ** 2.4
        return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b)
      }
      const contrast = (a: string, b: string) => {
        const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p)
        return (x! + 0.05) / (y! + 0.05)
      }
      const probe = document.body.appendChild(document.createElement('span'))
      probe.style.color = 'hsl(var(--mermaid-text))'
      const chartInk = getComputedStyle(probe).color
      probe.remove()
      const svg = document.querySelector('svg[aria-roledescription="gantt"]')
      const texts = [...(svg?.querySelectorAll('text') ?? [])].filter((t) =>
        /(done|active)Text\d/.test(t.getAttribute('class') ?? '')
      )
      const beside = texts.filter((t) => /taskTextOutside/.test(t.getAttribute('class') ?? ''))
      const onBar = texts.filter((t) => !beside.includes(t))
      return {
        chartInk,
        beside: beside.map((t) => getComputedStyle(t).fill),
        onBar: onBar.map((t) => {
          const bar = document.getElementById(t.id.replace(/-text$/, ''))
          return bar ? contrast(getComputedStyle(t).fill, getComputedStyle(bar).fill) : 0
        }),
      }
    })

  await expect.poll(async () => (await labels()).beside.length).toBeGreaterThanOrEqual(2)
  const { chartInk, beside, onBar } = await labels()
  expect(beside.every((fill) => fill === chartInk)).toBe(true)
  expect(onBar.length).toBeGreaterThanOrEqual(1)
  for (const ratio of onBar) expect(ratio).toBeGreaterThanOrEqual(4.5)
})
