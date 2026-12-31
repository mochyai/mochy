import { afterEach, describe, expect, it } from 'vitest'
import { setLocalePreference } from '@/shared/i18n'
import { localizeRunFailure } from './localizeRunFailure'

describe('localizeRunFailure', () => {
  afterEach(() => {
    setLocalePreference('zh-CN')
  })

  it('keeps Chinese wire text untouched in zh-CN', () => {
    setLocalePreference('zh-CN')
    expect(localizeRunFailure('该渠道余额已用完')).toBe('该渠道余额已用完')
    expect(localizeRunFailure('')).toBe('')
  })

  it('localizes fixed backend failure texts in en', () => {
    setLocalePreference('en')
    expect(localizeRunFailure('绑定的电脑离线或客户端过旧，无法发送模型请求')).toBe(
      'Paired computer is offline or client is outdated; unable to send model request'
    )
    expect(localizeRunFailure('电脑连接中断')).toBe('Computer connection lost')
    expect(localizeRunFailure('模型服务拒绝了历史思考内容的签名')).toBe(
      'Model provider rejected the signature of previous reasoning content'
    )
    expect(localizeRunFailure('该渠道余额已用完')).toBe('Channel balance exhausted')
    expect(localizeRunFailure('没有可用的模型渠道，请先在设置中添加')).toBe(
      'No available channel for this model. Add one in Settings.'
    )
    expect(localizeRunFailure('没有其他可切换的渠道')).toBe(
      'No other channel available to switch to'
    )
    expect(localizeRunFailure('该渠道不能提供当前模型')).toBe(
      'This channel does not provide the current model'
    )
    expect(localizeRunFailure('输出达到上限被截断')).toBe('Output reached limit and was truncated')
    expect(localizeRunFailure('上下文窗口已满，输出被截断')).toBe(
      'Context window full; output was truncated'
    )
    expect(localizeRunFailure('服务端内部错误')).toBe('Internal server error')
    expect(localizeRunFailure('服务端内部错误：exceeds max iterations')).toBe(
      'Internal server error: exceeds max iterations'
    )
    expect(localizeRunFailure('输出被提前终止（refusal）')).toBe('Output stopped early (refusal)')
  })

  it('localizes image and file undeliverable templates in en', () => {
    setLocalePreference('en')
    expect(localizeRunFailure('第 2 张图片无法发送给模型：大小 8.4 MiB 超过上限 5.0 MiB')).toBe(
      'Image #2 could not be sent to the model: size 8.4 MiB exceeds the 5.0 MiB limit'
    )
    expect(localizeRunFailure('图片无法发送给模型：大小超过上限 5.0 MiB')).toBe(
      'Image could not be sent to the model: size exceeds the 5.0 MiB limit'
    )
    expect(localizeRunFailure('第 1 张图片无法发送给模型：文件过大')).toBe(
      'Image #1 could not be sent to the model: file is too large'
    )
    expect(localizeRunFailure('图片无法发送给模型：图片边长超过解码上限（8000px）')).toBe(
      'Image could not be sent to the model: dimension exceeds the 8000px decode limit'
    )
    expect(localizeRunFailure('图片无法发送给模型：像素尺寸超过解码上限（5000 万像素）')).toBe(
      'Image could not be sent to the model: pixel count exceeds the 5000×10k pixel decode limit'
    )
    expect(localizeRunFailure('图片无法发送给模型：图片内容损坏或格式无法解码')).toBe(
      'Image could not be sent to the model: image data is corrupted or unsupported'
    )
    expect(localizeRunFailure('图片无法发送给模型：压缩后仍超过上限 4.0 MiB')).toBe(
      'Image could not be sent to the model: still exceeds 4.0 MiB after compression'
    )
    expect(localizeRunFailure('图片无法发送给模型：图片文件已缺失或被删除')).toBe(
      'Image could not be sent to the model: image file is missing or deleted'
    )
    expect(localizeRunFailure('文件附件无法发送给模型，当前渠道不支持此文件的发送方式')).toBe(
      'File attachment cannot be sent to the model; this channel does not support this delivery method'
    )
    expect(
      localizeRunFailure('文件附件无法发送给模型，文件超过 20 MiB 内联上限，且没有可用的文件链接')
    ).toBe(
      'File attachment cannot be sent to the model; file exceeds the 20 MiB inline limit and has no reachable URL'
    )
  })

  it('re-localizes client-side chat errors bidirectionally on live language switch', () => {
    setLocalePreference('en')
    expect(localizeRunFailure('无权访问该会话')).toBe('No permission to access this conversation')
    expect(localizeRunFailure('无权执行此操作')).toBe('No permission to perform this action')
    expect(localizeRunFailure('未知错误')).toBe('Unknown error')
    expect(localizeRunFailure('流式连接中断，请重新发送。')).toBe(
      'Stream connection interrupted. Please send again.'
    )
    expect(localizeRunFailure('停止尚未确认：timeout')).toBe('Stop not yet confirmed: timeout')

    setLocalePreference('zh-CN')
    expect(localizeRunFailure('No permission to access this conversation')).toBe('无权访问该会话')
    expect(localizeRunFailure('No permission to perform this action')).toBe('无权执行此操作')
    expect(localizeRunFailure('Unknown error')).toBe('未知错误')
    expect(localizeRunFailure('Stream connection interrupted. Please send again.')).toBe(
      '流式连接中断，请重新发送。'
    )
    expect(localizeRunFailure('Stop not yet confirmed: timeout')).toBe('停止尚未确认：timeout')
  })

  it('passes unknown upstream errors through untouched', () => {
    setLocalePreference('en')
    expect(localizeRunFailure('upstream 502 bad gateway')).toBe('upstream 502 bad gateway')
  })
})
