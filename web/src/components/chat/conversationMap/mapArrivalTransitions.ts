import type { Ref, ShallowRef } from 'vue'
import { MOTION } from '@/shared/motion/tokens'
import type { ConversationMapNode } from '@/features/chat/utils/conversationMapLayout'
import { isPlaceholderNode, runKeyOf } from './mapGeometry'

export interface FrozenPlaceholder {
  copy: HTMLElement
  rect: DOMRect
}

/** Where each card is on screen now, by node. */
export function collectCardRects(stage: HTMLElement | undefined): Map<string, DOMRect> {
  const rects = new Map<string, DOMRect>()
  for (const card of stage?.querySelectorAll<HTMLElement>('[data-map-node]') ?? []) {
    const group = card.parentElement
    if (card.dataset.mapNode && group)
      rects.set(card.dataset.mapNode, group.getBoundingClientRect())
  }
  return rects
}

/**
 * Freeze a placeholder card's content at the current frame so it can fade out
 * in place if a real reply takes over its card.
 */
function freezeContent(content: HTMLElement): HTMLElement {
  const copy = content.cloneNode(true) as HTMLElement
  const live = [content, ...content.querySelectorAll<HTMLElement>('*')]
  const frozen = [copy, ...copy.querySelectorAll<HTMLElement>('*')]
  live.forEach((el, i) => {
    const css = getComputedStyle(el)
    const to = frozen[i]
    if (!to) return
    to.style.animation = 'none'
    to.style.opacity = css.opacity
    to.style.clipPath = css.clipPath
    to.style.filter = css.filter
  })
  // Its pointer sees itself off separately.
  copy.querySelector('.map-live-pen')?.remove()
  return copy
}

export function capturePlaceholderContents(
  stage: HTMLElement | undefined
): Map<string, FrozenPlaceholder> {
  const out = new Map<string, FrozenPlaceholder>()
  for (const card of stage?.querySelectorAll<HTMLElement>('[data-map-node^="live:"]') ?? []) {
    const content = card.querySelector<HTMLElement>('.map-node-content')
    if (card.dataset.mapNode && content) {
      out.set(card.dataset.mapNode, {
        copy: freezeContent(content),
        rect: content.getBoundingClientRect(),
      })
    }
  }
  return out
}

export function fadeOutMapGhost(
  ghostLayer: HTMLElement | undefined,
  stage: HTMLElement | undefined,
  { copy, rect }: FrozenPlaceholder
) {
  const origin = stage?.getBoundingClientRect()
  if (!ghostLayer || !origin) return
  Object.assign(copy.style, {
    position: 'absolute',
    left: `${rect.left - origin.left}px`,
    top: `${rect.top - origin.top}px`,
    width: `${rect.width}px`,
    height: `${rect.height}px`,
  })
  ghostLayer.append(copy)
  const fade = copy.animate([{ opacity: 1 }, { opacity: 0 }], {
    duration: MOTION.fade.duration,
    easing: MOTION.fade.easing,
  })
  fade.onfinish = fade.oncancel = () => copy.remove()
}

export interface SettleMapArrivalsContext {
  stage: Ref<HTMLElement | undefined>
  ghostLayer: Ref<HTMLElement | undefined>
  visibleNodes: Ref<readonly ConversationMapNode[]>
  nodeLookup: Ref<ReadonlyMap<string, ConversationMapNode>>
  mapOwner: (id: string) => string
  slides: Map<string, Animation>
  entering: ShallowRef<ReadonlySet<string>>
  moving: ShallowRef<ReadonlySet<string>>
  replacing: ShallowRef<ReadonlySet<string>>
  enterTimers: Set<ReturnType<typeof setTimeout>>
  enterMs: number
}

