import { test, expect, type Page } from './fixtures/cdp'
import { installSettingsApi } from './fixtures/agent-api'
import { nativeAssistantRow, nativeUserRow } from './fixtures/entries'
import { audit } from './fixtures/audit'

const sizes = [
  [375, 812],
  [390, 844],
  [768, 1024],
  [1024, 768],
  [1440, 900],
] as const
for (const lang of ['en', 'zh-CN'] as const) {
  const en = lang === 'en'
  for (const theme of ['light', 'dark'] as const)
    for (const [width, height] of sizes) {
      test.describe(`${lang} ${theme} ${width}x${height}`, () => {
        test.use({
          locale: lang,
          colorScheme: theme,
          viewport: { width, height },
          reducedMotion: 'reduce',
        })
        test('workspace, settings and usage', async ({ page }) => {
          test.setTimeout(90000)
          await page.addInitScript(
            (value) => localStorage.setItem('eino_flow_ui:v1:theme', value),
            theme
          )
          await installWorkspace(page)
          const check = (state: string) => audit(page, lang, state)
          const button = (name: string) => page.getByRole('button', { name, exact: true })
          const nav = page.getByRole('navigation', { name: en ? 'Primary navigation' : '主导航' })
          await page.goto('/chat')
          await expect(nav).toBeVisible()
          expect(await page.locator('html').evaluate((el) => el.classList.contains('dark'))).toBe(
            theme === 'dark'
          )
          await check('chats')
          const expand = page.getByRole('separator', { name: en ? 'Expand sidebar' : '展开侧边栏' })
          const openTab = async (name: string, heading: string) => {
            await nav.getByRole('button', { name, exact: true }).click()
            if (await expand.isVisible()) await expand.click()
            await expect(
              page.getByRole('heading', { name: heading, exact: true }).first()
            ).toBeVisible()
            await check(heading)
          }
          await openTab(en ? 'Files' : '文件空间', en ? 'File Space' : '文件空间')
          const environments = en ? 'Environments' : '环境'
          await openTab(environments, environments)
          await page.getByTestId('add-device-bottom-btn').click()
          const modal = page.getByTestId('pair-device-modal')
          await expect(modal.getByPlaceholder('XXXX-XXXX')).toBeVisible()
          await check('pair code')
          await modal.getByPlaceholder('XXXX-XXXX').fill('ABCD-EFGH')
          await button(en ? 'Next' : '下一步').click()
          await expect(modal).toContainText(
            en ? 'Invalid or expired pairing code' : '配对码无效或已过期'
          )
          await check('pair error')
          await modal.getByPlaceholder('XXXX-XXXX').fill('BCDE-FGHJ')
          await button(en ? 'Next' : '下一步').click()
          await expect(modal).toContainText('Laptop')
          await check('pair details')
          await button(en ? 'Confirm & Add' : '确认添加').click()
          await expect(modal).toContainText(en ? 'Type y' : '终端输入 y')
          await check('terminal confirmation')
          await modal
            .getByRole('button', { name: en ? 'Close add device dialog' : '关闭添加设备' })
            .click()
          await expect(modal).toBeHidden()

          await nav.getByRole('button', { name: en ? 'Settings' : '设置', exact: true }).click()
          await expect(button(en ? 'Features' : '功能')).toBeVisible()
          await check('settings')
          for (const section of en
            ? ['Channels', 'Models', 'Agents', 'Web Search', 'Features', 'Display', 'Usage']
            : ['渠道', '模型', 'Agent', '网页搜索', '功能', '显示', '用量统计']) {
            if (await expand.isVisible()) await expand.click()
            await button(section).first().click()
            await expect(
              page.getByRole('heading', { name: section, exact: true }).first()
            ).toBeVisible()
            if (section === 'Usage' || section === '用量统计') {
              await expect(page.getByRole('table')).toContainText('Alice')
              await check('usage by user')
              await page.getByRole('radio', { name: en ? 'Model' : '模型', exact: true }).click()
              await expect(page.getByRole('table')).not.toContainText('Alice')
            }
            await check(section)
            if (section === 'Features' || section === '功能') {
              await page.getByTestId('features-routing-entry').click()
              await expect(page.locator('#routing-policy-heading')).toBeVisible()
              await check('routing')
              await page.goBack()
              await expect(page.getByTestId('features-routing-entry')).toBeVisible()
            }
            if (section === 'Display' || section === '显示') {
              const density = page.getByRole('radiogroup', {
                name: en ? 'Conversation list' : '会话列表',
              })
              await density.getByRole('radio', { name: en ? 'Compact' : '紧凑' }).click()
              await check('compact')
              const group = page.getByRole('radiogroup', {
                name: en ? 'Theme' : '主题',
                exact: true,
              })
              for (const dark of [theme === 'light', theme === 'dark']) {
                await group
                  .getByRole('radio', {
                    name: dark ? (en ? 'Dark' : '深色') : en ? 'Light' : '浅色',
                    exact: true,
                  })
                  .click()
                await expect
                  .poll(() => page.locator('html').evaluate((el) => el.classList.contains('dark')))
                  .toBe(dark)
                await check('theme')
              }
            }
            const back = button(en ? 'Back' : '返回')
            if (width < 768) await back.click()
          }
          await page.goto('/chat/c/tree-a')
          await expect(page.getByTestId('context-footnote')).toHaveAttribute(
            'title',
            en ? /Context 42k.*Cache hit 75%/ : /上下文已用 42k，缓存命中 75%/
          )
          await check('conversation usage')
          for (const menu of ['responder', 'thinking']) {
            const trigger = page.getByTestId(menu)
            await trigger.click()
            await expect(trigger).toHaveAttribute('aria-expanded', 'true')
            await check(menu)
            await trigger.click()
            await expect(trigger).toHaveAttribute('aria-expanded', 'false')
          }
          await button(
            en ? 'Reference File Space or upload files' : '引用文件空间或上传其他文件'
          ).click()
          await expect(page.getByRole('dialog')).toBeVisible()
          await check('space picker')
        })
      })
    }
}

