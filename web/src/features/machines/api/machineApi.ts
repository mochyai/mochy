import type {
  BranchEnvironmentResponse,
  BranchFocusTarget,
  DefaultMachineResponse,
  HostMachineResponse,
  MachineListResponse,
  PairConfirmResponse,
  PairPreview,
  UserMachine,
} from '../types'
import { chatApiClient } from '@/shared/api/base'
import { requestWithPolicy } from '@/shared/api/request'
import { onAccountReset } from '@/shared/lib/accountReset'

const PAIR_CODE_LENGTH = 8

// Users may type the code lowercase, with spaces, or without the dash. Strip
// everything but letters/digits and re-insert the dash: "abcd efgh" → "ABCD-EFGH".
export const normalizePairCode = (input: string): string => {
  const raw = input.toUpperCase().replace(/[^A-Z0-9]/g, '')
  if (raw.length !== PAIR_CODE_LENGTH) return raw
  return `${raw.slice(0, 4)}-${raw.slice(4)}`
}

export const isValidPairCode = (input: string): boolean =>
  /^[A-Z0-9]{4}-[A-Z0-9]{4}$/.test(normalizePairCode(input))

export const fetchMachines = async (): Promise<UserMachine[]> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<MachineListResponse>('/api/machines', {
        signal,
      })
      return response.data?.machines ?? []
    },
    { retryCount: 1, timeoutMs: 10000 }
  )
}

// Whether other computers can pair here (a server only its own host reaches
// cannot), and this server's own host among the caller's machines.
export const fetchHostMachine = async (): Promise<HostMachineResponse> => {
  const response = await chatApiClient.get<HostMachineResponse>('/api/machines/host')
  return { pairing: response.data?.pairing ?? true, host: response.data?.host ?? null }
}

export const renameMachine = async (id: string, name: string): Promise<UserMachine> => {
  const response = await chatApiClient.patch<UserMachine>(
    `/api/machines/${encodeURIComponent(id)}`,
    { name }
  )
  return response.data
}

export const revokeMachine = async (id: string): Promise<void> => {
  await chatApiClient.delete(`/api/machines/${encodeURIComponent(id)}`)
}

export const fetchPairPreview = async (code: string): Promise<PairPreview> => {
  const response = await chatApiClient.get<PairPreview>(
    `/api/machines/pair/${encodeURIComponent(normalizePairCode(code))}`
  )
  return response.data
}

export const confirmPair = async (code: string, name: string): Promise<PairConfirmResponse> => {
  const response = await chatApiClient.post<PairConfirmResponse>('/api/machines/pair/confirm', {
    code: normalizePairCode(code),
    name,
  })
  return response.data
}

// Where this deployment's users download the client (a release folder with
// the binaries, SHA256SUMS and install scripts).
export const fetchDownloadURL = async (): Promise<string> => {
  const response = await chatApiClient.get<{ download_url: string }>('/api/machines/install')
  return response.data?.download_url ?? ''
}

// The token comes from the link mochy opened (?pair=); it names the
// same pending pairing as the code, without anything to type.
export const fetchPairPreviewByToken = async (token: string): Promise<PairPreview> => {
  const response = await chatApiClient.get<PairPreview>('/api/machines/pair', {
    params: { token },
  })
  return response.data
}

export const confirmPairByToken = async (
  token: string,
  name: string
): Promise<PairConfirmResponse> => {
  const response = await chatApiClient.post<PairConfirmResponse>('/api/machines/pair/confirm', {
    token,
    name,
  })
  return response.data
}

const branchTrustByThread = new Map<string, 'personal' | 'isolated'>()
const branchEnvByThread = new Map<string, BranchEnvironmentResponse>()
let accountEpoch = 0

onAccountReset(() => {
  accountEpoch++
  branchTrustByThread.clear()
  branchEnvByThread.clear()
})

export const lastBranchTrust = (threadId: string): 'personal' | 'isolated' | undefined =>
  branchTrustByThread.get(threadId)

export const lastBranchEnvironment = (threadId: string): BranchEnvironmentResponse | undefined =>
  branchEnvByThread.get(threadId)

export const fetchBranchEnvironment = async (
  threadId: string
): Promise<BranchEnvironmentResponse> => {
  const epoch = accountEpoch
  const response = await chatApiClient.get<BranchEnvironmentResponse>(
    `/api/branches/${encodeURIComponent(threadId)}/environment`
  )
  const data = response.data
  if (epoch === accountEpoch) {
    if (data) {
      branchEnvByThread.set(threadId, data)
      const trust = data.trust
      if (trust === 'isolated' || trust === 'personal') branchTrustByThread.set(threadId, trust)
      else branchTrustByThread.delete(threadId)
    } else {
      branchEnvByThread.delete(threadId)
      branchTrustByThread.delete(threadId)
    }
  }
  return (
    data ?? {
      branch_id: threadId,
      tree_id: '',
      mounts: [],
    }
  )
}

