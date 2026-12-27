import { test, expect } from './fixtures/cdp'
import { installAgentApi } from './fixtures/agent-api'
import { isApiRequest } from './fixtures/entries'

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
})
