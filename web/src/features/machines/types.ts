// A user's own computer paired via the `mochy` CLI. Field names mirror
// the backend JSON (snake_case), like the container-inspector types.
export interface UserMachine {
  id: string
  name: string
  os: string
  arch: string
  hostname: string
  fingerprint: string
  client_version: string
  online: boolean
  // Whether the connected client can send model requests for a provider;
  // only known while online. Older backends omit it.
  supports_model_requests?: boolean
  created_at: string
  last_seen_at: string | null
}

export interface MachineListResponse {
  machines: UserMachine[]
}

// Whether other computers can pair with this server, and the caller's
// machine that is this server's own host (read-only; null when none).
export interface HostMachineResponse {
  pairing: boolean
  host: UserMachine | null
}

// What the pairing code resolves to before the user confirms it.
export interface PairPreview {
  code: string
  hostname: string
  os: string
  arch: string
  fingerprint: string
  client_version: string
  expires_at: string
}

export interface PairConfirmResponse {
  status: string
}

export interface BranchEnvironmentMount {
  machine_id: string
  attached_at: string
}

export interface BranchWorldMount {
  world_id: string
  name?: string
  lifecycle?: 'persistent_workspace' | 'ephemeral_sandbox'
}

// A default sandbox selection must be authorized even without a world id.
// Clearing focus alone leaves the next target to normal branch resolution.
export type BranchFocusTarget =
  | { kind: 'machine'; machine_id: string }
  | { kind: 'sandbox'; world_id?: string }
  | { kind: 'none' }

export interface BranchEnvironmentFocus {
  kind?: 'none' | 'machine' | 'sandbox'
  machine_id?: string
  environment_id?: string
  world_id?: string
  name?: string
}

export interface BranchEnvironmentResponse {
  branch_id: string
  tree_id: string
  trust?: 'personal' | 'isolated'
  env_locked?: boolean
  focus?: BranchEnvironmentFocus | null
  mounts: BranchEnvironmentMount[]
  mounted_worlds?: Array<string | BranchWorldMount>
  unmounted_machines?: string[]
}

// The owner's default machine and this server's own host, "" for none, and
// whether a sandbox runs: only then is no machine a place to work.
export interface DefaultMachineResponse {
  machine_id: string
  host_id: string
  sandbox?: boolean
  sandbox_locked?: boolean
}

export type { InitialTreeEnvironment, ServerEnvironmentFocus } from '@/shared/types/environment'
