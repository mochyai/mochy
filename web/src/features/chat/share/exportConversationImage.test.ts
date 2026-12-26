import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { domToCanvas, loadMedia } from 'modern-screenshot'
import {
  copyConversationImage,
  createConversationImageFilename,
  downloadConversationImage,
  downloadErrorMessage,
  renderConversationImage,
} from './exportConversationImage'

const hostApi = vi.hoisted(() => ({ saveOnHost: vi.fn(), getHostUi: vi.fn() }))
vi.mock('@/shared/api/hostUiApi', () => hostApi)

vi.mock('modern-screenshot', () => ({
  domToCanvas: vi.fn(),
  loadMedia: vi.fn(),
}))

const mockedDomToCanvas = vi.mocked(domToCanvas)

function makeSourceCanvas(width = 120, height = 80): HTMLCanvasElement {
  const canvas = document.createElement('canvas')
  canvas.width = width
  canvas.height = height
  return canvas
}

function makeRect(left: number, top: number, width: number, height: number): DOMRect {
  return {
    left,
    top,
    width,
    height,
    right: left + width,
    bottom: top + height,
    x: left,
    y: top,
    toJSON: () => ({}),
  }
}

describe('exportConversationImage', () => {
  const canvasContext = {
    fillStyle: '',
    lineWidth: 0,
    strokeStyle: '',
    scale: vi.fn(),
    beginPath: vi.fn(),
    arc: vi.fn(),
    fill: vi.fn(),
    stroke: vi.fn(),
    save: vi.fn(),
    clip: vi.fn(),
    restore: vi.fn(),
    fillRect: vi.fn(),
    drawImage: vi.fn(),
  }

  beforeEach(() => {
    vi.clearAllMocks()
    document.body.innerHTML = ''
    Object.defineProperty(HTMLCanvasElement.prototype, 'getContext', {
      configurable: true,
      value: vi.fn(() => canvasContext),
    })
    Object.defineProperty(HTMLCanvasElement.prototype, 'toBlob', {
      configurable: true,
      value: vi.fn((callback: BlobCallback) => {
        callback(new Blob(['image'], { type: 'image/jpeg' }))
      }),
    })
    Object.defineProperty(HTMLCanvasElement.prototype, 'toDataURL', {
      configurable: true,
      value: vi.fn(() => 'data:image/png;base64,agent'),
    })
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0',
    })
    Object.defineProperty(navigator, 'standalone', {
      configurable: true,
      value: false,
    })
    Object.defineProperty(navigator, 'share', {
      configurable: true,
      value: undefined,
    })
    Object.defineProperty(navigator, 'canShare', {
      configurable: true,
      value: undefined,
    })
    mockedDomToCanvas.mockResolvedValue(makeSourceCanvas())
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('renders a DOM node to a jpeg blob with stable export options', async () => {
    const node = document.createElement('div')
    node.appendChild(document.createElement('span'))
    vi.spyOn(node, 'getBoundingClientRect').mockReturnValue(makeRect(0, 0, 200, 100))

    const result = await renderConversationImage(node, {
      backgroundColor: '#fff',
      pixelRatio: 3,
      quality: 0.9,
    })

    if (!result.ok || !result.blob) {
      throw new Error('Expected render to succeed')
    }

    expect(result.blob.type).toBe('image/jpeg')
    expect(mockedDomToCanvas).toHaveBeenCalledWith(node, {
      backgroundColor: '#fff',
      font: false,
      width: 200,
      height: 100,
      scale: 3,
      style: undefined,
    })
    expect(HTMLCanvasElement.prototype.toBlob).toHaveBeenCalledWith(
      expect.any(Function),
      'image/jpeg',
      0.9
    )
  })

  it('lays the page and the clone out at the output size in Chrome, so they wrap alike', async () => {
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (Macintosh) AppleWebKit/537.36 Chrome/142.0.0.0 Safari/537.36',
    })
    const node = document.createElement('div')
    node.appendChild(document.createElement('span'))
    // jsdom has no style.zoom; the rect stands in for Chrome's: in output pixels while
    // zoomed, where a line that wraps once more makes the node taller than 4 × 100.
    let zoomDuringCapture: string | undefined
    vi.spyOn(node, 'getBoundingClientRect').mockImplementation(() =>
      node.style.zoom === '4' ? makeRect(0, 0, 800, 488) : makeRect(0, 0, 200, 100)
    )
    mockedDomToCanvas.mockImplementation(async () => {
      zoomDuringCapture = node.style.zoom
      return makeSourceCanvas()
    })

    const result = await renderConversationImage(node, { pixelRatio: 4 })

    expect(result.ok).toBe(true)
    expect(zoomDuringCapture).toBe('4')
    expect(mockedDomToCanvas).toHaveBeenCalledWith(node, {
      backgroundColor: '#ffffff',
      font: false,
      width: 800,
      height: 488,
      scale: 1,
      style: { zoom: '4', width: '200px', height: '122px' },
    })
    // The page node gets its inline style back.
    expect(node.style.zoom || '').toBe('')
    expect(node.style.width).toBe('')
  })

  it('gives the page node its style back when the capture fails', async () => {
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (Macintosh) AppleWebKit/537.36 Chrome/142.0.0.0 Safari/537.36',
    })
    const node = document.createElement('div')
    node.appendChild(document.createElement('span'))
    node.style.width = '50%'
    vi.spyOn(node, 'getBoundingClientRect').mockReturnValue(makeRect(0, 0, 200, 100))
    mockedDomToCanvas.mockRejectedValueOnce(new Error('capture failed'))

    const result = await renderConversationImage(node, { pixelRatio: 4 })

    expect(result).toEqual({ ok: false, error: 'render-failed' })
    expect(node.style.zoom || '').toBe('')
    expect(node.style.width).toBe('50%')
  })

  it('measures the offscreen copy after its lazy pictures have loaded', async () => {
    const node = document.createElement('div')
    const picture = document.createElement('img')
    picture.setAttribute('loading', 'lazy')
    node.append(picture)
    let height = 48
    vi.spyOn(node, 'getBoundingClientRect').mockImplementation(() => makeRect(0, 0, 200, height))
    vi.mocked(loadMedia).mockImplementationOnce(async () => {
      await Promise.resolve()
      height = 192
      return picture
    })

    await renderConversationImage(node)

    expect(picture.loading).toBe('eager')
    expect(loadMedia).toHaveBeenCalledWith(picture, expect.anything())
    expect(mockedDomToCanvas).toHaveBeenCalledWith(node, expect.objectContaining({ height: 192 }))
  })

  it('caps screenshot pixelRatio on iOS devices to at most min(devicePixelRatio, 2)', async () => {
    const originalDpr = Object.getOwnPropertyDescriptor(window, 'devicePixelRatio')
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)',
    })
    Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 3 })
    try {
      const node = document.createElement('div')
      node.appendChild(document.createElement('span'))
      vi.spyOn(node, 'getBoundingClientRect').mockReturnValue(makeRect(0, 0, 200, 100))

      const result = await renderConversationImage(node, { pixelRatio: 4 })

      expect(result.ok).toBe(true)
      expect(mockedDomToCanvas).toHaveBeenCalledWith(node, expect.objectContaining({ scale: 2 }))
    } finally {
      if (originalDpr) Object.defineProperty(window, 'devicePixelRatio', originalDpr)
      else Reflect.deleteProperty(window, 'devicePixelRatio')
    }
  })

  it('rejects an empty export node before rendering', async () => {
    const node = document.createElement('div')

    await expect(renderConversationImage(node)).resolves.toEqual({
      ok: false,
      error: 'empty-selection',
    })
    expect(mockedDomToCanvas).not.toHaveBeenCalled()
  })

  it('crops a calibration dummy from the top of the rendered canvas', async () => {
    const node = document.createElement('div')
    const dummy = document.createElement('div')
    const header = document.createElement('div')
    const content = document.createElement('div')
    dummy.dataset.shareCropBefore = 'true'
    node.style.paddingTop = '20px'
    node.append(dummy, header, content)
    mockedDomToCanvas.mockResolvedValue(makeSourceCanvas(200, 400))
    vi.spyOn(node, 'getBoundingClientRect').mockReturnValue({
      top: 10,
      bottom: 410,
      left: 0,
      right: 200,
      width: 200,
      height: 400,
      x: 0,
      y: 10,
      toJSON: () => ({}),
    })
    vi.spyOn(dummy, 'getBoundingClientRect').mockReturnValue({
      top: 30,
      bottom: 70,
      left: 0,
      right: 200,
      width: 200,
      height: 40,
      x: 0,
      y: 30,
      toJSON: () => ({}),
    })
    vi.spyOn(header, 'getBoundingClientRect').mockReturnValue({
      top: 90,
      bottom: 120,
      left: 0,
      right: 200,
      width: 200,
      height: 30,
      x: 0,
      y: 90,
      toJSON: () => ({}),
    })

    const result = await renderConversationImage(node, { pixelRatio: 2 })

    expect(result.ok).toBe(true)
    expect(canvasContext.drawImage).toHaveBeenCalledWith(
      expect.any(HTMLCanvasElement),
      0,
      160,
      200,
      240,
      0,
      40,
      200,
      240
    )
    expect(HTMLCanvasElement.prototype.toBlob).toHaveBeenCalledWith(
      expect.any(Function),
      'image/jpeg',
      0.92
    )
  })

  it('preserves requested visual bleed above the first kept export element', async () => {
    const node = document.createElement('div')
    const dummy = document.createElement('div')
    const card = document.createElement('div')
    const content = document.createElement('div')
    dummy.dataset.shareCropBefore = 'true'
    dummy.dataset.shareCropBleed = '16'
    node.style.paddingTop = '24px'
    node.append(dummy, card, content)
    mockedDomToCanvas.mockResolvedValue(makeSourceCanvas(200, 400))
    vi.spyOn(node, 'getBoundingClientRect').mockReturnValue(makeRect(0, 10, 200, 400))
    vi.spyOn(dummy, 'getBoundingClientRect').mockReturnValue(makeRect(0, 30, 200, 40))
    vi.spyOn(card, 'getBoundingClientRect').mockReturnValue(makeRect(0, 90, 200, 200))

    const result = await renderConversationImage(node, { pixelRatio: 2 })

    expect(result.ok).toBe(true)
    expect(canvasContext.drawImage).toHaveBeenCalledWith(
      expect.any(HTMLCanvasElement),
      0,
      128,
      200,
      272,
      0,
      16,
      200,
      272
    )
    expect(HTMLCanvasElement.prototype.toBlob).toHaveBeenCalledWith(
      expect.any(Function),
      'image/jpeg',
      0.92
    )
  })

  it('uses a temporary raster for agent icons while rendering and restores the DOM', async () => {
    vi.stubGlobal(
      'Image',
      class {
        onload: (() => void) | null = null
        onerror: (() => void) | null = null
        naturalWidth = 48
        naturalHeight = 48
        width = 48
        height = 48

        set src(_value: string) {
          queueMicrotask(() => this.onload?.())
        }
      }
    )

    const node = document.createElement('div')
    const icon = document.createElement('div')
    const inner = document.createElement('div')
    const overlay = document.createElement('div')
    const bot = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    const badge = document.createElement('span')
    const message = document.createElement('span')
    icon.dataset.agentIconRoot = 'true'
    icon.dataset.agentIconSrc = '/agent.svg'
    inner.dataset.agentIconInner = 'true'
    overlay.dataset.agentIconOverlay = 'true'
    bot.dataset.agentIconBot = 'true'
    bot.setAttribute('stroke-width', '1.5')
    badge.dataset.agentIconBadge = 'true'
    inner.append(overlay, bot)
    icon.append(inner, badge)
    icon.style.background = 'red'
    icon.style.borderColor = 'blue'
    icon.style.boxShadow = '0 0 1px black'
    node.append(icon, message)

    vi.spyOn(node, 'getBoundingClientRect').mockReturnValue(makeRect(0, 0, 120, 80))
    vi.spyOn(icon, 'getBoundingClientRect').mockReturnValue(makeRect(10, 10, 24, 24))
    vi.spyOn(inner, 'getBoundingClientRect').mockReturnValue(makeRect(12, 12, 19, 19))
    vi.spyOn(bot, 'getBoundingClientRect').mockReturnValue(makeRect(16, 16, 11, 11))
    vi.spyOn(badge, 'getBoundingClientRect').mockReturnValue(makeRect(28, 28, 6, 6))
    mockedDomToCanvas.mockImplementation(async () => {
      const raster = icon.querySelector<HTMLImageElement>('img[aria-hidden="true"]')
      expect(raster).not.toBeNull()
      expect(raster?.style.inset).toBe('-1px')
      expect(inner.style.visibility).toBe('hidden')
      expect(icon.style.background).toBe('transparent')
      expect(icon.style.borderColor).toBe('transparent')
      expect(icon.style.boxShadow).toBe('none')
      return makeSourceCanvas()
    })

    const result = await renderConversationImage(node, { pixelRatio: 2 })

    expect(result.ok).toBe(true)
    expect(icon.querySelector('img[aria-hidden="true"]')).toBeNull()
    expect(inner.style.visibility).toBe('')
    expect(icon.style.background).toBe('red')
    expect(icon.style.borderColor).toBe('blue')
    expect(icon.style.boxShadow).toBe('0 0 1px black')
  })

  it('returns render-failed when modern-screenshot cannot produce a jpeg blob', async () => {
    const node = document.createElement('div')
    node.appendChild(document.createElement('span'))
    Object.defineProperty(HTMLCanvasElement.prototype, 'toBlob', {
      configurable: true,
      value: vi.fn((callback: BlobCallback) => {
        callback(new Blob([], { type: 'image/jpeg' }))
      }),
    })

    await expect(renderConversationImage(node)).resolves.toEqual({
      ok: false,
      error: 'render-failed',
    })
  })

  it('creates a deterministic jpg filename', () => {
    const date = new Date('2026-06-18T09:07:05')

    expect(createConversationImageFilename(date)).toBe('conversation-share-20260618-090705.jpg')
  })

  it("has the server keep it in the downloads folder on its own host's screen", async () => {
    const { hostUi } = await import('@/shared/services/hostUi')
    hostUi.available = true
    try {
      const blob = new Blob(['image'], { type: 'image/jpeg' })
      hostApi.saveOnHost.mockResolvedValueOnce(undefined)
      await expect(downloadConversationImage(blob, 'share.jpg')).resolves.toEqual({
        ok: true,
        method: 'download',
      })
      expect(hostApi.saveOnHost).toHaveBeenCalledWith('share.jpg', blob)
      hostApi.saveOnHost.mockRejectedValueOnce(new Error('disk full'))
      await expect(downloadConversationImage(blob, 'share.jpg')).resolves.toEqual({
        ok: false,
        error: 'download-failed',
      })
    } finally {
      hostUi.available = false
    }
  })

  it('tells why a download failed', () => {
    expect(downloadErrorMessage('download-failed')).toBe('保存到下载文件夹失败，请使用复制')
    expect(downloadErrorMessage('file-share-unsupported')).toContain('不支持直接下载')
    expect(downloadErrorMessage('file-share-failed')).toContain('保存面板打开失败')
  })

  it('downloads a blob through an object url with deferred revoke for Safari', async () => {
    vi.useFakeTimers()
    const click = vi.fn()
    Object.defineProperty(URL, 'createObjectURL', {
      configurable: true,
      value: vi.fn(),
    })
    Object.defineProperty(URL, 'revokeObjectURL', {
      configurable: true,
      value: vi.fn(),
    })
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:test')
    const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const createElement = vi.spyOn(document, 'createElement')

    createElement.mockImplementation((tagName: string) => {
      const element = document.createElementNS('http://www.w3.org/1999/xhtml', tagName)
      if (tagName === 'a') {
        Object.defineProperty(element, 'click', { value: click })
      }
      return element as HTMLElement
    })

    try {
      const blob = new Blob(['image'], { type: 'image/jpeg' })
      const result = await downloadConversationImage(blob, 'share.jpg')

      expect(result).toEqual({ ok: true, method: 'download' })
      expect(createObjectURL).toHaveBeenCalledWith(blob)
      expect(click).toHaveBeenCalledTimes(1)
      expect(revokeObjectURL).not.toHaveBeenCalled()
      vi.advanceTimersByTime(1000)
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:test')
    } finally {
      vi.useRealTimers()
      createElement.mockRestore()
      createObjectURL.mockRestore()
      revokeObjectURL.mockRestore()
    }
  })

  it('uses system file share for iOS standalone apps instead of opening an object url', async () => {
    const share = vi.fn(async (_data?: ShareData) => {})
    const canShare = vi.fn((_data?: ShareData) => true)
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)',
    })
    Object.defineProperty(navigator, 'standalone', {
      configurable: true,
      value: true,
    })
    Object.defineProperty(navigator, 'share', {
      configurable: true,
      value: share,
    })
    Object.defineProperty(navigator, 'canShare', {
      configurable: true,
      value: canShare,
    })
    Object.defineProperty(URL, 'createObjectURL', {
      configurable: true,
      value: vi.fn(),
    })

    const blob = new Blob(['image'], { type: 'image/jpeg' })
    const result = await downloadConversationImage(blob, 'share.jpg')
    const shareData = share.mock.calls[0]?.[0]

    if (!shareData) {
      throw new Error('Expected file share data')
    }

    expect(result).toEqual({ ok: true, method: 'file-share' })
    expect(shareData.files?.[0]).toBeInstanceOf(File)
    expect(shareData.files?.[0]?.name).toBe('share.jpg')
    expect(canShare).toHaveBeenCalledWith(shareData)
    expect(URL.createObjectURL).not.toHaveBeenCalled()
  })

  it('does not fall back to object-url navigation when iOS standalone file share is unsupported', async () => {
    Object.defineProperty(navigator, 'userAgent', {
      configurable: true,
      value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)',
    })
    Object.defineProperty(navigator, 'standalone', {
      configurable: true,
      value: true,
    })
    Object.defineProperty(navigator, 'share', {
      configurable: true,
      value: vi.fn(async () => {}),
    })
    Object.defineProperty(navigator, 'canShare', {
      configurable: true,
      value: vi.fn(() => false),
    })
    Object.defineProperty(URL, 'createObjectURL', {
      configurable: true,
      value: vi.fn(),
    })

    const result = await downloadConversationImage(
      new Blob(['image'], { type: 'image/jpeg' }),
      'share.jpg'
    )

    expect(result).toEqual({ ok: false, error: 'file-share-unsupported' })
    expect(URL.createObjectURL).not.toHaveBeenCalled()
  })

  it('copies a jpeg blob when ClipboardItem is supported', async () => {
    const write = vi.fn(async () => {})
    const blob = new Blob(['image'], { type: 'image/jpeg' })

    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { write },
    })
    Object.defineProperty(globalThis, 'ClipboardItem', {
      configurable: true,
      value: class {
        constructor(public readonly items: Record<string, Blob>) {}
      },
    })

    await expect(copyConversationImage(blob)).resolves.toEqual({ ok: true })
    expect(write).toHaveBeenCalledTimes(1)
  })

  it('reports unsupported clipboard image copy', async () => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: undefined,
    })
    Object.defineProperty(globalThis, 'ClipboardItem', {
      configurable: true,
      value: undefined,
    })

    await expect(
      copyConversationImage(new Blob(['image'], { type: 'image/jpeg' }))
    ).resolves.toEqual({
      ok: false,
      error: 'clipboard-unsupported',
    })
  })

  it('reports unsupported clipboard mime types when the browser exposes supports()', async () => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { write: vi.fn() },
    })
    Object.defineProperty(globalThis, 'ClipboardItem', {
      configurable: true,
      value: class {
        static supports = vi.fn(() => false)
        constructor(public readonly items: Record<string, Blob>) {}
      },
    })

    await expect(
      copyConversationImage(new Blob(['image'], { type: 'image/jpeg' }))
    ).resolves.toEqual({
      ok: false,
      error: 'clipboard-unsupported',
    })
  })
})
