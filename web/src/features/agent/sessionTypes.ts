import { t, type PlainMessageKey } from '@/shared/i18n'
import type { DraftConfig, PresetOverride } from './overrideSchema'
import type { AgentEnvPolicy } from './types'
export type { AgentEnvPolicy, WorkMode } from './types'
export type { DraftConfig, PresetOverride, SessionOverrideKey } from './overrideSchema'

export interface SaveTargetSnapshot {
  targetId: string | null
  baseVersion: number | null
  initialAction: 'update' | 'new'
  initialName: string
  overrideSnapshot: PresetOverride
  draftSnapshot: DraftConfig
  instructionPreview: string
  baseDescription?: string
  baseMode?: 'agent' | 'chat'
  baseMemorySections?: string[]
  baseEnvPolicy?: AgentEnvPolicy
}

export interface ToolOption {
  id: string
  name: string
  description: string
}

const TOOL_LABEL_KEYS: Record<string, { name: PlainMessageKey; description: PlainMessageKey }> = {
  agent: { name: 'chat.agent.tool.agent.name', description: 'chat.agent.tool.agent.desc' },
  web: { name: 'chat.agent.tool.web.name', description: 'chat.agent.tool.web.desc' },
  s3: { name: 'chat.agent.tool.s3.name', description: 'chat.agent.tool.s3.desc' },
  runner: { name: 'chat.agent.tool.runner.name', description: 'chat.agent.tool.runner.desc' },
  image: { name: 'chat.agent.tool.image.name', description: 'chat.agent.tool.image.desc' },
}

export function getToolLabel(id: string): Omit<ToolOption, 'id'> {
  const keys = TOOL_LABEL_KEYS[id]
  if (keys) return { name: t(keys.name), description: t(keys.description) }
  return { name: id, description: t('chat.agent.toolDefaultDesc') }
}
