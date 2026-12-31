export interface MachinesChangedEvent {
  resync: boolean
}

const machineChangeListeners = new Set<(event: MachinesChangedEvent) => void>()

/** Subscribes to machine/device state change notifications (`pref-changed` or desktop bridge). */
export const onMachinesChanged = (
  listener: (event: MachinesChangedEvent) => void
): (() => void) => {
  machineChangeListeners.add(listener)
  return () => {
    machineChangeListeners.delete(listener)
  }
}

/** Notifies subscribers that machine connection, pairing, or default state may have changed. */
export const notifyMachinesChanged = (event?: { resync?: boolean }): void => {
  const payload: MachinesChangedEvent = { resync: Boolean(event?.resync) }
  for (const listener of [...machineChangeListeners]) {
    listener(payload)
  }
}
