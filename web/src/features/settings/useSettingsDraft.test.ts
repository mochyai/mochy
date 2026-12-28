import { nextTick, ref } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import { useSettingsDraft } from './useSettingsDraft'

describe('useSettingsDraft', () => {
  it('tracks dirty state, clears error on edit, and resets cleanly', async () => {
    const source = ref({ name: 'alpha' })
    const onReset = vi.fn()
    const form = useSettingsDraft({
      initial: () => ({ ...source.value }),
      syncWhen: source,
      onReset,
    })

    expect(form.dirty.value).toBe(false)
    expect(form.hasUnsavedChanges.value).toBe(false)

    form.error.value = 'save failed'
    form.draft.value.name = 'beta'
    await nextTick()

    expect(form.dirty.value).toBe(true)
    expect(form.hasUnsavedChanges.value).toBe(true)
    expect(form.error.value).toBe('')

    form.done.value = true
    expect(form.hasUnsavedChanges.value).toBe(false)
    form.done.value = false

    form.reset()
    expect(form.draft.value).toEqual({ name: 'alpha' })
    expect(form.dirty.value).toBe(false)
    expect(onReset).toHaveBeenCalledTimes(1)
  })

  it('follows source changes only while clean, and always on first truthy load', async () => {
    const entity = ref<{ id: string; label: string } | undefined>(undefined)
    const form = useSettingsDraft({
      initial: () => ({ label: entity.value?.label ?? '' }),
      canBeDirty: () => !!entity.value,
      syncWhen: entity,
      requireTruthySync: true,
    })

    expect(form.dirty.value).toBe(false)

    entity.value = { id: '1', label: 'first' }
    await nextTick()
    expect(form.draft.value.label).toBe('first')
    expect(form.dirty.value).toBe(false)

    entity.value = { id: '1', label: 'second' }
    await nextTick()
    expect(form.draft.value.label).toBe('second')

    form.draft.value.label = 'edited'
    await nextTick()
    expect(form.dirty.value).toBe(true)

    entity.value = { id: '1', label: 'remote' }
    await nextTick()
    expect(form.draft.value.label).toBe('edited')
  })

  it('supports custom serializer and markClean for multi-ref drafts', () => {
    const extra = ref<string[]>([])
    const form = useSettingsDraft({
      initial: () => ({ key: '' }),
      serialize: (d) => JSON.stringify([d, extra.value]),
      clearErrorOnEdit: false,
    })

    expect(form.dirty.value).toBe(false)
    extra.value.push('item-1')
    expect(form.dirty.value).toBe(true)

    form.markClean()
    expect(form.dirty.value).toBe(false)

    form.draft.value.key = 'secret'
    expect(form.dirty.value).toBe(true)
  })
})
