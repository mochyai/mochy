// A model's thinking ladder as the user edits it: the levels a request chooses from,
// least first, each named by the word sent for it. The server takes the same rules
// (thinking.Ladder): 2 to 10 levels, lowercase words, none repeated, off only first,
// auto reserved.
import { AUTO, LEVEL_WORD, OFF, thinkingLevels } from '@/features/agent/thinking'
import { t } from '@/shared/i18n'

export { AUTO, OFF }
/** What a model added by hand starts with: every word gateways take, weakest first. */
export const supersetLadder: readonly string[] = thinkingLevels
/** One level is no choice at all. */
export const MIN_LEVELS = 2
export const MAX_LEVELS = 10

/** Why the word cannot stand at index in the ladder; '' when it can. */
export const levelProblem = (ladder: readonly string[], word: string, index: number) => {
  if (word === AUTO) return t('settings.models.ladderAutoReserved')
  const elsewhere = ladder.some((w, i) => w === word && i !== index)
  if (word === OFF) {
    if (elsewhere) return t('settings.models.ladderOffOnce')
    return index === 0 ? '' : t('settings.models.ladderOffFirst')
  }
  if (!word) return t('settings.models.ladderValueRequired')
  if (!LEVEL_WORD.test(word)) return t('settings.models.ladderWordFormat')
  return elsewhere ? t('settings.models.ladderDuplicate') : ''
}

/** Why the ladder cannot be saved; '' when it can (none at all is no ladder to save). */
export const ladderProblem = (ladder: readonly string[]) => {
  if (!ladder.length) return ''
  if (ladder.length < MIN_LEVELS) return t('settings.models.ladderMinLevels', { min: MIN_LEVELS })
  if (ladder.length > MAX_LEVELS) return t('settings.models.ladderMaxLevels', { max: MAX_LEVELS })
  return ladder.map((w, i) => levelProblem(ladder, w, i)).find(Boolean) ?? ''
}

/** How many leading places off holds: nothing moves past it. */
export const floorOf = (ladder: readonly string[]) => (ladder[0] === OFF ? 1 : 0)

/**
 * The next level to add and where: the first superset word the ladder lacks, after the
 * last level weaker than it; once the superset is used up, a word of its own at the
 * strong end. Off is added by its own action, never here.
 */
export const nextLevel = (ladder: readonly string[]): { word: string; at: number } => {
  const rank = (w: string) => supersetLadder.indexOf(w)
  const known = supersetLadder.find((w) => w !== OFF && !ladder.includes(w))
  if (known) {
    const weaker = ladder.reduce(
      (last, w, i) => (rank(w) >= 0 && rank(w) < rank(known) ? i : last),
      -1
    )
    return { word: known, at: Math.max(weaker + 1, floorOf(ladder)) }
  }
  let n = ladder.length + 1
  while (ladder.includes(`level-${n}`)) n++
  return { word: `level-${n}`, at: ladder.length }
}

// Each edit is a pure function of the ladder. Those that shift places are written for any
// list, so an editor can keep a key per level in step with the words.

/** The list with an item put at index. */
export const insertAt = <T>(list: readonly T[], index: number, item: T) => [
  ...list.slice(0, index),
  item,
  ...list.slice(index),
]
/** The list without the item at index. */
export const removeAt = <T>(list: readonly T[], index: number) => list.filter((_, i) => i !== index)
/** The list with the item at from moved to to. */
export const moveItem = <T>(list: readonly T[], from: number, to: number) => {
  if (from < 0 || from >= list.length || to < 0 || to >= list.length) return [...list]
  return insertAt(removeAt(list, from), to, list[from] as T)
}

/** Where a level moved toward `to` lands: off stays first and nothing passes it. */
export const moveTarget = (ladder: readonly string[], from: number, to: number) =>
  ladder[from] === OFF ? from : Math.min(Math.max(to, floorOf(ladder)), ladder.length - 1)
/** The ladder with the level at index called word. */
export const renameLevel = (ladder: readonly string[], index: number, word: string) =>
  ladder.map((w, i) => (i === index ? word : w))

/** Two ladders alike, word for word; null (official) only equals null. */
export const sameLadder = (a: readonly string[] | null, b: readonly string[] | null) =>
  a === b || (!!a && !!b && a.length === b.length && a.every((w, i) => w === b[i]))
