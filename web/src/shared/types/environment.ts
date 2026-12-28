export interface InitialTreeEnvironment {
  machine_ids?: string[]
  world_ids?: string[]
  unmounted_machine_ids?: string[]
  focus?: {
    kind: 'none' | 'machine' | 'sandbox'
    machine_id?: string
    world_id?: string
  }
}

export type ServerEnvironmentFocus =
  | { kind: 'machine'; machineId: string }
  | { kind: 'sandbox'; worldId: string; name?: string }
