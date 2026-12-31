import type {
  Agent,
  AgentConfiguration,
  AgentListResponse,
  CreateAgentRequest,
  MemorySection,
  PatchAgentOverridesRequest,
  RegistrySkillsResponse,
  RegistryToolsResponse,
  UpdateAgentRequest,
} from '@/features/agent/types'
import type { ThinkingLevel } from '@/features/agent/thinking'
import { SESSION_OVERRIDE_WIRE_KEYS } from '@/features/agent/overrideSchema'
import { chatApiClient } from '@/shared/api/base'
import { isApiClientError } from '@/shared/api/errors'
import { requestWithPolicy } from '@/shared/api/request'
import { t } from '@/shared/i18n'

export function agentConflictMessage(err: unknown): string | undefined {
  if (!isApiClientError(err) || err.status !== 409) return undefined
  const code = err.code
  if (code === 'conflict') return t('chat.agent.conflict')
  if (code === 'name_taken') return t('chat.agent.nameTaken')
  return err.message || t('chat.agent.saveConflict')
}

interface ApiAgentSpec {
  name: string
  description?: string
  instructions: string
  model?: string
  model_key?: string
  image_model?: string
  image_model_key?: string
  thinking?: string
  mode: 'agent' | 'chat'
  tool_groups?: string[]
  skills?: string[]
  memory_sections?: string[]
  env_policy?: string
  default_lock_env?: boolean
}

interface ApiAgent {
  id: string
  kind: string
  version: number
  read_only: boolean
  spec: ApiAgentSpec
  created_at?: string
  updated_at?: string
}

interface ApiDefaultConfig {
  model?: string
  model_key?: string
  image_model?: string
  image_model_key?: string
  thinking?: string
  instructions?: string
  tool_groups?: string[]
  skills?: string[]
}

interface ApiAgentsListResponse {
  agents: ApiAgent[]
  default_config?: ApiDefaultConfig
}

interface ApiToolsResponse {
  tools?: unknown[]
  groups?: string[]
}

interface ApiSkill {
  name: string
  description: string
  disable_model_invocation?: boolean
}

interface ApiSkillsResponse {
  skills?: ApiSkill[]
}

interface ApiMemorySectionsResponse {
  sections?: { name: string; description?: string }[]
}

const configFieldsFromApi = (c: {
  model?: string
  model_key?: string
  image_model?: string
  image_model_key?: string
  thinking?: string
  instructions?: string
  tool_groups?: string[]
  skills?: string[]
}) => {
  const imageModel = c.image_model_key || c.image_model || ''
  return {
    model: c.model_key || c.model || '',
    ...(imageModel ? { image_model: imageModel } : {}),
    thinking: ((c.thinking ?? '') || null) as ThinkingLevel | null,
    system_prompt: c.instructions ?? '',
    tools: [...(c.tool_groups ?? [])],
    skills: [...(c.skills ?? [])],
  }
}

const agentFromApi = (a: ApiAgent): Agent => ({
  id: a.id,
  version: a.version,
  mode: a.spec.mode === 'chat' ? 'chat' : 'agent',
  name: a.spec.name,
  description: a.spec.description ?? '',
  ...configFieldsFromApi(a.spec),
  memory_sections: [...(a.spec.memory_sections ?? [])],
  envPolicy:
    a.spec.default_lock_env === true || a.spec.env_policy === 'isolated' ? 'isolated' : 'default',
  created_at: a.created_at ?? '',
  updated_at: a.updated_at ?? '',
})

const defaultConfigFromApi = (c?: ApiDefaultConfig): AgentConfiguration | undefined =>
  c ? configFieldsFromApi(c) : undefined

