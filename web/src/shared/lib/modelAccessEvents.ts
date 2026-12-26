const modelPrefListeners = new Set<() => void>()

/** Subscribes to server-pushed model preference/visibility updates (`pref-changed`). */
export const onModelPrefChanged = (listener: () => void): (() => void) => {
  modelPrefListeners.add(listener)
  return () => {
    modelPrefListeners.delete(listener)
  }
}

/** Notifies subscribers that model or deployment-channel visibility preferences changed. */
export const notifyModelPrefChanged = (): void => {
  for (const listener of modelPrefListeners) {
    listener()
  }
}
