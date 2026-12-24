import { beforeEach, describe, expect, it, vi } from 'vitest'

const mockGet = vi.fn()
const mockPost = vi.fn()
const mockPatch = vi.fn()
const mockDelete = vi.fn()
const mockPut = vi.fn()

vi.mock('@/shared/api/base', () => ({
  chatApiClient: {
    get: (...args: unknown[]) => mockGet(...args),
    post: (...args: unknown[]) => mockPost(...args),
    patch: (...args: unknown[]) => mockPatch(...args),
    delete: (...args: unknown[]) => mockDelete(...args),
    put: (...args: unknown[]) => mockPut(...args),
  },
}))

import {
  confirmPair,
  confirmPairByToken,
  fetchDefaultMachine,
  fetchDownloadURL,
  fetchHostMachine,
  fetchMachines,
  fetchPairPreview,
  fetchPairPreviewByToken,
  fetchSessionMachine,
  isValidPairCode,
  normalizePairCode,
  putBranchFocus,
  putDefaultMachine,
  putSessionMachine,
  renameMachine,
  revokeMachine,
} from './machineApi'

const machine = {
  id: 'm-1',
  name: 'Laptop',
  os: 'darwin',
  arch: 'arm64',
  hostname: 'mbp',
  fingerprint: 'SHA256:abc',
  client_version: '0.1.0',
  online: true,
  created_at: '2026-09-01T00:00:00Z',
  last_seen_at: null,
}

describe('machineApi', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('keeps the default sandbox distinct from clearing a branch focus', async () => {
    for (const target of [
      { kind: 'sandbox' },
      { kind: 'sandbox', world_id: 'world' },
      { kind: 'machine', machine_id: 'device' },
      { kind: 'none' },
    ] as const) {
      await putBranchFocus('thread', target)
      expect(mockPut).toHaveBeenLastCalledWith(
        '/api/branches/thread/environment/focus',
        target,
        expect.anything()
      )
    }
  })

  describe('normalizePairCode', () => {
    it.each([
      ['abcd-efgh', 'ABCD-EFGH'],
      ['abcdefgh', 'ABCD-EFGH'],
      [' AbCd EfGh ', 'ABCD-EFGH'],
      ['ABCD-EFGH', 'ABCD-EFGH'],
      ['ab2d_e7gh', 'AB2D-E7GH'],
    ])('normalizes %j to %j', (input, expected) => {
      expect(normalizePairCode(input)).toBe(expected)
    })

    it('leaves wrong-length input undashed so validation rejects it', () => {
      expect(normalizePairCode('abc')).toBe('ABC')
      expect(isValidPairCode('abc')).toBe(false)
      expect(isValidPairCode('abcdefghi')).toBe(false)
      expect(isValidPairCode('')).toBe(false)
      expect(isValidPairCode('abcd efgh')).toBe(true)
    })
  })

  it('lists machines from GET /api/machines', async () => {
    mockGet.mockResolvedValue({ data: { machines: [machine] } })
    await expect(fetchMachines()).resolves.toEqual([machine])
    expect(mockGet).toHaveBeenCalledWith('/api/machines', expect.anything())
  })

  it("reads whether others can pair here and this server's own host", async () => {
    mockGet.mockResolvedValueOnce({ data: { pairing: false, host: machine } })
    await expect(fetchHostMachine()).resolves.toEqual({ pairing: false, host: machine })
    expect(mockGet).toHaveBeenLastCalledWith('/api/machines/host')
    mockGet.mockResolvedValueOnce({ data: {} })
    await expect(fetchHostMachine()).resolves.toEqual({ pairing: true, host: null })
  })

  it('treats a missing machines array as empty', async () => {
    mockGet.mockResolvedValue({ data: {} })
    await expect(fetchMachines()).resolves.toEqual([])
  })

  it('renames via PATCH with a name body', async () => {
    mockPatch.mockResolvedValue({ data: { ...machine, name: 'Work' } })
    await expect(renameMachine('m-1', 'Work')).resolves.toMatchObject({ name: 'Work' })
    expect(mockPatch).toHaveBeenCalledWith('/api/machines/m-1', { name: 'Work' })
  })

  it('revokes via DELETE', async () => {
    mockDelete.mockResolvedValue({ status: 204 })
    await revokeMachine('m-1')
    expect(mockDelete).toHaveBeenCalledWith('/api/machines/m-1')
  })

  it('previews a pairing code with the normalized code in the path', async () => {
    mockGet.mockResolvedValue({ data: { code: 'ABCD-EFGH' } })
    await fetchPairPreview('abcdefgh')
    expect(mockGet).toHaveBeenCalledWith('/api/machines/pair/ABCD-EFGH')
  })

  it('confirms pairing with the normalized code and name', async () => {
    mockPost.mockResolvedValue({ data: { status: 'confirmed' } })
    await expect(confirmPair('abcd-efgh', 'Home')).resolves.toEqual({ status: 'confirmed' })
    expect(mockPost).toHaveBeenCalledWith('/api/machines/pair/confirm', {
      code: 'ABCD-EFGH',
      name: 'Home',
    })
  })

  it('reads the deployment download url, "" when missing', async () => {
    mockGet.mockResolvedValueOnce({ data: { download_url: 'https://dl.example.com/x' } })
    await expect(fetchDownloadURL()).resolves.toBe('https://dl.example.com/x')
    expect(mockGet).toHaveBeenCalledWith('/api/machines/install')
    mockGet.mockResolvedValueOnce({ data: {} })
    await expect(fetchDownloadURL()).resolves.toBe('')
  })

  it('previews and confirms a link by token, sent as a query param and in the body', async () => {
    mockGet.mockResolvedValue({ data: { code: 'ABCD-EFGH' } })
    await fetchPairPreviewByToken('t&ok')
    expect(mockGet).toHaveBeenCalledWith('/api/machines/pair', { params: { token: 't&ok' } })
    mockPost.mockResolvedValue({ data: { status: 'confirmed' } })
    await expect(confirmPairByToken('t&ok', 'Home')).resolves.toEqual({ status: 'confirmed' })
    expect(mockPost).toHaveBeenCalledWith('/api/machines/pair/confirm', {
      token: 't&ok',
      name: 'Home',
    })
  })

  it('reads the session mount from branch environment, "" when none', async () => {
    mockGet.mockResolvedValueOnce({
      data: {
        branch_id: 'thread/1',
        tree_id: 'tree-1',
        mounts: [{ machine_id: 'm-1', attached_at: '2026-09-01T00:00:00Z' }],
      },
    })
    await expect(fetchSessionMachine('thread/1')).resolves.toBe('m-1')
    expect(mockGet).toHaveBeenCalledWith('/api/branches/thread%2F1/environment')
    mockGet.mockResolvedValueOnce({ data: { branch_id: 't2', tree_id: 'tree-2', mounts: [] } })
    await expect(fetchSessionMachine('t2')).resolves.toBe('')
  })

  it('propagates HTTP errors', async () => {
    mockGet.mockRejectedValue(new Error('boom'))
    await expect(fetchPairPreview('ABCD-EFGH')).rejects.toThrow('boom')
  })
})

