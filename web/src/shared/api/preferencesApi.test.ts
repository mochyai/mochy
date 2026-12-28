import { beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('@/shared/api/base', () => ({ chatApiClient: api }))

const prefs = await import('./preferencesApi')

beforeEach(() => {
  vi.clearAllMocks()
})

describe('preferencesApi', () => {
  it('reads both native endpoints in parallel for wildcard topic', async () => {
    api.get.mockImplementation(async (url: string) => {
      if (url === '/api/memory/settings')
        return { data: { enabled: true, model: 'claude-opus-5-5', default_model: '' } }
      if (url === '/api/model/settings')
        return { data: { manual_channel_switch: false, default_image_model: 'gpt-image' } }
      throw new Error(`unexpected url ${url}`)
    })

    await expect(prefs.getPreferences()).resolves.toEqual({
      memory_enabled: true,
      memory_model: 'claude-opus-5-5',
      memory_default_model: '',
      memory_retry_at: '',
      manual_channel_switch: false,
      default_image_model: 'gpt-image',
    })
    expect(api.get).toHaveBeenCalledWith('/api/memory/settings')
    expect(api.get).toHaveBeenCalledWith('/api/model/settings')
  })

  it('omits failed domains on partial failure', async () => {
    api.get.mockImplementation(async (url: string) => {
      if (url === '/api/memory/settings') throw new Error('memory unavailable')
      if (url === '/api/model/settings') return { data: { manual_channel_switch: true } }
      throw new Error(`unexpected url ${url}`)
    })

    const result = await prefs.getPreferences('*')
    expect(result).toEqual({
      manual_channel_switch: true,
    })
    expect('memory_enabled' in result).toBe(false)
  })

  it('rejects when all endpoints fail', async () => {
    api.get.mockRejectedValue(new Error('offline'))
    await expect(prefs.getPreferences('*')).rejects.toThrow('offline')
  })

  it('rejects non-boolean payloads rather than fabricating false', async () => {
    api.get.mockResolvedValue({ data: {} })
    await expect(prefs.getMemorySettings()).rejects.toThrow('must be a boolean')
    await expect(prefs.getModelSettings()).rejects.toThrow('must be a boolean')
  })

  it('reads the deployment default and the retry time with the memory topic', async () => {
    api.get.mockResolvedValueOnce({
      data: {
        enabled: true,
        model: '',
        default_model: 'grok-5',
        retry_at: '2026-12-01T10:30:00Z',
      },
    })
    await expect(prefs.getPreferences('memory')).resolves.toEqual({
      memory_enabled: true,
      memory_model: '',
      memory_default_model: 'grok-5',
      memory_retry_at: '2026-12-01T10:30:00Z',
    })
  })

  it('leaves the model fields out for a server that does not send them, keeping the switch', async () => {
    api.get.mockResolvedValueOnce({ data: { enabled: true } })
    await expect(prefs.getPreferences('memory')).resolves.toEqual({
      memory_enabled: true,
      memory_retry_at: '',
    })
    api.put.mockResolvedValueOnce({ data: { enabled: false } })
    await expect(prefs.updatePreferences({ memory_enabled: false })).resolves.toEqual({
      memory_enabled: false,
      memory_retry_at: '',
    })
  })

  it('reads a single topic from only its owner endpoint', async () => {
    api.get.mockResolvedValueOnce({ data: { enabled: true, model: '', default_model: '' } })
    await expect(prefs.getPreferences('memory')).resolves.toEqual({
      memory_enabled: true,
      memory_model: '',
      memory_default_model: '',
      memory_retry_at: '',
    })
    expect(api.get).toHaveBeenLastCalledWith('/api/memory/settings')

    api.get.mockResolvedValueOnce({ data: { manual_channel_switch: true } })
    await expect(prefs.getPreferences('model')).resolves.toEqual({
      manual_channel_switch: true,
    })
    expect(api.get).toHaveBeenLastCalledWith('/api/model/settings')
  })

  it('writes each switch directly to its owner endpoint', async () => {
    api.put.mockResolvedValueOnce({ data: { enabled: true, model: 'm1', default_model: '' } })
    await expect(prefs.updatePreferences({ memory_enabled: true })).resolves.toEqual({
      memory_enabled: true,
      memory_model: 'm1',
      memory_default_model: '',
      memory_retry_at: '',
    })
    expect(api.put).toHaveBeenLastCalledWith('/api/memory/settings', { enabled: true })

    api.put.mockResolvedValueOnce({
      data: { manual_channel_switch: true, default_image_model: '' },
    })
    await expect(prefs.updatePreferences({ manual_channel_switch: true })).resolves.toEqual({
      manual_channel_switch: true,
      default_image_model: '',
    })
    expect(api.put).toHaveBeenLastCalledWith('/api/model/settings', {
      manual_channel_switch: true,
    })

    api.put.mockResolvedValueOnce({
      data: { manual_channel_switch: true, default_image_model: 'gpt-image' },
    })
    await expect(prefs.updatePreferences({ default_image_model: 'gpt-image' })).resolves.toEqual({
      manual_channel_switch: true,
      default_image_model: 'gpt-image',
    })
    expect(api.put).toHaveBeenLastCalledWith('/api/model/settings', {
      default_image_model: 'gpt-image',
    })
  })

  it('writes the memory model through the memory endpoint, sending only the fields given', async () => {
    api.put.mockResolvedValueOnce({ data: { enabled: true, model: 'claude-opus-5-5' } })
    await expect(prefs.updatePreferences({ memory_model: 'claude-opus-5-5' })).resolves.toEqual({
      memory_enabled: true,
      memory_model: 'claude-opus-5-5',
      memory_retry_at: '',
    })
    expect(api.put).toHaveBeenLastCalledWith('/api/memory/settings', { model: 'claude-opus-5-5' })

    // '' clears the choice: memory takes the deployment default.
    api.put.mockResolvedValueOnce({ data: { enabled: true, model: '' } })
    await expect(prefs.updatePreferences({ memory_model: '' })).resolves.toEqual({
      memory_enabled: true,
      memory_model: '',
      memory_retry_at: '',
    })
    expect(api.put).toHaveBeenLastCalledWith('/api/memory/settings', { model: '' })

    api.put.mockResolvedValueOnce({ data: { enabled: false, model: 'm2' } })
    await prefs.updatePreferences({ memory_enabled: false, memory_model: 'm2' })
    expect(api.put).toHaveBeenCalledTimes(3)
    expect(api.put).toHaveBeenLastCalledWith('/api/memory/settings', {
      enabled: false,
      model: 'm2',
    })
  })

  it('rejects a failed memory write', async () => {
    api.put.mockRejectedValueOnce(new Error('500'))
    await expect(prefs.updatePreferences({ memory_model: 'm1' })).rejects.toThrow('500')
  })

  it('reads and writes title summary settings through the model settings endpoint', async () => {
    api.get.mockResolvedValueOnce({
      data: {
        manual_channel_switch: false,
        default_image_model: '',
        title_summary_enabled: true,
        title_summary_model: 'fast-model',
      },
    })
    await expect(prefs.getPreferences('model')).resolves.toEqual({
      manual_channel_switch: false,
      default_image_model: '',
      title_summary_enabled: true,
      title_summary_model: 'fast-model',
    })

    api.put.mockResolvedValueOnce({
      data: {
        manual_channel_switch: false,
        default_image_model: '',
        title_summary_enabled: false,
        title_summary_model: 'fast-model',
      },
    })
    await expect(prefs.updatePreferences({ title_summary_enabled: false })).resolves.toEqual({
      manual_channel_switch: false,
      default_image_model: '',
      title_summary_enabled: false,
      title_summary_model: 'fast-model',
    })
    expect(api.put).toHaveBeenLastCalledWith('/api/model/settings', {
      title_summary_enabled: false,
    })

    api.put.mockResolvedValueOnce({
      data: {
        manual_channel_switch: false,
        default_image_model: '',
        title_summary_enabled: false,
        title_summary_model: '',
      },
    })
    await expect(prefs.updatePreferences({ title_summary_model: '' })).resolves.toEqual({
      manual_channel_switch: false,
      default_image_model: '',
      title_summary_enabled: false,
      title_summary_model: '',
    })
    expect(api.put).toHaveBeenLastCalledWith('/api/model/settings', {
      title_summary_model: '',
    })
  })
})
