<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { Download, Loader2 } from '@/shared/icons'
import { MdPreview } from 'md-editor-v3'
import { markdownIcons } from '@/shared/icons/markdownIcons'
import MessageBubble from '@/components/chat/MessageBubble.vue'
import ModelAvatar from '@/components/chat/ModelAvatar.vue'
import type { AvatarItem, Message } from '@/features/chat'
import { useTheme } from '@/shared/composables/useTheme'
import { sanitizeMarkdownHtml } from '@/shared/lib/markdownSanitizer'

type LabRenderer =
  | 'solution-dummy-crop'
  | 'solution-drop-shadow'
  | 'html-to-image'
  | 'html-to-image-buffer'
  | 'modern-screenshot'
  | 'modern-screenshot-buffer'
  | 'modern-screenshot-inset'
  | 'modern-screenshot-gutter'
  | 'modern-screenshot-header-gap'
  | 'modern-screenshot-no-header-line'
  | 'modern-screenshot-block-md'
  | 'modern-screenshot-no-shadow'
  | 'modern-screenshot-drop-shadow'
  | 'modern-screenshot-pseudo-shadow'
  | 'modern-screenshot-canvas-shadow'
  | 'modern-screenshot-offscreen-dummy'
  | 'modern-screenshot-cropped-dummy'
  | 'modern-screenshot-visible-sentinel'
  | 'modern-screenshot-clipped-sentinel'
  | 'modern-screenshot-array-sentinel'
  | 'modern-screenshot-plain-first'
  | 'modern-screenshot-break-doing'
  | 'modern-screenshot-replace-doing'
  | 'modern-screenshot-svg'
  | 'html2canvas-pro'
type LabState = 'idle' | 'rendering' | 'success' | 'error'
type NakedCaseId =
  | 'naked-01-bg'
  | 'naked-02-text'
  | 'naked-03-shadow'
  | 'naked-04-time'
  | 'naked-05-tailwind-bg'
  | 'naked-06-header'
  | 'naked-07-two-bubbles'
  | 'naked-08-english-only'
  | 'naked-09-break-doing'
  | 'naked-10-md-shell'
  | 'naked-11-md-preview'
  | 'naked-12-message-bubble-one'
  | 'naked-13-message-bubble-two'
  | 'naked-14-message-bubble-array-sentinel'
  | 'naked-15-drop-shadow'
  | 'naked-16-pseudo-shadow'

interface LabRun {
  state: LabState
  message: string
  durationMs: number | null
}

interface LabRendererOption {
  id: LabRenderer
  label: string
  detail: string
}

interface NakedCase {
  id: NakedCaseId
  label: string
  detail: string
  showHeader?: boolean
  showText?: boolean
  showShadow?: boolean
  showTime?: boolean
  useTailwindBg?: boolean
  repeat?: number
  text?: string
  mdShell?: boolean
  mdPreview?: boolean
  messageBubble?: boolean
  arraySentinel?: boolean
  shadowMode?: 'box' | 'drop' | 'pseudo'
}

const { isDark } = useTheme()
const exportTargetRef = ref<HTMLElement | null>(null)
const nakedTargetRef = ref<HTMLElement | null>(null)
const activeRenderer = ref<LabRenderer | null>(null)
const activeNakedCaseId = ref<NakedCaseId>('naked-01-bg')
const bufferedCapture = ref(false)
const insetCapture = ref(false)
const gutterCapture = ref(false)
const headerGapCapture = ref(false)
const noHeaderLineCapture = ref(false)
const blockMdCapture = ref(false)
const noShadowCapture = ref(false)
const dropShadowCapture = ref(false)
const pseudoShadowCapture = ref(false)
const canvasShadowCapture = ref(false)
const offscreenDummyCapture = ref(false)
const croppedDummyCapture = ref(false)
const visibleSentinelCapture = ref(false)
const clippedSentinelCapture = ref(false)
const arraySentinelCapture = ref(false)
const plainFirstCapture = ref(false)
const breakDoingCapture = ref(false)
const replaceDoingCapture = ref(false)
const runs = ref<Record<LabRenderer, LabRun>>({
  'solution-dummy-crop': { state: 'idle', message: '未测试', durationMs: null },
  'solution-drop-shadow': { state: 'idle', message: '未测试', durationMs: null },
  'html-to-image': { state: 'idle', message: '未测试', durationMs: null },
  'html-to-image-buffer': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-buffer': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-inset': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-gutter': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-header-gap': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-no-header-line': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-block-md': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-no-shadow': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-drop-shadow': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-pseudo-shadow': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-canvas-shadow': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-offscreen-dummy': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-cropped-dummy': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-visible-sentinel': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-clipped-sentinel': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-array-sentinel': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-plain-first': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-break-doing': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-replace-doing': { state: 'idle', message: '未测试', durationMs: null },
  'modern-screenshot-svg': { state: 'idle', message: '未测试', durationMs: null },
  'html2canvas-pro': { state: 'idle', message: '未测试', durationMs: null },
})