describe('putSessionMachine', () => {
  beforeEach(() => {
    mockPost.mockReset()
    mockDelete.mockReset()
  })

  it('POSTs the machine on the encoded branch mounts and returns the trimmed id on 204', async () => {
    mockPost.mockResolvedValueOnce({ status: 204, data: '' })
    await expect(putSessionMachine('thread/1', ' m-1 ')).resolves.toBe('m-1')
    expect(mockPost).toHaveBeenCalledWith(
      '/api/branches/thread%2F1/environment/mounts',
      { machine_id: 'm-1' },
      expect.objectContaining({ signal: expect.anything() })
    )
    expect(mockDelete).not.toHaveBeenCalled()
  })

  it('DELETEs the active branch mount with an empty id and returns "" on 204', async () => {
    mockDelete.mockResolvedValueOnce({ status: 204, data: '' })
    await expect(putSessionMachine('t1', '')).resolves.toBe('')
    expect(mockDelete).toHaveBeenCalledWith(
      '/api/branches/t1/environment/mounts',
      expect.objectContaining({ signal: expect.anything() })
    )
    expect(mockPost).not.toHaveBeenCalled()
  })

  it('surfaces a refusal without retrying', async () => {
    mockPost.mockRejectedValue(new Error('Not Found'))
    await expect(putSessionMachine('t1', 'm-1')).rejects.toThrow('Not Found')
    expect(mockPost).toHaveBeenCalledTimes(1)
  })
})

describe('default machine API', () => {
  beforeEach(() => {
    mockGet.mockReset()
    mockPut.mockReset()
  })

  it('reads the default and this server’s host from GET /api/environment/default', async () => {
    mockGet.mockResolvedValueOnce({ data: { machine_id: 'm-1', host_id: 'm-host', sandbox: true } })
    await expect(fetchDefaultMachine()).resolves.toEqual({
      machineId: 'm-1',
      hostId: 'm-host',
      sandbox: true,
    })
    expect(mockGet).toHaveBeenCalledWith('/api/environment/default')

    mockGet.mockResolvedValueOnce({ data: { machine_id: '', host_id: '' } })
    await expect(fetchDefaultMachine()).resolves.toEqual({
      machineId: '',
      hostId: '',
      sandbox: false,
    })

    mockGet.mockRejectedValueOnce(new Error('Not Found'))
    await expect(fetchDefaultMachine()).rejects.toThrow()
  })

  it('PUTs /api/environment/default with trimmed machine_id or "" and returns it on 204', async () => {
    mockPut.mockResolvedValueOnce({ status: 204, data: '' })
    await expect(putDefaultMachine(' m-1 ')).resolves.toBe('m-1')
    expect(mockPut).toHaveBeenCalledWith(
      '/api/environment/default',
      { machine_id: 'm-1' },
      expect.objectContaining({ signal: expect.anything() })
    )

    mockPut.mockResolvedValueOnce({ status: 204, data: '' })
    await expect(putDefaultMachine('')).resolves.toBe('')

    mockPut.mockRejectedValueOnce(new Error('Not Found'))
    await expect(putDefaultMachine('m-x')).rejects.toThrow('Not Found')
    expect(mockPut).toHaveBeenCalledTimes(3)
  })
})
