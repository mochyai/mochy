import { createHash } from 'node:crypto'
import type { Page } from '@playwright/test'
import { test, expect } from './fixtures/cdp'
import { defaults, gate, installAgentApi } from './fixtures/agent-api'

const sha256 = (value: string) => createHash('sha256').update(value).digest('hex')

const composer = (p: Page) => p.getByRole('textbox', { name: '消息', exact: true })
const sendButton = (p: Page) => p.getByRole('button', { name: '发送消息', exact: true })
const responder = (p: Page) => p.getByTestId('responder')
const switchTo = (p: Page, mode: 'Agent' | 'Chat') =>
  p.getByRole('button', { name: `切换为 ${mode}`, exact: true }).click()
async function expectMode(p: Page, mode: 'Agent' | 'Chat') {
  await expect(responder(p)).toHaveAttribute('aria-label', new RegExp(`^${mode}：`))
}
async function toggleMode(p: Page) {
  const agent = (await responder(p).getAttribute('aria-label'))!.startsWith('Agent')
  await switchTo(p, agent ? 'Chat' : 'Agent')
}
async function ready(p: Page) {
  await expect(responder(p)).toBeEnabled()
}
async function start(p: Page) {
  const api = await installAgentApi(p)
  await p.goto('/chat/c/tree-a')
  await ready(p)
  return api
}
async function choosePreset(p: Page, id: string) {
  await responder(p).click()
  await p.locator(`[data-instance="${id}"]`).click()
}
async function chooseModel(p: Page, id: string) {
  await responder(p).click()
  await expect(p.getByTestId('settings-entry')).toBeVisible()
  const entry = p.getByTestId('agent-model-entry')
  if (await entry.isVisible()) await entry.click()
  await p.locator(`[data-model="${id}"]`).click()
}
// Retry and edit are in a message's menu: a right click on its bubble.
async function fromMessageMenu(p: Page, surface: 'user' | 'assistant', action: '重试' | '编辑') {
  const capsule = p.locator('[data-session-capsule]')
  if ((await capsule.getAttribute('aria-expanded')) === 'true') {
    await capsule.click()
    await expect(panel(p)).toHaveCount(0)
  }
  const bubbles = p.locator(`[data-message-surface="${surface}"]`)
  await (surface === 'user' ? bubbles.first() : bubbles.last()).click({ button: 'right' })
  await p.getByRole('menuitem', { name: action, exact: true }).click()
}
// A press on the level's notch in the thinking slider, which stays open until Escape.
const thinkingButton = (p: Page) => p.getByTestId('thinking')
async function chooseThinking(p: Page, level: string) {
  await thinkingButton(p).click()
  const notch = (await p.locator(`.thinking-notch[data-level="${level}"]`).boundingBox())!
  await p.mouse.click(notch.x + notch.width / 2, notch.y + notch.height / 2)
  await p.keyboard.press('Escape')
}
async function expectThinking(p: Page, label: string) {
  await thinkingButton(p).click()
  await expect(p.getByTestId('thinking-title')).toHaveText(label)
  await p.keyboard.press('Escape')
}
// The session panel holds the tool and Skill switches as a top-right tile popover.
const panel = (p: Page) => p.getByRole('dialog', { name: '会话', exact: true })
const tile = (p: Page, label: '环境' | '能力' | '技能') =>
  panel(p)
    .locator('.session-tile')
    .filter({
      has: p.locator('.tile-label', { hasText: new RegExp(`^${label}$`) }),
    })
async function openPanel(p: Page) {
  const capsule = p.locator('[data-session-capsule]')
  if ((await capsule.getAttribute('aria-expanded')) !== 'true') {
    await expect(panel(p)).toHaveCount(0)
    await capsule.click()
  }
  await expect(capsule).toHaveAttribute('aria-expanded', 'true')
  await expect(panel(p)).toBeVisible()
  const grid = panel(p).getByTestId('session-tile-grid')
  const back = panel(p).getByRole('button', { name: '返回', exact: true })
  if ((await grid.count()) > 0 && (await back.count()) > 0) await expect(back).toHaveCount(0)
  if ((await back.count()) > 0) await back.click()
  await expect(grid).toBeVisible()
  await expect(back).toHaveCount(0)
}
async function unfold(p: Page, label: '能力' | '技能') {
  await openPanel(p)
  await tile(p, label).click()
  await expect(panel(p).getByRole('heading', { name: label, exact: true })).toBeVisible()
  await expect(panel(p).getByTestId('session-tile-grid')).toHaveCount(0)
  return panel(p)
}
async function toggleCap(p: Page, id: string) {
  await (await unfold(p, '能力')).locator(`[data-cap="${id}"]`).click()
}
async function toggleSkill(p: Page, name: string) {
  await (await unfold(p, '技能')).getByRole('switch', { name }).click()
}
async function capsTile(p: Page) {
  await openPanel(p)
  return tile(p, '能力').locator('.tile-value')
}
async function skillsTile(p: Page) {
  await openPanel(p)
  return tile(p, '技能').locator('.tile-value')
}
async function expectQuickIdle(p: Page) {
  await openPanel(p)
  for (const label of ['环境', '能力', '技能'] as const) await expect(tile(p, label)).toBeDisabled()
}
async function send(p: Page, text = 'hello') {
  await composer(p).fill(text)
  await Promise.all([
    p.waitForResponse(
      (r) =>
        r.request().method() === 'POST' &&
        /\/api\/(?:trees|branches\/[^/]+\/messages)$/.test(new URL(r.url()).pathname)
    ),
    sendButton(p).click(),
  ])
  await expect(p.getByRole('button', { name: '停止生成', exact: true })).toBeHidden()
  await expect(composer(p)).toHaveValue('')
}
async function openList(p: Page) {
  const back = p.getByRole('button', { name: '打开对话列表', exact: true })
  if (await back.isVisible()) await back.click()
}
async function selectConversation(p: Page, title: string) {
  await openList(p)
  await p.getByText(title, { exact: true }).first().click()
  await ready(p)
}
async function newConversation(p: Page) {
  await openList(p)
  await p.getByRole('button', { name: '新建对话', exact: true }).click()
  await ready(p)
}
const saveDialog = (p: Page) => p.locator('dialog')
async function openSave(p: Page) {
  await responder(p).click()
  await p.getByTestId('save-agent-menu').click()
  await expect(saveDialog(p)).toBeVisible()
}
async function saveAs(p: Page, name: string) {
  await openSave(p)
  await p.getByLabel('名称', { exact: true }).fill(name)
  await p.getByTestId('confirm-save').click()
  await expect(saveDialog(p)).toBeHidden()
}