const rendererOptions: LabRendererOption[] = [
  {
    id: 'solution-dummy-crop',
    label: '✅ 方案A: dummy 吸收 + 裁切',
    detail: '现行 workaround：真 box-shadow，dummy 吸收首击后裁掉。阴影 100% 原样',
  },
  {
    id: 'solution-drop-shadow',
    label: '✅ 方案B: drop-shadow（无 dummy）',
    detail: '导出期 box-shadow→单层 filter drop-shadow，绕开 bug。阴影肉眼无差但非逐像素一致',
  },
  {
    id: 'html-to-image',
    label: 'html-to-image',
    detail: '当前主功能使用的方案',
  },
  {
    id: 'html-to-image-buffer',
    label: 'html-to-image + buffer',
    detail: '只在截图时给消息行加外扩空间',
  },
  {
    id: 'modern-screenshot',
    label: 'modern-screenshot',
    detail: '同类 SVG foreignObject 路线',
  },
  {
    id: 'modern-screenshot-buffer',
    label: 'modern-screenshot + buffer',
    detail: '同一库，再给气泡阴影留边界余量',
  },
  {
    id: 'modern-screenshot-inset',
    label: 'modern-screenshot + inset',
    detail: '截图时把右对齐气泡向内收一点',
  },
  {
    id: 'modern-screenshot-gutter',
    label: 'modern-screenshot + gutter',
    detail: '截图根节点四周增加真实留白',
  },
  {
    id: 'modern-screenshot-header-gap',
    label: 'modern-screenshot + header gap',
    detail: '标题和第一条消息之间加真实间隔',
  },
  {
    id: 'modern-screenshot-no-header-line',
    label: 'modern-screenshot + no header line',
    detail: '隐藏标题下方边框线',
  },
  {
    id: 'modern-screenshot-block-md',
    label: 'modern-screenshot + block md',
    detail: '截图时把 user Markdown 容器改成普通 block',
  },
  {
    id: 'modern-screenshot-no-shadow',
    label: 'modern-screenshot + no shadow',
    detail: '截图时移除所有气泡阴影',
  },
  {
    id: 'modern-screenshot-drop-shadow',
    label: 'modern-screenshot + drop shadow',
    detail: '截图时把 box-shadow 换成 filter drop-shadow',
  },
  {
    id: 'modern-screenshot-pseudo-shadow',
    label: 'modern-screenshot + pseudo shadow',
    detail: '截图时用模糊底层重建阴影',
  },
  {
    id: 'modern-screenshot-canvas-shadow',
    label: 'modern-screenshot + canvas shadow',
    detail: '截图后按气泡矩形在 canvas 重画阴影',
  },
  {
    id: 'modern-screenshot-offscreen-dummy',
    label: 'modern-screenshot + offscreen dummy',
    detail: '画布外先渲染一个真实 user 气泡',
  },
  {
    id: 'modern-screenshot-cropped-dummy',
    label: 'modern-screenshot + cropped dummy',
    detail: '先把真实 dummy 截进去，再裁掉它',
  },
  {
    id: 'modern-screenshot-visible-sentinel',
    label: 'modern-screenshot + visible sentinel',
    detail: '在真实消息前放一个可见假气泡',
  },
  {
    id: 'modern-screenshot-clipped-sentinel',
    label: 'modern-screenshot + clipped sentinel',
    detail: '用 1px 裁剪假气泡消耗首个绘制',
  },
  {
    id: 'modern-screenshot-array-sentinel',
    label: 'modern-screenshot + array sentinel',
    detail: '把假气泡放进同一个 v-for 数组',
  },
  {
    id: 'modern-screenshot-plain-first',
    label: 'modern-screenshot + plain first',
    detail: '第一条改成纯手写气泡，不走 MdPreview',
  },
  {
    id: 'modern-screenshot-break-doing',
    label: 'modern-screenshot + break doing',
    detail: '在 you 和 doing 之间强制换行',
  },
  {
    id: 'modern-screenshot-replace-doing',
    label: 'modern-screenshot + replace doing',
    detail: '把 doing 替换成 typing',
  },
  {
    id: 'modern-screenshot-svg',
    label: 'modern-screenshot SVG',
    detail: '下载 foreignObject SVG 本体，不转 canvas',
  },
  {
    id: 'html2canvas-pro',
    label: 'html2canvas-pro',
    detail: '走 CSS 解析和 Canvas 绘制路线',
  },
]

const conversationAvatars: AvatarItem[] = [{ type: 'model', id: 'gpt-4o' }]
const conversationTitle = 'Safari 阴影实测对话'
const baseTimestamp = new Date('2026-06-18T10:30:00+08:00').getTime()
const repeatedUserContent =
  '同一条用户消息用来排查 Safari 硬边。How are you doing today? What is up? 右侧阴影和底部阴影应该保持自然。'
const englishOnlyContent =
  'How are you doing today? What is up? The right shadow and bottom shadow should stay natural.'
const sentinelMessage: Message = {
  id: 'lab-user-sentinel',
  conversationId: 'lab-conversation',
  role: 'user',
  content: repeatedUserContent,
  timestamp: baseTimestamp - 60_000,
  status: 'sent',
}

const nakedCases: NakedCase[] = [
  {
    id: 'naked-01-bg',
    label: '01 bg only',
    detail: '只有右对齐圆角背景，没有文字和阴影',
  },
  {
    id: 'naked-02-text',
    label: '02 + text',
    detail: '加入同一段文字，不加阴影',
    showText: true,
  },
  {
    id: 'naked-03-shadow',
    label: '03 + shadow',
    detail: '加入原始 shadow-sm 阴影',
    showText: true,
    showShadow: true,
  },
  {
    id: 'naked-04-time',
    label: '04 + time',
    detail: '加入时间戳',
    showText: true,
    showShadow: true,
    showTime: true,
  },
  {
    id: 'naked-05-tailwind-bg',
    label: '05 + Tailwind bg',
    detail: '背景改成 bg-primary/10 这条真实样式',
    showText: true,
    showShadow: true,
    showTime: true,
    useTailwindBg: true,
  },
  {
    id: 'naked-06-header',
    label: '06 + header',
    detail: '加入标题区域',
    showHeader: true,
    showText: true,
    showShadow: true,
    showTime: true,
    useTailwindBg: true,
  },
  {
    id: 'naked-07-two-bubbles',
    label: '07 two bubbles',
    detail: '两个完全相同的裸气泡',
    showHeader: true,
    showText: true,
    showShadow: true,
    showTime: true,
    useTailwindBg: true,
    repeat: 2,
  },
  {
    id: 'naked-08-english-only',
    label: '08 English only',
    detail: '只保留英文文本',
    showHeader: true,
    showText: true,
    showShadow: true,
    showTime: true,
    useTailwindBg: true,
    text: englishOnlyContent,
  },
  {
    id: 'naked-09-break-doing',
    label: '09 break doing',
    detail: '在 you 和 doing 之间换行',
    showHeader: true,
    showText: true,
    showShadow: true,
    showTime: true,
    useTailwindBg: true,
    text: repeatedUserContent.replace('you doing', 'you  \ndoing'),
  },
  {
    id: 'naked-10-md-shell',
    label: '10 md shell',
    detail: '手写 md-editor 外壳类名',
    showHeader: true,
    showText: true,
    showShadow: true,
    showTime: true,
    useTailwindBg: true,
    mdShell: true,
  },
  {
    id: 'naked-11-md-preview',
    label: '11 real MdPreview',
    detail: '手写气泡里放真实 MdPreview 组件',
    showHeader: true,
    showText: true,
    showShadow: true,
    showTime: true,
    useTailwindBg: true,
    mdPreview: true,
  },
  {
    id: 'naked-12-message-bubble-one',
    label: '12 MessageBubble one',
    detail: '只有一条真实 MessageBubble',
    showHeader: true,
    messageBubble: true,
  },
  {
    id: 'naked-13-message-bubble-two',
    label: '13 MessageBubble two',
    detail: '两条完全相同的真实 MessageBubble',
    showHeader: true,
    repeat: 2,
    messageBubble: true,
  },
  {
    id: 'naked-14-message-bubble-array-sentinel',
    label: '14 array sentinel',
    detail: 'dummy 和真实第一条一起走同一个 v-for',
    showHeader: true,
    repeat: 2,
    messageBubble: true,
    arraySentinel: true,
  },
  {
    id: 'naked-15-drop-shadow',
    label: '15 drop-shadow',
    detail: '不用 box-shadow，改用 filter drop-shadow',
    showHeader: true,
    showText: true,
    showShadow: true,
    showTime: true,
    useTailwindBg: true,
    shadowMode: 'drop',
  },
  {
    id: 'naked-16-pseudo-shadow',
    label: '16 pseudo shadow',
    detail: '不用 box-shadow，改用模糊底层',
    showHeader: true,
    showText: true,
    showShadow: true,
    showTime: true,
    useTailwindBg: true,
    shadowMode: 'pseudo',
  },
]

