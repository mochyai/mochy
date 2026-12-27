import { afterEach, describe, expect, it } from 'vitest'
import { ApiClientError } from '@/shared/api/errors'
import { setLocalePreference } from '@/shared/i18n'
import { errorText } from './errorText'

describe('errorText', () => {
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

  it('falls back to raw message for unknown codes and localizes network errors', () => {
    setLocalePreference('en')
    const custom = new ApiClientError({ kind: 'http', status: 400, message: 'upstream detail' })
    expect(errorText('Save failed', custom)).toBe('Save failed: upstream detail')

    const net = new ApiClientError({ kind: 'network', message: 'Network Error' })
    expect(errorText('Save failed', net)).toBe('Save failed: Network error, please try again')
  })
})
