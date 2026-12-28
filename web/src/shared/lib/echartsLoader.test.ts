import { afterEach, describe, expect, it, vi } from 'vitest'
import { createLazyECharts, loadECharts, type EChartsChart, type EChartsLib } from './echartsLoader'

function fakeLib() {
  const makeChart = () => ({ setOption: vi.fn(), resize: vi.fn(), dispose: vi.fn() })
  const charts: Array<ReturnType<typeof makeChart>> = []
  const lib: EChartsLib = {
    init: vi.fn((): EChartsChart => {
      const chart = makeChart()
      charts.push(chart)
      return chart
    }),
  }
  return { lib, charts }
}

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

const flush = () => new Promise((r) => setTimeout(r, 0))

function attachedDiv() {
  const el = document.createElement('div')
  document.body.appendChild(el)
  return el
}

afterEach(() => {
  document.body.innerHTML = ''
  document.head.querySelectorAll('script').forEach((s) => s.remove())
  window.echarts = undefined
  vi.restoreAllMocks()
})

describe('createLazyECharts', () => {
  it('does not load echarts until a chart is rendered', () => {
    const load = vi.fn()
    createLazyECharts(load)
    expect(load).not.toHaveBeenCalled()
  })

  it('binds the real chart with the same element and theme, replaying setOption in order', async () => {
    const { lib, charts } = fakeLib()
    const el = attachedDiv()
    const chart = createLazyECharts(async () => lib).init(el, 'dark')
    chart.setOption({ a: 1 })
    chart.setOption({ b: 2 })
    await flush()

    expect(lib.init).toHaveBeenCalledWith(el, 'dark')
    expect(charts[0]?.setOption.mock.calls).toEqual([[{ a: 1 }], [{ b: 2 }]])
  })

  it('forwards setOption and resize directly once the chart exists', async () => {
    const { lib, charts } = fakeLib()
    const chart = createLazyECharts(async () => lib).init(attachedDiv())
    chart.resize() // before load: harmless no-op
    await flush()
    chart.setOption({ c: 3 })
    chart.resize()
    expect(charts[0]?.setOption).toHaveBeenCalledWith({ c: 3 })
    expect(charts[0]?.resize).toHaveBeenCalledTimes(1)
  })

  it('loads the library once for many charts', async () => {
    const { lib } = fakeLib()
    const load = vi.fn(async () => lib)
    const echarts = createLazyECharts(load)
    echarts.init(attachedDiv())
    echarts.init(attachedDiv())
    await flush()
    echarts.init(attachedDiv())
    await flush()
    expect(load).toHaveBeenCalledTimes(1)
    expect(lib.init).toHaveBeenCalledTimes(3)
  })

  it('never creates a real chart when disposed before the library arrives', async () => {
    const { lib } = fakeLib()
    const gate = deferred<EChartsLib>()
    const chart = createLazyECharts(() => gate.promise).init(attachedDiv())
    chart.dispose()
    gate.resolve(lib)
    await flush()
    expect(lib.init).not.toHaveBeenCalled()
  })

  it('disposes the real chart when disposed after load', async () => {
    const { lib, charts } = fakeLib()
    const chart = createLazyECharts(async () => lib).init(attachedDiv())
    await flush()
    chart.dispose()
    chart.resize()
    expect(charts[0]?.dispose).toHaveBeenCalledTimes(1)
    expect(charts[0]?.resize).not.toHaveBeenCalled()
  })

  it('skips elements that left the DOM before the library arrived (re-render)', async () => {
    const { lib } = fakeLib()
    const detached = document.createElement('div')
    createLazyECharts(async () => lib).init(detached)
    await flush()
    expect(lib.init).not.toHaveBeenCalled()
  })

  it('swallows a load failure (source stays visible) and retries on the next chart', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const { lib } = fakeLib()
    const load = vi
      .fn<() => Promise<EChartsLib>>()
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(lib)
    const echarts = createLazyECharts(load)

    expect(() => echarts.init(attachedDiv())).not.toThrow()
    await flush()
    expect(lib.init).not.toHaveBeenCalled()
    expect(console.error).toHaveBeenCalled()

    echarts.init(attachedDiv())
    await flush()
    expect(load).toHaveBeenCalledTimes(2)
    expect(lib.init).toHaveBeenCalledTimes(1)
  })
})

describe('loadECharts', () => {
  const injected = () => document.head.querySelector<HTMLScriptElement>('script')

  it('reuses an already-present window.echarts without injecting any script tag', async () => {
    const { lib } = fakeLib()
    window.echarts = lib
    await expect(loadECharts()).resolves.toBe(lib)
    expect(injected()).toBeNull()
  })

  it('loads self-hosted echarts dynamically without injecting external script tags', async () => {
    const lib = await loadECharts()
    expect(typeof lib.init).toBe('function')
    expect(injected()).toBeNull()
  })
})