const specToApi = (req: CreateAgentRequest | UpdateAgentRequest): ApiAgentSpec => ({
  name: req.name,
  description: req.description ?? '',
  instructions: req.system_prompt,
  model: req.model ?? '',
  ...(req.image_model ? { image_model: req.image_model } : {}),
  thinking: req.thinking ?? '',
  mode: req.mode === 'chat' ? 'chat' : 'agent',
  tool_groups: [...(req.tools ?? [])],
  skills: [...(req.skills ?? [])],
  ...(req.memory_sections ? { memory_sections: [...req.memory_sections] } : {}),
  ...(req.envPolicy !== undefined
    ? {
        default_lock_env: req.envPolicy === 'isolated',
      }
    : {}),
})

const runApi = <T>(op: (signal: AbortSignal) => Promise<T>, retryCount = 0): Promise<T> =>
  requestWithPolicy(op, { retryCount, timeoutMs: 10000 })

export const fetchAgents = (): Promise<AgentListResponse> =>
  runApi(async (signal) => {
    const response = await chatApiClient.get<ApiAgentsListResponse>('/api/agents', { signal })
    return {
      agents: (response.data.agents ?? []).filter((a) => !a.read_only).map(agentFromApi),
      default_config: defaultConfigFromApi(response.data.default_config),
    }
  }, 1)

export const createAgent = (req: CreateAgentRequest): Promise<Agent> =>
  runApi(async (signal) => {
    const response = await chatApiClient.post<ApiAgent>(
      '/api/agents',
      { spec: specToApi(req) },
      { signal }
    )
    return agentFromApi(response.data)
  })

export const updateAgent = (id: string, req: UpdateAgentRequest): Promise<Agent> =>
  runApi(async (signal) => {
    const response = await chatApiClient.put<ApiAgent>(
      `/api/agents/${encodeURIComponent(id)}`,
      { version: req.version, spec: specToApi(req) },
      { signal }
    )
    return agentFromApi(response.data)
  })

export const patchAgentOverrides = (id: string, req: PatchAgentOverridesRequest): Promise<Agent> =>
  runApi(async (signal) => {
    const body: Record<string, unknown> = { version: req.version }
    if (req.name !== undefined) body.name = req.name
    const record = req as unknown as Record<string, unknown>
    for (const wireKey of SESSION_OVERRIDE_WIRE_KEYS) {
      const value = record[wireKey]
      if (value !== undefined) body[wireKey] = Array.isArray(value) ? [...value] : value
    }
    const response = await chatApiClient.patch<ApiAgent>(
      `/api/agents/${encodeURIComponent(id)}`,
      body,
      { signal }
    )
    return agentFromApi(response.data)
  })

export const deleteAgent = (id: string, version: number): Promise<void> =>
  runApi(async (signal) => {
    await chatApiClient.delete(`/api/agents/${encodeURIComponent(id)}`, {
      params: { version },
      signal,
    })
  })

export const fetchRegistryTools = (): Promise<RegistryToolsResponse> =>
  runApi(async (signal) => {
    const response = await chatApiClient.get<ApiToolsResponse>('/api/tools', { signal })
    return { tools: response.data.groups ?? [] }
  }, 1)

export const reorderAgents = async (ids: string[]): Promise<void> => {
  await chatApiClient.post('/api/agents/reorder', { ids })
}

export const fetchRegistrySkills = (): Promise<RegistrySkillsResponse> =>
  runApi(async (signal) => {
    const response = await chatApiClient.get<ApiSkillsResponse>('/api/skills', { signal })
    return {
      skills: (response.data.skills ?? [])
        .filter((s) => !s.disable_model_invocation)
        .map((s) => ({ name: s.name, description: s.description })),
    }
  }, 1)

/**
 * The caller's memory sections, by name. Served only where the deployment runs memory,
 * which its capabilities say; read it only there.
 */
export const fetchMemorySections = async (): Promise<MemorySection[]> =>
  runApi(async (signal) => {
    const response = await chatApiClient.get<ApiMemorySectionsResponse>('/api/memory/sections', {
      signal,
    })
    return (response.data.sections ?? []).map((s) => ({
      name: s.name,
      description: s.description ?? '',
    }))
  }, 1)
