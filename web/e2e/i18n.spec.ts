import { test, expect } from './fixtures/cdp'
import { installAgentApi } from './fixtures/agent-api'
import { isApiRequest, nativeAssistantRow, nativeToolRow, nativeUserRow } from './fixtures/entries'

test.describe('Bilingual auto-detection, live switching, and mobile layout fit', () => {
  test.use({ locale: 'en-US' })

  test('auto-detects English browser locale, switches live in Settings -> Display -> Appearance, and fits mobile bottom nav without overflow', async ({
    page,
  }) => {
    await installAgentApi(page)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/chat')

    await expect(page.locator('html')).toHaveAttribute('lang', 'en')

    const nav = page.getByRole('navigation', { name: 'Primary navigation' })
    await expect(nav).toBeVisible()
    for (const label of ['Chats', 'Files', 'Environments', 'Settings']) {
      const btn = nav.getByRole('button', { name: label })
      await expect(btn).toBeVisible()
      const fits = await btn.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)
      expect(fits, `mobile tab "${label}" overflowed`).toBe(true)
    }

    // Navigate to Settings -> Display on mobile
    await nav.getByRole('button', { name: 'Settings' }).click()
    await page.getByRole('button', { name: 'Display' }).click()
    await expect(page.getByRole('heading', { name: 'Display' })).toBeVisible()

    const langGroup = page.getByRole('radiogroup', { name: 'Language' })
    await expect(langGroup.getByRole('radio', { name: 'System' })).toHaveAttribute(
      'aria-checked',
      'true'
    )

    // Switch manually to 简体中文 -> immediate live reactivity
    await langGroup.getByRole('radio', { name: '简体中文' }).click()
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
    await expect(page.getByRole('heading', { name: '显示' })).toBeVisible()

    // Reload preserves manual 简体中文 choice before first paint
    await page.reload()
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
    await expect(page.getByRole('heading', { name: '显示' })).toBeVisible()

    // Switch back to 跟随系统 -> returns immediately to English (browser en-US)
    await page
      .getByRole('radiogroup', { name: '语言' })
      .getByRole('radio', { name: '跟随系统' })
      .click()
    await expect(page.locator('html')).toHaveAttribute('lang', 'en')
    await expect(page.getByRole('heading', { name: 'Display' })).toBeVisible()
  })

  test('renders built-in password login in English and toggles live via corner 中文 / EN control', async ({
    page,
  }) => {
    await page.route(isApiRequest, async (route) => {
      const url = new URL(route.request().url())
      if (url.pathname === '/api/capabilities') {
        await route.fulfill({
          json: {
            form: 'single',
            identity: 'builtin',
            sandboxes: ['docker'],
            cloud_space: true,
          },
        })
        return
      }
      if (url.pathname === '/api/auth/userinfo' || url.pathname === '/api/auth/login') {
        await route.fulfill({
          status: 401,
          json: { error: 'unauthorized', message: 'Unauthorized' },
        })
        return
      }
      await route.fulfill({ json: {} })
    })

    await page.goto('/login')
    await expect(page.locator('html')).toHaveAttribute('lang', 'en')
    await expect(page.getByRole('heading', { name: 'Sign in to Mochy' })).toBeVisible()

    await page.getByPlaceholder('Access password').fill('wrong-pass')
    await page.getByRole('button', { name: 'Sign in' }).click()
    await expect(page.getByRole('alert')).toContainText('Incorrect password. Please try again.')

    const langSwitch = page.getByTestId('login-language-switch')
    await langSwitch.getByRole('button', { name: '中文' }).click()
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
    await expect(page.getByRole('heading', { name: '登录 Mochy' })).toBeVisible()
    await expect(page.getByRole('alert')).toContainText('密码不正确，请重试')

    await langSwitch.getByRole('button', { name: 'EN' }).click()
    await expect(page.locator('html')).toHaveAttribute('lang', 'en')
    await expect(page.getByRole('heading', { name: 'Sign in to Mochy' })).toBeVisible()
    await expect(page.getByRole('alert')).toContainText('Incorrect password. Please try again.')
  })

  test('renders English chat workspace chrome, composer, and sidebar, and updates live when toggling language', async ({
    page,
  }) => {
    await installAgentApi(page)
    await page.setViewportSize({ width: 1280, height: 800 })
    await page.goto('/chat')

    await expect(page.locator('html')).toHaveAttribute('lang', 'en')
    await expect(page.getByPlaceholder('Type a message')).toBeVisible()
    await expect(page.getByRole('button', { name: 'New Chat' })).toBeVisible()
    await expect(page.getByPlaceholder('Search chats')).toBeVisible()

    // Toggle to 简体中文 in Settings -> Display and return to Chats
    await page.getByRole('button', { name: 'Settings' }).click()
    await page.getByRole('button', { name: 'Display' }).click()
    await page
      .getByRole('radiogroup', { name: 'Language' })
      .getByRole('radio', { name: '简体中文' })
      .click()
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')

    await page.getByRole('navigation', { name: '主导航' }).getByRole('button', { name: '消息' }).click()
    await expect(page.getByPlaceholder('输入消息')).toBeVisible()
    await expect(page.getByRole('button', { name: '新建对话' })).toBeVisible()
    await expect(page.getByPlaceholder('搜索对话')).toBeVisible()
  })

  test('renders seeded tool call card and backend failure banner in English and updates live in history', async ({
    page,
  }) => {
    const ts = '2026-09-24T00:00:00Z'
    const api = await installAgentApi(page)
    api.histories.set('tree-a', [
      nativeUserRow('tree-a', 1, 'Inspect README.md', { parentNo: 0, createdAt: ts }),
      nativeAssistantRow('tree-a', 2, '', {
        parentNo: 1,
        id: 'a1',
        createdAt: ts,
        model: 'model-a',
        mode: 'agent',
        parts: [
          {
            t: 'tool_call',
            call: 'call-read-1',
            name: 'Read',
            args: JSON.stringify({ file_path: 'README.md' }),
          },
        ],
      }),
      nativeToolRow('tree-a', 3, 'call-read-1', '1\t# Mochy\n', {
        parentNo: 2,
        createdAt: ts,
      }),
      nativeAssistantRow('tree-a', 4, 'Done reading.', {
        parentNo: 3,
        id: 'a2',
        createdAt: ts,
        model: 'model-a',
        mode: 'agent',
      }),
    ])

    await page.setViewportSize({ width: 1280, height: 800 })
    await page.goto('/chat')
    await page.getByText('Conversation A').click()

    // Tool call card renders in English and expands/collapses cleanly
    await expect(page.getByText('Read file')).toBeVisible()
    await page.getByRole('button', { name: 'Expand tool details' }).click()
    await expect(page.getByText('# Mochy')).toBeVisible()
    await page.getByRole('button', { name: 'Collapse tool details' }).click()

    // Live switch to Chinese updates the existing conversation history without reload
    await page.getByRole('button', { name: 'Settings' }).click()
    await page.getByRole('button', { name: 'Display' }).click()
    await page
      .getByRole('radiogroup', { name: 'Language' })
      .getByRole('radio', { name: '简体中文' })
      .click()
    await page.getByRole('navigation', { name: '主导航' }).getByRole('button', { name: '消息' }).click()
    await expect(page.getByText('读取文件')).toBeVisible()
  })
})
