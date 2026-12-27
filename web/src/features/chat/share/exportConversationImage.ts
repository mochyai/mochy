import { t } from '@/shared/i18n'
import { hostUi } from '@/shared/services/hostUi'
import { saveOnHost } from '@/shared/api/hostUiApi'
import { embeddedFontCss } from './embeddedFonts'

export type ConversationImageExportError =
  | 'empty-selection'
  | 'render-failed'
  | 'clipboard-unsupported'
  | 'clipboard-write-failed'

export type ConversationImageDownloadError =
  | 'file-share-unsupported'
  | 'file-share-failed'
  | 'download-failed'
export type ConversationImageDownloadMethod = 'download' | 'file-share'

// What the person is told when downloading the image failed.
export const downloadErrorMessage = (error: ConversationImageDownloadError): string => {
  switch (error) {
    case 'file-share-unsupported':
      return t('chat.share.downloadUnsupported')
    case 'download-failed':
      return t('chat.share.downloadFailed')
    case 'file-share-failed':
    default:
      return t('chat.share.shareSheetFailed')
  }
}

export type ConversationImageExportResult =
  | { ok: true; blob?: Blob }
  | { ok: false; error: ConversationImageExportError }

export type ConversationImageDownloadResult =
  | { ok: true; method: ConversationImageDownloadMethod }
  | { ok: false; error: ConversationImageDownloadError }

export interface RenderConversationImageOptions {
  pixelRatio?: number
  backgroundColor?: string
  quality?: number
}

const SHARE_CROP_BEFORE_SELECTOR = '[data-share-crop-before="true"]'
const AGENT_ICON_SELECTOR = '[data-agent-icon-root="true"]'

type NavigatorWithFileShare = Navigator & {
  standalone?: boolean
  canShare?: (data?: ShareData) => boolean
  share?: (data?: ShareData) => Promise<void>
}

interface CropMetrics {
  boundaryTop: number
  sourceTop: number
  targetTop: number
}

function canvasToBlob(canvas: HTMLCanvasElement, quality: number): Promise<Blob | null> {
  return new Promise((resolve) => {
    canvas.toBlob((blob) => resolve(blob), 'image/jpeg', quality)
  })
}

function loadImage(src: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const image = new Image()
    image.onload = () => resolve(image)
    image.onerror = () => reject(new Error('image-load-failed'))
    image.src = src
  })
}

function drawCirclePath(
  context: CanvasRenderingContext2D,
  centerX: number,
  centerY: number,
  radius: number
) {
  context.beginPath()
  context.arc(centerX, centerY, Math.max(0, radius), 0, Math.PI * 2)
}

function drawCoverImage(
  context: CanvasRenderingContext2D,
  image: HTMLImageElement,
  x: number,
  y: number,
  width: number,
  height: number
) {
  const sourceWidth = image.naturalWidth || image.width
  const sourceHeight = image.naturalHeight || image.height
  if (!sourceWidth || !sourceHeight || !width || !height) return

  const sourceRatio = sourceWidth / sourceHeight
  const targetRatio = width / height
  const cropWidth = sourceRatio > targetRatio ? sourceHeight * targetRatio : sourceWidth
  const cropHeight = sourceRatio > targetRatio ? sourceHeight : sourceWidth / targetRatio
  const cropX = (sourceWidth - cropWidth) / 2
  const cropY = (sourceHeight - cropHeight) / 2

  context.drawImage(image, cropX, cropY, cropWidth, cropHeight, x, y, width, height)
}

function createBotSvgUrl(size: number, color: string, strokeWidth: string): string {
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="${color}" stroke-width="${strokeWidth}" stroke-linecap="round" stroke-linejoin="round"><path d="M12 8V4H8"/><rect width="16" height="12" x="4" y="8" rx="2"/><path d="M2 14h2"/><path d="M20 14h2"/><path d="M15 13v2"/><path d="M9 13v2"/></svg>`
  return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`
}

