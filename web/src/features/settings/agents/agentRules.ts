// The rules the Agent pages follow, kept apart from them so they can be tested: what a
// new agent starts from, what its row says, what keeps it from being saved.
import type {
  Agent,
  AgentConfiguration,
  AgentEnvPolicy,
  CreateAgentRequest,
  MemorySection,
} from '@/features/agent'
import { readThinking, thinkingSummary, thinkingWithin } from '@/features/agent/thinking'
import { ladderOf } from '@/features/provider'
import { t } from '@/shared/i18n'
import { firstUsableModel, sendProblem, type ModelWorld } from '../models/modelRules'

/** An agent as its page edits it: every field the server keeps, the model always named. */
export interface AgentDraft {
  name: string
  description: string
  system_prompt: string
  model: string
  image_model: string
  thinking: string
  tools: string[]
  skills: string[]
  memory_sections: string[]
  envPolicy: AgentEnvPolicy
}

/**
 * The form for an agent, or for a new one: the server's default configuration on the
 * first model that can send now. There is no default model: an agent names its own, and
 * one saved without (before models were required) shows none until one is chosen.
 */
export const draftOf = (
  world: ModelWorld,
  agent: Agent | undefined,
  defaults: AgentConfiguration | null
): AgentDraft => ({
  name: agent?.name ?? '',
  description: agent?.description ?? '',
  system_prompt: agent ? agent.system_prompt : (defaults?.system_prompt ?? ''),
  model: agent ? (agent.model ?? '') : firstUsableModel(world),
  image_model: agent ? (agent.image_model ?? '') : (defaults?.image_model ?? ''),
  thinking: readThinking(agent ? agent.thinking : defaults?.thinking),
  tools: [...((agent ? agent.tools : defaults?.tools) ?? [])],
  skills: [...((agent ? agent.skills : defaults?.skills) ?? [])],
  memory_sections: [...(agent?.memory_sections ?? [])],
  envPolicy: agent?.envPolicy === 'isolated' ? 'isolated' : 'default',
})

/** What the server is sent: the draft, its name trimmed. */
export const requestOf = (d: AgentDraft): CreateAgentRequest => ({
  name: d.name.trim(),
  description: d.description,
  system_prompt: d.system_prompt,
  model: d.model,
  ...(d.image_model ? { image_model: d.image_model } : {}),
  thinking: d.thinking,
  tools: [...d.tools],
  skills: [...d.skills],
  memory_sections: [...d.memory_sections],
  envPolicy: d.envPolicy,
})

/** A memory section's row on the agent's page; missing when the server no longer has it. */
export interface MemoryRow {
  name: string
  description: string
  missing: boolean
}

/**
 * The memory section rows: those the server lists, then the chosen ones it no longer has,
 * kept so they can be unchosen. While the list is unknown (loading, failed, or the
 * deployment runs without memory) the chosen ones alone, none of them called missing.
 */
export const memoryRowsOf = (
  sections: MemorySection[] | null | undefined,
  chosen: string[]
): MemoryRow[] => {
  if (!sections) return chosen.map((name) => ({ name, description: '', missing: false }))
  const listed = new Set(sections.map((s) => s.name))
  return [
    ...sections.map((s) => ({ name: s.name, description: s.description, missing: false })),
    ...chosen
      .filter((n) => !listed.has(n))
      .map((name) => ({ name, description: '', missing: true })),
  ]
}

/** Why the name cannot be saved; '' when it can. Names are unique among the user's agents. */
export const nameProblem = (name: string, agents: Pick<Agent, 'id' | 'name'>[], self?: string) => {
  const n = name.trim()
  if (!n) return t('settings.agents.nameRequired')
  return agents.some((a) => a.id !== self && a.name.trim() === n)
    ? t('settings.agents.nameTaken')
    : ''
}

/** The model's name, or its ID while the list does not have it. */
export const modelNameOf = (world: ModelWorld, id: string) =>
  world.catalog.find((m) => m.id === id)?.name ?? id

/**
 * The level an agent thinks at on its model, by the word that is sent: its choice, moved
 * to the model's nearest as the backend moves it. '' for a model with no levels.
 */
export const thinkingOn = (world: ModelWorld, model: string, thinking: unknown) => {
  const m = world.catalog.find((x) => x.id === model)
  const ladder = m ? ladderOf(m) : []
  return ladder.length ? thinkingWithin(readThinking(thinking), ladder) : ''
}

/**
 * An agent's row, after its name: the model, how hard it thinks, how many tools —
 * "Claude Opus 5.5 · 思考 auto · 3 个工具". The avatar shows the model; this names it.
 */
export const agentSummary = (
  world: ModelWorld,
  a: { model: string; thinking?: unknown; tools: string[] }
) => {
  const parts = [modelNameOf(world, a.model)]
  const level = thinkingOn(world, a.model, a.thinking)
  if (level) parts.push(thinkingSummary(level))
  if (a.tools.length) parts.push(t('settings.agents.toolCount', { count: a.tools.length }))
  return parts.join(' · ')
}

/**
 * What keeps the agent's model from sending, as the model list says it; while the model
 * is still listed, after its name. '' when it can send.
 */
export const agentWarning = (world: ModelWorld, model: string) => {
  if (!model) return t('settings.agents.noModelSelected')
  const problem = sendProblem(world, model)
  if (!problem) return ''
  return world.catalog.some((m) => m.id === model)
    ? `${modelNameOf(world, model)} · ${problem}`
    : problem
}