const messages: Message[] = [
  {
    id: 'lab-user-repeat-1',
    conversationId: 'lab-conversation',
    role: 'user',
    content: repeatedUserContent,
    timestamp: baseTimestamp,
    status: 'sent',
  },
  {
    id: 'lab-assistant-after-repeat-1',
    conversationId: 'lab-conversation',
    role: 'assistant',
    model: 'gpt-4o',
    content:
      '我这边正常。这个测试重点看两件事：第一，assistant 气泡左侧阴影是否完整；第二，英文单词间距是否保持正常，比如 `you doing` 不能变成 `youdoing`。',
    timestamp: baseTimestamp + 60_000,
    status: 'sent',
  },
  {
    id: 'lab-user-repeat-2',
    conversationId: 'lab-conversation',
    role: 'user',
    content: repeatedUserContent,
    timestamp: baseTimestamp + 120_000,
    status: 'sent',
  },
  {
    id: 'lab-user-repeat-3',
    conversationId: 'lab-conversation',
    role: 'user',
    content: repeatedUserContent,
    timestamp: baseTimestamp + 180_000,
    status: 'sent',
  },
  {
    id: 'lab-assistant-markdown',
    conversationId: 'lab-conversation',
    role: 'assistant',
    model: 'gpt-4o',
    content:
      '下面是 Markdown 内容，用来检查渲染库是否会破坏排版：\n\n1. Preserve spaces between words.\n2. Keep bubble shadow natural.\n3. Keep the header in the final JPG.\n\n```ts\nconst phrase = "How are you doing today?";\n```',
    timestamp: baseTimestamp + 240_000,
    status: 'sent',
  },
  {
    id: 'lab-user-repeat-4',
    conversationId: 'lab-conversation',
    role: 'user',
    content: repeatedUserContent,
    timestamp: baseTimestamp + 300_000,
    status: 'sent',
  },
  {
    id: 'lab-assistant-short',
    conversationId: 'lab-conversation',
    role: 'assistant',
    model: 'gpt-4o',
    content: '短回复只用来改变下一条 user 气泡的上下文位置。',
    timestamp: baseTimestamp + 360_000,
    status: 'sent',
  },
  {
    id: 'lab-user-repeat-5',
    conversationId: 'lab-conversation',
    role: 'user',
    content: repeatedUserContent,
    timestamp: baseTimestamp + 420_000,
    status: 'sent',
  },
  {
    id: 'lab-user-repeat-6',
    conversationId: 'lab-conversation',
    role: 'user',
    content: repeatedUserContent,
    timestamp: baseTimestamp + 480_000,
    status: 'sent',
  },
  {
    id: 'lab-assistant-final',
    conversationId: 'lab-conversation',
    role: 'assistant',
    model: 'gpt-4o',
    content: '最后再接一条 assistant，方便看前后邻居变化后阴影有没有变。',
    timestamp: baseTimestamp + 540_000,
    status: 'sent',
  },
  {
    id: 'lab-user-repeat-7',
    conversationId: 'lab-conversation',
    role: 'user',
    content: repeatedUserContent,
    timestamp: baseTimestamp + 600_000,
    status: 'sent',
  },
]

const displayMessages = computed(() => {
  const next = messages.map((message) => ({ ...message }))
  if (arraySentinelCapture.value) {
    next.unshift({ ...sentinelMessage })
  }
  const first = next[0]
  if (first && breakDoingCapture.value) {
    first.content = repeatedUserContent.replace('you doing', 'you  \ndoing')
  }
  if (first && replaceDoingCapture.value) {
    first.content = repeatedUserContent.replace('doing', 'typing')
  }
  return next
})

const activeNakedCase = computed(() => {
  const found = nakedCases.find((item) => item.id === activeNakedCaseId.value) ?? nakedCases[0]
  if (!found) throw new Error('nakedCases must not be empty')
  return found
})

const targetClass = computed(() => [
  'screenshot-lab-export-root',
  'chat-share-export-root',
  'space-y-6',
  'is-share-exporting',
  bufferedCapture.value ? 'screenshot-lab-export-root--buffered' : '',
  insetCapture.value ? 'screenshot-lab-export-root--inset' : '',
  gutterCapture.value ? 'screenshot-lab-export-root--gutter' : '',
  headerGapCapture.value ? 'screenshot-lab-export-root--header-gap' : '',
  noHeaderLineCapture.value ? 'screenshot-lab-export-root--no-header-line' : '',
  blockMdCapture.value ? 'screenshot-lab-export-root--block-md' : '',
  noShadowCapture.value ? 'screenshot-lab-export-root--no-shadow' : '',
  dropShadowCapture.value ? 'screenshot-lab-export-root--drop-shadow' : '',
  pseudoShadowCapture.value ? 'screenshot-lab-export-root--pseudo-shadow' : '',
  canvasShadowCapture.value ? 'screenshot-lab-export-root--canvas-shadow' : '',
  offscreenDummyCapture.value ? 'screenshot-lab-export-root--offscreen-dummy' : '',
  croppedDummyCapture.value ? 'screenshot-lab-export-root--cropped-dummy' : '',
  clippedSentinelCapture.value ? 'screenshot-lab-export-root--clipped-sentinel' : '',
])

