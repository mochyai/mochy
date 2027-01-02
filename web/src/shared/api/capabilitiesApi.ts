import { chatApiClient } from '@/shared/api/base'
import { parseHttpsOrigin } from '@/shared/utils/signedUrl'

export type PreviewMode = 'isolated_proxy' | 'disabled'

export interface DeploymentCapabilities {
  form: string
  identity: string
  sandboxes: string[]
  sandboxTiers: string[]
  sandboxProfiles: string[]
  previewMode: PreviewMode
  isolationAvailable: boolean
  strongIsolation: boolean
  webSearch: boolean
  blobPublicUrl: boolean
  blobPublicOrigin: string
  cloudSpace: boolean
  machinesEnabled: boolean
  clientExecutor?: boolean
  extensions?: string[]
  /** The memory service runs: its sections are served. */
  memory: boolean
}

interface RawCapabilitiesResponse {
  form?: unknown
  identity?: unknown
  sandboxes?: unknown
  sandbox_tiers?: unknown
  sandbox_profiles?: unknown
  preview_mode?: unknown
  isolation_available?: unknown
  strong_isolation?: unknown
  web_search?: unknown
  blob_public_url?: unknown
  blob_public_origin?: unknown
  cloud_space?: unknown
  machines_enabled?: unknown
  client_executor?: unknown
  extensions?: unknown
  memory?: unknown
}

const stringArray = (value: unknown): string[] =>
  Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []

export const fetchCapabilities = async (signal?: AbortSignal): Promise<DeploymentCapabilities> => {
  // /api/capabilities is unauthenticated public metadata; omit credentials so
  // cross-origin setups work cleanly with Access-Control-Allow-Origin: *.
  const response = await chatApiClient.get<RawCapabilitiesResponse>('/api/capabilities', {
    signal,
    withCredentials: false,
  })
  const data = response.data ?? {}
  return {
    form: typeof data.form === 'string' ? data.form : '',
    identity: typeof data.identity === 'string' ? data.identity : '',
    sandboxes: stringArray(data.sandboxes),
    sandboxTiers: stringArray(data.sandbox_tiers),
    sandboxProfiles: stringArray(data.sandbox_profiles),
    previewMode: data.preview_mode === 'isolated_proxy' ? 'isolated_proxy' : 'disabled',
    isolationAvailable: data.isolation_available === true,
    strongIsolation: data.strong_isolation === true,
    webSearch: data.web_search === true,
    blobPublicUrl: data.blob_public_url === true,
    blobPublicOrigin: parseHttpsOrigin(data.blob_public_origin),
    // Older servers that pre-date the cloud_space flag always exposed cloud space.
    cloudSpace: typeof data.cloud_space === 'boolean' ? data.cloud_space : true,
    machinesEnabled: data.machines_enabled === true,
    clientExecutor: data.client_executor === true,
    extensions: stringArray(data.extensions),
    memory: data.memory === true,
  }
}
