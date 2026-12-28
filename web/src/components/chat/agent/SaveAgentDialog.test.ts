import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SaveAgentDialog from './SaveAgentDialog.vue'
import AgentIcon from '../AgentIcon.vue'
import type { SaveTargetSnapshot } from '@/features/agent/sessionTypes'

const tempSnapshot = (over: Partial<SaveTargetSnapshot> = {}): SaveTargetSnapshot => ({
  targetId: null,
  baseVersion: null,
  initialAction: 'new',
  initialName: '',
  overrideSnapshot: {},
  draftSnapshot: { model: 'model-a', thinking: 'high', tools: [], skills: [], imageModel: '' },
  instructionPreview: '',
  ...over,
})

describe('save dialog completion', () => {
  beforeEach(() => {
    HTMLDialogElement.prototype.close = vi.fn()
    HTMLDialogElement.prototype.showModal = vi.fn()
  })

  it('allows programmatic completion while stale saving props still block user dismissal', async () => {
    const w = mount(SaveAgentDialog, {
      props: {
        models: [],
        tools: [],
        saving: true,
        error: '',
      },
    })
    w.vm.open(tempSnapshot())
    await w.vm.$nextTick()
    await w.get('[aria-label="关闭保存"]').trigger('click')
    expect(HTMLDialogElement.prototype.close).not.toHaveBeenCalled()
    w.vm.close()
    expect(HTMLDialogElement.prototype.close).toHaveBeenCalledTimes(1)
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
  })

  // The summary's model is the same circle as every other model avatar, not a hand-drawn image.
  it('draws the summary model as the shared model avatar, unmarked', async () => {
    const w = mount(SaveAgentDialog, {
      props: {
        models: [],
        tools: [],
        saving: false,
        error: '',
      },
    })
    w.vm.open(tempSnapshot())
    await w.vm.$nextTick()
    const avatar = w.get('.config-summary').getComponent(AgentIcon)
    expect(avatar.props()).toMatchObject({ modelId: 'model-a', size: 'sm', mark: false })
    w.unmount()
  })

  it('locks snapshot on open, shows accurate subtitle, and blocks update when target is deleted', async () => {
    const snapshot: SaveTargetSnapshot = {
      targetId: 'preset-1',
      baseVersion: 2,
      initialAction: 'update',
      initialName: 'Writer',
      overrideSnapshot: { thinking: 'low' },
      draftSnapshot: {
        model: 'model-a',
        thinking: 'low',
        tools: ['web'],
        skills: [],
        imageModel: '',
      },
      instructionPreview: 'Keep it crisp.',
    }
    const w = mount(SaveAgentDialog, {
      props: {
        targetDeleted: false,
        models: [{ id: 'model-a', name: 'Model A' }],
        tools: [{ id: 'web', name: '联网', description: '' }],
        saving: false,
        error: '',
      },
    })
    w.vm.open(snapshot)
    await w.vm.$nextTick()

    // Subtitle no longer claims changes are session-only or that instructions are edited here.
    expect(w.text()).not.toContain('只在当前会话中生效')
    expect(w.text()).not.toContain('能力和指令')
    expect(w.text()).toContain('Keep it crisp.')

    // If the locked target is deleted while the modal is open, update is blocked with a clear alert.
    await w.setProps({ targetDeleted: true })
    const alert = w.get('[role="alert"]')
    expect(alert.text()).toContain('已被删除')
    expect(w.get('[data-testid="confirm-save"]').attributes('disabled')).toBeDefined()
    await w.get('form').trigger('submit')
    expect(w.emitted('save')).toBeUndefined()

    // Switching to "另存为新 Agent" unlocks submission and updates subtitle accurately.
    await w.get('input[value="new"]').setValue(true)
    expect(w.text()).toContain('另存为新的 Agent')
    expect(w.get('[data-testid="confirm-save"]').attributes('disabled')).toBeUndefined()
    await w.get('form').trigger('submit')
    expect(w.emitted('save')?.[0]).toEqual(['Writer', false])
    w.unmount()
  })

  it('disables update submission when neither name nor overrides changed (no empty PATCH)', async () => {
    const snapshot: SaveTargetSnapshot = {
      targetId: 'preset-1',
      baseVersion: 2,
      initialAction: 'new',
      initialName: 'Writer',
      overrideSnapshot: {},
      draftSnapshot: {
        model: 'model-a',
        thinking: 'high',
        tools: ['web'],
        skills: [],
        imageModel: '',
      },
      instructionPreview: 'Keep it crisp.',
    }
    const w = mount(SaveAgentDialog, {
      props: {
        targetDeleted: false,
        models: [{ id: 'model-a', name: 'Model A' }],
        tools: [{ id: 'web', name: '联网', description: '' }],
        saving: false,
        error: '',
      },
    })
    w.vm.open(snapshot)
    await w.vm.$nextTick()

    // Initial action is 'new' (unmodified preset) -> subtitle reflects Save-As.
    expect(w.text()).toContain('另存为新的 Agent')

    // Switch to 'update' without changing name -> button disabled to avoid empty PATCH.
    await w.get('input[value="update"]').setValue(true)
    expect(w.text()).toContain('写回预设并同步到其他设备')
    expect(w.get('[data-testid="confirm-save"]').attributes('disabled')).toBeDefined()
    await w.get('form').trigger('submit')
    expect(w.emitted('save')).toBeUndefined()

    // Renaming enables update submission.
    await w.get('input[required]').setValue('Writer Renamed')
    expect(w.get('[data-testid="confirm-save"]').attributes('disabled')).toBeUndefined()
    await w.get('form').trigger('submit')
    expect(w.emitted('save')?.[0]).toEqual(['Writer Renamed', true])
    w.unmount()
  })
})