function updateRun(id: LabRenderer, patch: Partial<LabRun>) {
  runs.value = {
    ...runs.value,
    [id]: {
      ...runs.value[id],
      ...patch,
    },
  }
}

function dataUrlToBlob(dataUrl: string): Promise<Blob> {
  return fetch(dataUrl).then((response) => response.blob())
}

function canvasToJpegBlob(canvas: HTMLCanvasElement, quality = 0.92): Promise<Blob> {
  return new Promise((resolve, reject) => {
    canvas.toBlob(
      (blob) => {
        if (blob && blob.size > 0) {
          resolve(blob)
          return
        }
        reject(new Error('Canvas did not produce a JPG blob.'))
      },
      'image/jpeg',
      quality
    )
  })
}

function downloadBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')

  link.href = url
  link.download = filename
  link.rel = 'noopener'
  document.body.appendChild(link)
  link.click()
  link.remove()

  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

function collectBubbleRects(node: HTMLElement) {
  const rootRect = node.getBoundingClientRect()

  return Array.from(node.querySelectorAll<HTMLElement>('.chat-share-message-row .shadow-sm')).map(
    (bubble) => {
      const row = bubble.closest<HTMLElement>('.chat-share-message-row')
      const rect = bubble.getBoundingClientRect()
      return {
        role: row?.dataset.role === 'user' ? 'user' : 'assistant',
        x: rect.left - rootRect.left,
        y: rect.top - rootRect.top,
        width: rect.width,
        height: rect.height,
      }
    }
  )
}

function drawRoundRect(
  context: CanvasRenderingContext2D,
  x: number,
  y: number,
  width: number,
  height: number,
  radius: number
) {
  const r = Math.min(radius, width / 2, height / 2)
  context.beginPath()
  context.moveTo(x + r, y)
  context.lineTo(x + width - r, y)
  context.quadraticCurveTo(x + width, y, x + width, y + r)
  context.lineTo(x + width, y + height - r)
  context.quadraticCurveTo(x + width, y + height, x + width - r, y + height)
  context.lineTo(x + r, y + height)
  context.quadraticCurveTo(x, y + height, x, y + height - r)
  context.lineTo(x, y + r)
  context.quadraticCurveTo(x, y, x + r, y)
  context.closePath()
}

async function renderWithHtmlToImage(node: HTMLElement): Promise<Blob> {
  const { toJpeg } = await import('html-to-image')
  const dataUrl = await toJpeg(node, {
    backgroundColor: '#ffffff',
    cacheBust: true,
    pixelRatio: 2,
    quality: 0.92,
  })
  return dataUrlToBlob(dataUrl)
}

async function renderWithModernScreenshot(node: HTMLElement): Promise<Blob> {
  const { domToJpeg } = await import('modern-screenshot')
  const dataUrl = await domToJpeg(node, {
    backgroundColor: '#ffffff',
    quality: 0.92,
    scale: 2,
  })
  return dataUrlToBlob(dataUrl)
}

async function renderWithModernCroppedDummy(node: HTMLElement): Promise<Blob> {
  const dummy = node.querySelector<HTMLElement>('[data-cropped-dummy="true"]')
  if (!dummy) {
    throw new Error('Cropped dummy node is missing.')
  }

  const scale = 2
  const rootRect = node.getBoundingClientRect()
  const dummyRect = dummy.getBoundingClientRect()
  const nextElement =
    dummy.nextElementSibling instanceof HTMLElement ? dummy.nextElementSibling : null
  const paddingTop = parseFloat(getComputedStyle(node).paddingTop) || 0
  const cropTop = Math.max(
    0,
    (nextElement?.getBoundingClientRect().top ?? dummyRect.bottom) - rootRect.top
  )
  const { domToCanvas } = await import('modern-screenshot')
  const fullCanvas = await domToCanvas(node, {
    backgroundColor: '#ffffff',
    scale,
  })
  const cropTopPx = Math.round(cropTop * scale)
  const paddingTopPx = Math.round(paddingTop * scale)
  const canvas = document.createElement('canvas')
  canvas.width = fullCanvas.width
  canvas.height = Math.max(1, fullCanvas.height - cropTopPx + paddingTopPx)
  const context = canvas.getContext('2d')
  if (!context) {
    throw new Error('Canvas context is unavailable.')
  }

  context.fillStyle = '#ffffff'
  context.fillRect(0, 0, canvas.width, canvas.height)
  context.drawImage(
    fullCanvas,
    0,
    cropTopPx,
    fullCanvas.width,
    fullCanvas.height - cropTopPx,
    0,
    paddingTopPx,
    fullCanvas.width,
    fullCanvas.height - cropTopPx
  )

  return canvasToJpegBlob(canvas)
}

async function renderWithModernCanvasShadow(node: HTMLElement): Promise<Blob> {
  const scale = 2
  const bubbleRects = collectBubbleRects(node)
  const { domToCanvas } = await import('modern-screenshot')
  const contentCanvas = await domToCanvas(node, {
    backgroundColor: null,
    scale,
  })
  const canvas = document.createElement('canvas')
  canvas.width = contentCanvas.width
  canvas.height = contentCanvas.height
  const context = canvas.getContext('2d')
  if (!context) {
    throw new Error('Canvas context is unavailable.')
  }

  context.fillStyle = '#ffffff'
  context.fillRect(0, 0, canvas.width, canvas.height)
  context.save()
  context.scale(scale, scale)
  for (const rect of bubbleRects) {
    context.save()
    context.shadowColor = 'rgba(0, 0, 0, 0.08)'
    context.shadowBlur = 6
    context.shadowOffsetX = 0
    context.shadowOffsetY = 1.5
    context.fillStyle = 'rgba(0, 0, 0, 0.04)'
    drawRoundRect(context, rect.x, rect.y, rect.width, rect.height, 16)
    context.fill()
    context.restore()
  }
  context.restore()
  context.drawImage(contentCanvas, 0, 0)

  return canvasToJpegBlob(canvas)
}

