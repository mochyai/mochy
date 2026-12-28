import { nextTick, onScopeDispose, watch, type ComputedRef, type Ref } from 'vue'

const DEFAULT_TOP_THRESHOLD_PX = 300
const DEFAULT_ROW_HEIGHT_PX = 160

export interface UpwardHistoryPaginationOptions<Row extends { id: string }> {
  scrollRef: Ref<HTMLElement | null>
  scope: Ref<string>
  conversationId: Ref<string | null | undefined>
  firstMessageId: () => string | undefined
  rows: ComputedRef<readonly Row[]>
  measuredHeights: Map<string, number>
  estimateRowHeight?: (row: Row) => number
  /** Optional prior IDs a row upgraded from (e.g. partial-tail chapter merged with older page). */
  aliasesOf?: (row: Row) => readonly string[] | undefined
  /** When true on `rows[0]`, anchor on `rows[1]` and subtract `rows[0]`'s height on prepend. */
  anchorNextRow?: (row: Row) => boolean
  isInitialLoad: Ref<boolean>
  historyLoading: Ref<boolean | undefined>
  atBottom: Ref<boolean>
  holdOffset: (delta: number) => void
  canLoadMore: () => boolean
  isLoadingOlder: () => boolean
  loadOlder: (conversationId: string) => Promise<boolean>
  thresholdPx?: number
}

/**
 * Triggers upward history pagination when the reader scrolls near the top of a
 * conversation, and compensates prepended virtual rows via `useHeldScrollOffset`
 * so the visible message stays anchored without a scroll jump.
 */
export function useUpwardHistoryPagination<Row extends { id: string }>(
  options: UpwardHistoryPaginationOptions<Row>
): void {
  const threshold = options.thresholdPx ?? DEFAULT_TOP_THRESHOLD_PX

  const rowHeight = (row: Row | undefined): number => {
    if (!row) return DEFAULT_ROW_HEIGHT_PX
    const measured = options.measuredHeights.get(row.id)
    if (measured !== undefined) return measured
    return options.estimateRowHeight ? options.estimateRowHeight(row) : DEFAULT_ROW_HEIGHT_PX
  }

  const captureAnchor = (rows: readonly Row[]) => {
    const first = rows[0]
    if (first && options.anchorNextRow?.(first) && rows[1]) {
      return {
        anchorId: rows[1].id,
        anchorIndex: 1,
        priorHeaderHeight: rowHeight(first),
      }
    }
    return {
      anchorId: first?.id,
      anchorIndex: 0,
      priorHeaderHeight: 0,
    }
  }

  let prevScope = options.scope.value
  let prevAnchor = captureAnchor(options.rows.value)

  watch(
    () => {
      const rows = options.rows.value
      return [options.scope.value, rows[0]?.id, rows[1]?.id, rows.length] as const
    },
    ([scope]) => {
      const rows = options.rows.value
      if (scope !== prevScope) {
        prevScope = scope
        prevAnchor = captureAnchor(rows)
        return
      }
      const anchorId = prevAnchor.anchorId
      if (anchorId && rows.length > 0) {
        const nextIndex = rows.findIndex(
          (row) => row.id === anchorId || options.aliasesOf?.(row)?.includes(anchorId)
        )
        // Only compensate when new rows actually prepended above the anchor (never on tail appends).
        if (nextIndex > prevAnchor.anchorIndex && !options.atBottom.value) {
          let delta = -prevAnchor.priorHeaderHeight
          for (let i = 0; i < nextIndex; i++) {
            delta += rowHeight(rows[i])
          }
          if (delta > 0) options.holdOffset(delta)
        }
      }
      prevAnchor = captureAnchor(rows)
    },
    { flush: 'pre' }
  )

  const maybeLoadOlder = (onlyIfShort: boolean) => {
    if (
      options.isInitialLoad.value ||
      options.historyLoading.value ||
      !options.canLoadMore() ||
      options.isLoadingOlder()
    ) {
      return
    }
    const id = options.conversationId.value
    const el = options.scrollRef.value
    if (!id || !el) return
    if (el.scrollTop > threshold) return
    if (onlyIfShort && (el.clientHeight === 0 || el.scrollHeight > el.clientHeight)) return
    if (options.atBottom.value && el.scrollHeight > el.clientHeight + 2) return
    void options.loadOlder(id)
  }

  // Several pages can fold into one bubble or chapter. Only a new head before grouping
  // signals progress, never a tail append or the end of a failed request.
  watch(
    [
      options.scrollRef,
      options.scope,
      options.conversationId,
      options.firstMessageId,
      options.isInitialLoad,
      options.historyLoading,
      options.canLoadMore,
    ],
    async (_, __, onCleanup) => {
      let stale = false
      onCleanup(() => {
        stale = true
      })
      // The virtualizer replaces estimated heights in a follow-up patch.
      await nextTick()
      if (!stale) maybeLoadOlder(true)
    }
  )

  const onScroll = () => maybeLoadOlder(false)
  let attached: HTMLElement | null = null
  const detach = () => {
    if (!attached) return
    attached.removeEventListener('scroll', onScroll)
    attached = null
  }
  watch(
    options.scrollRef,
    (el) => {
      detach()
      if (!el) return
      attached = el
      el.addEventListener('scroll', onScroll, { passive: true })
    },
    { immediate: true }
  )
  onScopeDispose(detach)
}
