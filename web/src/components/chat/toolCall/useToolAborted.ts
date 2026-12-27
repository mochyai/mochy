import { computed, inject, provide, type ComputedRef, type InjectionKey, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import type { ToolCallState } from '@/features/chat/types'
import { toolUnexecutedLabel } from '@/features/chat/utils/toolCallDisplayStatus'

// Whether a run is active on the conversation tree, provided by the chat card.
const runActiveKey: InjectionKey<Ref<boolean>> = Symbol('runActive')

export function provideRunActive(active: Ref<boolean>): void {
  provide(runActiveKey, active)
}

/** A call without a result while no run is active never finished: it shows as "已中止". */
export function useToolAborted(tools: () => ToolCallState[]): ComputedRef<boolean> {
  const runActive = inject(runActiveKey, null)
  return computed(
    () => runActive?.value === false && tools().some((tool) => tool.result === undefined)
  )
}

/** A discarded model round never released its tool calls for execution. */
export function useUnexecutedLabel(tools: () => ToolCallState[]): ComputedRef<string | undefined> {
  return computed(() => {
    const labels = tools().map(toolUnexecutedLabel).filter(Boolean)
    if (!labels.length) return undefined
    const incomplete = t('tools.unexecutedIncompleteArgs')
    return labels.includes(incomplete) ? incomplete : t('tools.unexecuted')
  })
}