for (const dependency of ['agents', 'registry'] as const) {
  test(`slow ${dependency}: input survives Enter, settings stay locked, full defaults arrive`, async ({
    page,
  }) => {
    const api = await installAgentApi(page),
      hold = gate()
    api[dependency === 'agents' ? 'agentsGate' : 'registryGate'] = hold
    await page.goto('/chat/c/tree-a')
    await composer(page).fill('keep this draft')
    await expect(responder(page)).toBeDisabled()
    await expect(thinkingButton(page)).toBeDisabled()
    await expect(page.getByRole('button', { name: '切换为 Chat', exact: true })).toBeDisabled()
    await expect(sendButton(page)).toBeDisabled()
    await composer(page).press('Enter')
    await expect(composer(page)).toHaveValue('keep this draft')
    expect(api.requests).toHaveLength(0)
    // The pill is usable as soon as loading ends, while its veil still fades out over it:
    // a long fade holds that moment open, and a mouse press (no wait for the veil) lands.
    const longFade = await page.addStyleTag({ content: ':root { --motion-fade-duration: 10s }' })
    hold.release()
    await ready(page)
    await expect(page.getByRole('status', { name: '正在加载配置' })).toBeAttached()
    const pill = (await responder(page).boundingBox())!
    await page.mouse.click(pill.x + pill.width / 2, pill.y + pill.height / 2)
    await expect(responder(page)).toHaveAttribute('aria-expanded', 'true')
    await longFade.evaluate((style) => (style as HTMLStyleElement).remove())
    await page.keyboard.press('Escape')
    await expect(await capsTile(page)).toHaveText('2 项已开')
    await sendButton(page).click()
    await expect.poll(() => api.requests.length).toBe(1)
    expect(api.requests[0]!.body.agent).toMatchObject({
      model: 'model-a',
      inline: { tools: defaults.tool_groups, skills: [], instructions: '' },
    })
  })
  test(`failed ${dependency}: retry restores readiness without losing the draft`, async ({
    page,
  }) => {
    const api = await installAgentApi(page)
    api[dependency === 'agents' ? 'agentsFail' : 'registryFail'] = true
    await page.goto('/chat/c/tree-a')
    await composer(page).fill('recover me')
    await expect(page.getByRole('button', { name: '重试加载配置' })).toBeVisible()
    await composer(page).press('Enter')
    await expect(composer(page)).toHaveValue('recover me')
    expect(api.requests).toHaveLength(0)
    // The snapshot stream ends after each response. Hold the next connection so
    // reconnect cannot retry the failed load ahead of the button.
    const reconnect = gate()
    await page.route('**/api/activity/stream', () => reconnect.release())
    await reconnect.promise
    api.agentsFail = false
    api.registryFail = false
    await page.getByRole('button', { name: '重试加载配置' }).click()
    await ready(page)
    await sendButton(page).click()
    await expect.poll(() => api.requests.length).toBe(1)
    expect(api.requests[0]!.body.agent.inline.tools).toEqual(defaults.tool_groups)
  })
}

test('invalid preset model blocks button and Enter, then repairs without losing text', async ({
  page,
}) => {
  const api = await start(page)
  await choosePreset(page, 'preset-invalid')
  await composer(page).fill('important draft')
  await expect(sendButton(page)).toBeDisabled()
  await composer(page).press('Enter')
  await expect(composer(page)).toHaveValue('important draft')
  expect(api.requests).toHaveLength(0)
  await chooseModel(page, 'model-b')
  await sendButton(page).click()
  await expect.poll(() => api.requests.length).toBe(1)
  expect(api.requests[0]!.body.agent).toMatchObject({
    preset_id: 'preset-invalid',
    model: 'model-b',
  })
})

test('temporary runs never save a preset; title remains the conversation title', async ({
  page,
}) => {
  const api = await start(page)
  await expect(page.getByTestId('conversation-title')).toHaveText('Conversation A')
  await send(page)
  await expect.poll(() => api.requests.length).toBe(1)
  expect(api.requests[0]!.body.agent.preset_id).toBeUndefined()
  expect(api.saves).toHaveLength(0)
})

test('A → B → temporary → A restores independent unsaved edits', async ({ page }) => {
  const api = await start(page)
  // A distinct edit per preset: temporary drops web, Writer adds runner, Coder drops runner.
  await toggleCap(page, 'web')
  await choosePreset(page, 'preset-a')
  await toggleCap(page, 'runner')
  await choosePreset(page, 'preset-b')
  await toggleCap(page, 'runner')
  await choosePreset(page, 'temporary')
  await expect(await capsTile(page)).toHaveText('1 项已开')
  await expect(
    (await unfold(page, '能力')).locator('[data-cap="web"]').getByRole('switch')
  ).toHaveAttribute('aria-checked', 'false')
  await choosePreset(page, 'preset-a')
  await expect(await capsTile(page)).toHaveText('2 项已开')
  await send(page)
  expect(api.requests[0]!.body.agent).toEqual({
    preset_id: 'preset-a',
    model: 'model-a',
    thinking: 'off',
    tools: ['web', 'runner'],
  })
  expect(api.saves).toHaveLength(0)
})

