import { describe, expect, it } from 'vitest'
import { inferKeyFormat, isLoopbackUrl, normalizeCustomBaseUrl } from './channelFormatDetect'

describe('normalizeCustomBaseUrl', () => {
  it('strips explicit endpoint tails and infers the matching format', () => {
    expect(normalizeCustomBaseUrl('https://relay.example.com/v1/responses')).toEqual({
      baseUrl: 'https://relay.example.com/v1',
      formats: ['openairesponses'],
    })
    expect(normalizeCustomBaseUrl('https://relay.example.com/v1/chat/completions')).toEqual({
      baseUrl: 'https://relay.example.com/v1',
      formats: ['openai'],
    })
    expect(normalizeCustomBaseUrl('https://relay.example.com/v1/messages')).toEqual({
      baseUrl: 'https://relay.example.com',
      formats: ['anthropic'],
    })
    expect(normalizeCustomBaseUrl('https://relay.example.com/tenant/v1/messages/')).toEqual({
      baseUrl: 'https://relay.example.com/tenant',
      formats: ['anthropic'],
    })
    expect(
      normalizeCustomBaseUrl(
        'https://relay.example.com/gemini/v1beta/models/gemini-2.5-pro:generateContent'
      )
    ).toEqual({
      baseUrl: 'https://relay.example.com/gemini',
      formats: ['google'],
    })
    expect(normalizeCustomBaseUrl('https://relay.example.com/v1beta')).toEqual({
      baseUrl: 'https://relay.example.com',
      formats: ['google'],
    })
  })

  it('keeps /anthropic and /gemini subpaths intact while inferring their format', () => {
    expect(normalizeCustomBaseUrl('https://relay.example.com/anthropic/')).toEqual({
      baseUrl: 'https://relay.example.com/anthropic',
      formats: ['anthropic'],
    })
    expect(normalizeCustomBaseUrl('https://relay.example.com/gemini')).toEqual({
      baseUrl: 'https://relay.example.com/gemini',
      formats: ['google'],
    })
  })

  it('leaves plain base URLs, /v1beta/openai, and invalid inputs untouched', () => {
    expect(normalizeCustomBaseUrl('https://relay.example.com/v1')).toEqual({
      baseUrl: 'https://relay.example.com/v1',
    })
    expect(
      normalizeCustomBaseUrl('https://generativelanguage.googleapis.com/v1beta/openai')
    ).toEqual({
      baseUrl: 'https://generativelanguage.googleapis.com/v1beta/openai',
    })
    expect(normalizeCustomBaseUrl('not-a-url')).toEqual({ baseUrl: 'not-a-url' })
    expect(normalizeCustomBaseUrl('   ')).toEqual({ baseUrl: '' })
  })
})

describe('inferKeyFormat', () => {
  it('infers only unambiguous provider-exclusive prefixes', () => {
    expect(inferKeyFormat('sk-ant-api03-secret')).toBe('anthropic')
    expect(inferKeyFormat('AIzaSyExampleKey')).toBe('google')
    expect(inferKeyFormat('sk-or-v1-abc')).toBeNull()
    expect(inferKeyFormat('sk-generic-relay-key')).toBeNull()
    expect(inferKeyFormat('')).toBeNull()
  })
})

describe('isLoopbackUrl', () => {
  it('recognizes local loopback hosts and rejects remote or invalid addresses', () => {
    expect(isLoopbackUrl('http://localhost:11434/v1')).toBe(true)
    expect(isLoopbackUrl('http://127.0.0.1:8000/v1')).toBe(true)
    expect(isLoopbackUrl('http://[::1]:11434/v1')).toBe(true)
    expect(isLoopbackUrl('http://0.0.0.0:11434/v1')).toBe(true)
    expect(isLoopbackUrl('https://relay.example.com/v1')).toBe(false)
    expect(isLoopbackUrl('invalid')).toBe(false)
  })
})