/** After the new data is on screen: classify what changed and set it in motion. */
export function settleMapArrivals(
  ctx: SettleMapArrivalsContext,
  before: ReadonlyMap<string, ConversationMapNode>,
  from: ReadonlyMap<string, DOMRect>,
  contents: ReadonlyMap<string, FrozenPlaceholder>
) {
  const known = new Set([...before.values()].flatMap((node) => node.sourceIds ?? [node.id]))
  const runs = new Set([...before.values()].filter(isPlaceholderNode).map(runKeyOf))
  const groups = new Map(
    [...(ctx.stage.value?.querySelectorAll<HTMLElement>('[data-map-node]') ?? [])].map((card) => [
      card.dataset.mapNode ?? '',
      card.parentElement,
    ])
  )
  const to = collectCardRects(ctx.stage.value)
  const moved = new Map<string, { dx: number; dy: number }>()
  for (const [id, rect] of to) {
    const was = from.get(id)
    if (!was) continue
    const dx = was.left - rect.left
    const dy = was.top - rect.top
    if (Math.abs(dx) > 0.5 || Math.abs(dy) > 0.5) moved.set(id, { dx, dy })
  }
  // A writing card that moved on to grow from a new reply left that reply its spot.
  const movedOn = [...before.values()].filter(
    (old) => isPlaceholderNode(old) && ctx.nodeLookup.value.get(old.id)?.parentId !== old.parentId
  )
  const arrived = { entering: [] as string[], replacing: [] as string[] }
  for (const node of ctx.visibleNodes.value) {
    const members = node.sourceIds ?? [node.id]
    const old = before.get(node.id)
    if (old) {
      if (!isPlaceholderNode(node) && members.length > (old.sourceIds ?? [old.id]).length)
        arrived.replacing.push(node.id)
      continue
    }
    if (members.some((id) => known.has(id))) continue
    const takesOver =
      !isPlaceholderNode(node) &&
      (runs.has(runKeyOf(node)) ||
        movedOn.some(
          (old) =>
            old.parentId === node.parentId && ctx.nodeLookup.value.get(old.id)?.parentId === node.id
        ))
    arrived[takesOver ? 'replacing' : 'entering'].push(node.id)
  }
  // A placeholder whose reply took over (its run's reply, or the card it grew on,
  // which the reply joined): its content fades out where it was, across the heir's.
  for (const old of before.values()) {
    if (!isPlaceholderNode(old) || ctx.nodeLookup.value.has(old.id)) continue
    const heir = ctx.visibleNodes.value.find(
      (node) => runKeyOf(node) === runKeyOf(old) || node.id === ctx.mapOwner(old.parentId ?? '')
    )
    const ghost = contents.get(old.id)
    if (!heir || !ghost) continue
    if (!arrived.replacing.includes(heir.id)) arrived.replacing.push(heir.id)
    fadeOutMapGhost(ctx.ghostLayer.value, ctx.stage.value, ghost)
  }
  for (const [id, { dx, dy }] of moved) {
    ctx.slides.get(id)?.cancel()
    const group = groups.get(id)
    if (!group) continue
    const slide = group.animate(
      [{ transform: `translate(${dx}px, ${dy}px)` }, { transform: 'none' }],
      { duration: MOTION.layout.duration, easing: MOTION.layout.easing }
    )
    ctx.slides.set(id, slide)
    slide.onfinish = slide.oncancel = () => ctx.slides.get(id) === slide && ctx.slides.delete(id)
  }
  const slid = [...moved.keys()]
  if (!arrived.entering.length && !arrived.replacing.length && !slid.length) return
  ctx.entering.value = new Set([...ctx.entering.value, ...arrived.entering])
  ctx.moving.value = new Set([...ctx.moving.value, ...slid])
  ctx.replacing.value = new Set([...ctx.replacing.value, ...arrived.replacing])
  const timer = setTimeout(() => {
    ctx.enterTimers.delete(timer)
    const done = (ids: ReadonlySet<string>, ended: string[]) =>
      new Set([...ids].filter((id) => !ended.includes(id)))
    ctx.entering.value = done(ctx.entering.value, arrived.entering)
    ctx.moving.value = done(ctx.moving.value, slid)
    ctx.replacing.value = done(ctx.replacing.value, arrived.replacing)
  }, ctx.enterMs)
  ctx.enterTimers.add(timer)
}
