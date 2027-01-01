import { test, expect, type Page } from './fixtures/cdp'
import { installAgentApi } from './fixtures/agent-api'
import {
  activitySnapshot,
  branchMessages,
  installConversationApi,
  nativeAssistantRow,
} from './fixtures/entries'

// A message's menu (#141): a right click opens a list at the cursor; a long press on a
// phone opens a grid standing off the bubble. The bubble's own text stays selectable.

const bubble = (p: Page, kind: 'user' | 'assistant') =>
  p.locator(`[data-message-surface="${kind}"]`).first()
const menu = (p: Page) => p.getByRole('menu', { name: '消息操作' })
const items = (p: Page) => menu(p).getByRole('menuitem').allTextContents()

async function open(page: Page) {
  await installAgentApi(page)
  await page.goto('/chat/c/tree-a')
  await expect(bubble(page, 'assistant')).toBeVisible()
}

test.describe('on a desktop', () => {
  test('a right click opens the list at the cursor; copy copies the message', async ({
    page,
    context,
  }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    await open(page)
    const box = (await bubble(page, 'assistant').boundingBox())!
    const at = { x: box.x + 20, y: box.y + box.height / 2 }
    await page.mouse.click(at.x, at.y, { button: 'right' })
    await expect(menu(page)).toBeVisible()
    expect(await items(page)).toEqual(['复制', '重试', '多选'])
    const panel = (await menu(page).boundingBox())!
    expect(Math.abs(panel.x - at.x)).toBeLessThan(1)
    expect(Math.abs(panel.y - at.y)).toBeLessThan(1)
    await menu(page).getByRole('menuitem', { name: '复制' }).click()
    await expect(menu(page)).toBeHidden()
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('Answer tree-a')
  })

  test('the text still selects by dragging, and copy copies that selection', async ({
    page,
    context,
  }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    await open(page)
    const text = bubble(page, 'user').locator('[data-message-text]')
    const box = (await text.boundingBox())!
    await page.mouse.move(box.x + 1, box.y + box.height / 2)
    await page.mouse.down()
    await page.mouse.move(box.x + box.width - 1, box.y + box.height / 2, { steps: 8 })
    await page.mouse.up()
    expect(await page.evaluate(() => document.getSelection()!.toString())).toBe('Question tree-a')
    await text.click({ button: 'right' })
    await menu(page).getByRole('menuitem', { name: '复制' }).click()
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('Question tree-a')
  })

  test('the keyboard reaches it: Tab to a bubble, the menu key, arrows, Escape', async ({
    page,
  }) => {
    // Linux headless Chromium can report no pointer even in a desktop context.
    // Supply only the missing input capability. The app still owns tab order and focus.
    await page.addInitScript(() => {
      const media = window.matchMedia.bind(window)
      if (media('(pointer: none)').matches) {
        window.matchMedia = (query) => media(query === '(pointer: fine)' ? 'all' : query)
      }
    })
    await open(page)
    const user = bubble(page, 'user')
    await expect(user).toHaveAttribute('tabindex', '0')
    await user.focus()
    await page.keyboard.press('Shift+Tab')
    await expect(user).not.toBeFocused()
    await page.keyboard.press('Tab')
    await expect(user).toBeFocused()
    await page.keyboard.press('Shift+F10')
    await expect(menu(page)).toBeVisible()
    await expect(menu(page).getByRole('menuitem', { name: '复制' })).toBeFocused()
    await page.keyboard.press('ArrowDown')
    await expect(menu(page).getByRole('menuitem', { name: '编辑' })).toBeFocused()
    await page.keyboard.press('Escape')
    await expect(menu(page)).toBeHidden()
    await expect(bubble(page, 'user')).toBeFocused()
  })

  test('the hover menu handle sits snug beside generated file cards regardless of filename length', async ({
    page,
  }) => {
    await page.addInitScript(() => {
      const media = window.matchMedia.bind(window)
      if (media('(pointer: none)').matches) {
        window.matchMedia = (query) =>
          media(
            query === '(hover: hover) and (pointer: fine)' ||
              query === '(pointer: fine)' ||
              query === '(hover: hover)'
              ? 'all'
              : query
          )
      }
    })

    const snapshot = activitySnapshot({
      id: 'file-card-handle',
      title: 'Generated file card menu handle',
      last_message: 'Generated files',
      created_at: '2026-09-24T00:00:00Z',
      updated_at: '2026-09-24T00:00:00Z',
    })
    await installConversationApi(page, snapshot, async (route, pathname, respond) => {
      if (pathname === '/api/branches/file-card-handle/files') {
        await route.fulfill({ json: { files: [] } })
        return
      }
      if (pathname === '/api/branches/file-card-handle/events') {
        await route.fulfill({ status: 404, json: { error: 'run not found' } })
        return
      }
      if (pathname === '/api/branches/file-card-handle/messages') {
        const longDeliverable = [
          '已生成报表：',
          '',
          '[quarterly-financial-analysis-and-forecast-2026-v3-final.xlsx](/workspace/reports/quarterly-financial-analysis-and-forecast-2026-v3-final.xlsx)',
          '',
          '另外附一个短文件：',
          '',
          '[a.md](/workspace/a.md)',
        ].join('\n')
        await route.fulfill({
          json: branchMessages('file-card-handle', 'tree_file-card-handle', [
            nativeAssistantRow('file-card-handle', 1, longDeliverable, {
              parentNo: 0,
              model: 'model-a',
              mode: 'agent',
              createdAt: '2026-09-24T00:00:00Z',
            }),
          ]),
        })
        return
      }
      return respond()
    })

    await page.goto('/chat/c/file-card-handle')
    const cards = page.getByTestId('chat-file-card')
    await expect(cards).toHaveCount(2)
    await expect(cards.nth(0)).toBeVisible()
    await expect(cards.nth(1)).toBeVisible()

    const handle = page.getByTestId('message-menu-handle')

    const longCard = cards.nth(0)
    await longCard.hover()
    await expect(handle).toBeVisible()
    await handle.evaluate((el) => Promise.allSettled(el.getAnimations().map((a) => a.finished)))
    const longBox = (await longCard.boundingBox())!
    const longHandleBox = (await handle.boundingBox())!
    expect(Math.round(longBox.width)).toBe(268)
    const longGap = longHandleBox.x - (longBox.x + longBox.width)
    expect(longGap).toBeGreaterThanOrEqual(4)
    expect(longGap).toBeLessThanOrEqual(16)

    const shortCard = cards.nth(1)
    await shortCard.hover()
    await expect(handle).toHaveCount(1)
    await expect
      .poll(async () => {
        const box = await shortCard.boundingBox()
        const hBox = await handle.boundingBox()
        if (!box || !hBox) return Number.POSITIVE_INFINITY
        return Math.abs(hBox.y + hBox.height - (box.y + box.height))
      })
      .toBeLessThan(16)
    await handle.evaluate((el) => Promise.allSettled(el.getAnimations().map((a) => a.finished)))
    const shortBox = (await shortCard.boundingBox())!
    const shortHandleBox = (await handle.boundingBox())!
    expect(Math.round(shortBox.width)).toBe(204)
    const shortGap = shortHandleBox.x - (shortBox.x + shortBox.width)
    expect(shortGap).toBeGreaterThanOrEqual(4)
    expect(shortGap).toBeLessThanOrEqual(16)
  })
})

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 800 }, hasTouch: true, isMobile: true })

  async function longPress(page: Page, x: number, y: number) {
    const cdp = await page.context().newCDPSession(page)
    const point = [{ x, y }]
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: point })
    await page.waitForTimeout(700)
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
  }

  test('a long press opens the grid above the point pressed; select text selects it in place', async ({
    page,
  }) => {
    await open(page)
    const target = bubble(page, 'user')
    await expect(target).not.toHaveAttribute('tabindex')
    const box = (await target.boundingBox())!
    const pressed = { x: box.x + box.width / 2, y: box.y + box.height / 2 }
    await longPress(page, pressed.x, pressed.y)
    await expect(menu(page)).toBeVisible()
    expect(await items(page)).toEqual(['复制', '选择文本', '编辑', '多选'])
    // Measured at rest: its pop overshoots its size on the way.
    await menu(page).evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)))
    const panel = (await menu(page).boundingBox())!
    expect(panel.y + panel.height).toBeLessThan(pressed.y)
    expect(panel.x).toBeGreaterThanOrEqual(16)
    expect(panel.x + panel.width).toBeLessThanOrEqual(390 - 16)
    await menu(page).getByRole('menuitem', { name: '选择文本' }).tap()
    await expect(menu(page)).toBeHidden()
    // One line: the word under the finger, not the whole message (copy already has that).
    const selected = await page.evaluate(() => document.getSelection()!.toString())
    expect(['Question', 'tree', 'a']).toContain(selected)
    await expect(target).toHaveAttribute('data-selecting', '')
  })

  test('a one-line message with whitespace the layout folds still selects a word', async ({
    page,
  }) => {
    await open(page)
    await page.getByRole('textbox', { name: '消息', exact: true }).fill('short    folded   spaces')
    await page.getByRole('button', { name: '发送消息', exact: true }).click()
    const target = page.locator('[data-message-surface="user"]').last()
    await expect(target).toContainText('spaces')
    await page.waitForTimeout(800)
    const box = (await target.boundingBox())!
    expect(box.height).toBeLessThan(48) // laid out on one line
    // Its text keeps the spaces the layout folds: the line selected is not equal to it.
    expect(await target.locator('[data-message-text]').evaluate((el) => el.textContent)).toContain(
      '    '
    )
    await longPress(page, box.x + box.width / 2, box.y + box.height / 2)
    await menu(page).getByRole('menuitem', { name: '选择文本' }).tap()
    const selected = await page.evaluate(() => document.getSelection()!.toString())
    expect(['short', 'folded', 'spaces']).toContain(selected)
  })

  test('in a message of several lines, select text starts at the line under the finger', async ({
    page,
  }) => {
    await open(page)
    const long = '这是一条在手机上会换好几行的长消息，用来确认选择文本只选手指下面那一行。'.repeat(
      3
    )
    await page.getByRole('textbox', { name: '消息', exact: true }).fill(long)
    await page.getByRole('button', { name: '发送消息', exact: true }).click()
    const text = page.locator('[data-message-surface="user"] [data-message-text]').last()
    await expect(text).toContainText('只选手指下面那一行')
    await page.waitForTimeout(800)
    // The middle line of the bubble, as laid out.
    const lines = await text.evaluate((el) => {
      const range = document.createRange()
      range.selectNodeContents(el)
      const tops = [...new Set([...range.getClientRects()].map((r) => Math.round(r.top)))]
      const box = el.getBoundingClientRect()
      return { tops, x: box.left + box.width / 2 }
    })
    expect(lines.tops.length).toBeGreaterThanOrEqual(3)
    const middle = lines.tops[Math.floor(lines.tops.length / 2)]!
    await longPress(page, lines.x, middle + 8)
    await menu(page).getByRole('menuitem', { name: '选择文本' }).tap()
    const selection = await page.evaluate(() => {
      const s = document.getSelection()!
      const rects = [...s.getRangeAt(0).getClientRects()].filter((r) => r.width > 0)
      return { text: s.toString(), tops: [...new Set(rects.map((r) => Math.round(r.top)))] }
    })
    expect(selection.text.length).toBeGreaterThan(0)
    expect(selection.text.length).toBeLessThan(long.length)
    // One line, the pressed one (a text box's top sits a few px off its line's).
    expect(selection.tops).toHaveLength(1)
    expect(Math.abs(selection.tops[0]! - middle)).toBeLessThan(6)
  })

  test('a tap outside closes the grid and reaches nothing below it', async ({ page }) => {
    await open(page)
    const box = (await bubble(page, 'assistant').boundingBox())!
    await longPress(page, box.x + 20, box.y + box.height / 2)
    await expect(menu(page)).toBeVisible()
    // On the composer: had the tap gone through, it would take focus.
    const composer = page.getByRole('textbox', { name: '消息', exact: true })
    const field = (await composer.boundingBox())!
    await page.touchscreen.tap(field.x + field.width / 2, field.y + field.height / 2)
    await expect(menu(page)).toBeHidden()
    await expect(composer).not.toBeFocused()
  })
})
