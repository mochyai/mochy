import { chatApiClient } from '@/shared/api/base'

const TIME_ZONE_PATH = '/api/user/time-zone'
const savedListeners = new Set<() => void>()

/** Subscribes to successful user time-zone saves; returns an unsubscribe callback. */
export const onTimeZoneSaved = (listener: () => void): (() => void) => {
  savedListeners.add(listener)
  return () => {
    savedListeners.delete(listener)
  }
}

/** The user's stored time zone, an IANA name; '' when none is set. */
export const getTimeZone = async (): Promise<string> => {
  const response = await chatApiClient.get<{ time_zone?: unknown }>(TIME_ZONE_PATH)
  const zone = response.data?.time_zone
  return typeof zone === 'string' ? zone : ''
}

/** Stores the user's time zone; the server refuses a name that is not an IANA zone. */
export const setTimeZone = async (zone: string): Promise<void> => {
  await chatApiClient.put(TIME_ZONE_PATH, { time_zone: zone })
  for (const listener of savedListeners) {
    listener()
  }
}
