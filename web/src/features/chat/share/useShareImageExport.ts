import { computed, nextTick, ref, type Ref } from 'vue'
import { t, type PlainMessageKey } from '@/shared/i18n'
import type {
  ConversationImageExportError,
  ConversationImageExportResult,
} from './exportConversationImage'

// The renderer and its embedded fonts load on the first save, not with the app.
const loadExport = () => import('./exportConversationImage')

type ShareExportState = 'idle' | 'rendering' | 'copied' | 'downloaded' | 'error'
export type ShareSaveState = ShareExportState | 'shared'

const exportErrorKey = (error: ConversationImageExportError): PlainMessageKey => {
  switch (error) {
    case 'empty-selection':
      return 'chat.share.emptySelection'
    case 'clipboard-unsupported':
      return 'chat.share.clipboardUnsupported'
    case 'clipboard-write-failed':
      return 'chat.share.clipboardFailed'
    case 'render-failed':
    default:
      return 'chat.share.renderFailed'
  }
}

/**
 * Saves the share preview's selection as a JPG: renders the card's export area, then
 * downloads or copies it, and keeps how the last save went.
 */
export function useShareImageExport(opts: {
  area: Readonly<Ref<HTMLElement | null>>
  selectedCount: () => number
}) {
  const state = ref<ShareSaveState>('idle')
  const errorKey = ref<PlainMessageKey | null>(null)
  const rawError = ref('')
  const errorMessage = computed(() => (errorKey.value ? t(errorKey.value) : rawError.value))
  const exporting = ref(false)
  const canExport = computed(() => opts.selectedCount() > 0 && state.value !== 'rendering')

  const reset = () => {
    state.value = 'idle'
    errorKey.value = null
    rawError.value = ''
  }

  const failKey = (key: PlainMessageKey) => {
    state.value = 'error'
    errorKey.value = key
    rawError.value = ''
  }

  const fail = (message: string) => {
    state.value = 'error'
    errorKey.value = null
    rawError.value = message
  }

  const render = async (): Promise<Blob | null> => {
    state.value = 'rendering'
    errorKey.value = null
    rawError.value = ''
    exporting.value = true
    await nextTick()

    // The card paints itself with --background; the surrounding mat (and the crop's top
    // filler strip) is painted by this single backgroundColor, so it uses the greyer
    // --muted family to read as the faint backdrop the card floats on.
    const exportRoot = opts.area.value
    const exportStyle = exportRoot
      ? getComputedStyle(exportRoot)
      : getComputedStyle(document.documentElement)
    const mat = exportStyle.getPropertyValue('--muted')
    // A renderer that cannot load (offline before the first save) fails like a render.
    const result = await loadExport().then(
      ({ renderConversationImage }) =>
        renderConversationImage(opts.area.value, {
          backgroundColor: mat.trim() ? `hsl(${mat})` : '#ffffff',
          pixelRatio: 4,
          quality: 0.95,
        }),
      (): ConversationImageExportResult => ({ ok: false, error: 'render-failed' })
    )
    exporting.value = false

    if (!result.ok || !result.blob) {
      failKey(exportErrorKey(result.ok ? 'render-failed' : result.error))
      return null
    }
    return result.blob
  }

  const download = async () => {
    if (!canExport.value) return
    const blob = await render()
    if (!blob) return

    const { createConversationImageFilename, downloadConversationImage, downloadErrorMessage } =
      await loadExport()
    const result = await downloadConversationImage(blob, createConversationImageFilename())
    if (!result.ok) return fail(downloadErrorMessage(result.error))
    state.value = result.method === 'file-share' ? 'shared' : 'downloaded'
  }

  const copy = async () => {
    if (!canExport.value) return
    const blob = await render()
    if (!blob) return

    const { copyConversationImage } = await loadExport()
    const result = await copyConversationImage(blob)
    if (!result.ok) return failKey(exportErrorKey(result.error))
    state.value = 'copied'
  }

  return { state, errorMessage, exporting, canExport, reset, download, copy }
}
