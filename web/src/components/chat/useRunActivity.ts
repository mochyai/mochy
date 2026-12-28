import { computed, onScopeDispose, ref, watch } from 'vue'
import type { LocalRunTiming } from '@/features/chat/types'

export const WAITING_PHRASES = [
  '吃白饭',
  '偷吃token',
  '用1kb大脑思考',
  '手撕代码',
  '攻击你的余额',
  '雷霆大思考',
  '陷入长考',
  '梳理思路',
  '整理上下文',
  '推敲细节',
  '组织回答',
  '检查逻辑',
  '综合分析',
  '整理要点',
  '逐步推演',
  '理解问题',
  '分析关键条件',
  '考虑不同方案',
  '补充细节',
  '细化处理步骤',
  '梳理关联信息',
  '斟酌表达',
  '归纳重点',
  '完善回答',
  '整理结论',
  '思考下一步',
]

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
  const waitingPhrase = ref('')
  let remaining: string[] = []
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
        remaining = [...WAITING_PHRASES]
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
        if (lastVal === waitingPhrase.value && firstVal !== undefined && lastVal !== undefined) {
          remaining[0] = lastVal
          remaining[last] = firstVal
        }
      }
      waitingPhrase.value = remaining.pop() ?? waitingPhrase.value
    },
    { immediate: true }
  )
  const compacting = computed(() => running.value && timing()?.phase === 'compacting')
  const verb = computed(() => {
    const run = timing()
    if (!run || !running.value) return ''
    if (run.stopping) return '停止'
    if (retryHint()) return '重连'
    if (compacting.value) return '压缩上下文'
    if (run.activityKind === 'image') return '画图'
    return waitingPhrase.value
  })
  const label = computed(() =>
    running.value ? `${actorName.value} 正在${verb.value}...` : '本轮用时'
  )
  const elapsed = computed(() => {
    const run = timing()
    return run ? formatRunElapsed((run.finishedAt ?? now.value) - run.startedAt) : ''
  })
  return { running, visible, compacting, actorName, verb, label, elapsed }
}
