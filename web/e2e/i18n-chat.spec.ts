import { test, expect } from './fixtures/cdp'
import { installAgentApi, gate } from './fixtures/agent-api'
import { nativeAssistantRow, nativeUserRow } from './fixtures/entries'
import { audit } from './fixtures/audit'

for (const lang of ['en', 'zh-CN'] as const) {
  const en = lang === 'en'
  test.describe(lang, () => {
    test.use({ locale: lang, reducedMotion: 'reduce' })
    test('message menu, edit fork, retry and map', async ({ page }) => {
      const api = await installAgentApi(page)
      await page.goto('/chat/c/tree-a')
      for (const edit of [true, false]) {
        const surface = edit ? 'user' : 'assistant'
        const target = page.locator(`[data-message-surface="${surface}"]`).last()
        await expect(target).toBeVisible()
        await audit(page, lang, surface)
        await target.click({ button: 'right' })
        const action = page.getByRole('menuitem', {
          name: edit ? (en ? 'Edit' : '编辑') : en ? 'Retry' : '重试',
          exact: true,
        })
        await expect(action).toBeVisible()
        await audit(page, lang, 'message actions')
        await action.click()
        if (edit) {
          await page
            .getByRole('textbox', { name: en ? 'Edit message content' : '编辑消息内容' })
            .fill('Branch prompt')
          await audit(page, lang, 'editing')
          await page
            .getByRole('button', { name: en ? 'Save edit' : '确认编辑', exact: true })
            .click()
        }
        await expect
          .poll(() => api.requests.at(-1)?.path)
          .toMatch(edit ? /\/fork$/ : /\/regenerate$/)
        await expect(
          page.getByText(edit ? 'Reply 1' : 'Reply 2', { exact: true }).first()
        ).toBeVisible()
        await audit(page, lang, 'branch')
      }
      await page.locator('[data-map-toggle]').click()
      await expect(page.locator('[data-map-node]').first()).toBeVisible()
      await audit(page, lang, 'map')
      await page.locator('[data-map-toggle]').click()
      await page.route('**/api/branches/tree-b', (route) => route.fulfill({ status: 204 }))
      const other = page.getByText('Conversation B', { exact: true }).first()
      await other.click({ button: 'right' })
      const remove = page.getByRole('button', { name: en ? 'Delete' : '删除', exact: true })
      await expect(remove).toBeVisible()
      await audit(page, lang, 'conversation menu')
      await remove.click()
      await expect(other).toBeHidden()
      await audit(page, lang, 'deleted')
    })
    test('touch message menu and narrow share toolbar stay unclipped', async ({ page }) => {
      await page.setViewportSize({ width: 390, height: 844 })
      await installAgentApi(page)
      await page.goto('/chat/c/tree-a')
      const target = page.locator('[data-message-surface="user"]').last()
      await expect(target).toBeVisible()
      const box = await target.boundingBox()
      expect(box).toBeTruthy()
      await target.evaluate(
        (el, point) => {
          el.dispatchEvent(
            new PointerEvent('pointerdown', {
              bubbles: true,
              cancelable: true,
              pointerId: 1,
              pointerType: 'touch',
              isPrimary: true,
              clientX: point.x,
              clientY: point.y,
            })
          )
        },
        { x: (box?.x ?? 0) + (box?.width ?? 0) / 2, y: (box?.y ?? 0) + (box?.height ?? 0) / 2 }
      )
      const menu = page.getByRole('menu')
      await expect(menu).toBeVisible()
      await target.evaluate((el) => {
        el.dispatchEvent(
          new PointerEvent('pointerup', {
            bubbles: true,
            cancelable: true,
            pointerId: 1,
            pointerType: 'touch',
            isPrimary: true,
          })
        )
      })
      const multiSelect = menu.getByRole('menuitem', {
        name: en ? 'Multi-select' : '多选',
        exact: true,
      })
      await expect(multiSelect).toBeVisible()
      const minIconWidth = await menu.evaluate((el) => {
        const widths = [...el.querySelectorAll('svg')].map(
          (svg) => svg.getBoundingClientRect().width
        )
        return widths.length ? Math.min(...widths) : 0
      })
      expect(minIconWidth).toBeGreaterThanOrEqual(14)
      await audit(page, lang, 'touch message menu')

      await multiSelect.click()
      await page.setViewportSize({ width: 320, height: 568 })
      const darkBtn = page.getByTestId('share-theme-dark')
      await expect(darkBtn).toBeVisible()
      const darkBox = await darkBtn.boundingBox()
      expect(darkBox).toBeTruthy()
      expect((darkBox?.x ?? 0) + (darkBox?.width ?? 0)).toBeLessThanOrEqual(321)
      await audit(page, lang, 'narrow share toolbar')
    })
    test('retry hint updates live when locale switches mid-retry', async ({ page }) => {
      await installAgentApi(page)
      const run = { threadId: 'tree_tree-a', runId: 'stream-retry-locale' }
      await page.route('**/api/branches/tree-a/messages', (route) =>
        route.request().method() === 'POST'
          ? route.fulfill({
              status: 202,
              json: {
                run: run.runId,
                exec: 'exec',
                tree: run.threadId,
                branch: 'tree-a',
                queued: false,
              },
            })
          : route.fallback()
      )
      const hold = gate()
      await page.exposeFunction('holdRetryStream', () => hold.promise)
      await page.addInitScript((r) => {
        const origFetch = window.fetch.bind(window)
        window.fetch = async (input, init) => {
          const url = new URL(input instanceof Request ? input.url : String(input), location.href)
          if (!url.pathname.endsWith('/events') || url.searchParams.get('run') !== r.runId)
            return origFetch(input, init)
          return new Response(
            new ReadableStream({
              async start(c) {
                const emit = (event: object) =>
                  c.enqueue(new TextEncoder().encode('data: ' + JSON.stringify(event) + '\n\n'))
                emit({ type: 'RUN_STARTED', ...r, sessionId: 'tree-a', mode: 'agent' })
                emit({
                  type: 'CUSTOM',
                  name: 'run_retry',
                  value: {
                    reason: 'request_failed',
                    attempt: 1,
                    max_retries: 3,
                    channel: 'Primary',
                    error: 'HTTP 503',
                    delay_ms: 4000,
                  },
                })
                await (
                  window as unknown as { holdRetryStream: () => Promise<void> }
                ).holdRetryStream()
                c.close()
              },
            }),
            { headers: { 'Content-Type': 'text/event-stream' } }
          )
        }
      }, run)
      try {
        const expectedRetry = (l: 'en' | 'zh-CN') =>
          l === 'en' ? 'Request failed, retrying (1/3)...' : '请求失败，正在重试（1/3）...'
        await page.goto('/chat/c/tree-a')
        await page
          .getByRole('textbox', { name: en ? 'Message' : '消息', exact: true })
          .fill('Retry')
        await page.getByRole('button', { name: en ? 'Send message' : '发送消息' }).click()
        await expect(page.getByRole('status').filter({ hasText: expectedRetry(lang) })).toHaveCount(
          1
        )
        await expect(page.getByText(expectedRetry(lang), { exact: true }).last()).toBeVisible()
        await audit(page, lang, 'active retry')

        const flipped = en ? 'zh-CN' : 'en'
        await page.evaluate((next) => {
          window.dispatchEvent(
            new CustomEvent('mochy:desktop-locale', {
              detail: { locale: next, localePref: next },
            })
          )
        }, flipped)
        await expect(
          page.getByRole('status').filter({ hasText: expectedRetry(flipped) })
        ).toHaveCount(1)
        await expect(page.getByText(expectedRetry(flipped), { exact: true }).last()).toBeVisible()
        await audit(page, flipped, 'active retry flipped locale')
      } finally {
        hold.release()
      }
    })
    test('streamed tools expose running, completed and failed states', async ({ page }) => {
      await installAgentApi(page)
      // Hold each result until its card has been audited. A buffered HTTP mock
      // would deliver the start and result in the same render.
      const run = { threadId: 'tree_tree-a', runId: 'stream-tools' }
      await page.route('**/api/branches/tree-a/messages', (route) =>
        route.request().method() === 'POST'
          ? route.fulfill({
              status: 202,
              json: {
                run: run.runId,
                exec: 'exec',
                tree: run.threadId,
                branch: 'tree-a',
                queued: false,
              },
            })
          : route.fallback()
      )
      const complete = gate(),
        fail = gate()
      await page.exposeFunction('resultReady', (i: number) => (i === 1 ? complete : fail).promise)
      await page.addInitScript((run) => {
        const fetch = window.fetch.bind(window)
        window.fetch = async (input, init) => {
          const url = new URL(input instanceof Request ? input.url : String(input), location.href)
          if (!url.pathname.endsWith('/events') || url.searchParams.get('run') !== run.runId)
            return fetch(input, init)
          return new Response(
            new ReadableStream({
              async start(c) {
                const emit = (event: object) =>
                  c.enqueue(new TextEncoder().encode('data: ' + JSON.stringify(event) + '\n\n'))
                emit({ type: 'RUN_STARTED', ...run, sessionId: 'tree-a', mode: 'agent' })
                for (const i of [1, 2]) {
                  const toolCallId = 'call' + i
                  emit({
                    type: 'TOOL_CALL_START',
                    toolCallId,
                    toolCallName: i === 1 ? 'Read' : 'exec_command',
                    parentMessageId: 'm' + i,
                  })
                  emit({
                    type: 'TOOL_CALL_ARGS',
                    toolCallId,
                    delta: JSON.stringify(i === 1 ? { file_path: 'report.txt' } : { cmd: 'pwd' }),
                  })
                  emit({ type: 'TOOL_CALL_END', toolCallId })
                  await (
                    window as unknown as { resultReady: (n: number) => Promise<void> }
                  ).resultReady(i)
                  emit({
                    type: 'TOOL_CALL_RESULT',
                    toolCallId,
                    messageId: 'r' + i,
                    content:
                      i === 1 ? '1\tcontents' : JSON.stringify({ error: 'permission denied' }),
                  })
                }
              },
            }),
            { headers: { 'Content-Type': 'text/event-stream' } }
          )
        }
      }, run)
      await page.goto('/chat/c/tree-a')
      await page.getByRole('textbox', { name: en ? 'Message' : '消息', exact: true }).fill('Read')
      await page.getByRole('button', { name: en ? 'Send message' : '发送消息' }).click()
      const status = (name: string) => page.getByRole('img', { name, exact: true }).first()
      try {
        await expect(status(en ? 'Running' : '运行中')).toBeVisible()
        await audit(page, lang, 'running tool')
        complete.release()
        await expect(status(en ? 'Done' : '已完成')).toBeVisible()
        await audit(page, lang, 'completed tool')
        fail.release()
        await expect(status(en ? 'Failed' : '失败')).toBeVisible()
        await audit(page, lang, 'failed tool')
        await page
          .getByRole('button', { name: en ? 'Expand tool details' : '展开工具详情' })
          .first()
          .click()
        await expect(page.getByText(/contents/).first()).toBeVisible()
        await audit(page, lang, 'tool details')
      } finally {
        complete.release()
        fail.release()
      }
    })
    for (const decision of ['allow', 'deny', 'question']) {
      test('prompt ' + decision, async ({ page }) => {
        const api = await installAgentApi(page)
        const approval = decision !== 'question'
        const prompt = {
          kind: 'mount_machine',
          header: '使用电脑',
          question: '是否允许本会话使用你的电脑「Laptop」？',
          detail: '使用电脑',
          options: [
            { label: '允许', description: '允许操作' },
            { label: '拒绝', description: '拒绝操作' },
          ],
          default: '拒绝',
        }
        const question = {
          header: 'Fruit',
          question: 'Pick fruit',
          options: [
            { label: 'Apple', description: 'Red' },
            { label: 'Pear', description: 'Green' },
          ],
          multiSelect: false,
        }
        api.histories.set('tree-a', [
          nativeUserRow('tree-a', 1, 'Choose'),
          nativeAssistantRow('tree-a', 2, '', {
            id: 'a1',
            mode: 'agent',
            model: 'model-a',
            parts: [
              {
                t: 'tool_call',
                call: 'q1',
                name: approval ? 'use_environment' : 'AskUserQuestion',
                args: JSON.stringify(approval ? { machine: 'Laptop' } : { questions: [question] }),
              },
            ],
          }),
        ])
        const stream = gate()
        await page.route('**/api/branches/tree-a/events*', async (route) => {
          await stream.promise
          await route.fulfill({ status: 204 })
        })
        await page.route('**/api/branches/tree-a/questions', (route) =>
          route.fulfill({
            json: {
              questions: [
                {
                  id: 'q1',
                  tool_call_id: 'q1',
                  status: 'pending',
                  kind: approval ? 'approval' : 'question',
                  prompt: approval ? prompt : undefined,
                },
              ],
            },
          })
        )
        await page.route('**/api/questions/q1/*', (route) => route.fulfill({ json: {} }))
        try {
          await page.goto('/chat/c/tree-a')
          const card = page.getByTestId('ask-user')
          const allow = decision === 'allow'
          const choice = card.getByText(
            approval ? (allow ? (en ? 'Allow' : '允许') : en ? 'Deny' : '拒绝') : 'Apple',
            { exact: true }
          )
          await expect(choice).toBeVisible()
          await audit(page, lang, decision)
          const answer = page.waitForRequest('**/api/questions/q1/answer')
          await choice.click()
          if (!approval) {
            await audit(page, lang, 'selection')
            await card.getByRole('button', { name: en ? 'Submit' : '提交' }).click()
          }
          expect((await answer).postDataJSON()).toEqual(
            approval
              ? { verdict: allow ? { approve: true, scope: 'session' } : { approve: false } }
              : { selections: [{ labels: ['Apple'] }] }
          )
          await audit(page, lang, 'submitted')
        } finally {
          stream.release()
        }
      })
    }
  })
}