async function installWorkspace(page: Page) {
  const api = await installSettingsApi(page)
  api.histories.set('tree-a', [
    nativeUserRow('tree-a', 1, 'Question'),
    nativeAssistantRow('tree-a', 2, 'Answer', {
      model: 'model-a',
      mode: 'agent',
      usage: {
        input: 40000,
        cache_read: 30000,
        cache_write: 0,
        output: 2000,
        reasoning: 0,
        total: 42000,
      },
    }),
  ])
  await page.route('**/api/capabilities', (route) =>
    route.fulfill({
      json: {
        form: 'single',
        identity: 'local',
        sandboxes: ['docker'],
        cloud_space: true,
        web_search: true,
        machines_enabled: true,
      },
    })
  )
  await page.route('**/api/tools/web-settings', (route) =>
    route.fulfill({
      json: {
        method: 'auto',
        fetch_method: 'auto',
        model: '',
        provider: '',
        fetch_provider: '',
        providers: [],
        fetch_providers: [],
        keys: {},
        deployment: '',
        deployment_fetch: '',
      },
    })
  )
  await page.route('**/api/machines/install', (route) =>
    route.fulfill({ json: { download_url: 'https://example.org/cli' } })
  )
  await page.route('**/api/machines/pair/ABCD-EFGH', (route) =>
    route.fulfill({ status: 404, json: { error: 'not_found' } })
  )
  await page.route('**/api/machines/pair/BCDE-FGHJ', (route) =>
    route.fulfill({
      json: {
        code: 'BCDE-FGHJ',
        hostname: 'Laptop',
        arch: 'arm64',
        os: 'darwin',
        fingerprint: '12:34',
        client_version: '1.0',
      },
    })
  )
  await page.route('**/api/machines/pair/confirm', (route) =>
    route.fulfill({ json: { status: 'confirmed' } })
  )
  const cell = {
    user_id: 'alice',
    user_name: 'Alice',
    model: 'model-a',
    calls: 3,
    prompt_tokens: 1024,
    completion_tokens: 10,
    cached_tokens: 0,
    total_tokens: 1034,
    avg_latency_ms: 300,
    failures: 1,
  }
  await page.route('**/api/admin/usage/summary*', (route) => route.fulfill({ json: [cell] }))
  await page.route('**/api/cloud-space/files?*', (route) =>
    route.fulfill({ json: { files: [], total: 0 } })
  )
}
