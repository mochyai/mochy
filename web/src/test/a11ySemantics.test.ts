import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import MessageReasoningSection from '@/components/chat/messageBubble/MessageReasoningSection.vue'
import MessageHiddenContext from '@/components/chat/messageBubble/MessageHiddenContext.vue'
import StoreSyncOverlay from '@/components/chat/StoreSyncOverlay.vue'
import FileSpaceEntryRow from '@/components/cloud-space/FileSpaceEntryRow.vue'
import WorkspaceHeaderBar from '@/components/environments/WorkspaceHeaderBar.vue'
import ComputerDetailSection from '@/components/environments/ComputerDetailSection.vue'
import SaveAgentDialog from '@/components/chat/agent/SaveAgentDialog.vue'
import DesktopWorkspaceHost from '@/layout/DesktopWorkspaceHost.vue'
import { useModelCatalogStore } from '@/features/provider'
import type { SaveTargetSnapshot } from '@/features/agent/sessionTypes'
import type { CloudFile } from '@/features/cloud-space'
import type { UserMachine } from '@/features/machines/types'

vi.mock('@/components/file-preview/FilePreviewPane.vue', () => ({
  default: { name: 'FilePreviewPane', template: '<div />' },
}))
vi.mock('@/components/tool-source/ToolSourcePane.vue', () => ({
  default: { name: 'ToolSourcePane', template: '<div />' },
}))
vi.mock('@/components/container-terminal/ContainerTerminalPane.vue', () => ({
  default: { name: 'ContainerTerminalPane', template: '<div />' },
}))

const mdPreviewStub = {
  props: ['modelValue'],
  template:
    '<div data-testid="md-preview"><a href="https://example.com">{{ modelValue }}</a></div>',
}

afterEach(() => {
  document.body.innerHTML = ''
})

