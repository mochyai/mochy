import { toRaw } from 'vue'
import { isToolCallOnly } from '../groupToolCallMessages'
import type { Message, ToolCallState } from '../types'

/**
 * Display steps: the ordered units the chat page reveals one after another
 * (docs/design/stream-display-sequencing.md). Pure — derived from the source
 * message list on every change, never stored on the messages.
 */
export type DisplayStepKind = 'reasoning' | 'tools' | 'content'

export interface DisplayStep {
  key: string
  kind: DisplayStepKind
  /** Something visible exists. A step without data that is not settled is "waiting". */
  hasData: boolean
  /** No more data is expected for this step. */
  settled: boolean
  /** Never queued (user / notice / hidden / error): shown at once, still a successor; steps before it jump to their latest state. */
  exempt?: boolean
}

export interface MessageStepKeys {
  reasoning?: string
  tools?: string
  content?: string
  /** The row's exempt step. */
  exempt?: string
}

export interface DisplayPlan {
  steps: DisplayStep[]
  /** Keyed by the raw source message object. */
  byMessage: Map<Message, MessageStepKeys>
  /** Tool call id → its step key. */
  toolStep: Map<string, string>
  /** Tool step key → tool call ids, in display order. */
  stepTools: Map<string, string[]>
}

const hasText = (value: string | undefined) => !!value && /\S/.test(value)

const isExempt = (m: Message) =>
  m.role !== 'assistant' || !!m.hidden || !!m.superseded || m.status === 'error'

/** A tool's own data is final: it failed, returned, or finished without a pending result. */
export const toolSettled = (tc: ToolCallState) =>
  tc.status === 'error' || tc.result !== undefined || (tc.status === 'done' && !tc.awaitingResult)

export function buildDisplayPlan(
  messages: readonly Message[],
  renderKey: (message: Message) => string | number | undefined
): DisplayPlan {
  const steps: DisplayStep[] = []
  const byMessage = new Map<Message, MessageStepKeys>()
  const toolStep = new Map<string, string>()
  const stepTools = new Map<string, string[]>()
  const used = new Set<string>()

  // A round's steps keep their key when the stream moves them between rows
  // (placeholder → tool row, tool row → body) or a resync swaps the row object;
  // fall back to the row itself.
  const unique = (preferred: string, fallback: string) => {
    const key = used.has(preferred) ? fallback : preferred
    used.add(key)
    return key
  }
  const keysOf = (m: Message) => {
    const raw = toRaw(m)
    let keys = byMessage.get(raw)
    if (!keys) byMessage.set(raw, (keys = {}))
    return keys
  }
  // The row object is stable while its id may be swapped in place (temp → server id).
  const row = (m: Message) => `rk${renderKey(m) ?? m.id}`
  const identity = (m: Message) => m.sourceMessageId ?? row(m)

  const pushReasoning = (m: Message) => {
    const hasData = hasText(m.reasoning_content)
    const settled = m.reasoningStatus !== 'thinking'
    if (!hasData && settled) return
    const key = unique(`${identity(m)}:r`, `${row(m)}:r`)
    keysOf(m).reasoning = key
    steps.push({ key, kind: 'reasoning', hasData, settled })
  }

  const pushContent = (m: Message) => {
    // A reply with nothing yet but what went wrong on the way shows that alone.
    const hasData = hasText(m.content) || !!m.images?.length || !!m.trouble
    const settled = m.status !== 'streaming'
    // A tool row's own (empty) body never waits; its tools step stands for it.
    if (!hasData && (settled || m.tool_calls?.length)) return
    const key = unique(`${identity(m)}:c`, `${row(m)}:c`)
    keysOf(m).content = key
    steps.push({ key, kind: 'content', hasData, settled })
  }

  const pushTools = (lead: Message, members: Message[]) => {
    const key = unique(`${identity(lead)}:t`, `${row(lead)}:t`)
    const ids: string[] = []
    let settled = true
    for (const m of members) {
      keysOf(m).tools = key
      for (const tc of m.tool_calls ?? []) {
        ids.push(tc.id)
        toolStep.set(tc.id, key)
        if (!toolSettled(tc)) settled = false
      }
    }
    stepTools.set(key, ids)
    steps.push({ key, kind: 'tools', hasData: true, settled })
  }

  // Index past the last parallel group member already taken as a unit.
  let consumed = 0
  messages.forEach((m, i) => {
    if (i < consumed) return
    if (isExempt(m)) {
      const key = `${row(m)}:x`
      keysOf(m).exempt = key
      steps.push({ key, kind: 'content', hasData: true, settled: true, exempt: true })
      return
    }
    if (isToolCallOnly(m)) {
      // Consecutive tool rows of one model message = one parallel group.
      const members = [m]
      const sibling = (next: Message | undefined) =>
        !!next &&
        m.sourceMessageId !== undefined &&
        isToolCallOnly(next) &&
        !isExempt(next) &&
        next.sourceMessageId === m.sourceMessageId
      for (let j = i + 1; ; j++) {
        const next = messages[j]
        if (!next || !sibling(next)) break
        members.push(next)
      }
      members.forEach(pushReasoning)
      pushTools(m, members)
      consumed = i + members.length
      return
    }
    pushReasoning(m)
    if (m.tool_calls?.length) pushTools(m, [m])
    pushContent(m)
  })

  return { steps, byMessage, toolStep, stepTools }
}