async function renderWithModernSvg(node: HTMLElement): Promise<Blob> {
  const { domToSvg } = await import('modern-screenshot')
  const dataUrl = await domToSvg(node, {
    backgroundColor: '#ffffff',
    scale: 2,
  })
  return dataUrlToBlob(dataUrl)
}

async function renderWithHtml2CanvasPro(node: HTMLElement): Promise<Blob> {
  const { default: html2canvas } = await import('html2canvas-pro')
  const canvas = await html2canvas(node, {
    backgroundColor: '#ffffff',
    logging: false,
    scale: 2,
    useCORS: true,
  })
  return canvasToJpegBlob(canvas)
}

async function runRenderer(id: LabRenderer) {
  const node = exportTargetRef.value
  if (!node) return

  activeRenderer.value = id
  bufferedCapture.value = id === 'html-to-image-buffer' || id === 'modern-screenshot-buffer'
  insetCapture.value = id === 'modern-screenshot-inset'
  gutterCapture.value = id === 'modern-screenshot-gutter'
  headerGapCapture.value = id === 'modern-screenshot-header-gap'
  noHeaderLineCapture.value = id === 'modern-screenshot-no-header-line'
  blockMdCapture.value = id === 'modern-screenshot-block-md'
  noShadowCapture.value = id === 'modern-screenshot-no-shadow'
  dropShadowCapture.value = id === 'modern-screenshot-drop-shadow' || id === 'solution-drop-shadow'
  pseudoShadowCapture.value = id === 'modern-screenshot-pseudo-shadow'
  canvasShadowCapture.value = id === 'modern-screenshot-canvas-shadow'
  offscreenDummyCapture.value = id === 'modern-screenshot-offscreen-dummy'
  croppedDummyCapture.value =
    id === 'modern-screenshot-cropped-dummy' || id === 'solution-dummy-crop'
  visibleSentinelCapture.value = id === 'modern-screenshot-visible-sentinel'
  clippedSentinelCapture.value = id === 'modern-screenshot-clipped-sentinel'
  arraySentinelCapture.value = id === 'modern-screenshot-array-sentinel'
  plainFirstCapture.value = id === 'modern-screenshot-plain-first'
  breakDoingCapture.value = id === 'modern-screenshot-break-doing'
  replaceDoingCapture.value = id === 'modern-screenshot-replace-doing'
  updateRun(id, { state: 'rendering', message: '生成中...', durationMs: null })

  await nextTick()
  const startedAt = performance.now()

  try {
    const blob =
      id === 'modern-screenshot-svg'
        ? await renderWithModernSvg(node)
        : id === 'html2canvas-pro'
          ? await renderWithHtml2CanvasPro(node)
          : id === 'modern-screenshot-canvas-shadow'
            ? await renderWithModernCanvasShadow(node)
            : id === 'modern-screenshot-cropped-dummy' || id === 'solution-dummy-crop'
              ? await renderWithModernCroppedDummy(node)
              : id === 'html-to-image' || id === 'html-to-image-buffer'
                ? await renderWithHtmlToImage(node)
                : await renderWithModernScreenshot(node)

    const durationMs = Math.round(performance.now() - startedAt)
    const extension = id === 'modern-screenshot-svg' ? 'svg' : 'jpg'
    downloadBlob(blob, `screenshot-lab-${id}.${extension}`)
    updateRun(id, {
      state: 'success',
      message: `已下载 JPG，${Math.round(blob.size / 1024)} KB`,
      durationMs,
    })
  } catch (error) {
    const durationMs = Math.round(performance.now() - startedAt)
    const message = error instanceof Error ? error.message : '未知错误'
    updateRun(id, { state: 'error', message, durationMs })
  } finally {
    bufferedCapture.value = false
    insetCapture.value = false
    gutterCapture.value = false
    headerGapCapture.value = false
    noHeaderLineCapture.value = false
    blockMdCapture.value = false
    noShadowCapture.value = false
    dropShadowCapture.value = false
    pseudoShadowCapture.value = false
    canvasShadowCapture.value = false
    offscreenDummyCapture.value = false
    croppedDummyCapture.value = false
    visibleSentinelCapture.value = false
    clippedSentinelCapture.value = false
    arraySentinelCapture.value = false
    plainFirstCapture.value = false
    breakDoingCapture.value = false
    replaceDoingCapture.value = false
    activeRenderer.value = null
  }
}

async function runNakedCase(id: NakedCaseId) {
  const node = nakedTargetRef.value
  if (!node) return

  activeNakedCaseId.value = id
  await nextTick()

  const blob = await renderWithModernScreenshot(node)
  downloadBlob(blob, `screenshot-lab-${id}.jpg`)
}

function formatTime(timestamp: number): string {
  return new Date(timestamp).toLocaleTimeString([], {
    hour: '2-digit',
    minute: '2-digit',
  })
}

// TEMP DEBUG: real-Safari self-capture. Open /dev/screenshot-lab#autocap=drop to
// render the REAL export node with a renderer and POST the PNG to a local collector.
async function autoCapture() {
  const m = location.hash.match(/autocap=([a-z-]+)/)
  if (!m) return
  const id = `solution-${m[1]}` as LabRenderer
  await nextTick()
  await new Promise((r) => requestAnimationFrame(() => r(null)))
  // mirror runRenderer's capture flags for the two solution variants
  dropShadowCapture.value = id === 'solution-drop-shadow'
  croppedDummyCapture.value = id === 'solution-dummy-crop'
  await nextTick()
  const node = exportTargetRef.value
  if (!node) return
  try {
    const blob =
      id === 'solution-dummy-crop'
        ? await renderWithModernCroppedDummy(node)
        : await renderWithModernScreenshot(node)
    const dataUrl = await new Promise<string>((res) => {
      const reader = new FileReader()
      reader.onload = () => res(reader.result as string)
      reader.readAsDataURL(blob)
    })
    await fetch('http://localhost:4877/collect', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ua: navigator.userAgent, which: m[1], report: 'ok', png: dataUrl }),
    })
  } finally {
    dropShadowCapture.value = false
    croppedDummyCapture.value = false
  }
}
onMounted(() => {
  void autoCapture()
})

