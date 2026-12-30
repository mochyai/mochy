import { test, expect } from './fixtures/cdp'
import { audit } from './fixtures/audit'
import { gate, installAgentApi } from './fixtures/agent-api'
import {
  activitySnapshot,
  activityStreamBody,
  isApiRequest,
  nativeAssistantRow,
  nativeToolRow,
  nativeUserRow,
} from './fixtures/entries'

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
    await audit(page, 'en', 'navigation')
    for (const label of ['Chats', 'Files', 'Environments', 'Settings']) {
      const btn = nav.getByRole('button', { name: label })
      await expect(btn).toBeVisible()
      const fits = await btn.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)
      expect(fits, `mobile tab "${label}" overflowed`).toBe(true)
    }

    // Navigate to Settings -> Display on mobile
    await nav.getByRole('button', { name: 'Settings' }).click()
    await audit(page, 'en', 'settings')
    await page.getByRole('button', { name: 'Display' }).click()
    await expect(page.getByRole('heading', { name: 'Display' })).toBeVisible()
    await audit(page, 'en', 'display')

    const langGroup = page.getByRole('radiogroup', { name: 'Language' })
    await expect(langGroup.getByRole('radio', { name: 'System' })).toHaveAttribute(
      'aria-checked',
      'true'
    )

    // Switch manually to 简体中文 -> immediate live reactivity
    await langGroup.getByRole('radio', { name: '简体中文' }).click()
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
    await expect(page.getByRole('heading', { name: '显示' })).toBeVisible()

    await audit(page, 'zh-CN', 'display')
    // Hold module requests until the inline bootstrap has painted without Vue.
    const modules = gate()
    const pattern = /\.(?:js|ts)(?:\?|$)/
    const hold = async (route: import('@playwright/test').Route) => {
      await modules.promise
      await route.continue()
    }
    await page.route(pattern, hold)
    try {
      await page.reload({ waitUntil: 'commit' })
      await page.locator('body').waitFor({ state: 'attached' })
      await page.evaluate(
        () =>
          new Promise<void>((done) =>
            requestAnimationFrame(() => requestAnimationFrame(() => done()))
          )
      )
      await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
      await expect(page).toHaveTitle('Mochy')
    } finally {
      modules.release()
      await page.unroute(pattern, hold)
    }
    await expect(page.getByRole('heading', { name: '显示' })).toBeVisible()
    await audit(page, 'zh-CN', 'display reload')

    // Switch back to 跟随系统 -> returns immediately to English (browser en-US)
    await page
      .getByRole('radiogroup', { name: '语言' })
      .getByRole('radio', { name: '跟随系统' })
      .click()
    await expect(page.locator('html')).toHaveAttribute('lang', 'en')
    await expect(page.getByRole('heading', { name: 'Display' })).toBeVisible()
    await audit(page, 'en', 'display')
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
    await audit(page, 'en', 'login')

    await page.getByPlaceholder('Access password').fill('wrong-pass')
    await page.getByRole('button', { name: 'Sign in' }).click()
    await expect(page.getByRole('alert')).toContainText('Incorrect password. Please try again.')
    await audit(page, 'en', 'wrong password')

    const langSwitch = page.getByTestId('login-language-switch')
    await langSwitch.getByRole('button', { name: '中文' }).click()
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
    await expect(page.getByRole('heading', { name: '登录 Mochy' })).toBeVisible()
    await expect(page.getByRole('alert')).toContainText('密码不正确，请重试')
    await audit(page, 'zh-CN', 'translated error')

    await langSwitch.getByRole('button', { name: 'EN' }).click()
    await expect(page.locator('html')).toHaveAttribute('lang', 'en')
    await expect(page.getByRole('heading', { name: 'Sign in to Mochy' })).toBeVisible()
    await expect(page.getByRole('alert')).toContainText('Incorrect password. Please try again.')
    await audit(page, 'en', 'wrong password')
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
    await audit(page, 'en', 'chat navigation')

    // Toggle to 简体中文 in Settings -> Display and return to Chats
    await page.getByRole('button', { name: 'Settings' }).click()
    await audit(page, 'en', 'settings')
    await page.getByRole('button', { name: 'Display' }).click()
    await expect(page.getByRole('heading', { name: 'Display' })).toBeVisible()
    await audit(page, 'en', 'display')
    await page
      .getByRole('radiogroup', { name: 'Language' })
      .getByRole('radio', { name: '简体中文' })
      .click()
    await audit(page, 'zh-CN', 'display')
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')

    await page
      .getByRole('navigation', { name: '主导航' })
      .getByRole('button', { name: '消息' })
      .click()
    await expect(page.getByPlaceholder('输入消息')).toBeVisible()
    await audit(page, 'zh-CN', 'composer')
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
      nativeUserRow('tree-a', 5, 'Retry without channel', { parentNo: 4, createdAt: ts }),
    ])
    await page.route(isApiRequest, async (route) => {
      const url = new URL(route.request().url())
      if (url.pathname === '/api/activity' || url.pathname === '/api/activity/stream') {
        const snapshot = activitySnapshot(
          {
            id: 'tree-a',
            title: 'Conversation A',
            last_message: 'Retry without channel',
            created_at: ts,
            updated_at: ts,
          },
          {
            id: 'tree-b',
            title: 'Conversation B',
            last_message: 'Answer tree-b',
            created_at: ts,
            updated_at: ts,
          }
        )
        Object.assign(snapshot.trees['tree_tree-a']!.branches[0]!, {
          latest_run: {
            run_id: 'run-fail-1',
            session_id: 'tree-a',
            status: 'failed',
            final_message_id: 5,
            stop: {
              kind: 'all_channels_failed',
              channel: '',
              provider_id: '',
              error: '没有可用的模型渠道，请先在设置中添加',
              at: ts,
            },
          },
        })
        await route.fulfill({
          contentType: 'text/event-stream',
          body: activityStreamBody(snapshot),
        })
        return
      }
      await route.fallback()
    })

    await page.setViewportSize({ width: 1280, height: 800 })
    await page.goto('/chat')
    await page.getByText('Conversation A').click()

    // Tool call card and backend failure banner render in English
    await expect(page.getByText('Read file')).toBeVisible()
    await expect(
      page.getByText('No available channel for this model. Add one in Settings.')
    ).toBeVisible()
    await audit(page, 'en', 'failure')
    await page.getByRole('button', { name: 'Expand tool details' }).click()
    await expect(page.getByText('# Mochy')).toBeVisible()
    await audit(page, 'en', 'tool details')
    await page.getByRole('button', { name: 'Collapse tool details' }).click()

    // Live switch to Chinese updates both tool card and failure banner without reload
    await page
      .getByRole('navigation', { name: 'Primary navigation' })
      .getByRole('button', { name: 'Settings', exact: true })
      .click()
    await audit(page, 'en', 'settings')
    await page.getByRole('button', { name: 'Display' }).click()
    await expect(page.getByRole('heading', { name: 'Display' })).toBeVisible()
    await audit(page, 'en', 'display')
    await page
      .getByRole('radiogroup', { name: 'Language' })
      .getByRole('radio', { name: '简体中文' })
      .click()
    await audit(page, 'zh-CN', 'display')
    await page
      .getByRole('navigation', { name: '主导航' })
      .getByRole('button', { name: '消息' })
      .click()
    await expect(page.getByText('读取文件')).toBeVisible()
    await expect(page.getByText('没有可用的模型渠道，请先在设置中添加')).toBeVisible()
    await audit(page, 'zh-CN', 'failure')
  })

  test('renders English Settings subpages, Environments, and File Space without CJK leakage or mobile overflow', async ({
    page,
  }) => {
    await installAgentApi(page)
    await page.route(isApiRequest, async (route) => {
      const url = new URL(route.request().url())
      if (url.pathname === '/api/channels/presets' || url.pathname === '/api/models/presets') {
        await route.fulfill({ json: [] })
        return
      }
      if (url.pathname === '/api/environments') {
        await route.fulfill({ json: [] })
        return
      }
      if (url.pathname === '/api/cloud-space/files') {
        await route.fulfill({ json: { files: [], total: 0 } })
        return
      }
      await route.fallback()
    })
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/chat')

    const expectNoHorizontalOverflow = async (label: string) => {
      const ok = await page.evaluate(
        () => document.documentElement.scrollWidth <= window.innerWidth + 1
      )
      expect(ok, `horizontal overflow on ${label}`).toBe(true)
      await audit(page, 'en', label)
    }

    const nav = page.getByRole('navigation', { name: 'Primary navigation' })
    await expectNoHorizontalOverflow('Chats mobile')

    // Settings subpages: Channels, Models, Agents, Features
    await nav.getByRole('button', { name: 'Settings' }).click()
    await expect(page.getByRole('heading', { name: 'Settings' })).toBeVisible()
    await expectNoHorizontalOverflow('Settings root mobile')

    for (const section of ['Channels', 'Models', 'Agents', 'Features']) {
      await page.getByRole('button', { name: section, exact: true }).click()
      await expect(page.getByRole('heading', { name: section })).toBeVisible()
      await expectNoHorizontalOverflow(`Settings -> ${section} mobile`)
      await page.getByRole('button', { name: 'Back', exact: true }).click()
    }

    // Environments workspace
    await nav.getByRole('button', { name: 'Environments' }).click()
    await expect(page.getByRole('heading', { name: 'Environments' })).toBeVisible()
    await expectNoHorizontalOverflow('Environments mobile')

    // File Space workspace
    await nav.getByRole('button', { name: 'Files' }).click()
    await expect(page.getByRole('heading', { name: 'File Space' })).toBeVisible()
    await expect(page.getByText('Memories & Skills')).toBeVisible()
    await expect(page.getByText('Show hidden files')).toBeVisible()
    await expectNoHorizontalOverflow('File Space mobile')
  })

  test('fits English labels inside desktop narrow sidebar, PillToggle groups, tool status bar, and mobile top bars without clipping or overflow', async ({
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
    await page.route(isApiRequest, async (route) => {
      const url = new URL(route.request().url())
      if (url.pathname === '/api/environments') {
        await route.fulfill({ json: [] })
        return
      }
      if (url.pathname === '/api/cloud-space/files') {
        await route.fulfill({ json: { files: [], total: 0 } })
        return
      }
      await route.fallback()
    })

    const assertNoElementOverflow = async (
      selector: string,
      contextLabel: string,
      options: { checkScrollWidth?: boolean } = {}
    ) => {
      const checkScroll = options.checkScrollWidth ?? true
      await expect
        .poll(
          async () =>
            page.evaluate(
              ({ sel, checkScrollWidth }) => {
                const vw = window.innerWidth
                const bad: string[] = []
                let matched = 0
                for (const el of document.querySelectorAll<HTMLElement>(sel)) {
                  if (el.closest('[inert], [aria-hidden="true"]')) continue
                  const rect = el.getBoundingClientRect()
                  if (rect.width === 0 || rect.height === 0) continue
                  const style = window.getComputedStyle(el)
                  if (style.visibility === 'hidden' || style.display === 'none') continue
                  matched++
                  if (rect.left < -1 || rect.right > vw + 1) {
                    bad.push(
                      `viewport overflow (${Math.round(rect.left)}..${Math.round(rect.right)} vs ${vw}): ${(el.innerText || el.getAttribute('aria-label') || el.tagName).trim().slice(0, 40)}`
                    )
                  }
                  if (checkScrollWidth && el.scrollWidth > el.clientWidth + 2) {
                    bad.push(
                      `content clipped (${el.scrollWidth} > ${el.clientWidth}): ${(el.innerText || el.getAttribute('aria-label') || el.tagName).trim().slice(0, 40)}`
                    )
                  }
                }
                if (matched === 0) {
                  bad.push(`no visible elements matched selector: ${sel}`)
                }
                return bad
              },
              { sel: selector, checkScrollWidth: checkScroll }
            ),
          { message: `${contextLabel} layout violations`, timeout: 3000 }
        )
        .toEqual([])
    }

    // 1. Desktop narrow viewport (1024x768): sidebar, tool status bar, and Settings -> Display PillToggles
    await page.setViewportSize({ width: 1024, height: 768 })
    await page.goto('/chat')
    await expect(page.locator('html')).toHaveAttribute('lang', 'en')

    // Desktop narrow sidebar buttons
    await assertNoElementOverflow('nav[aria-label="Primary navigation"] button', 'desktop nav rail')
    await audit(page, 'en', 'desktop navigation')
    const newChatBtn = page.getByRole('button', { name: 'New Chat' })
    await expect(newChatBtn).toBeVisible()
    const newChatFits = await newChatBtn.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)
    expect(newChatFits, 'desktop New Chat button clipped').toBe(true)

    // Tool call header / status bar on Conversation A
    await page.getByText('Conversation A').click()
    const toolToggle = page.getByRole('button', { name: 'Expand tool details' })
    await expect(toolToggle).toBeVisible()
    const toolHeaderOk = await toolToggle.evaluate((el) => {
      const rect = el.getBoundingClientRect()
      return (
        rect.left >= 0 &&
        rect.right <= window.innerWidth + 1 &&
        el.scrollWidth <= el.clientWidth + 2
      )
    })
    expect(toolHeaderOk, 'desktop tool call header overflowed').toBe(true)
    await audit(page, 'en', 'desktop tool')

    // Settings -> Display PillToggle groups on desktop
    await page.getByRole('button', { name: 'Settings' }).click()
    await audit(page, 'en', 'settings')
    await page.getByRole('button', { name: 'Display' }).click()
    await expect(page.getByRole('heading', { name: 'Display' })).toBeVisible()
    await audit(page, 'en', 'display')
    await assertNoElementOverflow(
      '.settings-display [role="radiogroup"]',
      'desktop Settings -> Display PillToggle track',
      { checkScrollWidth: false }
    )
    await assertNoElementOverflow(
      '.settings-display [role="radio"]',
      'desktop Settings -> Display PillToggle options'
    )

    // 2. Mobile 390x844: top bars across Chat thread, Chats list, Settings -> Display, Environments, File Space, plus PillToggles & tool status bar
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/chat')
    await expect(page.locator('html')).toHaveAttribute('lang', 'en')

    // Conversation A is already open on mobile; inspect its top bar and tool status bar
    await expect(page.getByRole('button', { name: 'Expand tool details' })).toBeVisible()
    await assertNoElementOverflow(
      'div:has(> button[aria-label="Open conversation list"]), h3',
      'mobile Chat thread top bar'
    )
    const mobileToolOk = await page
      .getByRole('button', { name: 'Expand tool details' })
      .evaluate((el) => {
        const rect = el.getBoundingClientRect()
        return (
          rect.left >= 0 &&
          rect.right <= window.innerWidth + 1 &&
          el.scrollWidth <= el.clientWidth + 2
        )
      })
    expect(mobileToolOk, 'mobile tool call header overflowed').toBe(true)
    await audit(page, 'en', 'mobile tool')

    // Return to mobile Chats list and bottom navigation
    await page.getByRole('button', { name: 'Open conversation list' }).click()
    const nav = page.getByRole('navigation', { name: 'Primary navigation' })
    await expect(nav).toBeVisible()
    await audit(page, 'en', 'navigation')
    await assertNoElementOverflow(
      'div:has(> h2):has(button[aria-label="New Chat"])',
      'mobile Chats list top bar'
    )

    await nav.getByRole('button', { name: 'Settings' }).click()
    await audit(page, 'en', 'settings')
    await page.getByRole('button', { name: 'Display' }).click()
    await expect(page.getByRole('heading', { name: 'Display' })).toBeVisible()
    await audit(page, 'en', 'display')
    await assertNoElementOverflow('div:has(> h2)', 'mobile Settings -> Display top bar')
    await assertNoElementOverflow('h2', 'mobile Settings -> Display heading')
    await assertNoElementOverflow(
      '.settings-display [role="radiogroup"]',
      'mobile Settings -> Display PillToggle track',
      { checkScrollWidth: false }
    )
    await assertNoElementOverflow(
      '.settings-display [role="radio"]',
      'mobile Settings -> Display PillToggle options'
    )

    await page.getByRole('button', { name: 'Back', exact: true }).click()
    await nav.getByRole('button', { name: 'Environments' }).click()
    await expect(page.getByRole('heading', { name: 'Environments' })).toBeVisible()
    await audit(page, 'en', 'environments')
    await assertNoElementOverflow(
      '[data-testid="environments-master-list"] div:has(> h1)',
      'mobile Environments top bar'
    )
    await assertNoElementOverflow(
      '[data-testid="environments-master-list"] h1',
      'mobile Environments heading'
    )

    await nav.getByRole('button', { name: 'Files' }).click()
    await expect(page.getByRole('heading', { name: 'File Space' })).toBeVisible()
    await audit(page, 'en', 'files')
    await assertNoElementOverflow(
      '[data-testid="file-space-master-tree"] div:has(> h1)',
      'mobile File Space top bar'
    )
    await assertNoElementOverflow(
      '[data-testid="file-space-master-tree"] h1',
      'mobile File Space heading'
    )
  })
})