async function createAgentIconRaster(root: HTMLElement, scale: number): Promise<string | null> {
  const rootRect = root.getBoundingClientRect()
  const width = rootRect.width
  const height = rootRect.height
  const iconSrc = root.dataset.agentIconSrc
  if (!iconSrc || width <= 0 || height <= 0) return null

  const inner = root.querySelector<HTMLElement>('[data-agent-icon-inner="true"]')
  const overlay = root.querySelector<HTMLElement>('[data-agent-icon-overlay="true"]')
  const bot = root.querySelector<SVGElement>('[data-agent-icon-bot="true"]')
  const badge = root.querySelector<HTMLElement>('[data-agent-icon-badge="true"]')
  if (!inner || !overlay || !bot || !badge) return null

  const canvas = document.createElement('canvas')
  canvas.width = Math.max(1, Math.round(width * scale))
  canvas.height = Math.max(1, Math.round(height * scale))
  const context = canvas.getContext('2d')
  if (!context) return null

  context.scale(scale, scale)

  const rootStyle = getComputedStyle(root)
  const borderWidth = parseFloat(rootStyle.borderTopWidth) || 0
  drawCirclePath(context, width / 2, height / 2, Math.min(width, height) / 2 - borderWidth / 2)
  context.fillStyle = rootStyle.backgroundColor
  context.fill()
  if (borderWidth > 0) {
    context.lineWidth = borderWidth
    context.strokeStyle = rootStyle.borderTopColor
    context.stroke()
  }

  const innerRect = inner.getBoundingClientRect()
  const innerX = innerRect.left - rootRect.left
  const innerY = innerRect.top - rootRect.top
  const innerWidth = innerRect.width
  const innerHeight = innerRect.height
  const innerRadius = Math.min(innerWidth, innerHeight) / 2
  const innerStyle = getComputedStyle(inner)

  context.save()
  drawCirclePath(context, innerX + innerWidth / 2, innerY + innerHeight / 2, innerRadius)
  context.clip()
  context.fillStyle = innerStyle.backgroundColor
  context.fillRect(innerX, innerY, innerWidth, innerHeight)
  drawCoverImage(context, await loadImage(iconSrc), innerX, innerY, innerWidth, innerHeight)
  context.fillStyle = getComputedStyle(overlay).backgroundColor
  context.fillRect(innerX, innerY, innerWidth, innerHeight)
  context.restore()

  const botRect = bot.getBoundingClientRect()
  const botSize = Math.max(botRect.width, botRect.height)
  const botX = width / 2 - botSize / 2
  const botY = height / 2 - botSize / 2
  const botStyle = getComputedStyle(bot)
  const botStrokeWidth = bot.getAttribute('stroke-width') ?? '1.5'
  const botImage = await loadImage(createBotSvgUrl(botSize, botStyle.color, botStrokeWidth))
  context.drawImage(botImage, botX, botY, botSize, botSize)

  const badgeRect = badge.getBoundingClientRect()
  const badgeStyle = getComputedStyle(badge)
  const badgeBorderWidth = parseFloat(badgeStyle.borderTopWidth) || 0
  const badgeX = badgeRect.left - rootRect.left
  const badgeY = badgeRect.top - rootRect.top
  const badgeRadius = Math.min(badgeRect.width, badgeRect.height) / 2
  drawCirclePath(context, badgeX + badgeRect.width / 2, badgeY + badgeRect.height / 2, badgeRadius)
  context.fillStyle = badgeStyle.borderTopColor
  context.fill()
  drawCirclePath(
    context,
    badgeX + badgeRect.width / 2,
    badgeY + badgeRect.height / 2,
    badgeRadius - badgeBorderWidth
  )
  context.fillStyle = badgeStyle.backgroundColor
  context.fill()

  return canvas.toDataURL('image/png')
}