function nakedBubbleClass(item: NakedCase) {
  const shadowMode = item.shadowMode ?? 'box'

  return [
    'screenshot-lab-naked-bubble',
    item.showShadow && shadowMode === 'box' ? 'screenshot-lab-naked-bubble--shadow' : '',
    item.showShadow && shadowMode === 'drop' ? 'screenshot-lab-naked-bubble--drop-shadow' : '',
    item.showShadow && shadowMode === 'pseudo' ? 'screenshot-lab-naked-bubble--pseudo-shadow' : '',
    item.useTailwindBg ? 'bg-primary/10 dark:bg-primary/20' : '',
  ]
}

function nakedTextFor(item: NakedCase) {
  return item.text ?? repeatedUserContent
}

function nakedMessageFor(item: NakedCase, index: number): Message {
  if (item.arraySentinel && index === 1) {
    return { ...sentinelMessage, id: 'naked-array-sentinel' }
  }

  const firstMessage = messages[0]
  if (!firstMessage) return { ...sentinelMessage, id: `naked-message-${index}` }
  return {
    ...firstMessage,
    id: `naked-message-${index}`,
    timestamp: baseTimestamp + (index - 1) * 60_000,
  }
}
</script>

<template>
  <main class="h-full overflow-y-auto bg-muted/50 px-4 py-6 text-foreground md:px-8">
    <div class="mx-auto flex w-full max-w-6xl flex-col gap-5 pb-10">
      <section class="flex flex-col gap-3 md:flex-row md:items-end md:justify-between">
        <div>
          <p class="text-xs font-medium uppercase tracking-[0.16em] text-muted-foreground">
            Screenshot Lab
          </p>
          <h1 class="mt-1 text-2xl font-semibold">聊天长图截图实测</h1>
          <p class="mt-2 max-w-2xl text-sm leading-6 text-muted-foreground">
            用 Safari 和 Chrome 分别点下面的按钮，重点看用户气泡和 assistant
            气泡的阴影边缘，以及英文空格和 Markdown 排版。
          </p>
        </div>
        <div
          class="rounded-lg border border-border/60 bg-background px-3 py-2 text-xs text-muted-foreground"
        >
          JPG quality 0.92 · scale 2
        </div>
      </section>

      <section class="grid gap-4 lg:grid-cols-[18rem_minmax(0,1fr)]">
        <aside class="space-y-3 lg:sticky lg:top-6 lg:max-h-[calc(100dvh-3rem)] lg:overflow-y-auto">
          <button
            v-for="option in rendererOptions"
            :key="option.id"
            type="button"
            class="flex w-full items-center justify-between gap-3 rounded-lg border border-border/60 bg-background px-3 py-3 text-left transition-colors duration-150 hover:bg-muted/40 disabled:cursor-wait disabled:opacity-70"
            :disabled="activeRenderer !== null"
            @click="runRenderer(option.id)"
          >
            <span class="min-w-0">
              <span class="block text-sm font-medium text-foreground">{{ option.label }}</span>
              <span class="mt-1 block text-xs leading-5 text-muted-foreground">
                {{ option.detail }}
              </span>
              <span
                class="mt-2 block text-xs leading-5"
                :class="
                  runs[option.id].state === 'error' ? 'text-destructive' : 'text-muted-foreground'
                "
              >
                {{ runs[option.id].message }}
                <template v-if="runs[option.id].durationMs !== null">
                  · {{ runs[option.id].durationMs }} ms
                </template>
              </span>
            </span>
            <Loader2
              v-if="activeRenderer === option.id"
              class="h-4 w-4 shrink-0 animate-spin text-muted-foreground"
            />
            <Download v-else class="h-4 w-4 shrink-0 text-muted-foreground" />
          </button>
        </aside>

        <section class="overflow-hidden rounded-xl border border-border/60 bg-background shadow-sm">
          <div class="border-b border-border/50 px-4 py-3 text-sm font-medium">导出目标 DOM</div>
          <div class="overflow-auto bg-muted/30 p-4 md:p-6">
            <div ref="exportTargetRef" :class="targetClass">
              <div
                v-if="croppedDummyCapture"
                class="screenshot-lab-cropped-dummy"
                data-cropped-dummy="true"
                aria-hidden="true"
              >
                <div class="chat-share-message-row" data-role="user">
                  <MessageBubble :message="sentinelMessage" />
                </div>
              </div>

              <div class="chat-share-export-header">
                <div
                  class="chat-share-export-title-chip flex h-9 min-w-0 items-center gap-1.5 rounded-full pl-1 pr-3"
                >
                  <ModelAvatar :avatars="conversationAvatars" size="md" class="shrink-0" />
                  <h3 class="truncate text-sm font-semibold text-foreground">
                    {{ conversationTitle }}
                  </h3>
                </div>
              </div>

              <div
                v-if="offscreenDummyCapture"
                class="chat-share-message-row screenshot-lab-offscreen-dummy"
                data-role="user"
                aria-hidden="true"
              >
                <MessageBubble :message="sentinelMessage" />
              </div>

              <div
                v-if="visibleSentinelCapture || clippedSentinelCapture"
                class="chat-share-message-row screenshot-lab-sentinel-row"
                data-role="user"
              >
                <MessageBubble :message="sentinelMessage" />
              </div>

              <div
                v-for="(message, index) in displayMessages"
                :key="message.id"
                class="chat-share-message-row"
                :data-role="message.role"
              >
                <div v-if="index === 0 && plainFirstCapture" class="flex w-full flex-col items-end">
                  <div class="flex max-w-[95%] items-end justify-end gap-2 md:max-w-[90%]">
                    <div
                      class="relative max-w-full rounded-2xl rounded-tr-sm border border-border/50 bg-primary/10 px-4 py-3 text-sm text-foreground shadow-sm dark:bg-primary/20"
                    >
                      <p class="screenshot-lab-plain-text">
                        {{ message.content }}
                      </p>
                      <div
                        class="mt-1 select-none text-right text-[10px] text-muted-foreground opacity-70"
                      >
                        {{ formatTime(message.timestamp) }}
                      </div>
                    </div>
                  </div>
                </div>
                <MessageBubble
                  v-else
                  :message="message"
                  :hide-label="
                    message.role === 'assistant' &&
                    index > 0 &&
                    displayMessages[index - 1]?.role === 'assistant'
                  "
                />
              </div>
            </div>
          </div>
        </section>
      </section>

      <section class="grid gap-4 lg:grid-cols-[18rem_minmax(0,1fr)]">
        <aside class="space-y-2 lg:sticky lg:top-6 lg:max-h-[calc(100dvh-3rem)] lg:overflow-y-auto">
          <div class="px-1 pb-1 text-xs font-medium text-muted-foreground">Naked stack</div>
          <button
            v-for="item in nakedCases"
            :key="item.id"
            type="button"
            class="flex w-full flex-col rounded-lg border border-border/60 bg-background px-3 py-2 text-left transition-colors duration-150 hover:bg-muted/40"
            :class="activeNakedCaseId === item.id ? 'border-primary/60' : ''"
            @click="runNakedCase(item.id)"
          >
            <span class="text-sm font-medium text-foreground">{{ item.label }}</span>
            <span class="mt-1 text-xs leading-5 text-muted-foreground">{{ item.detail }}</span>
          </button>
        </aside>

        <section class="overflow-hidden rounded-xl border border-border/60 bg-background shadow-sm">
          <div class="border-b border-border/50 px-4 py-3 text-sm font-medium">最小裸 DOM 目标</div>
          <div class="overflow-auto bg-muted/30 p-4 md:p-6">
            <div ref="nakedTargetRef" class="screenshot-lab-naked-export">
              <div v-if="activeNakedCase.showHeader" class="screenshot-lab-naked-header">
                <span class="screenshot-lab-naked-header-dot"></span>
                <span>{{ conversationTitle }}</span>
              </div>

              <div
                v-for="index in activeNakedCase.repeat ?? 1"
                :key="index"
                class="screenshot-lab-naked-row"
              >
                <MessageBubble
                  v-if="activeNakedCase.messageBubble"
                  :message="nakedMessageFor(activeNakedCase, index)"
                />
                <div v-else :class="nakedBubbleClass(activeNakedCase)">
                  <template v-if="activeNakedCase.showText">
                    <div v-if="activeNakedCase.mdShell" class="md-editor md-editor-previewOnly">
                      <div class="md-editor-preview default-theme md-editor-scrn">
                        <p class="screenshot-lab-naked-text">
                          {{ nakedTextFor(activeNakedCase) }}
                        </p>
                      </div>
                    </div>
                    <div v-else-if="activeNakedCase.mdPreview" class="screenshot-lab-naked-md">
                      <MdPreview
                        :editor-id="`naked-preview-${activeNakedCase.id}-${index}`"
                        :model-value="nakedTextFor(activeNakedCase)"
                        :sanitize="sanitizeMarkdownHtml"
                        :theme="isDark ? 'dark' : 'light'"
                        language="zh-CN"
                        :show-code-row-number="true"
                        code-theme="github"
                        preview-theme="default"
                        :custom-icon="markdownIcons"
                        :code-foldable="false"
                      />
                    </div>
                    <p v-else class="screenshot-lab-naked-text">
                      {{ nakedTextFor(activeNakedCase) }}
                    </p>
                  </template>
                  <div v-if="activeNakedCase.showTime" class="screenshot-lab-naked-time">
                    {{ formatTime(baseTimestamp + (index - 1) * 60_000) }}
                  </div>
                </div>
              </div>
            </div>
          </div>
        </section>
      </section>
    </div>
  </main>
