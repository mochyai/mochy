import { onUnmounted, reactive } from 'vue'
import { followCritically } from '@/shared/motion/spring'
import { SPRINGS } from '@/shared/motion/tokens'

export type ChapterFoldMode = 'tuck' | 'extrude'

const STAGGER_MS = 44
const STAGGER_CAP_MS = 176
const DT_CAP_MS = 48
const REST_EPS = 0.0015

interface SavedRowStyles {
  height: string
  minHeight: string
  overflow: string
  marginTop: string
  marginBottom: string
  opacity: string
  width: string
  boxSizing: string
  position: string
  zIndex: string
}

interface SavedInnerStyles {
  transform: string
}

interface SavedHeaderStyles {
  el: HTMLElement
  position: string
  zIndex: string
}

interface InterruptedSnapshot {
  fullHeight: number
  fullMarginTop: number
  fullMarginBottom: number
  open: number
  velocity: number
}

interface FoldMember {
  el: HTMLElement
  inner: HTMLElement | null
  fullHeight: number
  fullMarginTop: number
  fullMarginBottom: number
  open: number
  velocity: number
  fadeDistance?: number
  delayMs: number
  started: boolean
  saved: SavedRowStyles
  savedInner?: SavedInnerStyles
  inertWas: boolean
  done: () => void
  observer?: ResizeObserver
}

interface FoldGroup {
  key: string
  mode: ChapterFoldMode
  direction: 'enter' | 'leave'
  members: FoldMember[]
  headerSaved?: SavedHeaderStyles
  frameId?: number
  started: boolean
}

export interface ChapterFoldCallbacks {
  onEnterSettled?: (el: HTMLElement) => void
  onLeaveSettled?: (groupKey: string) => void
}

function clamp01(value: number): number {
  return value <= 0 ? 0 : value >= 1 ? 1 : value
}

function rowIdentity(el: HTMLElement): string {
  return el.dataset.messageId || el.dataset.chapterRowId || ''
}

function captureSavedStyles(el: HTMLElement): SavedRowStyles {
  return {
    height: el.style.height,
    minHeight: el.style.minHeight,
    overflow: el.style.overflow,
    marginTop: el.style.marginTop,
    marginBottom: el.style.marginBottom,
    opacity: el.style.opacity,
    width: el.style.width,
    boxSizing: el.style.boxSizing,
    position: el.style.position,
    zIndex: el.style.zIndex,
  }
}

function captureInnerStyles(inner: HTMLElement | null): SavedInnerStyles | undefined {
  if (!inner) return undefined
  return {
    transform: inner.style.transform,
  }
}

function restoreMember(member: FoldMember) {
  member.observer?.disconnect()
  Object.assign(member.el.style, member.saved)
  if (member.inner && member.savedInner) {
    Object.assign(member.inner.style, member.savedInner)
  }
  member.el.inert = member.inertWas
  delete member.el.dataset.flowEntering
  delete member.el.dataset.flowLeaving
}

function restoreHeader(saved: SavedHeaderStyles | undefined) {
  if (!saved) return
  saved.el.style.position = saved.position
  saved.el.style.zIndex = saved.zIndex
}

function sortMembersByDocumentOrder(members: FoldMember[]) {
  members.sort((a, b) => {
    const idxA = Number(a.el.dataset.index)
    const idxB = Number(b.el.dataset.index)
    if (!Number.isNaN(idxA) && !Number.isNaN(idxB) && idxA !== idxB) return idxA - idxB
    const rel = a.el.compareDocumentPosition(b.el)
    if (rel & Node.DOCUMENT_POSITION_FOLLOWING) return -1
    if (rel & Node.DOCUMENT_POSITION_PRECEDING) return 1
    return 0
  })
}

function findHeaderRow(groupKey: string, referenceEl: HTMLElement | undefined): HTMLElement | null {
  const root = referenceEl?.parentElement
  if (!root) return null
  for (const child of root.children) {
    if (child instanceof HTMLElement && child.dataset.chapterRowId === groupKey) return child
  }
  return null
}