async function prepareAgentIconRasters(node: HTMLElement, scale: number): Promise<() => void> {
  const restores: Array<() => void> = []
  const roots = Array.from(node.querySelectorAll<HTMLElement>(AGENT_ICON_SELECTOR))

  for (const root of roots) {
    try {
      const dataUrl = await createAgentIconRaster(root, scale)
      if (!dataUrl) continue

      const previousPosition = root.style.position
      const previousOverflow = root.style.overflow
      const previousBackground = root.style.background
      const previousBorderColor = root.style.borderColor
      const previousBoxShadow = root.style.boxShadow
      const hiddenChildren: Array<{ element: HTMLElement; visibility: string }> = []
      for (const child of Array.from(root.children)) {
        if (child instanceof HTMLElement) {
          hiddenChildren.push({ element: child, visibility: child.style.visibility })
          child.style.visibility = 'hidden'
        }
      }

      root.style.position = previousPosition || 'relative'
      root.style.overflow = 'visible'
      root.style.background = 'transparent'
      root.style.borderColor = 'transparent'
      root.style.boxShadow = 'none'

      const raster = document.createElement('img')
      raster.src = dataUrl
      raster.alt = ''
      raster.setAttribute('aria-hidden', 'true')
      raster.style.position = 'absolute'
      raster.style.inset = '-1px'
      raster.style.width = 'calc(100% + 2px)'
      raster.style.height = 'calc(100% + 2px)'
      raster.style.maxWidth = 'none'
      raster.style.pointerEvents = 'none'
      raster.style.zIndex = '999'
      root.appendChild(raster)

      restores.push(() => {
        raster.remove()
        root.style.position = previousPosition
        root.style.overflow = previousOverflow
        root.style.background = previousBackground
        root.style.borderColor = previousBorderColor
        root.style.boxShadow = previousBoxShadow
        for (const child of hiddenChildren) {
          child.element.style.visibility = child.visibility
        }
      })
    } catch {
      // Keep the normal DOM icon if rasterization is not available for an icon.
    }
  }

  return () => {
    for (const restore of restores.reverse()) {
      restore()
    }
  }
}

function getCropMetrics(node: HTMLElement): CropMetrics | null {
  const cropNode = node.querySelector<HTMLElement>(SHARE_CROP_BEFORE_SELECTOR)
  if (!cropNode) return null

  const nextElement =
    cropNode.nextElementSibling instanceof HTMLElement ? cropNode.nextElementSibling : null
  const rootRect = node.getBoundingClientRect()
  const cropRect = cropNode.getBoundingClientRect()
  const cropBoundary = nextElement?.getBoundingClientRect().top ?? cropRect.bottom
  const boundaryTop = Math.max(0, cropBoundary - rootRect.top)
  const paddingTop = parseFloat(getComputedStyle(node).paddingTop) || 0
  const requestedBleed = parseFloat(cropNode.dataset.shareCropBleed ?? '') || 0
  const bleed = Math.min(Math.max(0, requestedBleed), paddingTop, boundaryTop)

  return {
    boundaryTop,
    sourceTop: boundaryTop - bleed,
    targetTop: paddingTop - bleed,
  }
}