describe('accessibility semantics sweep', () => {
  it('renders MessageReasoningSection fold toggles as native buttons and recovers focus cleanly in compact mode', async () => {
    const baseProps = {
      visible: true,
      previewId: 'r-1',
      displayReasoning: 'Checking plan.',
      sanitize: (h: string) => h,
      markdownTheme: 'light' as const,
      isThinking: false,
      reasoningTitle: '思考 3 秒',
      showHeader: true,
      collapsed: true,
      cursorVisible: false,
      cursorTyping: false,
      cursorStalled: false,
      cursorExiting: false,
      cursorExitStyle: {},
      caretHanded: false,
      onBeforeEnter: () => {},
      onEnter: (_el: Element, done: () => void) => done(),
      onEnterCancelled: () => {},
    }
    const wrapper = mount(MessageReasoningSection, {
      attachTo: document.body,
      props: baseProps,
      global: { stubs: { MdPreview: mdPreviewStub } },
    })

    const headerButton = wrapper.get('button[aria-expanded]')
    expect(headerButton.attributes('type')).toBe('button')
    expect(headerButton.attributes('aria-expanded')).toBe('false')
    const controlsId = headerButton.attributes('aria-controls')
    expect(controlsId).toBeTruthy()
    const body = wrapper.get(`#${controlsId}`)
    expect(body.attributes('inert')).toBeDefined()

    // Compact mode: expanding from compact header transfers focus out of the inert header.
    await wrapper.setProps({ showHeader: false, collapsed: true })
    const compactBtn = wrapper.get('button[aria-expanded]')
    ;(compactBtn.element as HTMLElement).focus()
    expect(document.activeElement).toBe(compactBtn.element)

    await wrapper.setProps({ collapsed: false })
    await nextTick()
    const collapseBtn = wrapper.get('button[aria-label="收起思考过程"]')
    expect(document.activeElement).toBe(collapseBtn.element)

    // Collapsing from inside the body returns focus to the compact header toggle.
    await collapseBtn.trigger('click')
    expect(wrapper.emitted('update:collapsed')).toEqual([[true]])
    await wrapper.setProps({ collapsed: true })
    await nextTick()
    expect(document.activeElement).toBe(compactBtn.element)

    // Parent-driven auto-collapse while focused on collapseBtn also restores focus cleanly.
    await wrapper.setProps({ collapsed: false })
    await nextTick()
    const collapseBtnAgain = wrapper.get('button[aria-label="收起思考过程"]')
    ;(collapseBtnAgain.element as HTMLElement).focus()
    expect(document.activeElement).toBe(collapseBtnAgain.element)
    await wrapper.setProps({ collapsed: true })
    await nextTick()
    expect(document.activeElement).toBe(compactBtn.element)
    wrapper.unmount()
  })

  it('keeps a single persistent toggle button in MessageHiddenContext, ignores link clicks, and recovers focus on collapse', async () => {
    setActivePinia(createPinia())
    const wrapper = mount(MessageHiddenContext, {
      attachTo: document.body,
      props: {
        editorId: 'h-1',
        content: 'Injected text',
        markdownTheme: 'light',
        autoCollapse: true,
      },
      global: { stubs: { MdPreview: mdPreviewStub } },
    })

    const button = wrapper.get('button[aria-expanded]')
    const buttonEl = button.element
    expect(button.attributes('aria-expanded')).toBe('false')
    const controlsId = button.attributes('aria-controls')
    expect(wrapper.get(`#${controlsId}`).attributes('inert')).toBeDefined()

    await button.trigger('click')
    expect(wrapper.get('button[aria-expanded]').element).toBe(buttonEl)
    expect(button.attributes('aria-expanded')).toBe('true')
    expect(wrapper.get(`#${controlsId}`).attributes('inert')).toBeUndefined()

    // Clicking an interactive link inside the expanded preview must not collapse the section.
    const link = wrapper.get('a')
    ;(link.element as HTMLElement).focus()
    expect(document.activeElement).toBe(link.element)
    await link.trigger('click')
    expect(button.attributes('aria-expanded')).toBe('true')

    // Collapsing while focus is inside the preview moves focus back to the toggle button before inert applies.
    wrapper.vm.setCollapsed(true)
    await nextTick()
    expect(button.attributes('aria-expanded')).toBe('false')
    expect(wrapper.get(`#${controlsId}`).attributes('inert')).toBeDefined()
    expect(document.activeElement).toBe(buttonEl)
    wrapper.unmount()
  })

  it('exposes keyboard-accessible file open button and ARIA menu controls in FileSpaceEntryRow', async () => {
    setActivePinia(createPinia())
    const entry: CloudFile = {
      id: 'f-1',
      name: 'notes.md',
      path: 'notes.md',
      is_dir: false,
      size: 128,
      content_type: 'text/markdown',
      created_at: '',
    }
    const wrapper = mount(FileSpaceEntryRow, {
      attachTo: document.body,
      props: { entry, selected: false, menuOpen: false },
    })

    const openBtn = wrapper.get('button[aria-label="预览文件 notes.md"]')
    await openBtn.trigger('click')
    expect(wrapper.emitted('open')).toEqual([[entry]])

    const trigger = wrapper.get('button[aria-haspopup="menu"]')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    await wrapper.setProps({ menuOpen: true })
    await nextTick()

    const menu = wrapper.get('[role="menu"]')
    expect(menu.attributes('aria-labelledby')).toBe(trigger.attributes('id'))
    expect(document.activeElement?.getAttribute('role')).toBe('menuitem')

    await menu.trigger('keydown', { key: 'Escape' })
    expect(wrapper.emitted('closeMenu')).toHaveLength(1)
    expect(document.activeElement).toBe(trigger.element)
    wrapper.unmount()
  })

  it('supports Escape close and focus restoration on WorkspaceHeaderBar and ComputerDetailSection overflow menus', async () => {
    const ws = mount(WorkspaceHeaderBar, {
      attachTo: document.body,
      props: {
        name: 'Dev Box',
        isEphemeral: false,
        isRunning: true,
        showDefaultChip: false,
        showSpecItem: true,
        lampClass: 'ms-lamp-ok',
        statusText: '运行中',
        specs: '2c / 4g',
        sourceBranchId: '',
        busy: false,
      },
    })
    const wsTrigger = ws.get('[data-testid="workspace-overflow-menu-btn"]')
    expect(wsTrigger.attributes('aria-haspopup')).toBe('menu')
    await wsTrigger.trigger('click')
    await nextTick()
    const wsMenu = ws.get('[role="menu"]')
    expect(wsMenu.attributes('aria-labelledby')).toBe(wsTrigger.attributes('id'))
    await wsMenu.trigger('keydown', { key: 'Escape' })
    expect(ws.find('[role="menu"]').exists()).toBe(false)
    expect(document.activeElement).toBe(wsTrigger.element)
    ws.unmount()

    const machine: UserMachine = {
      id: 'm-1',
      name: 'MacBook',
      hostname: 'mbp',
      os: 'darwin',
      arch: 'arm64',
      online: true,
      last_seen_at: '',
      fingerprint: 'fp-1',
      client_version: '0.7.0',
      created_at: '',
    }
    const comp = mount(ComputerDetailSection, {
      attachTo: document.body,
      props: { machine, online: true, isHost: false, isDefault: false },
    })
    const compTrigger = comp.get('button[aria-haspopup="menu"]')
    await compTrigger.trigger('click')
    await nextTick()
    const compMenu = comp.get('[role="menu"]')
    await compMenu.trigger('keydown', { key: 'Escape' })
    expect(comp.find('[role="menu"]').exists()).toBe(false)
    expect(document.activeElement).toBe(compTrigger.element)
    comp.unmount()
  })

  it('renders StoreSyncOverlay as a polite status region with sr-only label', () => {
    setActivePinia(createPinia())
    const catalog = useModelCatalogStore()
    catalog.syncing = true
    const wrapper = mount(StoreSyncOverlay, { props: { top: '52px' } })
    const overlay = wrapper.get('[data-testid="store-sync-overlay"]')
    expect(overlay.attributes('role')).toBe('status')
    expect(overlay.text()).toContain('正在同步配置')
    wrapper.unmount()
  })

  it('wires SaveAgentDialog open(), aria-labelledby, unique radio group name, and saving disabled states', async () => {
    const origShowModal = Object.getOwnPropertyDescriptor(HTMLDialogElement.prototype, 'showModal')
    const origClose = Object.getOwnPropertyDescriptor(HTMLDialogElement.prototype, 'close')
    const showModal = vi.fn()
    HTMLDialogElement.prototype.showModal = showModal
    HTMLDialogElement.prototype.close = vi.fn()

    try {
      const snapshot: SaveTargetSnapshot = {
        targetId: 'preset-1',
        baseVersion: 1,
        initialAction: 'update',
        initialName: 'Writer',
        overrideSnapshot: { thinking: 'low' },
        draftSnapshot: {
          model: 'm1',
          thinking: 'low',
          tools: [],
          skills: [],
          imageModel: '',
        },
        instructionPreview: '',
      }

      const wrapper = mount(SaveAgentDialog, {
        props: {
          models: [{ id: 'm1', name: 'Model 1' }],
          tools: [],
          saving: true,
          error: '',
        },
        global: { stubs: { ModelAvatar: true } },
      })

      await wrapper.vm.open(snapshot)
      expect(showModal).toHaveBeenCalledTimes(1)

      const dialog = wrapper.get('dialog')
      const labelledby = dialog.attributes('aria-labelledby')
      expect(labelledby).toBeTruthy()
      expect(wrapper.get(`#${labelledby}`).element.tagName).toBe('H2')
      expect(wrapper.get(`#${labelledby}`).text()).toBe('保存 Agent')

      const radios = wrapper.findAll('input[type="radio"]')
      expect(radios).toHaveLength(2)
      const radioName = radios[0]?.attributes('name')
      expect(radioName).toBeTruthy()
      expect(radios[1]?.attributes('name')).toBe(radioName)

      expect(wrapper.get('button[aria-label="关闭保存"]').attributes('disabled')).toBeDefined()
      const cancelBtn = wrapper.findAll('button[type="button"]').find((b) => b.text() === '取消')
      expect(cancelBtn?.attributes('disabled')).toBeDefined()
      wrapper.unmount()
    } finally {
      if (origShowModal) {
        Object.defineProperty(HTMLDialogElement.prototype, 'showModal', origShowModal)
      } else {
        delete (HTMLDialogElement.prototype as Partial<HTMLDialogElement>).showModal
      }
      if (origClose) {
        Object.defineProperty(HTMLDialogElement.prototype, 'close', origClose)
      } else {
        delete (HTMLDialogElement.prototype as Partial<HTMLDialogElement>).close
      }
    }
  })

  it('marks mobile DesktopWorkspaceHost as a modal dialog, manages focus on open/close, and exempts terminal from Escape close', async () => {
    setActivePinia(createPinia())
    const opener = document.createElement('button')
    document.body.append(opener)
    opener.focus()
    expect(document.activeElement).toBe(opener)

    const wrapper = mount(DesktopWorkspaceHost, {
      attachTo: document.body,
      props: {
        activeWorkspace: 'file',
        workspaceOpen: true,
        closing: false,
        hasFile: true,
        hasToolSource: false,
        hasTerminal: true,
        messages: [],
        toolSourceRunActive: false,
        mobile: true,
        inspectorWidth: 360,
        minWidth: 280,
        maxWidth: 640,
        isOverlay: true,
      },
      global: {
        stubs: {
          Teleport: true,
          FilePreviewPane: true,
          ToolSourcePane: true,
          ContainerTerminalPane: true,
        },
      },
    })
    await flushPromises()
    await nextTick()

    const sheet = wrapper.get('[data-testid="workspace-mobile-sheet"]')
    expect(sheet.attributes('role')).toBe('dialog')
    expect(sheet.attributes('aria-modal')).toBe('true')
    expect(sheet.attributes('aria-label')).toBe('文件预览')
    expect(document.activeElement).toBe(sheet.element)

    await sheet.trigger('keydown', { key: 'Escape' })
    expect(wrapper.emitted('closeFile')).toHaveLength(1)

    await wrapper.setProps({ activeWorkspace: 'terminal' })
    await flushPromises()
    // VTU's Teleport stub remounts its subtree on parent re-render, so re-query the active sheet node.
    const terminalSheet = wrapper.get('[data-testid="workspace-mobile-sheet"]')
    expect(terminalSheet.attributes('aria-label')).toBe('终端')
    await terminalSheet.trigger('keydown', { key: 'Escape' })
    expect(wrapper.emitted('closeTerminal')).toBeUndefined()

    await wrapper.setProps({ workspaceOpen: false })
    await nextTick()
    expect(document.activeElement).toBe(opener)
    wrapper.unmount()
  })
})
