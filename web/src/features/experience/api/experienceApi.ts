import { chatApiClient, getRuntimeApiUrl } from '@/shared/api/base'
import type { RecordingBundle, RecordingSummary } from '@/shared/experience/types'

// Admin experience-lab API: stored recordings, one bundle each. The recorder's
// own upload is not here: it goes straight through the transport seam so it
// never records itself.

const RECORDINGS = '/api/experience/recordings'
const recordingPath = (id: string) => `${RECORDINGS}/${encodeURIComponent(id)}`

export interface RecordingAnnotation {
  name: string
  notes: string
  regression: boolean
}
/** GET /experience/recordings query; unset fields are not sent. */
export interface RecordingQuery {
  /** Exactly this recording (a ?case= link). */
  id?: string
  source?: 'client' | 'server'
  run?: string
  thread?: string
  user?: string
  model?: string
  regression?: 'true' | 'false'
  /** Only recordings with an error (has_error). */
  errors_only?: true
  from?: string
  to?: string
  limit?: number
  cursor?: string
}
export interface RecordingPage {
  items: RecordingSummary[]
  /** Absent on the last page. */
  next_cursor?: string
}

/** One page of recordings, newest first. */
export const listRecordings = async (query: RecordingQuery) =>
  (await chatApiClient.get<RecordingPage>(RECORDINGS, { params: query })).data

/** A recording's whole bundle (stored gzip; the browser decodes it). */
export const recordingBundle = async (id: string) =>
  (await chatApiClient.get<RecordingBundle>(`${recordingPath(id)}/bundle`)).data

/** Where the browser downloads a recording's bundle as a file, with the admin session. */
export const recordingDownloadUrl = (id: string) =>
  getRuntimeApiUrl(`${recordingPath(id)}/bundle?download=1`)

export const annotateRecording = async (id: string, annotation: RecordingAnnotation) => {
  await chatApiClient.patch(recordingPath(id), annotation)
}
