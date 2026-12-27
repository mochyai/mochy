import { computed, shallowRef, triggerRef } from 'vue'
import { SCHEMA_VERSION, type RecordingBundle, type RecordingEvent } from './types'
import { appendEvents, createTimelineBuilder, type Lane, type Source } from './timeline'

export type LaneState = Lane

/** Local-only playback session for constructed scenarios and imported JSON bundles. */
export function createLabSession() {
  const lanes = shallowRef<LaneState[]>([])
  const primary = shallowRef('')
  let build = createTimelineBuilder()
  const timeline = computed(() => build(lanes.value, primary.value))
  const primaryLane = computed(() => lanes.value.find((lane) => lane.id === primary.value))

  function reset() {
    build = createTimelineBuilder()
    lanes.value = []
    primary.value = ''
  }

  /** Open an in-memory bundle (import or constructed scenario); one lane per recording. */
  function openLocal(bundle: RecordingBundle, prefer?: Source) {
    reset()
    const groups = new Map<string, LaneState>()
    for (const event of bundle.events) {
      const id = event.recording_id || event.source
      let lane = groups.get(id)
      if (!lane)
        groups.set(
          id,
          (lane = {
            id,
            source: event.source,
            runId: event.source === 'server' ? event.run_id : undefined,
            events: [],
          })
        )
      lane.events.push(event)
    }
    for (const lane of groups.values()) appendEvents(lane, lane.events.splice(0))
    lanes.value = [...groups.values()]
    primary.value =
      lanes.value.find((lane) => lane.source === prefer)?.id ?? lanes.value[0]?.id ?? ''
  }

  /** Append events to the primary local lane (constructed scenarios report as they build). */
  function pushLocal(events: RecordingEvent[]) {
    const lane = primaryLane.value
    if (!lane) {
      openLocal({ schema_version: SCHEMA_VERSION, events })
      return
    }
    appendEvents(lane, events)
    triggerRef(lanes)
  }

  function setPrimary(id: string) {
    if (lanes.value.some((lane) => lane.id === id)) primary.value = id
  }

  return {
    lanes,
    primary,
    primaryLane,
    timeline,
    openLocal,
    pushLocal,
    setPrimary,
    reset,
  }
}
