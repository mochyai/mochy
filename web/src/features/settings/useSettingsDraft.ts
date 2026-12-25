import { computed, ref, watch, type ComputedRef, type Ref, type WatchSource } from 'vue'

export interface UseSettingsDraftOptions<T> {
  /** Builds a fresh draft value from the current backing source. */
  initial: () => T
  /** Custom snapshot serializer for dirty checks (defaults to JSON.stringify). */
  serialize?: (draft: T) => string
  /** Optional predicate required for `dirty` to report true (e.g. backing entity loaded). */
  canBeDirty?: () => boolean
  /** Reactive source whose updates auto-reset the form while it is clean. */
  syncWhen?: WatchSource<unknown>
  /**
   * When true, only auto-resets when `syncWhen` resolves to a truthy value,
   * and always resets on the first truthy transition (late entity load).
   */
  requireTruthySync?: boolean
  /** Extra cleanup or baseline updates to run on every reset. */
  onReset?: () => void
  /** Clears `error` automatically whenever `draft` mutates (default: true). */
  clearErrorOnEdit?: boolean
}

export interface UseSettingsDraftResult<T> {
  draft: Ref<T>
  saved: Ref<string>
  dirty: ComputedRef<boolean>
  error: Ref<string>
  done: Ref<boolean>
  hasUnsavedChanges: ComputedRef<boolean>
  reset: () => void
  markClean: () => void
}

/**
 * Shared draft-form state for settings detail and creation pages: tracks a
 * serialized clean baseline, clears form errors on edit, follows late/external
 * source updates while untouched, and exposes `hasUnsavedChanges` for leave guards.
 */
export function useSettingsDraft<T>(
  options: UseSettingsDraftOptions<T>
): UseSettingsDraftResult<T> {
  const serialize = options.serialize ?? ((value: T) => JSON.stringify(value))
  const draft = ref(options.initial()) as Ref<T>
  const saved = ref(serialize(draft.value))
  const error = ref('')
  const done = ref(false)

  const dirty = computed(() => {
    if (options.canBeDirty && !options.canBeDirty()) return false
    return serialize(draft.value) !== saved.value
  })

  const hasUnsavedChanges = computed(() => !done.value && dirty.value)

  const markClean = () => {
    saved.value = serialize(draft.value)
  }

  const reset = () => {
    if (options.canBeDirty && !options.canBeDirty()) return
    draft.value = options.initial()
    saved.value = serialize(draft.value)
    error.value = ''
    options.onReset?.()
  }

  if (options.syncWhen) {
    watch(options.syncWhen, (next, before) => {
      if (options.requireTruthySync) {
        if (next && (!before || !dirty.value)) reset()
        return
      }
      if (!dirty.value) reset()
    })
  }

  if (options.clearErrorOnEdit !== false) {
    watch(
      draft,
      () => {
        error.value = ''
      },
      { deep: true }
    )
  }

  return {
    draft,
    saved,
    dirty,
    error,
    done,
    hasUnsavedChanges,
    reset,
    markClean,
  }
}