for (const scope of ['temporary', 'preset-a']) {
  test(`${scope}: empty tools survive Chat round trip and sending`, async ({ page }) => {
    const api = await start(page)
    if (scope !== 'temporary') await choosePreset(page, scope)
    await toggleCap(page, 'web')
    if (scope === 'temporary') await toggleCap(page, 'runner')
    await switchTo(page, 'Chat')
    await expectQuickIdle(page)
    await expect(panel(page).getByRole('button', { name: '返回', exact: true })).toHaveCount(0)
    await expect(panel(page).getByRole('button', { name: '存为 Agent' })).toHaveCount(0)
    await responder(page).click()
    await expect(page.locator('[data-model="model-a"]')).toBeVisible()
    await expect(page.locator('[data-instance]')).toHaveCount(0)
    await page.keyboard.press('Escape')
    await send(page, 'chat turn')
    expect(api.requests[0]!.body.agent).toEqual({
      preset_id: 'builtin:chat',
      model: 'model-a',
      thinking: scope === 'preset-a' ? 'off' : 'high',
    })
    await switchTo(page, 'Agent')
    await expect(await capsTile(page)).toHaveText('0 项已开')
    await send(page, 'agent turn')
    if (scope === 'temporary') {
      expect(api.requests[1]!.body.agent.inline.tools).toEqual([])
    } else {
      expect(api.requests[1]!.body.agent.inline).toBeUndefined()
      expect(api.requests[1]!.body.agent.tools).toEqual([])
    }
  })
}

// Untouched, the temporary Agent thinks at the default level, high.
for (const thinking of ['high', 'off', 'medium', 'max'] as const) {
  test(`save and reload thinking=${thinking}, tools and Skills`, async ({ page }) => {
    const api = await start(page)
    if (thinking !== 'high') await chooseThinking(page, thinking)
    await toggleCap(page, 'runner')
    await toggleSkill(page, 'writing')
    await saveAs(page, `Saved ${thinking}`)
    expect(api.saves[0].spec).toMatchObject({
      thinking,
      tool_groups: ['web'],
      skills: ['writing'],
      instructions: '',
    })
    const id = api.agents.at(-1)!.id
    await page.reload()
    await ready(page)
    await choosePreset(page, id)
    await send(page)
    expect(api.requests[0]!.body.agent).toEqual({
      preset_id: id,
      model: 'model-a',
      thinking,
    })
  })
}

test('saving after Chat roundtrip persists full Agent capabilities and uses saved ID', async ({
  page,
}) => {
  const api = await start(page)
  await switchTo(page, 'Chat')
  await expectQuickIdle(page)
  await expectMode(page, 'Chat')
  await switchTo(page, 'Agent')
  await saveAs(page, 'Saved after Chat')
  expect(api.saves[0].spec.tool_groups).toEqual(defaults.tool_groups)
  await send(page)
  expect(api.requests[0]!.body.agent.preset_id).toBe(api.agents.at(-1)!.id)
})

test('failed save preserves instance and edits; retry succeeds', async ({ page }) => {
  const api = await start(page)
  api.saveFail = true
  await toggleSkill(page, 'writing')
  await openSave(page)
  await page.getByLabel('名称', { exact: true }).fill('Retry save')
  await page.getByTestId('confirm-save').click()
  await expect(saveDialog(page).getByRole('alert')).toBeVisible()
  await expect(saveDialog(page)).toBeVisible()
  api.saveFail = false
  await page.getByTestId('confirm-save').click()
  await expect(saveDialog(page)).toBeHidden()
  await expect(await skillsTile(page)).toHaveText('1 个已开')
  expect(api.saves).toHaveLength(2)
  expect(api.saves[1].spec.skills).toEqual(['writing'])
})

test('update saved preset includes explicit empty tools and its new thinking level', async ({
  page,
}) => {
  const api = await start(page)
  await choosePreset(page, 'preset-a')
  await chooseThinking(page, 'low') // off → low
  await toggleCap(page, 'web')
  await openSave(page)
  await page.getByTestId('confirm-save').click()
  await expect(saveDialog(page)).toBeHidden()
  expect(api.saves[0]).toEqual({
    version: 1,
    thinking: 'low',
    tools: [],
  })
  expect(api.agents.find((a) => a.id === 'preset-a')?.spec).toMatchObject({
    thinking: 'low',
    tool_groups: [],
    skills: ['writing'],
    instructions: 'write clearly',
  })
})

for (const operation of ['send', 'retry', 'edit'] as const) {
  test(`${operation} serializes current settings, including explicit empty tools`, async ({
    page,
  }) => {
    const api = await start(page)
    await choosePreset(page, 'preset-b')
    await toggleCap(page, 'runner')
    if (operation === 'send') await send(page)
    if (operation === 'retry') await fromMessageMenu(page, 'assistant', '重试')
    if (operation === 'edit') {
      await fromMessageMenu(page, 'user', '编辑')
      await expect(page.getByRole('textbox', { name: '编辑消息内容' })).toBeFocused()
      await page.getByRole('textbox', { name: '编辑消息内容' }).fill('edited question')
      await page.getByRole('button', { name: '确认编辑', exact: true }).click()
    }
    await expect.poll(() => api.requests.length).toBe(1)
    expect(api.requests[0]!.body.agent).toEqual({
      model: 'model-b',
      thinking: 'high',
      preset_id: 'preset-b',
      tools: [],
    })
    if (operation === 'retry') expect(api.requests[0]!.path).toBe('/branches/tree-a/regenerate')
    if (operation === 'edit') {
      expect(api.requests[0]!.path).toBe('/trees/tree_tree-a/fork')
      expect(api.requests[0]!.body.message).toEqual({ content: 'edited question' })
    }
  })
}

test('a draft becomes its conversation at the first send without dropping edits; another conversation continues its last reply', async ({
  page,
}) => {
  const api = await start(page)
  await newConversation(page)
  await choosePreset(page, 'preset-b')
  await toggleSkill(page, 'writing')
  await send(page)
  // The 202 names the branch: the draft's address is replaced by the conversation's.
  await expect(page).toHaveURL(/\/chat\/c\/tree-new-/)
  await expect(await skillsTile(page)).toHaveText('1 个已开')
  await expectThinking(page, 'high')
  await selectConversation(page, 'Conversation B')
  await expect(await skillsTile(page)).toHaveText('未开启')
  await expect(await capsTile(page)).toHaveText('2 项已开')
  expect(api.saves).toHaveLength(0)
})

