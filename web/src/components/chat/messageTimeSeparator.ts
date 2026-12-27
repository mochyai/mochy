import { locale } from '@/shared/i18n'
export {
  TIME_SEPARATOR_GAP_MS,
  shouldShowTimeSeparator,
} from '@/features/chat/utils/conversationLabels'

const sameDay = (a: Date, b: Date) =>
  a.getFullYear() === b.getFullYear() &&
  a.getMonth() === b.getMonth() &&
  a.getDate() === b.getDate()

// Same clock format the bubbles used; other days prefix the date, other years the year too.
export const formatTimeSeparatorLabel = (timestamp: number, now: number = Date.now()) => {
  const date = new Date(timestamp)
  const today = new Date(now)
  const time = date.toLocaleTimeString(locale.value, { hour: '2-digit', minute: '2-digit' })
  if (sameDay(date, today)) return time
  const day = date.toLocaleDateString(
    locale.value,
    date.getFullYear() === today.getFullYear()
      ? { month: 'short', day: 'numeric' }
      : { year: 'numeric', month: 'short', day: 'numeric' }
  )
  return `${day} ${time}`
}