export async function renderConversationImage(
  node: HTMLElement | null,
  options: RenderConversationImageOptions = {}
): Promise<ConversationImageExportResult> {
  if (!node || node.childElementCount === 0) {
    return { ok: false, error: 'empty-selection' }
  }

  let restoreAgentIconRasters = () => {}
  try {
    const requestedScale = options.pixelRatio ?? 2
    const scale = isIosDevice()
      ? Math.min(requestedScale, Math.min(window.devicePixelRatio || 1, 2))
      : requestedScale
    const quality = options.quality ?? 0.92
    restoreAgentIconRasters = await prepareAgentIconRasters(node, scale)
    // The clone is laid out again inside an SVG image, with every box fixed at its size
    // here. Chrome gives an emoji below 24px a wider advance there than in the page, so
    // a line can wrap once more and spill out of its box; at the output size the text is
    // past that. Only Chrome is zoomed: WebKit lays out alike but paints a filtered layer
    // past ~16M pixels blank, and an engine not checked keeps the CSS-size image, scaled
    // up, that it always had.
    const zoom = navigator.userAgent.includes('Chrome') ? scale : 1
    const { domToCanvas, loadMedia } = await import('modern-screenshot')
    // The export copy lives outside the viewport. Load its pictures before fixing
    // the canvas size, or a lazy picture can still have its placeholder height.
    const pictures = node.querySelectorAll<HTMLImageElement>('img[loading="lazy"]')
    await Promise.all(
      Array.from(pictures, (picture) => {
        picture.loading = 'eager'
        return loadMedia(picture, { timeout: 30_000 })
      })
    )
    const fontCss = await embeddedFontCss(node)
    const { width } = node.getBoundingClientRect()
    const previousWidth = node.style.width
    const previousZoom = node.style.zoom
    let fullCanvas: HTMLCanvasElement
    try {
      // The page node takes the zoom too, so the sizes fixed into the clone come from the
      // same layout it gets: a line that just fits at 1x (CJK runs often fill one to the
      // edge) can overflow by a fraction at 4x and wrap once more.
      if (zoom > 1) {
        node.style.width = `${width}px`
        node.style.zoom = String(zoom)
      }
      const output = node.getBoundingClientRect()
      fullCanvas = await domToCanvas(node, {
        backgroundColor: options.backgroundColor ?? '#ffffff',
        font: fontCss ? { cssText: fontCss } : false,
        width: output.width,
        height: output.height,
        scale: scale / zoom,
        style:
          zoom > 1
            ? { zoom: String(zoom), width: `${width}px`, height: `${output.height / zoom}px` }
            : undefined,
      })
    } finally {
      node.style.width = previousWidth
      node.style.zoom = previousZoom
    }
    // Safari can over-darken the first captured CSS box-shadow. A real calibration
    // bubble is rendered first, then cropped away so visible messages keep native shadows.
    const cropMetrics = getCropMetrics(node)
    const paddingTop = parseFloat(getComputedStyle(node).paddingTop) || 0
    const cropBoundaryPx = Math.round((cropMetrics?.boundaryTop ?? 0) * scale)
    const sourceTopPx = Math.round((cropMetrics?.sourceTop ?? 0) * scale)
    const targetTopPx = Math.round((cropMetrics?.targetTop ?? 0) * scale)
    const paddingTopPx = Math.round(paddingTop * scale)
    const targetCanvas = cropBoundaryPx > 0 ? document.createElement('canvas') : fullCanvas

    if (cropBoundaryPx > 0) {
      targetCanvas.width = fullCanvas.width
      targetCanvas.height = Math.max(1, fullCanvas.height - cropBoundaryPx + paddingTopPx)
      const context = targetCanvas.getContext('2d')
      if (!context) {
        return { ok: false, error: 'render-failed' }
      }
      const copyHeight = Math.max(
        1,
        Math.min(fullCanvas.height - sourceTopPx, targetCanvas.height - targetTopPx)
      )

      context.fillStyle = options.backgroundColor ?? '#ffffff'
      context.fillRect(0, 0, targetCanvas.width, targetCanvas.height)
      context.drawImage(
        fullCanvas,
        0,
        sourceTopPx,
        fullCanvas.width,
        copyHeight,
        0,
        targetTopPx,
        fullCanvas.width,
        copyHeight
      )
    }

    const blob = await canvasToBlob(targetCanvas, quality)

    if (!blob || blob.size === 0) {
      return { ok: false, error: 'render-failed' }
    }

    return { ok: true, blob }
  } catch {
    return { ok: false, error: 'render-failed' }
  } finally {
    restoreAgentIconRasters()
  }
}