</template>

<style scoped>
.screenshot-lab-export-root {
  box-sizing: border-box;
  width: min(100%, 760px);
  margin: 0 auto;
  overflow: visible;
  padding: 1.25rem 1.5rem 1.5rem;
  background: hsl(var(--background));
}

.screenshot-lab-export-root .chat-share-export-header {
  display: flex;
  min-height: 3rem;
  align-items: center;
  justify-content: flex-start;
  margin: -0.25rem 0 -0.125rem;
}

.screenshot-lab-export-root .chat-share-export-title-chip {
  max-width: min(100%, 28rem);
  border: 1px solid hsl(var(--border) / 0.45);
  background: hsl(var(--background));
  color: hsl(var(--foreground));
  box-shadow: 0 1px 2px hsl(var(--foreground) / 0.08);
}

.screenshot-lab-export-root .chat-share-message-row {
  display: block;
  overflow: visible;
}

.screenshot-lab-export-root--buffered .chat-share-message-row {
  margin: -0.375rem -0.75rem;
  padding: 0.375rem 0.75rem;
}

.screenshot-lab-export-root--inset .chat-share-message-row[data-role='user'] {
  padding-right: 0.5rem;
}

.screenshot-lab-export-root--inset .chat-share-message-row[data-role='assistant'] {
  padding-left: 0.5rem;
}

.screenshot-lab-export-root--gutter {
  padding: 1.75rem 2.25rem 2rem;
}

.screenshot-lab-export-root--header-gap .chat-share-export-header {
  margin-bottom: 1rem;
}

.screenshot-lab-export-root--no-header-line .chat-share-export-header {
  border-bottom-color: transparent;
}

.screenshot-lab-export-root--block-md .chat-share-message-row[data-role='user'] :deep(.md-editor),
.screenshot-lab-export-root--block-md
  .chat-share-message-row[data-role='user']
  :deep(.md-editor-preview) {
  display: block !important;
}

.screenshot-lab-export-root--no-shadow :deep(.shadow-sm) {
  box-shadow: none !important;
}

/* Single-layer drop-shadow tuned to match the real shadow-sm falloff on real
 * Safari (mean per-pixel Δ≈0.5/255 vs native box-shadow). drop-shadow uses a
 * different WebKit paint path that avoids the first-box-shadow rasterization bug. */
