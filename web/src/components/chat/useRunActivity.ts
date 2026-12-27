import { computed, onScopeDispose, ref, watch } from 'vue'
import type { LocalRunTiming } from '@/features/chat/types'
import { t } from '@/shared/i18n'
import { zhChatUi } from '@/shared/i18n/messages/zh-CN/chatUi'

const WAITING_PHRASE_KEYS = [
  'chatUi.waiting.0',
  'chatUi.waiting.1',
  'chatUi.waiting.2',
  'chatUi.waiting.3',
  'chatUi.waiting.4',
  'chatUi.waiting.5',
  'chatUi.waiting.6',
  'chatUi.waiting.7',
  'chatUi.waiting.8',
  'chatUi.waiting.9',
  'chatUi.waiting.10',
  'chatUi.waiting.11',
  'chatUi.waiting.12',
  'chatUi.waiting.13',
  'chatUi.waiting.14',
  'chatUi.waiting.15',
  'chatUi.waiting.16',
  'chatUi.waiting.17',
  'chatUi.waiting.18',
  'chatUi.waiting.19',
  'chatUi.waiting.20',
  'chatUi.waiting.21',
  'chatUi.waiting.22',
  'chatUi.waiting.23',
  'chatUi.waiting.24',
  'chatUi.waiting.25',
] as const

type WaitingPhraseKey = (typeof WAITING_PHRASE_KEYS)[number]

export const WAITING_PHRASES: string[] = WAITING_PHRASE_KEYS.map((key) => zhChatUi[key])

export function formatRunElapsed(milliseconds: number): string {
  const seconds = Math.max(0, Math.floor(milliseconds / 1000))
  const minutes = Math.floor(seconds / 60)
  return minutes < 60
    ? `${minutes}:${String(seconds % 60).padStart(2, '0')}`
    : `${Math.floor(minutes / 60)}:${String(minutes % 60).padStart(2, '0')}:${String(seconds % 60).padStart(2, '0')}`
}

export function useRunActivity(timing: () => LocalRunTiming | null, retryHint: () => string) {
  const now = ref(Date.now())
  let interval: ReturnType<typeof setInterval> | undefined
  const running = computed(() => {
    const run = timing()
    return !!run && run.finishedAt === undefined
  })
  // Local wall-clock duration catches up immediately after background-tab throttling.
  watch(
    [running, () => timing()?.runId],
    ([active]) => {
      clearInterval(interval)
      now.value = Date.now()
      if (active)
        interval = setInterval(() => {
          now.value = Date.now()
        }, 250)
    },
    { immediate: true }
  )
  onScopeDispose(() => clearInterval(interval))

  const visible = computed(() => !!timing())
  const actorName = computed(() => timing()?.actorName || 'AI')
  const waitingPhraseKey = ref<WaitingPhraseKey>(WAITING_PHRASE_KEYS[0])
  let remaining: WaitingPhraseKey[] = []
  watch(
    [
      () => timing()?.runId,
      () => timing()?.conversationId,
      () => {
        const run = timing()
        return run && running.value
          ? Math.floor(Math.max(0, now.value - run.startedAt) / 10000)
          : null
      },
    ],
    ([runId, conversationId, step], [previousId, previousConversation]) => {
      if (step === null) return
      if (runId !== previousId || conversationId !== previousConversation) remaining = []
      if (!remaining.length) {
        remaining = [...WAITING_PHRASE_KEYS]
        for (let i = remaining.length - 1; i > 0; i--) {
          const j = Math.floor(Math.random() * (i + 1))
          const a = remaining[i]
          const b = remaining[j]
          if (a !== undefined && b !== undefined) {
            remaining[i] = b
            remaining[j] = a
          }
        }
        // Keep the boundary between shuffled rounds free of immediate repeats.
        const last = remaining.length - 1
        const firstVal = remaining[0]
        const lastVal = remaining[last]
        if (lastVal === waitingPhraseKey.value && firstVal !== undefined && lastVal !== undefined) {
          remaining[0] = lastVal
          remaining[last] = firstVal
        }
      }
      waitingPhraseKey.value = remaining.pop() ?? waitingPhraseKey.value
    },
    { immediate: true }
  )
  const compacting = computed(() => running.value && timing()?.phase === 'compacting')
  const verb = computed(() => {
    const run = timing()
    if (!run || !running.value) return ''
    if (run.stopping) return t('chatUi.activity.verbStopping')
    if (retryHint()) return t('chatUi.activity.verbReconnecting')
    if (compacting.value) return t('chatUi.activity.verbCompacting')
    if (run.activityKind === 'image') return t('chatUi.activity.verbDrawing')
    return t(waitingPhraseKey.value)
  })
  const label = computed(() =>
    running.value
      ? t('chatUi.activity.runningLabel', { actor: actorName.value, verb: verb.value })
      : t('chatUi.activity.elapsedLabel')
  )
  const elapsed = computed(() => {
    const run = timing()
    return run ? formatRunElapsed((run.finishedAt ?? now.value) - run.startedAt) : ''
  })
  return { running, visible, compacting, actorName, verb, label, elapsed }
}
