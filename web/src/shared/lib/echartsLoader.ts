/** The slice of the echarts API md-editor-v3 uses in its ```echarts fence renderer. */
export interface EChartsChart {
  setOption: (option: unknown) => void
  resize: () => void
  dispose: () => void
}

export interface EChartsLib {
  init: (el: HTMLElement, theme?: string) => EChartsChart
}

// md-editor-v3 declares `window.echarts: any`; narrow it at the boundary.
const globalECharts = () => window.echarts as EChartsLib | undefined

/** Lazily import the self-hosted echarts bundle (never injects third-party CDN scripts). */
export async function loadECharts(): Promise<EChartsLib> {
  const existing = globalECharts()
  if (existing) return existing
  const mod = await import('echarts')
  const lib = ((mod as { default?: EChartsLib }).default ?? mod) as EChartsLib
  if (!lib || typeof lib.init !== 'function') {
    throw new Error('echarts module loaded without init()')
  }
  return lib
}

/**
 * A synchronous stand-in for the echarts instance handed to md-editor-v3.
 *
 * Without an instance md-editor injects echarts from a CDN as soon as ANY preview mounts,
 * i.e. on every cold start that opens a conversation — even though charts are rare. This
 * proxy loads the self-hosted chunk only when a chart is actually rendered: `init` returns
 * a chart handle immediately and binds the real chart once the chunk arrives.
 */
export function createLazyECharts(load: () => Promise<EChartsLib> = loadECharts): EChartsLib {
  let pending: Promise<EChartsLib> | null = null

  const ensureLoaded = () => {
    if (!pending) {
      pending = load().catch((error: unknown) => {
        // Let the next chart retry (e.g. back online) instead of caching the failure.
        pending = null
        throw error
      })
    }
    return pending
  }

  return {
    init(el, theme) {
      let chart: EChartsChart | null = null
      let disposed = false
      const queuedOptions: unknown[] = []

      ensureLoaded()
        .then((lib) => {
          // md-editor disposes charts whose element left the DOM (re-render, theme switch).
          if (disposed || !el.isConnected) return
          chart = lib.init(el, theme)
          for (const option of queuedOptions) chart.setOption(option)
          queuedOptions.length = 0
        })
        .catch((error: unknown) => {
          // Same outcome as md-editor's own CDN failure: the fence source stays visible.
          console.error('[echarts] lazy load failed', error)
        })

      return {
        setOption(option) {
          if (chart) chart.setOption(option)
          else queuedOptions.push(option)
        },
        resize() {
          chart?.resize()
        },
        dispose() {
          disposed = true
          chart?.dispose()
          chart = null
        },
      }
    },
  }
}
