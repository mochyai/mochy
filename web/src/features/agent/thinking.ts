import { t } from '@/shared/i18n'

/**
 * How hard a model thinks before it answers: a word of the model's ladder, sent as it is,
 * or auto, which lets the model decide. A ladder may hold words of the user's own; these
 * are the canonical ones, least thinking first, as the server ranks them.
 */
export type ThinkingLevel = string
export const thinkingLevels: readonly ThinkingLevel[] = [
  'off',
  'minimal',
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
]

/** Not thinking at all: the floor of any ladder that has it. */
export const OFF = 'off'
/** The model decides whether and how hard to think; no ladder holds it. */
export const AUTO = 'auto'

/** The level where none was chosen: thinking on, as hard as it was before levels. */
export const defaultThinking: ThinkingLevel = 'high'

/** A level in a few words, by the word that is sent: "思考 high", "思考 auto". */
export const thinkingSummary = (level: ThinkingLevel): string =>
  t('chat.thinking.summary', { level })

/** A word a ladder may name, as the server takes it. */
export const LEVEL_WORD = /^[a-z0-9_-]{1,20}$/

/**
 * A stored or sent value: a level, or auto, as it is. Before levels thinking was a switch,
 * and on was high; none chosen (null, unset) is the default.
 */
export function readThinking(value: unknown): ThinkingLevel {
  if (value === false) return OFF
  if (value === true || value === 'on') return defaultThinking
  return typeof value === 'string' && LEVEL_WORD.test(value) ? value : defaultThinking
}

const rank = (level: ThinkingLevel) => thinkingLevels.indexOf(level)

/**
 * The level a model answers a choice with, as the backend moves it: the choice if the
 * ladder has it, else the nearest canonical level, the stronger on a tie. Off is not a
 * degree, so a level that thinks never lands on it. Auto, and any choice on a model with
 * no levels, stand as they are; a word of another ladder has nothing near and is sent
 * unset, which reads as the default.
 */
export function thinkingWithin(
  level: ThinkingLevel,
  supported: readonly ThinkingLevel[]
): ThinkingLevel {
  if (level === AUTO || !supported.length || supported.includes(level)) return level
  const want = rank(level)
  if (want < 0) return thinkingWithin(defaultThinking, supported)
  let best = ''
  let bestDistance = Infinity
  for (const candidate of supported) {
    const r = rank(candidate)
    if (r < 0 || (candidate === OFF && level !== OFF)) continue
    const distance = Math.abs(r - want)
    if (distance < bestDistance || (distance === bestDistance && r > rank(best))) {
      best = candidate
      bestDistance = distance
    }
  }
  // A ladder of the user's own words only: its strongest stands for the choice.
  return best || (supported[supported.length - 1] ?? level)
}