test('temporary edits stay marked until reset, independently on a branch and in drafts', async ({
  page,
}) => {
  const api = await start(page)
  const dot = page.locator('.modified-dot')
  await newConversation(page)
  await expect(dot).toHaveCount(0)
  await toggleSkill(page, 'writing')
  await expect(dot).toBeVisible()
  await selectConversation(page, 'Conversation B')
  await expect(await skillsTile(page)).toHaveText('1 个已开')
  await expect(dot).toBeVisible()
  await expect(page).toHaveURL(/\/chat\/c\/tree-b$/)
  await page.reload()
  await ready(page)
  await expect(await skillsTile(page)).toHaveText('1 个已开')
  await responder(page).click()
  await page.getByTestId('reset-agent-menu').click()
  await expect(dot).toHaveCount(0)
  await expect(await skillsTile(page)).toHaveText('未开启')
  await newConversation(page)
  await expect(page).toHaveURL(/\/chat\/draft\//)
  await expect(await skillsTile(page)).toHaveText('1 个已开')
  await expect(dot).toBeVisible()
  await responder(page).click()
  await page.getByTestId('reset-agent-menu').click()
  await expect(dot).toHaveCount(0)
  await selectConversation(page, 'Conversation B')
  await expect(await skillsTile(page)).toHaveText('未开启')
  await newConversation(page)
  await expect(page).toHaveURL(/\/chat\/draft\//)
  await expect(await skillsTile(page)).toHaveText('未开启')
  await expect(dot).toHaveCount(0)
  expect(api.saves).toHaveLength(0)
})

test('a new conversation inherits the last draft mode, preset and edits across a branch visit', async ({
  page,
}) => {
  const api = await start(page)
  await newConversation(page)
  await choosePreset(page, 'preset-b')
  await toggleSkill(page, 'writing')
  await switchTo(page, 'Chat')
  await selectConversation(page, 'Conversation A')
  await expectMode(page, 'Agent')
  await expect(page.getByTestId('responder-label')).toHaveText('Model A')
  await newConversation(page)
  await expectMode(page, 'Chat')
  await switchTo(page, 'Agent')
  await expect(page.getByTestId('responder-label')).toHaveText('Coder')
  await expect(page.locator('.modified-dot')).toBeVisible()
  await send(page)
  expect(api.requests[0]!.body.agent).toEqual({
    preset_id: 'preset-b',
    model: 'model-b',
    thinking: 'high',
    skills: ['writing'],
  })
  expect(api.saves).toHaveLength(0)
})

test('list expansion and return preserve settings and Chat mode', async ({ page, isMobile }) => {
  await start(page)
  await choosePreset(page, 'preset-b')
  await toggleSkill(page, 'writing')
  await switchTo(page, 'Chat')
  if (isMobile) await selectConversation(page, 'Conversation A')
  else {
    await page.getByRole('separator', { name: '调整侧边栏宽度' }).click()
    await page.getByRole('separator', { name: '展开侧边栏' }).click()
  }
  await expectMode(page, 'Chat')
  await switchTo(page, 'Agent')
  await expect(page.getByTestId('responder-label')).toHaveText('Coder')
  await expect(await skillsTile(page)).toHaveText('1 个已开')
})

for (const workspace of ['file', 'terminal'] as const) {
  test(`${workspace} open-close preserves preset edits and Chat mode`, async ({
    page,
    isMobile,
  }) => {
    await start(page)
    await choosePreset(page, 'preset-b')
    await toggleSkill(page, 'writing')
    await switchTo(page, 'Chat')
    await openList(page)
    await page
      .getByRole('button', {
        name: workspace === 'file' ? '文件空间' : '环境',
        exact: true,
      })
      .click()
    if (workspace === 'file') {
      await page.getByText('preview.txt', { exact: true }).first().click()
      await expect(page.getByRole('complementary', { name: '文件预览' })).toBeVisible()
      await page.getByRole('button', { name: '关闭预览', exact: true }).click()
    } else {
      if (isMobile) await page.getByText('terminal', { exact: true }).first().click()
      await page.getByText('终端', { exact: true }).first().click()
      await expect(page.getByText('ready')).toBeVisible()
    }
    await page.getByRole('button', { name: '消息', exact: true }).click()
    if (isMobile) {
      await page.getByText('Conversation A', { exact: true }).first().click()
    }
    await expectMode(page, 'Chat')
    await switchTo(page, 'Agent')
    await expect(await skillsTile(page)).toHaveText('1 个已开')
    await expect(await capsTile(page)).toHaveText('1 项已开')
  })
}

test('leaving for settings and returning continues the conversation; preset edits are kept', async ({
  page,
  isMobile,
}) => {
  await start(page)
  await choosePreset(page, 'preset-b')
  await toggleSkill(page, 'writing')
  await openList(page)
  const settings = page.getByRole('button', { name: '设置', exact: true })
  await settings.click()
  await expect(settings).toHaveAttribute('aria-current', 'page')
  await page.getByRole('button', { name: '消息', exact: true }).click()
  if (isMobile) await page.getByText('Conversation A', { exact: true }).first().click()
  await ready(page)
  await expect(page.getByTestId('responder-label')).toHaveText('Coder')
  await expect(await skillsTile(page)).toHaveText('1 个已开')
  await choosePreset(page, 'temporary')
  await expect(await skillsTile(page)).toHaveText('未开启')
  await expect(await capsTile(page)).toHaveText('2 项已开')
  await choosePreset(page, 'preset-b')
  await expect(await skillsTile(page)).toHaveText('1 个已开')
})

test("reload continues in the last reply's mode, keeps remembered edits and mixed-mode badges", async ({
  page,
}) => {
  const api = await start(page)
  await send(page, 'agent turn')
  // Skills switch only in Agent mode, so the remembered edit is made before Chat.
  await toggleSkill(page, 'writing')
  await switchTo(page, 'Chat')
  await send(page, 'chat turn')
  await page.reload()
  await ready(page)
  await expectMode(page, 'Chat')
  await expect(await skillsTile(page)).toHaveText('1 个已开')
  await expect(
    page
      .locator('.chat-share-message-row')
      .filter({ hasText: 'Reply 1' })
      .getByText('Agent', { exact: true })
  ).toBeVisible()
  await expect(
    page
      .locator('.chat-share-message-row')
      .filter({ hasText: 'Reply 2' })
      .getByText('Agent', { exact: true })
  ).toHaveCount(0)
  await expect(page.locator('[data-line]', { hasText: 'Reply 2' })).toBeVisible()
  expect(
    api.requests.map((r) =>
      r.body.agent.inline ||
      (r.body.agent.preset_id && r.body.agent.preset_id !== 'builtin:chat' && !r.body.agent.chat)
        ? 'agent'
        : 'chat'
    )
  ).toEqual(['agent', 'chat'])
  expect(api.requests[1]!.body.agent).toEqual({
    preset_id: 'builtin:chat',
    model: 'model-a',
    thinking: 'high',
  })
  await expectQuickIdle(page)
  await switchTo(page, 'Agent')
  await expect(await skillsTile(page)).toHaveText('1 个已开')
  await send(page, 'agent after reload')
  expect(api.requests[2]!.body.agent.inline.skills).toEqual(['writing'])
})

test('changing selection while a request is pending affects only the next turn', async ({
  page,
}) => {
  const api = await start(page)
  api.runGate = gate()
  await choosePreset(page, 'preset-a')
  await composer(page).fill('in flight')
  await sendButton(page).click()
  await expect.poll(() => api.requests.length).toBe(1)
  await choosePreset(page, 'preset-b')
  expect(api.requests[0]!.body.agent.preset_id).toBe('preset-a')
  api.runGate.release()
  await expect(page.getByRole('button', { name: '停止生成', exact: true })).toBeHidden()
  await send(page, 'next')
  expect(api.requests[1]!.body.agent.preset_id).toBe('preset-b')
})

test('rapid mode toggles finish consistently and retain configuration', async ({ page }) => {
  const api = await start(page)
  await choosePreset(page, 'preset-b')
  for (let i = 0; i < 7; i++) await toggleMode(page)
  await expectMode(page, 'Chat')
  await expectQuickIdle(page)
  await switchTo(page, 'Agent')
  await expect(await capsTile(page)).toHaveText('1 项已开')
  await send(page)
  expect(api.requests[0]!.body.agent).toEqual({
    preset_id: 'preset-b',
    model: 'model-b',
    thinking: 'high',
  })
})

test('a mouse drag that starts on the avatar slides the pill and lands the switch', async ({
  page,
}) => {
  await installAgentApi(page)
  // The fixture's models wear their initials; this one wears its vendor's logo, drawn inline.
  await page.route('**/api/models', (route) =>
    route.fulfill({
      json: ['model-a', 'gpt-logo'].map((id, position) => ({
        id,
        key: id,
        name: id,
        description: '',
        position,
        version: 1,
        priority: { enabled: false },
        thinking_levels: [],
      })),
    })
  )
  await page.goto('/chat/c/tree-a')
  await ready(page)
  await chooseModel(page, 'gpt-logo')
  await expect(responder(page).locator('[data-agent-icon-root] svg').first()).toBeVisible()
  // A native drag would steal the pointer here and leave the pill hanging mid-slide.
  for (const [dx, mode] of [
    [24, 'Chat'],
    [-24, 'Agent'],
  ] as const) {
    const avatar = (await responder(page).locator('[data-agent-icon-root]').first().boundingBox())!
    const x = avatar.x + avatar.width / 2
    const y = avatar.y + avatar.height / 2
    await page.mouse.move(x, y)
    await page.mouse.down()
    for (let i = 1; i <= 8; i++) await page.mouse.move(x + (dx * i) / 8, y)
    await page.mouse.up()
    await expectMode(page, mode)
    await expect(responder(page)).toHaveAttribute('aria-expanded', 'false')
    await expect(page.locator('.responder-track')).not.toHaveClass(/is-dragging/)
  }
})

test('blocked send retains an uploaded attachment and releases it only after successful send', async ({
  page,
}) => {
  const api = await start(page)
  await choosePreset(page, 'preset-invalid')
  const [chooser] = await Promise.all([
    page.waitForEvent('filechooser'),
    page.getByRole('button', { name: /^上传(文件或)?图片$/ }).click(),
  ])
  await chooser.setFiles({
    name: 'pixel.png',
    mimeType: 'image/png',
    buffer: Buffer.from(
      'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+j4uoAAAAASUVORK5CYII=',
      'base64'
    ),
  })
  await expect(page.getByAltText('pixel.png')).toBeVisible()
  await composer(page).fill('image draft')
  await composer(page).press('Enter')
  await expect(page.getByAltText('pixel.png')).toBeVisible()
  await expect(composer(page)).toHaveValue('image draft')
  expect(api.requests).toHaveLength(0)
  await chooseModel(page, 'model-a')
  await sendButton(page).click()
  await expect.poll(() => api.requests.length).toBe(1)
  expect(api.requests[0]!.body.message.parts).toEqual(
    expect.arrayContaining([expect.objectContaining({ t: 'image', key: 'test/image.png' })])
  )
  await expect(page.locator('.chat-input-integrated img[alt="pixel.png"]')).toHaveCount(0)
})

test('slow save prevents double submission and closes once the response arrives', async ({
  page,
}) => {
  const api = await start(page)
  api.saveGate = gate()
  await openSave(page)
  await page.getByLabel('名称', { exact: true }).fill('Slow save')
  await page.getByTestId('confirm-save').click()
  await expect.poll(() => api.saves.length).toBe(1)
  await expect(page.getByTestId('confirm-save')).toBeDisabled()
  await page.getByLabel('名称', { exact: true }).press('Enter')
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog')).toBeVisible()
  expect(api.saves).toHaveLength(1)
  api.saveGate.release()
  await expect(page.getByRole('dialog')).toBeHidden()
})

test('stop remains available when selecting an invalid model during an active run', async ({
  page,
}) => {
  const api = await start(page)
  api.runGate = gate()
  await composer(page).fill('pending')
  await sendButton(page).click()
  await expect.poll(() => api.requests.length).toBe(1)
  await choosePreset(page, 'preset-invalid')
  const stop = page.getByRole('button', { name: '停止生成', exact: true })
  await expect(stop).toBeEnabled()
  await stop.click()
  api.runGate.release()
  await expect(stop).toBeHidden()
  await expect(sendButton(page)).toBeDisabled()
})

test('upstream error followed by retry uses the newly selected configuration', async ({ page }) => {
  const api = await start(page)
  api.chatFail = true
  await send(page, 'error turn')
  await expect(page.getByText(/发送消息时出现错误: upstream failed/).first()).toBeVisible()
  api.chatFail = false
  await choosePreset(page, 'preset-b')
  await fromMessageMenu(page, 'assistant', '重试')
  await expect.poll(() => api.requests.length).toBe(2)
  expect(api.requests[1]!.body.agent).toMatchObject({
    preset_id: 'preset-b',
    model: 'model-b',
    thinking: 'high',
  })
})

test('explicit empty server defaults are not replaced with all registry tools', async ({
  page,
}) => {
  const api = await installAgentApi(page)
  api.defaults.tool_groups = []
  await page.goto('/chat/c/tree-a')
  await ready(page)
  await expect(await capsTile(page)).toHaveText('0 项已开')
  await send(page)
  expect(api.requests[0]!.body.agent.inline.tools).toEqual([])
})

test('Chat changes to model and thinking stay isolated and restore the untouched preset on return to Agent', async ({
  page,
}) => {
  const api = await start(page)
  await choosePreset(page, 'preset-a')
  await switchTo(page, 'Chat')
  await chooseModel(page, 'model-b')
  await chooseThinking(page, 'medium')
  await send(page, 'chat settings')
  expect(api.requests[0]!.body.agent).toEqual({
    preset_id: 'builtin:chat',
    model: 'model-b',
    thinking: 'medium',
  })
  await switchTo(page, 'Agent')
  await expect(page.getByTestId('responder-label')).toHaveText('Writer')
  await send(page, 'agent settings')
  expect(api.requests[1]!.body.agent).toEqual({
    preset_id: 'preset-a',
    model: 'model-a',
    thinking: 'off',
  })
})

for (const [label, defaultPrompt, expectedSent] of [
  ['empty default prompt', '', { preset_id: 'builtin:chat', model: 'model-a', thinking: 'off' }],
  [
    'non-empty default prompt',
    '  always concise  ',
    { system_prompt: 'always concise', model: 'model-a', thinking: 'off' },
  ],
] as const) {
  test(`Chat from saved preset (${label}) omits preset ID and matches cache rebuild hash`, async ({
    page,
  }) => {
    const api = await installAgentApi(page)
    api.defaults.instructions = defaultPrompt
    api.instructionsHashes['tree-a'] = sha256(defaultPrompt.trim())
    await page.goto('/chat/c/tree-a')
    await ready(page)

    await choosePreset(page, 'preset-a')
    const cacheWarning = page.getByRole('status').filter({ hasText: '重建上下文缓存' })
    await expect(cacheWarning).toBeVisible()

    await switchTo(page, 'Chat')
    await expect(cacheWarning).toHaveCount(0)
    await openPanel(page)
    await expect(panel(page).getByRole('button', { name: '存为 Agent' })).toHaveCount(0)

    await send(page, 'decoupled chat turn')
    expect(api.requests[0]!.body.agent).toEqual(expectedSent)
    expect(api.requests[0]!.body.agent.preset_id).not.toBe('preset-a')
    expect(api.requests[0]!.body.agent.image_model).toBeUndefined()
  })
}

test('editing while configuration becomes invalid retains the edit until repaired', async ({
  page,
}) => {
  const api = await start(page)
  await fromMessageMenu(page, 'user', '编辑')
  const editor = page.getByRole('textbox', { name: '编辑消息内容' })
  await expect(editor).toBeFocused()
  await editor.fill('keep edited question')
  await choosePreset(page, 'preset-invalid')
  await editor.press('Control+Enter')
  await expect(editor).toHaveValue('keep edited question')
  await expect(page.getByRole('button', { name: '确认编辑', exact: true })).toBeDisabled()
  expect(api.requests).toHaveLength(0)
  await chooseModel(page, 'model-a')
  await page.getByRole('button', { name: '确认编辑', exact: true }).click()
  await expect.poll(() => api.requests.length).toBe(1)
  expect(api.requests[0]!.body.message).toEqual({ content: 'keep edited question' })
})

test('switching conversations before delayed defaults arrive initializes the new session correctly', async ({
  page,
}) => {
  const api = await installAgentApi(page)
  api.agentsGate = gate()
  await page.goto('/chat/c/tree-a')
  await composer(page).fill('draft in A')
  await openList(page)
  await page.getByText('Conversation B', { exact: true }).first().click()
  await expect(composer(page)).toHaveValue('')
  api.agentsGate.release()
  await ready(page)
  await expect(page.getByTestId('conversation-title')).toHaveText('Conversation B')
  await expect(await capsTile(page)).toHaveText('2 项已开')
  await send(page)
  // The run goes to the entry opened: Conversation B's branch.
  expect(api.requests[0]!.path).toBe('/branches/tree-b/messages')
  expect(api.requests[0]!.body.agent.inline.tools).toEqual(defaults.tool_groups)
})

test('a branch restores its own preset on reload without overwriting the draft preset or temporary model', async ({
  page,
}) => {
  const api = await start(page)
  await newConversation(page)
  await chooseModel(page, 'model-b')
  await choosePreset(page, 'preset-a')
  await selectConversation(page, 'Conversation A')
  // Without a stored selection, reloading still resumes the last reply.
  await expect(page).toHaveURL(/\/chat\/c\/tree-a$/)
  await page.reload()
  await ready(page)
  await expect(page.getByTestId('responder-label')).toHaveText('Model A')
  await choosePreset(page, 'preset-b')
  await page.reload()
  await ready(page)
  await expect(page.getByTestId('responder-label')).toHaveText('Coder')
  await newConversation(page)
  await expectMode(page, 'Agent')
  await expect(page.getByTestId('responder-label')).toHaveText('Writer')
  await choosePreset(page, 'temporary')
  await expect(page.getByTestId('responder-label')).toHaveText('Model B')
  await expect(await capsTile(page)).toHaveText('2 项已开')
  await expectThinking(page, 'high')
  expect(api.saves).toHaveLength(0)
})

test('reopening a conversation continues with the preset and model of its last reply', async ({
  page,
}) => {
  const api = await start(page)
  await choosePreset(page, 'preset-b')
  await chooseModel(page, 'model-a')
  await send(page)
  await selectConversation(page, 'Conversation B')
  await expect(page.getByTestId('responder-label')).toHaveText('Model A')
  await selectConversation(page, 'Conversation A')
  await expect(page.getByTestId('responder-label')).toHaveText('Coder')
  await send(page, 'again')
  expect(api.requests[1]!.body.agent).toEqual({
    preset_id: 'preset-b',
    model: 'model-a',
    thinking: 'high',
  })
})

test('a long model name truncates on narrow screens; the chevron stays inside the pill', async ({
  page,
}) => {
  await installAgentApi(page)
  await page.route('**/api/models', (route) =>
    route.fulfill({
      json: ['a', 'b'].map((s, position) => ({
        id: `model-${s}`,
        key: `model-${s}`,
        name: `DeepSeek V4.1 Flash Thinking ${s.toUpperCase()}`,
        description: '',
        position,
        version: 1,
        priority: { enabled: false },
        thinking_levels:
          s === 'a'
            ? ['off', 'low', 'medium', 'high', 'xhigh', 'max']
            : ['off', 'low', 'medium', 'high'],
      })),
    })
  )
  await page.goto('/chat/c/tree-a')
  await ready(page)
  await expect(page.getByTestId('responder-label')).toContainText('DeepSeek')
  for (const mode of ['Agent', 'Chat'] as const) {
    if (mode === 'Chat') await switchTo(page, 'Chat')
    await expectMode(page, mode)
    for (const width of [320, 360, 390, 430, 768]) {
      await page.setViewportSize({ width, height: 800 })
      // Polls through the slide and width transitions.
      await expect
        .poll(
          () =>
            responder(page).evaluate((thumb) => {
              const pill = thumb.parentElement!.getBoundingClientRect()
              const chevron = thumb.querySelector('.chevron')!.getBoundingClientRect()
              return pill.right - chevron.right
            }),
          { message: `${mode} @ ${width}px` }
        )
        .toBeGreaterThanOrEqual(5.5)
    }
  }
})

test('the thinking slider: drag across notches, sparks, each model its own notches', async ({
  page,
}) => {
  const api = await start(page)
  // The lightbulb reads the level: blue at the default, high.
  await expect(thinkingButton(page)).toHaveAccessibleName('思考强度：high')
  await expect(thinkingButton(page)).not.toHaveClass(/is-top|is-off/)
  await thinkingButton(page).click()
  const slider = page.getByTestId('thinking-slider')
  const title = page.getByTestId('thinking-title')
  // Its own popover: the model list stays shut.
  await expect(page.locator('[data-model="model-a"]')).toHaveCount(0)
  await expect(title).toHaveText('high')
  const notch = async (level: string) => {
    const box = (await page.locator(`.thinking-notch[data-level="${level}"]`).boundingBox())!
    return { x: box.x + box.width / 2, y: box.y + box.height / 2 }
  }
  // A drag from low to max passes every notch; max says what it costs.
  const from = await notch('low')
  const to = await notch('max')
  await page.mouse.move(from.x, from.y)
  await page.mouse.down()
  await expect(title).toHaveText('low')
  const sparkCount = async () =>
    Number(await page.locator('[data-sparks]').getAttribute('data-sparks'))
  const lowSparks = await sparkCount()
  for (let i = 1; i <= 10; i++) await page.mouse.move(from.x + ((to.x - from.x) * i) / 10, from.y)
  await page.mouse.up()
  await expect(title).toHaveText('max')
  await expect(page.getByTestId('thinking-ultra-note')).toHaveText('使用额度消耗更快')
  await expect(slider).toHaveAttribute('aria-valuetext', 'max')
  expect(await sparkCount()).toBeGreaterThan(lowSparks)
  // It stays open through the drag; the lightbulb turns violet; the pill names only the responder.
  await expect(thinkingButton(page)).toHaveAttribute('aria-expanded', 'true')
  await expect(thinkingButton(page)).toHaveClass(/is-top/)
  await expect(page.getByTestId('responder-label')).toHaveText('Model A')
  await expect(responder(page)).not.toContainText('max')

  // Model B stops at high: max reads as high there, and its four notches span the track,
  // high at the right end where max was.
  // The thumb's right edge rests 2px inside the track's at the strongest level, any model.
  const thumbInset = async () => {
    const track = (await slider.boundingBox())!
    const thumb = (await page.locator('.thinking-thumb').boundingBox())!
    return Math.round(track.x + track.width - (thumb.x + thumb.width))
  }
  await expect.poll(thumbInset).toBe(2)
  await page.keyboard.press('Escape')
  await chooseModel(page, 'model-b')
  await thinkingButton(page).click()
  await expect(title).toHaveText('high')
  await expect(page.locator('.thinking-notch')).toHaveCount(4)
  await expect.poll(thumbInset).toBe(2)
  // Its strongest streams as many sparks as max did and reads violet: by place, not by name.
  expect(await sparkCount()).toBe(24)
  await expect(title).toHaveClass(/is-ultra/)
  const track = (await slider.boundingBox())!
  const highNotch = await notch('high')
  expect(highNotch.x).toBeCloseTo(track.x + track.width - 14, 0)
  const medium = await notch('medium')
  await page.mouse.click(medium.x, medium.y)
  await expect(title).toHaveText('medium')
  await page.mouse.click(highNotch.x, highNotch.y)
  await expect(title).toHaveText('high')
  await page.keyboard.press('Escape')
  await send(page)
  // The choice is what is sent; the backend moves it to the level the channel takes.
  expect(api.requests[0]!.body.agent.thinking).toBe('high')
  expect(api.unexpected.filter((r) => r.endsWith('/thinking'))).toEqual([])
})

test('the thinking colour and place settle on one value; a drag out of the card selects nothing', async ({
  page,
}) => {
  await start(page)
  await thinkingButton(page).click()
  const slider = page.getByTestId('thinking-slider')
  const title = page.getByTestId('thinking-title')
  // Blue at every level but the strongest, where the violet is laid the track's width.
  const paint = () =>
    page.evaluate(() => {
      const track = document.querySelector<HTMLElement>('[data-testid=thinking-slider]')!
      const fill = track.querySelector('.thinking-fill')!
      const violet = getComputedStyle(fill, '::before')
      return {
        fill: getComputedStyle(fill).backgroundColor,
        violet: Number(violet.opacity),
        violetWidth: violet.width,
        track: `${track.getBoundingClientRect().width}px`,
        at: getComputedStyle(track).getPropertyValue('--thinking-at').trim(),
      }
    })
  const seen: Record<string, Awaited<ReturnType<typeof paint>>> = {}
  for (const key of ['ArrowLeft', 'ArrowLeft', 'End', 'ArrowLeft', 'ArrowLeft', 'Home']) {
    await slider.press(key)
    await page.waitForTimeout(700)
    const a = await paint()
    await page.waitForTimeout(300)
    // At rest it holds still.
    expect(await paint()).toEqual(a)
    seen[(await title.textContent())!] = a
  }
  const all = Object.values(seen)
  for (const [label, p] of Object.entries(seen)) {
    expect(p.fill).toBe(all[0]!.fill)
    expect(p.violet).toBe(label === 'max' ? 1 : 0)
    expect(p.violetWidth).toBe(p.track)
  }
  expect(Object.keys(seen)).toEqual(
    expect.arrayContaining(['medium', 'high', 'xhigh', 'max', 'off'])
  )
  expect(Number(seen['max']!.at)).toBe(1)
  expect(Number(seen['off']!.at)).toBe(0)

  // A press shows no focus ring; the keyboard does.
  const ring = () => slider.evaluate((el) => getComputedStyle(el).outlineStyle)
  const mid = (await page.locator('.thinking-notch[data-level="medium"]').boundingBox())!
  await page.mouse.click(mid.x + 2, mid.y + 2)
  await expect(slider).toBeFocused()
  expect(await ring()).toBe('none')
  await slider.press('ArrowRight')
  expect(await ring()).not.toBe('none')

  // A drag that runs past the card, up and out, and is released there.
  const low = (await page.locator('.thinking-notch[data-level="low"]').boundingBox())!
  await page.mouse.move(low.x + 2, low.y + 2)
  await page.mouse.down()
  await page.mouse.move(low.x + 300, low.y - 260, { steps: 12 })
  await page.mouse.move(low.x + 600, low.y - 400, { steps: 6 })
  await page.mouse.up()
  expect(await page.evaluate(() => getSelection()?.toString() ?? '')).toBe('')
  expect(await ring()).toBe('none')
  await expect(thinkingButton(page)).toHaveAttribute('aria-expanded', 'true')
  await expect(title).toHaveText('max')
  // The next click outside still closes it.
  await page.mouse.click(5, 5)
  await expect(thinkingButton(page)).toHaveAttribute('aria-expanded', 'false')
})

// The abilities left the composer for the session panel; the slider is its one popover.
test('the lightbulb opens its slider in both modes', async ({ page }) => {
  await start(page)
  await thinkingButton(page).click()
  await expect(page.getByTestId('thinking-slider')).toBeVisible()
  await page.keyboard.press('Escape')
  // Chat has no abilities but still thinks.
  await switchTo(page, 'Chat')
  await expect(thinkingButton(page)).toBeVisible()
  await chooseThinking(page, 'off')
  await expect(thinkingButton(page)).toHaveAccessibleName('思考强度：off')
  await expect(thinkingButton(page)).toHaveClass(/is-off/)
  await send(page, 'chat off')
  // No model list was opened along the way.
  await expect(page.locator('[data-model]')).toHaveCount(0)
})

test('the thinking card stands centred over its button, unless the screen edge is in the way', async ({
  page,
}) => {
  await start(page)
  for (const width of [1280, 768, 390, 320]) {
    await page.setViewportSize({ width, height: 800 })
    // The responder releases its inline width once the toolbar spring settles.
    await expect.poll(() => responder(page).evaluate((el) => el.style.width)).toBe('')
    // Wait for sidebar auto-collapse transitions at 768px to finish moving the toolbar.
    await expect
      .poll(async () => {
        const x1 = (await thinkingButton(page).boundingBox())?.x ?? 0
        await page.waitForTimeout(60)
        const x2 = (await thinkingButton(page).boundingBox())?.x ?? 0
        return Math.abs(x2 - x1)
      })
      .toBeLessThan(0.5)
    await thinkingButton(page).click()
    const card = page.getByTestId('thinking-section')
    await expect(card).toBeVisible()
    const b = (await thinkingButton(page).boundingBox())!
    const c = (await card.boundingBox())!
    const centred = b.x + b.width / 2 - c.width / 2
    const fits = centred >= 14 && centred + c.width <= width - 14
    if (fits) expect(Math.abs(c.x - centred), `${width}px centred`).toBeLessThan(1)
    else {
      // Pushed in only as far as the edge needs: one side sits on the gutter.
      expect(c.x, `${width}px left`).toBeGreaterThanOrEqual(14 - 0.5)
      expect(c.x + c.width, `${width}px right`).toBeLessThanOrEqual(width - 14 + 0.5)
      expect(Math.min(Math.abs(c.x - 14), Math.abs(width - 14 - (c.x + c.width)))).toBeLessThan(1)
    }
    // Above the button, clear of it.
    expect(c.y + c.height).toBeLessThanOrEqual(b.y)
    await page.keyboard.press('Escape')
  }
})

test('a drag on a model whose thinking cannot be adjusted selects nothing either', async ({
  page,
}) => {
  const api = await installAgentApi(page)
  api.thinkingLevels['model-b'] = []
  await page.goto('/chat/c/tree-a')
  await ready(page)
  await chooseModel(page, 'model-b')
  await thinkingButton(page).click()
  const slider = page.getByTestId('thinking-slider')
  await expect(slider).toHaveAttribute('aria-disabled', 'true')
  const box = (await slider.boundingBox())!
  await page.mouse.move(box.x + 20, box.y + 14)
  await page.mouse.down()
  await page.mouse.move(box.x + 300, box.y - 300, { steps: 12 })
  await page.mouse.move(box.x - 200, box.y - 500, { steps: 8 })
  await page.mouse.up()
  expect(await page.evaluate(() => getSelection()?.toString() ?? '')).toBe('')
  await expect(page.getByTestId('thinking-title')).toHaveClass(/is-off/)
})
