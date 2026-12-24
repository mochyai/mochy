import { expect, it } from 'vitest'
import { parseRunStop, troubleFromStop } from './runStop'

it('restores a structured failure from the activity feed without inferring it from text', () => {
  const stop = { kind: 'channel_failed', provider_id: 'managed:a', error: 'credits_exhausted' }
  const legacy = parseRunStop(stop)
  if (!legacy) throw new Error('missing legacy stop')
  expect(troubleFromStop(legacy, 0).failureKind).toBeUndefined()
  const saved = parseRunStop({ ...stop, failure_kind: 'credits_exhausted' })
  if (!saved) throw new Error('missing stop')
  expect(troubleFromStop(saved, 0)).toMatchObject({
    channelId: 'managed:a',
    failureKind: 'credits_exhausted',
  })
})