// 按文档顺序叠放真实气泡，收起时从下往上，展开时反向。HUD 只在原位撑开高度。
export function useChapterFoldMotion(
  reducedMotion: MediaQueryList,
  callbacks: ChapterFoldCallbacks = {}
) {
  const pendingBeforeEnter = new Map<HTMLElement, SavedRowStyles>()
  const activeEnterGroups = new Map<string, FoldGroup>()
  const activeEnterKeys = reactive(new Set<string>())
  const activeLeaveGroups = new Map<string, FoldGroup>()
  const memberToGroup = new Map<HTMLElement, FoldGroup>()
  const interruptedMembers = new Map<string, InterruptedSnapshot>()

  const stashInterrupted = (member: FoldMember) => {
    const key = rowIdentity(member.el)
    if (!key || member.fullHeight < 0.5) return
    interruptedMembers.set(key, {
      fullHeight: member.fullHeight,
      fullMarginTop: member.fullMarginTop,
      fullMarginBottom: member.fullMarginBottom,
      open: member.open,
      velocity: member.velocity,
    })
    queueMicrotask(() => interruptedMembers.delete(key))
  }

  const takeInterrupted = (el: HTMLElement): InterruptedSnapshot | undefined => {
    const key = rowIdentity(el)
    if (!key) return undefined
    const snap = interruptedMembers.get(key)
    if (snap) interruptedMembers.delete(key)
    return snap
  }

  const applyMemberFrame = (group: FoldGroup, member: FoldMember) => {
    const open = clamp01(member.open)
    const slotH = Math.max(0, member.fullHeight * open)
    member.el.style.height = `${slotH}px`
    member.el.style.marginTop = `${Math.max(0, member.fullMarginTop * open)}px`
    member.el.style.marginBottom = `${Math.max(0, member.fullMarginBottom * open)}px`

    if (group.mode === 'extrude') {
      member.el.style.opacity = String(clamp01(open / 0.25))
      return
    }

    // 底边跟随占位，避免遮住后续消息。高卡片滑过上一行之前淡出，不从更早的行里穿出来。
    const travel = member.fullHeight - slotH
    const fade = member.fadeDistance || member.fullHeight
    member.el.style.opacity = String(fade ? clamp01(1 - travel / fade) : open)
    if (member.inner) {
      member.inner.style.transform = `translate3d(0, ${-travel}px, 0)`
    }
  }

  const finishGroup = (group: FoldGroup, cancelled: boolean, notifyLeave = true) => {
    const map = group.direction === 'enter' ? activeEnterGroups : activeLeaveGroups
    if (map.get(group.key) === group) {
      map.delete(group.key)
      if (group.direction === 'enter') activeEnterKeys.delete(group.key)
    }
    if (group.frameId !== undefined) {
      cancelAnimationFrame(group.frameId)
      group.frameId = undefined
    }
    restoreHeader(group.headerSaved)
    group.headerSaved = undefined
    const members = [...group.members]
    group.members.length = 0
    for (const member of members) {
      if (cancelled) stashInterrupted(member)
      memberToGroup.delete(member.el)
      restoreMember(member)
      if (!cancelled && group.direction === 'enter') callbacks.onEnterSettled?.(member.el)
      member.done()
    }
    if (notifyLeave && group.direction === 'leave') {
      callbacks.onLeaveSettled?.(group.key)
    }
  }

  const setupTuckStacking = (group: FoldGroup) => {
    const count = group.members.length
    const header = findHeaderRow(group.key, group.members[0]?.el)
    if (header) {
      group.headerSaved = {
        el: header,
        position: header.style.position,
        zIndex: header.style.zIndex,
      }
      header.style.position = 'relative'
      header.style.zIndex = String(count + 2)
    }
    for (let i = 0; i < count; i++) {
      const member = group.members[i]
      if (!member) continue
      member.el.style.position = 'relative'
      member.el.style.zIndex = String(count - i)
      member.el.style.overflow = 'visible'
      const above = group.members[i - 1]?.fullHeight ?? header?.offsetHeight ?? member.fullHeight
      member.fadeDistance = Math.min(above, member.fullHeight)
    }
  }

  const startGroup = (group: FoldGroup) => {
    if (group.started || group.members.length === 0) return
    group.started = true
    sortMembersByDocumentOrder(group.members)

    const hasMeasurable = group.members.some(
      (m) => m.fullHeight + m.fullMarginTop + m.fullMarginBottom >= 0.5
    )
    if (reducedMotion.matches || !hasMeasurable) {
      finishGroup(group, false)
      return
    }

    if (group.mode === 'tuck') setupTuckStacking(group)

    const count = group.members.length
    const targetOpen = group.direction === 'enter' ? 1 : 0
    for (let i = 0; i < count; i++) {
      const member = group.members[i]
      if (!member) continue
      const order = group.direction === 'leave' ? count - 1 - i : i
      member.delayMs =
        group.mode === 'extrude' || member.velocity !== 0
          ? 0
          : Math.min(order * STAGGER_MS, STAGGER_CAP_MS)
      member.started = member.velocity !== 0
      applyMemberFrame(group, member)
    }

    if (group.direction === 'enter' && typeof ResizeObserver !== 'undefined') {
      for (const member of group.members) {
        if (!member.inner) continue
        const observer = new ResizeObserver(() => {
          if (!member.inner) return
          const innerStyle = getComputedStyle(member.inner)
          const nextH =
            (parseFloat(innerStyle.height) || 0) +
            (parseFloat(innerStyle.marginTop) || 0) +
            (parseFloat(innerStyle.marginBottom) || 0)
          if (Number.isFinite(nextH) && Math.abs(nextH - member.fullHeight) >= 0.5) {
            member.fullHeight = nextH
          }
        })
        observer.observe(member.inner)
        member.observer = observer
      }
    }

    let startTime: number | undefined
    let lastTime: number | undefined
    const tick = (now: number) => {
      group.frameId = undefined
      if (startTime === undefined) {
        startTime = now
        lastTime = now
        group.frameId = requestAnimationFrame(tick)
        return
      }
      const dt = Math.min(DT_CAP_MS, Math.max(1, now - (lastTime ?? now)))
      lastTime = now
      const elapsed = now - startTime
      let allSettled = true

      for (const member of group.members) {
        if (member.open === targetOpen && member.velocity === 0) continue
        if (!member.started) {
          if (elapsed < member.delayMs) {
            allSettled = false
            continue
          }
          member.started = true
        }
        const stepDt = Math.min(dt, Math.max(1, elapsed - member.delayMs))
        const [nextOpen, nextVel] = followCritically(
          SPRINGS.layout.response,
          member.open,
          member.velocity,
          targetOpen,
          stepDt,
          REST_EPS
        )
        member.open = nextOpen
        member.velocity = nextVel
        applyMemberFrame(group, member)
        if (nextOpen !== targetOpen || nextVel !== 0) allSettled = false
      }

      if (allSettled) {
        finishGroup(group, false)
      } else {
        group.frameId = requestAnimationFrame(tick)
      }
    }

    group.frameId = requestAnimationFrame(tick)
  }

  const beforeEnter = (element: Element) => {
    const el = element as HTMLElement
    if (reducedMotion.matches || !el.animate) return
    pendingBeforeEnter.set(el, captureSavedStyles(el))
    el.dataset.flowEntering = 'true'
    Object.assign(el.style, {
      height: '0px',
      minHeight: '0px',
      overflow: 'clip',
      marginTop: '0px',
      marginBottom: '0px',
      opacity: '0',
    })
  }

  const enter = (element: Element, groupKey: string, mode: ChapterFoldMode, done: () => void) => {
    const el = element as HTMLElement
    const saved = pendingBeforeEnter.get(el)
    pendingBeforeEnter.delete(el)
    if (!saved || reducedMotion.matches || !el.animate) {
      if (saved) Object.assign(el.style, saved)
      delete el.dataset.flowEntering
      done()
      return
    }

    const leaving = activeLeaveGroups.get(groupKey)
    if (leaving) finishGroup(leaving, true)

    const interrupted = takeInterrupted(el)
    Object.assign(el.style, saved)
    const inner = el.firstElementChild as HTMLElement | null
    const rowStyle = getComputedStyle(el)
    const fullMarginTop = interrupted?.fullMarginTop ?? (parseFloat(rowStyle.marginTop) || 0)
    const fullMarginBottom =
      interrupted?.fullMarginBottom ?? (parseFloat(rowStyle.marginBottom) || 0)
    const innerStyle = inner ? getComputedStyle(inner) : null
    const measuredH = innerStyle
      ? (parseFloat(innerStyle.height) || 0) +
        (parseFloat(innerStyle.marginTop) || 0) +
        (parseFloat(innerStyle.marginBottom) || 0)
      : parseFloat(rowStyle.height) || el.offsetHeight
    const fullHeight = Math.max(0, interrupted?.fullHeight ?? measuredH)
    const savedInner = captureInnerStyles(inner)

    Object.assign(el.style, {
      height: `${(fullHeight * (interrupted?.open ?? 0)).toFixed(2)}px`,
      minHeight: '0px',
      overflow: 'clip',
      marginTop: `${(fullMarginTop * (interrupted?.open ?? 0)).toFixed(2)}px`,
      marginBottom: `${(fullMarginBottom * (interrupted?.open ?? 0)).toFixed(2)}px`,
      opacity: interrupted ? String(clamp01(interrupted.open / 0.22)) : '0',
    })
    el.dataset.flowEntering = 'true'

    let group = activeEnterGroups.get(groupKey)
    if (!group || group.started) {
      if (group) finishGroup(group, true)
      const created: FoldGroup = {
        key: groupKey,
        mode,
        direction: 'enter',
        members: [],
        started: false,
      }
      group = created
      activeEnterGroups.set(groupKey, created)
      activeEnterKeys.add(groupKey)
      queueMicrotask(() => startGroup(created))
    }

    const member: FoldMember = {
      el,
      inner,
      fullHeight,
      fullMarginTop,
      fullMarginBottom,
      open: interrupted?.open ?? 0,
      velocity: interrupted?.velocity ?? 0,
      delayMs: 0,
      started: false,
      saved,
      savedInner,
      inertWas: el.inert,
      done,
    }
    group.members.push(member)
    memberToGroup.set(el, group)
  }

  const leave = (element: Element, groupKey: string, done: () => void) => {
    const el = element as HTMLElement
    if (reducedMotion.matches || !el.animate) {
      done()
      return
    }

    const existingGroup = memberToGroup.get(el)
    if (existingGroup && existingGroup.direction === 'enter') {
      cancelElement(el)
    }

    const interrupted = takeInterrupted(el)
    const rect = el.getBoundingClientRect()
    const style = getComputedStyle(el)
    const fullMarginTop = interrupted?.fullMarginTop ?? (parseFloat(style.marginTop) || 0)
    const fullMarginBottom = interrupted?.fullMarginBottom ?? (parseFloat(style.marginBottom) || 0)
    const fullHeight = interrupted?.fullHeight ?? rect.height
    const open = interrupted?.open ?? 1
    const velocity = interrupted?.velocity ?? 0

    if (fullHeight + fullMarginTop + fullMarginBottom < 0.5) {
      done()
      return
    }

    const saved = captureSavedStyles(el)
    const inner = el.firstElementChild as HTMLElement | null
    const savedInner = captureInnerStyles(inner)
    const inertWas = el.inert
    el.inert = true
    el.dataset.flowLeaving = 'true'
    Object.assign(el.style, {
      height: `${(fullHeight * open).toFixed(2)}px`,
      minHeight: '0px',
      overflow: 'clip',
      marginTop: `${(fullMarginTop * open).toFixed(2)}px`,
      marginBottom: `${(fullMarginBottom * open).toFixed(2)}px`,
      width: `${rect.width}px`,
      boxSizing: 'border-box',
    })

    let group = activeLeaveGroups.get(groupKey)
    if (!group || group.started) {
      if (group) finishGroup(group, true)
      const created: FoldGroup = {
        key: groupKey,
        mode: 'tuck',
        direction: 'leave',
        members: [],
        started: false,
      }
      group = created
      activeLeaveGroups.set(groupKey, created)
      queueMicrotask(() => startGroup(created))
    }

    const member: FoldMember = {
      el,
      inner,
      fullHeight,
      fullMarginTop,
      fullMarginBottom,
      open,
      velocity,
      delayMs: 0,
      started: false,
      saved,
      savedInner,
      inertWas,
      done,
    }
    group.members.push(member)
    memberToGroup.set(el, group)
  }

  const cancelElement = (element: Element) => {
    const el = element as HTMLElement
    const savedBefore = pendingBeforeEnter.get(el)
    if (savedBefore) {
      pendingBeforeEnter.delete(el)
      Object.assign(el.style, savedBefore)
      delete el.dataset.flowEntering
    }
    const group = memberToGroup.get(el)
    if (!group) return
    const idx = group.members.findIndex((m) => m.el === el)
    if (idx < 0) return
    const [member] = group.members.splice(idx, 1)
    memberToGroup.delete(el)
    if (member) {
      stashInterrupted(member)
      restoreMember(member)
    }
    if (group.members.length === 0) finishGroup(group, true)
  }

  const cancelAll = () => {
    for (const [el, saved] of pendingBeforeEnter) {
      Object.assign(el.style, saved)
      delete el.dataset.flowEntering
    }
    pendingBeforeEnter.clear()
    for (const group of [...activeEnterGroups.values()]) finishGroup(group, true, false)
    for (const group of [...activeLeaveGroups.values()]) finishGroup(group, true, false)
    activeEnterKeys.clear()
    interruptedMembers.clear()
  }

  const hasActiveEnter = (groupKey: string) => activeEnterKeys.has(groupKey)
  const hasActiveLeave = (groupKey: string) => activeLeaveGroups.has(groupKey)

  reducedMotion.addEventListener?.('change', cancelAll)
  onUnmounted(() => {
    reducedMotion.removeEventListener?.('change', cancelAll)
    cancelAll()
  })

  return {
    beforeEnter,
    enter,
    leave,
    cancelEnter: cancelElement,
    cancelLeave: cancelElement,
    cancelAll,
    hasActiveEnter,
    hasActiveLeave,
  }
}
