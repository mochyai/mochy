import { expect, test, type Page } from './fixtures/cdp'
import {
  activitySnapshot,
  branchMessages,
  installConversationApi,
  nativeAssistantRow,
} from './fixtures/entries'

const installTerminalApiMocks = async (page: Page) => {
  const snapshot = activitySnapshot({
    id: 'e2e-terminal',
    title: 'Terminal conversation',
    last_message: 'Chat remains visible beside terminal',
    created_at: '2026-08-05T00:00:00Z',
    updated_at: '2026-08-05T00:00:00Z',
  })
  await installConversationApi(page, snapshot, async (route, pathname, respond) => {
    if (pathname === '/api/environments') {
      await route.fulfill({
        json: [
          {
            id: 'terminal-container',
            name: 'terminal',
            image: 'sandbox:latest',
            state: 'running',
            status: 'Up',
            created: 1,
            work_dir: '/workspace',
            network_mode: 'none',
          },
          {
            id: 'stopped-container',
            name: 'stopped',
            image: 'sandbox:latest',
            state: 'exited',
            status: 'Exited',
            created: 1,
            work_dir: '/workspace',
            network_mode: 'none',
          },
        ],
      })
      return
    }
    if (pathname === '/api/environments/terminal-container') {
      await route.fulfill({
        json: {
          id: 'terminal-container',
          name: 'terminal',
          image: 'sandbox:latest',
          state: 'running',
          status: 'Up',
          created: 1,
          work_dir: '/workspace',
          network_mode: 'none',
        },
      })
      return
    }
    if (pathname === '/api/environments/terminal-container/previews') {
      await route.fulfill({ json: { previews: [] } })
      return
    }
    if (pathname === '/api/environments/terminal-container/files') {
      await route.fulfill({
        json: {
          current_path: '/',
          parent_path: '/',
          entries: [
            {
              name: 'hello.txt',
              path: '/hello.txt',
              is_dir: false,
              size: 6,
              modified_at: '2026-08-05T00:00:00Z',
              content_type: 'text/plain',
              preview_kind: 'text',
              previewable: true,
            },
          ],
          next_cursor: '',
          truncated: false,
        },
      })
      return
    }
    if (pathname === '/api/environments/terminal-container/files/content') {
      await route.fulfill({
        status: 206,
        headers: {
          'content-type': 'text/plain; charset=utf-8',
          'content-range': 'bytes 0-5/6',
          'content-length': '6',
        },
        body: 'hello\n',
      })
      return
    }
    if (pathname === '/api/branches/e2e-terminal/messages') {
      await route.fulfill({
        json: branchMessages('e2e-terminal', 'tree_e2e-terminal', [
          nativeAssistantRow('e2e-terminal', 1, 'Chat remains visible beside terminal', {
            parentNo: 0,
            model: 'e2e-model',
            createdAt: '2026-08-05T00:00:00Z',
          }),
        ]),
      })
      return
    }
    if (pathname === '/api/branches/e2e-terminal/events') {
      await route.fulfill({ status: 404, json: { error: 'run not found' } })
      return
    }
    return respond()
  })

  await page.routeWebSocket(/\/api\/environments\/terminal-container\/terminal/, (ws) => {
    let inputBuffer = ''
    ws.send(JSON.stringify({ type: 'ready' }))
    ws.send(Buffer.from('\u001b[32mterminal-ready\u001b[0m\r\n$ '))
    ws.onMessage((message) => {
      if (typeof message === 'string') return
      inputBuffer += message.toString('utf8')
      if (inputBuffer.includes('echo terminal-e2e')) {
        ws.send(Buffer.from('echo terminal-e2e\r\nterminal-e2e\r\n$ '))
        inputBuffer = ''
      }
    })
  })
}

test('connects a live terminal and previews files in the desktop environments workspace', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 720 })
  await installTerminalApiMocks(page)
  await page.goto('/chat/c/e2e-terminal')
  await page.getByRole('button', { name: '环境', exact: true }).click()
  await expect(
    page.locator('[data-line]', { hasText: 'Chat remains visible beside terminal' })
  ).toBeVisible()
  await page.getByRole('button', { name: /terminal/ }).click()

  const detail = page.getByTestId('environment-detail-view')
  const terminalRows = page.locator('.xterm-rows')
  await expect(detail).toBeVisible()
  await detail.getByRole('radio', { name: '终端', exact: true }).click()
  await expect(detail.getByText('UTF-8 · connected')).toBeVisible()
  await expect(terminalRows).toContainText('terminal-ready')

  const input = page.locator('.xterm-helper-textarea')
  await input.focus()
  await page.keyboard.type('echo terminal-e2e')
  await page.keyboard.press('Enter')
  await expect(terminalRows).toContainText('terminal-e2e')

  await detail.getByRole('radio', { name: '文件', exact: true }).click()
  await page.getByRole('button', { name: '预览文件 hello.txt', exact: true }).click()
  const filePane = page.getByRole('complementary', { name: '文件预览' })
  await expect(filePane).toBeVisible()
  const paneBox = await filePane.boundingBox()
  expect(paneBox?.width).toBeLessThan(1280)
  await expect(page.getByRole('separator', { name: '调整预览宽度' })).toBeAttached()
  await expect(filePane.getByText('hello', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '关闭预览', exact: true }).click()
  await expect(filePane).toBeHidden()

  await detail.getByRole('radio', { name: '终端', exact: true }).click()
  await expect(detail.getByText('UTF-8 · connected')).toBeVisible()
  await expect(terminalRows).toContainText('terminal-ready')

  await page.getByRole('button', { name: '消息', exact: true }).click()
  await expect(
    page.locator('[data-line]', { hasText: 'Chat remains visible beside terminal' })
  ).toBeVisible()
})

test('uses a full-screen terminal on mobile and restores the environment list after back', async ({
  page,
}) => {
  await page.setViewportSize({ width: 767, height: 720 })
  await installTerminalApiMocks(page)
  await page.goto('/chat')
  await page.getByRole('button', { name: '环境', exact: true }).click()
  await expect(page.getByRole('heading', { name: '环境' })).toBeVisible()
  await page.getByRole('button', { name: /terminal/ }).click()

  const detail = page.getByTestId('environment-detail-view')
  await expect(detail).toBeVisible()
  await detail.getByRole('radio', { name: '终端', exact: true }).click()
  await expect(detail.getByText('UTF-8 · connected')).toBeVisible()
  await expect(page.locator('.xterm-rows')).toContainText('terminal-ready')

  await expect
    .poll(async () => detail.boundingBox())
    .toMatchObject({ x: 0, y: 0, width: 767, height: 720 })
  await expect(page.getByRole('separator', { name: '调整预览宽度' })).toBeHidden()

  await page.getByRole('button', { name: '返回环境列表', exact: true }).click()
  await expect(detail).toBeHidden()
  await expect(page.getByRole('heading', { name: '环境' })).toBeVisible()
})
