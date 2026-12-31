import { afterEach, describe, expect, it } from 'vitest'
import { localizeApiErrorCode, localizeApiErrorMessage } from '@/shared/api/errorMessage'
import { ApiClientError } from '@/shared/api/errors'
import { setLocalePreference } from '@/shared/i18n'
import { errorText } from './errorText'

describe('errorText & shared API error localization', () => {
  afterEach(() => {
    setLocalePreference('zh-CN')
  })

  it('translates structured backend error codes in both Chinese and English', () => {
    const err = new ApiClientError({
      kind: 'http',
      status: 409,
      code: 'version_conflict',
      message: 'model: version conflict',
    })
    setLocalePreference('zh-CN')
    expect(errorText('未能保存', err)).toBe('未能保存：内容已被其他地方修改，请刷新后重试')

    setLocalePreference('en')
    expect(errorText('Could not save', err)).toBe(
      'Could not save: Updated elsewhere. Refresh and try again.'
    )
  })

  it('localizes sandbox_locked and environment/preview codes without leaking opposite-language backend text', () => {
    const locked = new ApiClientError({
      kind: 'forbidden',
      status: 403,
      code: 'sandbox_locked',
      message: '当前账号暂不可用云端沙箱',
    })
    const stopped = new ApiClientError({
      kind: 'http',
      status: 409,
      code: 'container_not_running',
      message: 'container is not running',
    })
    const missingPreview = new ApiClientError({
      kind: 'http',
      status: 404,
      code: 'preview_not_found',
      message: 'preview not found',
    })

    setLocalePreference('zh-CN')
    expect(localizeApiErrorMessage(locked)).toBe('当前账号暂不可用云端沙箱')
    expect(localizeApiErrorMessage(stopped)).toBe('环境当前未运行')
    expect(localizeApiErrorCode('preview_not_found')).toBe('预览入口不存在')

    setLocalePreference('en')
    expect(localizeApiErrorMessage(locked)).toBe(
      'Cloud sandboxes are currently unavailable for this account'
    )
    expect(localizeApiErrorMessage(stopped)).toBe('The environment is not running')
    expect(localizeApiErrorMessage(missingPreview)).toBe('Preview not found')
  })

  it('distinguishes previews_unavailable causes instead of misreporting outdated devices', () => {
    const disabled = new ApiClientError({
      kind: 'http',
      status: 501,
      code: 'previews_unavailable',
      message: 'environment: previews are disabled on this server',
    })
    const outdatedDevice = new ApiClientError({
      kind: 'http',
      status: 501,
      code: 'previews_unavailable',
      message: 'environment: preview target unavailable or device update required',
    })
    const noSandbox = new ApiClientError({
      kind: 'http',
      status: 501,
      code: 'previews_unavailable',
      message: 'container sandboxes are not available on this server',
    })

    setLocalePreference('en')
    expect(localizeApiErrorMessage(disabled)).toBe(
      'Preview proxy is not enabled on this deployment'
    )
    expect(localizeApiErrorMessage(outdatedDevice)).toBe(
      'This device does not support web previews yet. Please update the client.'
    )
    expect(localizeApiErrorMessage(noSandbox)).toBe(
      'Cloud sandboxes are not enabled on this deployment'
    )

    setLocalePreference('zh-CN')
    expect(localizeApiErrorMessage(outdatedDevice)).toBe('该设备暂不支持网页预览，请先升级客户端')
  })

  it('falls back to raw message for unknown codes and localizes network errors', () => {
    setLocalePreference('en')
    const custom = new ApiClientError({ kind: 'http', status: 400, message: 'upstream detail' })
    expect(errorText('Save failed', custom)).toBe('Save failed: upstream detail')

    const net = new ApiClientError({ kind: 'network', message: 'Network Error' })
    expect(errorText('Save failed', net)).toBe('Save failed: Network error, please try again')
    expect(localizeApiErrorMessage(net)).toBe('Network error, please try again')
  })
})