export function createConversationImageFilename(date = new Date()): string {
  const pad = (value: number) => String(value).padStart(2, '0')
  const stamp = [
    date.getFullYear(),
    pad(date.getMonth() + 1),
    pad(date.getDate()),
    '-',
    pad(date.getHours()),
    pad(date.getMinutes()),
    pad(date.getSeconds()),
  ].join('')

  return `conversation-share-${stamp}.jpg`
}

function isIosDevice(): boolean {
  const userAgent = navigator.userAgent || ''
  const platform = navigator.platform || ''
  const maxTouchPoints = navigator.maxTouchPoints || 0

  return /iPad|iPhone|iPod/i.test(userAgent) || (platform === 'MacIntel' && maxTouchPoints > 1)
}

function isStandaloneDisplayMode(): boolean {
  const navigatorWithShare = navigator as NavigatorWithFileShare
  const isStandaloneApp = navigatorWithShare.standalone === true
  const matchesStandalone = window.matchMedia?.('(display-mode: standalone)').matches === true

  return isStandaloneApp || matchesStandalone
}

function shouldUseFileShareForDownload(): boolean {
  return isIosDevice() && isStandaloneDisplayMode()
}

async function shareImageFile(
  blob: Blob,
  filename: string
): Promise<ConversationImageDownloadResult> {
  const navigatorWithShare = navigator as NavigatorWithFileShare
  if (typeof File === 'undefined' || typeof navigatorWithShare.share !== 'function') {
    return { ok: false, error: 'file-share-unsupported' }
  }

  const file = new File([blob], filename, {
    type: blob.type || 'image/jpeg',
    lastModified: Date.now(),
  })
  const shareData: ShareData = {
    files: [file],
    title: filename,
  }

  if (
    typeof navigatorWithShare.canShare === 'function' &&
    !navigatorWithShare.canShare(shareData)
  ) {
    return { ok: false, error: 'file-share-unsupported' }
  }

  try {
    await navigatorWithShare.share(shareData)
    return { ok: true, method: 'file-share' }
  } catch {
    return { ok: false, error: 'file-share-failed' }
  }
}

// Where the server's own host has a screen, the server keeps the image in
// its downloads folder: the page's window cannot save a file itself.
export async function downloadConversationImage(
  blob: Blob,
  filename: string
): Promise<ConversationImageDownloadResult> {
  if (hostUi.available) {
    try {
      await saveOnHost(filename, blob)
      return { ok: true, method: 'download' }
    } catch {
      return { ok: false, error: 'download-failed' }
    }
  }
  if (shouldUseFileShareForDownload()) {
    return shareImageFile(blob, filename)
  }

  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')

  link.href = url
  link.download = filename
  link.rel = 'noopener'
  document.body.appendChild(link)
  link.click()
  link.remove()

  // Safari reads the blob URL asynchronously after link.click(); deferring
  // revocation keeps Safari from aborting the download with an empty file.
  setTimeout(() => URL.revokeObjectURL(url), 1000)
  return { ok: true, method: 'download' }
}

export async function copyConversationImage(blob: Blob): Promise<ConversationImageExportResult> {
  if (!navigator.clipboard?.write || typeof ClipboardItem === 'undefined') {
    return { ok: false, error: 'clipboard-unsupported' }
  }

  const mimeType = blob.type || 'image/jpeg'
  const clipboardItem = ClipboardItem as typeof ClipboardItem & {
    supports?: (type: string) => boolean
  }
  if (typeof clipboardItem.supports === 'function' && !clipboardItem.supports(mimeType)) {
    return { ok: false, error: 'clipboard-unsupported' }
  }

  try {
    await navigator.clipboard.write([
      new ClipboardItem({
        [mimeType]: blob,
      }),
    ])

    return { ok: true }
  } catch {
    return { ok: false, error: 'clipboard-write-failed' }
  }
}
