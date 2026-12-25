import { describe, expect, it } from 'vitest'
import { createHttpStatusError, normalizeApiError } from './errors'

const bytes = (value: unknown): ArrayBuffer =>
  new TextEncoder().encode(JSON.stringify(value)).buffer as ArrayBuffer

describe('createHttpStatusError', () => {
  it.each([400, 401, 403, 409, 500])(
    'takes code and message from the error body on %i',
    (status) => {
      const err = createHttpStatusError(status, 'Status Text', {
        error: 'name_taken',
        message: 'name taken',
      })
      expect(err).toMatchObject({ status, code: 'name_taken', message: 'name taken' })
    }
  )

  it('reads a run admission code and leaves non-binary metadata intact', () => {
    const body = { code: 'run_active', error: 'busy', byteLength: 10 }
    expect(createHttpStatusError(409, '', body)).toMatchObject({
      code: 'run_active',
      message: 'busy',
      cause: body,
    })
    expect(createHttpStatusError(500, '', { msg: 'failed' }).message).toBe('failed')
  })

  it('keeps the kind each status had', () => {
    const body = { error: 'x', message: 'y' }
    expect(createHttpStatusError(401, '', body).kind).toBe('unauthorized')
    expect(createHttpStatusError(403, '', body).kind).toBe('forbidden')
    expect(createHttpStatusError(409, '', body)).toMatchObject({ kind: 'http', retryable: false })
    expect(createHttpStatusError(503, '', body)).toMatchObject({ kind: 'http', retryable: true })
  })

  it('reads a bare error text as the message, never as a code', () => {
    const err = createHttpStatusError(404, 'Not Found', { error: 'session not found' })
    expect(err.code).toBeUndefined()
    expect(err.message).toBe('session not found')
  })

  it('prefers the message of a body without a code', () => {
    const err = createHttpStatusError(400, 'Bad Request', { message: 'too long' })
    expect(err.code).toBeUndefined()
    expect(err.message).toBe('too long')
  })

  it('decodes an error body read as bytes', () => {
    const body = { error: 'forbidden', message: 'not yours' }
    expect(createHttpStatusError(403, 'Forbidden', bytes(body))).toMatchObject({
      code: 'forbidden',
      message: 'not yours',
      cause: body,
    })
    const view = new Uint8Array(bytes(body))
    expect(createHttpStatusError(413, 'Too Large', view)).toMatchObject({
      code: 'forbidden',
      message: 'not yours',
    })
  })

  it('falls back to the status text when the body says nothing', () => {
    const notJson = new TextEncoder().encode('<html>').buffer as ArrayBuffer
    expect(createHttpStatusError(502, 'Bad Gateway', notJson)).toMatchObject({
      code: undefined,
      message: 'Bad Gateway',
    })
    expect(createHttpStatusError(500, 'Internal', null).message).toBe('Internal')
    expect(createHttpStatusError(500, 'Internal', 'plain text').message).toBe('Internal')
    expect(createHttpStatusError(500, '', { error: '', message: '' }).message).toBe('HTTP 500')
    expect(createHttpStatusError(401, '', undefined).message).toBe('Unauthorized')
  })
})

describe('normalizeApiError', () => {
  it.each([
    'Failed to fetch',
    'Load failed',
    'NetworkError when attempting to fetch resource.',
    'fetch failed',
    'connection reset',
    'offline',
  ])('classifies fetch network TypeError (%s) as retryable network', (message) => {
    expect(normalizeApiError(new TypeError(message))).toMatchObject({
      kind: 'network',
      retryable: true,
    })
  })

  it.each([
    "Cannot read properties of undefined (reading 'foo')",
    "Cannot read properties of undefined (reading 'connection')",
    'handler is not a function',
    'Invalid URL',
    '',
  ])('does not treat arbitrary JS bug TypeError (%s) as a retryable network error', (message) => {
    expect(normalizeApiError(new TypeError(message))).toMatchObject({
      kind: 'unknown',
      retryable: false,
    })
  })

  it('classifies AbortError DOMException and Error as non-retryable abort', () => {
    expect(
      normalizeApiError(new DOMException('The operation was aborted.', 'AbortError'))
    ).toMatchObject({
      kind: 'abort',
      retryable: false,
    })
    const err = new Error('aborted')
    err.name = 'AbortError'
    expect(normalizeApiError(err)).toMatchObject({ kind: 'abort', retryable: false })
  })
})
