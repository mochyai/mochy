import { onScopeDispose, shallowRef, watch } from 'vue'
import { STREAM_REVEAL_DURATION } from '../messageBubble/useSmoothStreamPresentation'

/** Text shown as it was, and each later append as its own run fading in. */
export interface AppendedText {
  base: string
  runs: { key: number; text: string }[]
}

/**
 * Text that grows while it is on screen (a command's output, its arguments streaming
 * in): what it showed when it mounted stays as it is; each later append fades in on
 * its own, as streamed reply text does, then joins the rest. Text that changes other
 * than by growing shows as it is.
 */
export function useAppendedFade(source: () => string) {
  const shown = shallowRef<AppendedText>({ base: source(), runs: [] })
  let born: number[] = []
  let timer: ReturnType<typeof setTimeout> | undefined
  // A run that has faded in joins the base: keyed runs stay few however long it grows.
  const settle = () => {
    const now = performance.now()
    const { base, runs } = shown.value
    const done = born.findIndex((at) => now - at < STREAM_REVEAL_DURATION)
    const keep = done < 0 ? runs.length : done
    if (!keep) return
    shown.value = {
      base:
        base +
        runs
          .slice(0, keep)
          .map((run) => run.text)
          .join(''),
      runs: runs.slice(keep),
    }
    born = born.slice(keep)
  }
  const schedule = () => {
    clearTimeout(timer)
    const firstBorn = born[0]
    if (firstBorn !== undefined)
      timer = setTimeout(
        () => {
          settle()
          schedule()
        },
        firstBorn + STREAM_REVEAL_DURATION - performance.now()
      )
  }
  watch(source, (text) => {
    const { base, runs } = shown.value
    const before = base + runs.map((run) => run.text).join('')
    if (text === before) return
    if (
      !text.startsWith(before) ||
      window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    ) {
      shown.value = { base: text, runs: [] }
      born = []
    } else {
      shown.value = {
        base,
        runs: [...runs, { key: before.length, text: text.slice(before.length) }],
      }
      born = [...born, performance.now()]
    }
    schedule()
  })
  onScopeDispose(() => clearTimeout(timer))
  return shown
}
