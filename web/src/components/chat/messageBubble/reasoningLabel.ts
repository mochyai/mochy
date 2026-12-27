import { t } from '@/shared/i18n'

// The line naming a thought: how long it took once the server recorded it, else
// the generic name (older messages, and thoughts that could not be timed).
export function reasoningLabel(ms: number | undefined): string {
  if (!ms || ms <= 0) return t('tools.bubble.reasoningGeneric')
  const seconds = Math.max(1, Math.round(ms / 1000))
  if (seconds < 60) return t('tools.bubble.reasoningSeconds', { seconds })
  return t('tools.bubble.reasoningMinutesSeconds', {
    minutes: Math.floor(seconds / 60),
    seconds: seconds % 60,
  })
}