// "" means no machine is mounted to this conversation.
export const fetchSessionMachine = async (threadId: string): Promise<string> => {
  const data = await fetchBranchEnvironment(threadId)
  if (data.focus?.machine_id) return data.focus.machine_id
  return data.mounts?.[0]?.machine_id ?? ''
}

// Mounts a machine or virtual workspace world onto a branch.
export const mountBranchEnvironment = async (
  threadId: string,
  payload: { machine_id?: string; world_id?: string }
): Promise<void> =>
  requestWithPolicy(
    async (signal) => {
      await chatApiClient.post(
        `/api/branches/${encodeURIComponent(threadId)}/environment/mounts`,
        payload,
        { signal }
      )
    },
    { retryCount: 0, timeoutMs: 10000 }
  )

// Explicitly removes (kicks off) a single mounted machine from a branch.
export const unmountBranchMachine = async (threadId: string, machineId: string): Promise<void> =>
  requestWithPolicy(
    async (signal) => {
      await chatApiClient.delete(
        `/api/branches/${encodeURIComponent(threadId)}/environment/mounts/${encodeURIComponent(machineId)}`,
        { signal }
      )
    },
    { retryCount: 0, timeoutMs: 10000 }
  )

// Explicitly removes a single mounted world from a branch.
export const unmountBranchWorld = async (threadId: string, worldId: string): Promise<void> =>
  requestWithPolicy(
    async (signal) => {
      await chatApiClient.delete(
        `/api/branches/${encodeURIComponent(threadId)}/environment/world-mounts/${encodeURIComponent(worldId)}`,
        { signal }
      )
    },
    { retryCount: 0, timeoutMs: 10000 }
  )

// Switches the active focus among already-mounted environments on a branch.
export const putBranchFocus = async (threadId: string, target: BranchFocusTarget): Promise<void> =>
  requestWithPolicy(
    async (signal) => {
      await chatApiClient.put(
        `/api/branches/${encodeURIComponent(threadId)}/environment/focus`,
        target,
        { signal }
      )
    },
    { retryCount: 0, timeoutMs: 10000 }
  )

// Toggles live environment lock on a branch (iOS orientation-lock semantics).
export const putBranchEnvLock = async (
  threadId: string,
  locked: boolean
): Promise<BranchEnvironmentResponse | undefined> => {
  const epoch = accountEpoch
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.put<BranchEnvironmentResponse | undefined>(
        `/api/branches/${encodeURIComponent(threadId)}/environment/lock`,
        { locked },
        { signal }
      )
      const data = response?.data
      if (data && typeof data === 'object' && 'branch_id' in data) {
        if (epoch === accountEpoch) {
          branchEnvByThread.set(threadId, data)
          if (data.trust === 'isolated' || data.trust === 'personal') {
            branchTrustByThread.set(threadId, data.trust)
          }
        }
        return data
      }
      return undefined
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

// Mounts (machineId) or unmounts ("") right away, even during a running reply.
// Native endpoints return 204 No Content; returns the applied machine id.
export const putSessionMachine = async (threadId: string, machineId: string): Promise<string> =>
  requestWithPolicy(
    async (signal) => {
      const encodedId = encodeURIComponent(threadId)
      const trimmed = machineId.trim()
      if (trimmed !== '') {
        await chatApiClient.post(
          `/api/branches/${encodedId}/environment/mounts`,
          { machine_id: trimmed },
          { signal }
        )
        return trimmed
      }
      await chatApiClient.delete(`/api/branches/${encodedId}/environment/mounts`, { signal })
      return ''
    },
    // Not idempotent across a concurrent change from another tab; never retry.
    { retryCount: 0, timeoutMs: 10000 }
  )

// The owner's default machine, what a new conversation mounts, and this
// server's own host, which fetchMachines leaves out; "" is none. sandbox
// says a sandbox runs, the only place to work without a machine.
export const fetchDefaultMachine = async (): Promise<{
  machineId: string
  hostId: string
  sandbox: boolean
  sandboxLocked?: boolean
}> => {
  const response = await chatApiClient.get<DefaultMachineResponse>('/api/environment/default')
  return {
    machineId: response.data?.machine_id ?? '',
    hostId: response.data?.host_id ?? '',
    ...(response.data?.sandbox_locked === true ? { sandboxLocked: true } : {}),
    sandbox: !!response.data?.sandbox,
  }
}

// Sets the owner's default machine ("" = none) immediately.
// Native PUT returns 204 No Content; return the trimmed machine id.
export const putDefaultMachine = async (machineId: string): Promise<string> =>
  requestWithPolicy(
    async (signal) => {
      const trimmed = machineId.trim()
      await chatApiClient.put('/api/environment/default', { machine_id: trimmed }, { signal })
      return trimmed
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
