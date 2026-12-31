import { test, expect } from './fixtures/cdp'
import { audit } from './fixtures/audit'
import { installAgentApi, installSettingsApi } from './fixtures/agent-api'
import {
  activitySnapshot,
  activityStreamBody,
  nativeUserRow,
  nativeAssistantRow,
} from './fixtures/entries'

const capacity =
  'too many sub-agents running in this conversation tree; wait for some to finish or do the task yourself'
for (const lang of ['en', 'zh-CN'] as const) {
  const en = lang === 'en'
  test.describe(lang, () => {
    test.use({ locale: lang, reducedMotion: 'reduce' })
    test('terminal connects and reports a structured error', async ({ page }) => {
      await installAgentApi(page)
      let fail!: () => void
      await page.routeWebSocket(/\/api\/environments\/terminal-container\/terminal/, (ws) => {
        ws.send(JSON.stringify({ type: 'ready' }))
        fail = () =>
          ws.send(
            JSON.stringify({
              type: 'error',
              code: 'sandbox_locked',
              message: '当前账号暂不可用云端沙箱',
            })
          )
      })
      await page.goto('/chat/environments')
      await page.getByRole('button', { name: /terminal/ }).click()
      const detail = page.getByTestId('environment-detail-view')
      const tab = detail.getByRole('radio', { name: en ? 'Terminal' : '终端', exact: true })
      await expect(tab).toBeVisible()
      await audit(page, lang, 'environment')
      await tab.click()
      await expect(detail).toContainText(en ? 'UTF-8 · connected' : 'UTF-8 · 已连接')
      await audit(page, lang, 'connected')
      fail()
      await expect(detail).toContainText(en ? 'UTF-8 · error' : 'UTF-8 · 连接异常')
      await audit(page, lang, 'terminal error')
    })
    test('channel detection and model and agent forms', async ({ page }) => {
      await installSettingsApi(page)
      await page.route('**/api/channels/probe', (route) =>
        route.fulfill({
          json:
            route.request().postDataJSON().api_key === 'bad-key'
              ? { auth: 'invalid', error: { kind: 'auth' } }
              : { auth: 'ok', detected_formats: ['openai'], models: [{ id: 'model-a' }] },
        })
      )
      for (const [section, name] of [
        ['models', en ? 'Add Model' : '添加模型'],
        ['agents', en ? 'Add Agent' : '添加 Agent'],
        ['channels', en ? 'Add channel' : '添加渠道'],
      ] as const) {
        await page.goto('/chat/settings/' + section)
        const add = page.getByRole('button', { name, exact: true }).first()
        await expect(add).toBeVisible()
        await audit(page, lang, section)
        await add.click()
        await expect(page.getByRole('heading', { name, exact: true })).toBeVisible()
        await audit(page, lang, name)
      }
      await page.getByText(en ? 'Other service' : '其他服务', { exact: true }).click()
      const url = page.getByRole('textbox', { name: 'Base URL', exact: true })
      await expect(url).toBeVisible()
      await audit(page, lang, 'custom channel')
      await url.fill('https://example.org/v1')
      const key = page.getByPlaceholder('sk-…')
      await key.fill('bad-key')
      await expect(page.getByText(en ? /rejected this key/ : /拒绝了这个 Key/)).toBeVisible()
      await audit(page, lang, 'probe rejection')
      await key.fill('valid-key')
      await expect(page.getByText(en ? /Detected / : /已识别 /).first()).toBeVisible()
      await audit(page, lang, 'detected formats')
      await page.getByRole('button', { name: en ? 'API format' : '接口格式', exact: true }).click()
      await audit(page, lang, 'format picker')
    })
    test('computer channel without a pairing points to Environments', async ({ page }) => {
      await installSettingsApi(page)
      await page.route('**/api/channels', (route) =>
        route.fulfill({
          json: [
            {
              id: 'unpaired',
              key: 'unpaired',
              name: 'Laptop',
              base_url: 'https://example.org/v1',
              location: { kind: 'machine' },
              state: 'enabled',
              version: 1,
            },
          ],
        })
      )
      await page.goto('/chat/settings/channels/unpaired')
      await expect(
        page.getByText(en ? /Environments → Add Device/ : /「环境」选择「添加设备」/)
      ).toBeVisible()
      await audit(page, lang, 'unpaired computer')
    })
    test('file action menu fits its longest label', async ({ page }) => {
      await page.setViewportSize({ width: 1024, height: 768 })
      await installAgentApi(page)
      const file = {
        id: 'file',
        name: 'report.md',
        path: 'report.md',
        is_dir: false,
        size: 5,
        content_type: 'text/markdown',
        created_at: '2026-08-04T00:00:00Z',
        preview_kind: 'text',
        previewable: true,
      }
      await page.route('**/api/cloud-space/files?*', (route) =>
        route.fulfill({ json: { files: [file], total: 1, limit: 50, offset: 0, current_path: '' } })
      )
      await page.goto('/chat/files')
      const more = page
        .getByRole('button', {
          name: en ? 'More actions for report.md' : '更多操作 report.md',
          exact: true,
        })
        .first()
      await expect(more).toBeVisible()
      await audit(page, lang, 'file list')
      await more.click()
      await expect(
        page.getByRole('menuitem', { name: en ? 'Quote in current chat' : '引用到当前对话' })
      ).toBeVisible()
      await audit(page, lang, 'file menu')
    })
    test('file deliverable and preview', async ({ page }) => {
      const api = await installAgentApi(page)
      api.histories.set('tree-a', [
        nativeUserRow('tree-a', 1, 'Report'),
        nativeAssistantRow('tree-a', 2, '[report.txt](space:/report.txt)', {
          id: 'a1',
          mode: 'agent',
          model: 'model-a',
        }),
      ])
      await page.route('**/api/cloud-space/resolve-paths', (route) =>
        route.fulfill({
          json: {
            files: {
              'report.txt': {
                id: 'preview',
                name: 'report.txt',
                path: 'report.txt',
                size: 6,
                content_type: 'text/plain',
                preview_kind: 'text',
                previewable: true,
                is_dir: false,
              },
            },
          },
        })
      )
      await page.goto('/chat/c/tree-a')
      const preview = page.getByTestId('chat-file-preview')
      await expect(preview).toBeVisible()
      await audit(page, lang, 'deliverable')
      await preview.click()
      await expect(page.getByText('hello', { exact: true })).toBeVisible()
      await audit(page, lang, 'deliverable preview')
    })
    test('mobile file inspector keeps title readable and discard dialog sits above sheet', async ({
      page,
    }) => {
      await page.setViewportSize({ width: 360, height: 800 })
      await installAgentApi(page)
      const file = {
        id: 'preview',
        name: 'quarterly-architecture-review-notes.md',
        path: 'quarterly-architecture-review-notes.md',
        is_dir: false,
        size: 6,
        content_type: 'text/markdown',
        created_at: '2026-08-04T00:00:00Z',
        preview_kind: 'markdown',
        previewable: true,
        entry_token: 'tok-mobile-1',
      }
      await page.route('**/api/cloud-space/files?*', (route) =>
        route.fulfill({ json: { files: [file], total: 1, limit: 50, offset: 0, current_path: '' } })
      )
      await page.route('**/api/cloud-space/files/preview/content*', (route) =>
        route.fulfill({
          status: 206,
          headers: {
            'content-type': 'text/markdown',
            'content-range': 'bytes 0-5/6',
            'x-entry-token': 'tok-mobile-1',
          },
          body: 'hello\n',
        })
      )
      await page.goto('/chat/files')
      await page
        .getByRole('button', { name: /quarterly-architecture-review-notes\.md/ })
        .first()
        .click()
      const sheet = page.getByTestId('file-inspector-sheet')
      await expect(sheet).toBeVisible()
      const titleBox = await sheet.getByRole('heading', { level: 2 }).boundingBox()
      expect(titleBox?.width ?? 0).toBeGreaterThanOrEqual(160)
      await audit(page, lang, 'mobile file inspector')

      await page.getByTestId('inspector-start-edit').click()
      const editor = sheet.getByRole('textbox')
      await expect(editor).toBeVisible()
      await editor.fill('hello updated')
      await sheet
        .getByRole('button', { name: en ? 'Close preview' : '关闭预览', exact: true })
        .click()

      const dialog = page.getByRole('alertdialog')
      await expect(dialog).toBeVisible()
      const confirmBtn = page.getByTestId('preview-discard-confirm')
      await expect
        .poll(async () => {
          const box = await confirmBtn.boundingBox()
          if (!box || box.width <= 0 || box.height <= 0) return false
          const x = box.x + box.width / 2
          const y = box.y + box.height / 2
          if (x < 0 || y < 0 || x > 360 || y > 800) return false
          return await page.evaluate(
            ({ px, py }) =>
              Boolean(document.elementFromPoint(px, py)?.closest('[role="alertdialog"]')),
            { px: x, py: y }
          )
        })
        .toBe(true)
      await audit(page, lang, 'mobile discard dialog')
      await confirmBtn.click()
      await expect(sheet).toBeHidden()
    })
    test('mobile environment previews keep port chip clear of Open button', async ({ page }) => {
      await page.setViewportSize({ width: 360, height: 800 })
      await installAgentApi(page)
      await page.route('**/api/environments/terminal-container/previews*', (route) =>
        route.fulfill({
          json: [
            {
              id: 'pv-mobile-1',
              environment_id: 'terminal-container',
              port: 5173,
              initial_path: '/dashboard/overview/metrics',
              title: 'Frontend Dev Server Preview',
              expires_at: '2099-01-01T00:00:00Z',
              created_at: '2026-08-04T00:00:00Z',
            },
          ],
        })
      )
      await page.goto('/chat/environments')
      await page.getByRole('button', { name: /terminal/ }).click()
      const detail = page.getByTestId('environment-detail-view')
      await detail.getByRole('radio', { name: en ? /^Previews/ : /^预览入口/ }).click()
      const chip = detail.getByText(':5173/dashboard/overview/metrics', { exact: true })
      const openBtn = detail.getByRole('button', {
        name: en
          ? 'Open preview Frontend Dev Server Preview'
          : '打开预览 Frontend Dev Server Preview',
        exact: true,
      })
      await expect(chip).toBeVisible()
      await expect(openBtn).toBeVisible()
      const [chipBox, openBox] = await Promise.all([chip.boundingBox(), openBtn.boundingBox()])
      expect(chipBox && openBox).toBeTruthy()
      if (chipBox && openBox) {
        const overlaps =
          Math.min(chipBox.x + chipBox.width, openBox.x + openBox.width) -
            Math.max(chipBox.x, openBox.x) >
            1 &&
          Math.min(chipBox.y + chipBox.height, openBox.y + openBox.height) -
            Math.max(chipBox.y, openBox.y) >
            1
        expect(overlaps).toBe(false)
        expect(openBox.x + openBox.width).toBeLessThanOrEqual(361)
      }
      await audit(page, lang, 'mobile environment previews')
    })
    test('localized run stops preserve provider details', async ({ page }) => {
      const api = await installAgentApi(page)
      const ts = '2026-09-24T00:00:00Z'
      const cases = [
        ['电脑连接中断', en ? 'Computer connection lost' : '电脑连接中断'],
        ['该渠道余额已用完', en ? 'Channel balance exhausted' : '该渠道余额已用完'],
        ['HTTP 429', 'HTTP 429'],
        ['Tool failed', 'Tool failed'],
        ['Request aborted', 'Request aborted'],
        [
          capacity,
          en
            ? 'Too many sub-agents are running in this conversation. Wait for some to finish and try again.'
            : '当前对话树中运行的子 Agent 过多，请等待部分任务完成或自行处理。',
        ],
      ] as const
      const conversations = cases.map(([error], i) => {
        const id = 'stop-' + i
        api.histories.set(id, [nativeUserRow(id, 1, 'Try')])
        return {
          id,
          title: 'Case ' + i,
          created_at: ts,
          updated_at: ts,
          activity: {
            latest_run: {
              run_id: 'r' + i,
              session_id: id,
              status: 'failed',
              final_message_id: 1,
              stop: {
                kind: error === 'HTTP 429' ? 'channel_failed' : 'all_channels_failed',
                error,
                at: ts,
                channel: error === 'HTTP 429' ? 'A' : '',
                provider_id: '',
              },
            },
          },
        }
      })
      await page.route(/\/api\/activity(\/stream)?(\?|$)/, (route) =>
        route.fulfill({
          contentType: 'text/event-stream',
          body: activityStreamBody(activitySnapshot(...conversations)),
        })
      )
      for (const [i, [raw, translated]] of cases.entries()) {
        await page.goto('/chat/c/stop-' + i)
        await expect(page.getByText(translated, { exact: true }).first()).toBeVisible()
        const summary =
          raw === 'HTTP 429'
            ? en
              ? 'A request failed'
              : 'A 请求失败'
            : en
              ? 'All channels failed for this model; turn stopped'
              : '当前模型所有渠道请求失败，本轮已停止'
        await expect(page.getByText(summary, { exact: true }).first()).toBeVisible()
        await audit(page, lang, raw)
      }
    })
    test('forbidden, not-found, and local account pages localize cleanly', async ({ page }) => {
      await installSettingsApi(page)

      await page.goto('/chat/forbidden')
      await expect(
        page.getByRole('heading', {
          name: en ? 'Administrator access required' : '需要管理员权限',
          exact: true,
        })
      ).toBeVisible()
      await audit(page, lang, 'forbidden admin')

      await page.goto('/chat/forbidden?reason=undetermined')
      await expect(
        page.getByRole('heading', {
          name: en ? 'Unable to verify identity' : '暂时无法确认身份',
          exact: true,
        })
      ).toBeVisible()
      await audit(page, lang, 'forbidden undetermined')

      await page.goto('/nonexistent-route')
      await expect(
        page.getByRole('heading', {
          name: en ? 'Page not found' : '页面不存在',
          exact: true,
        })
      ).toBeVisible()
      await audit(page, lang, 'not found')

      await page.goto('/chat/settings/account')
      await expect(
        page.getByRole('heading', { name: en ? 'Account' : '账户', exact: true })
      ).toBeVisible()
      await expect(
        page
          .getByText(en ? 'Multi-user authentication is disabled' : '多用户认证未启用', {
            exact: true,
          })
          .last()
      ).toBeVisible()
      await audit(page, lang, 'settings account')
    })
  })
}