.screenshot-lab-export-root--drop-shadow :deep(.shadow-sm) {
  box-shadow: none !important;
  filter: drop-shadow(0 1px 2px rgb(0 0 0 / 0.16));
}

.screenshot-lab-export-root--pseudo-shadow :deep(.shadow-sm) {
  z-index: 0;
  box-shadow: none !important;
  isolation: isolate;
}

.screenshot-lab-export-root--pseudo-shadow
  .chat-share-message-row[data-role='user']
  :deep(.shadow-sm) {
  background: rgb(226 226 244) !important;
}

.screenshot-lab-export-root--pseudo-shadow
  .chat-share-message-row[data-role='assistant']
  :deep(.shadow-sm) {
  background: rgb(232 235 237) !important;
}

.screenshot-lab-export-root--pseudo-shadow :deep(.shadow-sm)::before {
  content: '';
  position: absolute;
  right: 1.75rem;
  bottom: -0.125rem;
  left: 1.75rem;
  height: 0.375rem;
  z-index: -1;
  border-radius: 9999px;
  background: rgb(0 0 0 / 0.08);
  filter: blur(4px);
  transform: translateY(1px);
  pointer-events: none;
}

.screenshot-lab-export-root--canvas-shadow {
  background: transparent;
}

.screenshot-lab-export-root--canvas-shadow :deep(.shadow-sm) {
  box-shadow: none !important;
}

.screenshot-lab-export-root--canvas-shadow
  .chat-share-message-row[data-role='user']
  :deep(.shadow-sm) {
  background: rgb(226 226 244) !important;
}

.screenshot-lab-export-root--canvas-shadow
  .chat-share-message-row[data-role='assistant']
  :deep(.shadow-sm) {
  background: rgb(232 235 237) !important;
}

.screenshot-lab-export-root--offscreen-dummy {
  position: relative;
}

.screenshot-lab-offscreen-dummy {
  position: absolute !important;
  top: 4.75rem;
  left: -64rem;
  width: 44rem;
  pointer-events: none;
}

.screenshot-lab-export-root--cropped-dummy {
  overflow: visible;
}

.screenshot-lab-cropped-dummy {
  margin-bottom: 1.5rem;
  pointer-events: none;
}

.screenshot-lab-export-root--clipped-sentinel .screenshot-lab-sentinel-row {
  height: 1px;
  margin-bottom: -1px;
  overflow: hidden;
}

.screenshot-lab-plain-text {
  margin: 0;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
}

.screenshot-lab-naked-export {
  box-sizing: border-box;
  width: min(100%, 760px);
  margin: 0 auto;
  overflow: visible;
  padding: 1.25rem 1.5rem 1.5rem;
  background: hsl(var(--background));
}

.screenshot-lab-naked-header {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  border-bottom: 1px solid hsl(var(--border) / 0.4);
  padding-bottom: 0.75rem;
  font-size: 0.875rem;
  font-weight: 600;
  color: hsl(var(--foreground));
}

.screenshot-lab-naked-header-dot {
  width: 1.75rem;
  height: 1.75rem;
  border-radius: 9999px;
  background: hsl(var(--primary) / 0.16);
  border: 1px solid hsl(var(--border) / 0.5);
}

.screenshot-lab-naked-row {
  display: flex;
  justify-content: flex-end;
  overflow: visible;
  margin: 1.5rem -0.75rem 0;
  padding: 0.375rem 0.75rem;
}

.screenshot-lab-naked-row:first-child {
  margin-top: 0;
}

.screenshot-lab-naked-header + .screenshot-lab-naked-row {
  margin-top: 1.5rem;
}

.screenshot-lab-naked-bubble {
  position: relative;
  box-sizing: border-box;
  max-width: 90%;
  border: 1px solid hsl(var(--border) / 0.5);
  border-radius: 1rem;
  border-top-right-radius: 0.125rem;
  background: hsl(var(--primary) / 0.1);
  padding: 0.75rem 1rem;
  color: hsl(var(--foreground));
  font-size: 0.875rem;
}

.screenshot-lab-naked-bubble--shadow {
  box-shadow:
    0 1px 2px 0 rgb(0 0 0 / 0.05),
    0 1px 3px 0 rgb(0 0 0 / 0.1);
}

.screenshot-lab-naked-bubble--drop-shadow {
  filter: drop-shadow(0 1px 2px rgb(0 0 0 / 0.05)) drop-shadow(0 1px 3px rgb(0 0 0 / 0.08));
}

.screenshot-lab-naked-bubble--pseudo-shadow {
  z-index: 0;
  isolation: isolate;
  background: rgb(226 226 244);
}

.screenshot-lab-naked-bubble--pseudo-shadow::before {
  content: '';
  position: absolute;
  right: 1.75rem;
  bottom: -0.125rem;
  left: 1.75rem;
  height: 0.375rem;
  z-index: -1;
  border-radius: 9999px;
  background: rgb(0 0 0 / 0.08);
  filter: blur(4px);
  transform: translateY(1px);
  pointer-events: none;
}

.screenshot-lab-naked-text {
  margin: 0;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
}

.screenshot-lab-naked-time {
  margin-top: 0.25rem;
  user-select: none;
  text-align: right;
  font-size: 0.625rem;
  line-height: 1;
  color: hsl(var(--muted-foreground));
  opacity: 0.7;
}

.screenshot-lab-naked-md {
  --md-bk-color: transparent !important;
}

.screenshot-lab-naked-md :deep(.md-editor),
.screenshot-lab-naked-md :deep(.md-editor-dark),
.screenshot-lab-naked-md :deep(.md-editor-preview-wrapper),
.screenshot-lab-naked-md :deep(.md-editor-preview) {
  width: max-content;
  max-width: 100%;
  background: transparent !important;
}

.screenshot-lab-naked-md :deep(.md-editor-preview) {
  font-family: var(--font-sans);
  font-size: 0.875rem;
  line-height: 1.6;
  word-break: break-word;
}

.screenshot-lab-naked-md :deep(.md-editor-preview > :first-child) {
  margin-top: 0 !important;
}

.screenshot-lab-naked-md :deep(.md-editor-preview > :last-child) {
  margin-bottom: 0 !important;
}
</style>
