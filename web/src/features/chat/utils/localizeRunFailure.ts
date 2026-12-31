import { locale, t, type PlainMessageKey } from '@/shared/i18n'
import { en } from '@/shared/i18n/messages/en'
import { zhCN } from '@/shared/i18n/messages/zh-CN'

// Deterministic backend failure texts from internal/run/domain/loop/failuretext.go,
// internal/model/app/media/{image_undeliverable,prepare,url}.go,
// internal/model/app/attempt_finish.go, and client stream/admission fallbacks.
// Matched strictly so persisted wire/DB error strings render live in the active UI
// language while unrecognized upstream provider messages pass through untouched.
const FIXED_FAILURE_KEYS = new Map<string, PlainMessageKey>([
  ['绑定的电脑离线或客户端过旧，无法发送模型请求', 'chat.serverFailure.machineUnavailable'], // i18n-match
  [
    'too many sub-agents running in this conversation tree; wait for some to finish or do the task yourself',
    'chat.serverFailure.subagentCapacity',
  ],
  ['电脑连接中断', 'chat.serverFailure.machineDisconnected'], // i18n-match
  ['模型服务拒绝了历史思考内容的签名', 'chat.serverFailure.thinkingSignatureInvalid'], // i18n-match
  ['该渠道余额已用完', 'chat.serverFailure.creditsExhausted'], // i18n-match
  ['没有可用的模型渠道，请先在设置中添加', 'chat.serverFailure.noModelChannel'], // i18n-match
  ['没有其他可切换的渠道', 'chat.serverFailure.noOtherChannel'], // i18n-match
  ['该渠道不能提供当前模型', 'chat.serverFailure.unknownChannel'], // i18n-match
  ['输出达到上限被截断', 'chat.serverFailure.outputTruncated'], // i18n-match
  ['上下文窗口已满，输出被截断', 'chat.serverFailure.windowTruncated'], // i18n-match
  ['图片无法发送给模型', 'chat.error.imageUndeliverable'], // i18n-match
  ['服务端内部错误', 'chat.serverFailure.internal'], // i18n-match
  ['文件附件无法发送给模型', 'chat.serverFailure.fileUndeliverable'], // i18n-match
  ['文件附件无法发送给模型，当前渠道不支持此文件的发送方式', 'chat.serverFailure.fileUnsupported'], // i18n-match
  ['文件附件无法发送给模型，上游无法读取附件链接', 'chat.serverFailure.fileUpstreamUnreadable'], // i18n-match
])

const CONTENT_FILTERED_RE = /^输出被提前终止（(.+)）$/ // i18n-match
const INTERNAL_CAUSE_RE = /^服务端内部错误：([\s\S]+)$/ // i18n-match
const FILE_INLINE_LIMIT_RE = /^([\s\S]+)，文件超过 (\d+) MiB 内联上限，且没有可用的文件链接$/ // i18n-match
const IMAGE_UNDELIVERABLE_RE = /^(?:第 (\d+) 张)?图片无法发送给模型：([\s\S]+)$/ // i18n-match
const IMAGE_TOO_LARGE_BOTH_RE = /^大小 (.+) 超过上限 (.+)$/ // i18n-match
const IMAGE_TOO_LARGE_LIMIT_RE = /^大小超过上限 (.+)$/ // i18n-match
const IMAGE_MAX_DIM_RE = /^图片边长超过解码上限（(\d+)px）$/ // i18n-match
const IMAGE_MAX_PIXELS_RE = /^像素尺寸超过解码上限（(\d+) 万像素）$/ // i18n-match
const IMAGE_INCOMPRESSIBLE_LIMIT_RE = /^压缩后仍超过上限 (.+)$/ // i18n-match

type ImageFixedReasonKey =
  | 'chat.serverFailure.imageTooLarge'
  | 'chat.serverFailure.imagePixels'
  | 'chat.serverFailure.imageDecodeFailed'
  | 'chat.serverFailure.imageIncompressible'
  | 'chat.serverFailure.imageNotFound'
  | 'chat.serverFailure.imageForbidden'
  | 'chat.serverFailure.imageReadFailed'

const IMAGE_FIXED_REASON_KEYS = new Map<string, ImageFixedReasonKey>([
  ['文件过大', 'chat.serverFailure.imageTooLarge'], // i18n-match
  ['像素尺寸超过解码上限', 'chat.serverFailure.imagePixels'], // i18n-match
  ['图片内容损坏或格式无法解码', 'chat.serverFailure.imageDecodeFailed'], // i18n-match
  ['无法压缩至限制大小内', 'chat.serverFailure.imageIncompressible'], // i18n-match
  ['图片文件已缺失或被删除', 'chat.serverFailure.imageNotFound'], // i18n-match
  ['无权限读取该图片', 'chat.serverFailure.imageForbidden'], // i18n-match
  ['读取图片失败', 'chat.serverFailure.imageReadFailed'], // i18n-match
])

const localizeImageDetail = (prefix: string, detail: string): string | null => {
  const fixedKey = IMAGE_FIXED_REASON_KEYS.get(detail)
  if (fixedKey) return t(fixedKey, { prefix })
  let m = IMAGE_TOO_LARGE_BOTH_RE.exec(detail)
  if (m?.[1] && m[2]) {
    return t('chat.serverFailure.imageTooLargeBoth', { prefix, size: m[1], limit: m[2] })
  }
  m = IMAGE_TOO_LARGE_LIMIT_RE.exec(detail)
  if (m?.[1]) return t('chat.serverFailure.imageTooLargeLimit', { prefix, limit: m[1] })
  m = IMAGE_MAX_DIM_RE.exec(detail)
  if (m?.[1]) return t('chat.serverFailure.imageMaxDim', { prefix, dim: m[1] })
  m = IMAGE_MAX_PIXELS_RE.exec(detail)
  if (m?.[1]) return t('chat.serverFailure.imageMaxPixels', { prefix, tenThousands: m[1] })
  m = IMAGE_INCOMPRESSIBLE_LIMIT_RE.exec(detail)
  if (m?.[1]) return t('chat.serverFailure.imageIncompressibleLimit', { prefix, limit: m[1] })
  return null
}

// Client-side chat errors stored in message.errorText can be created in either
// locale and must re-localize live when the user switches languages.
const CLIENT_ERROR_KEYS: readonly PlainMessageKey[] = [
  'chat.error.noConversationAccess',
  'chat.error.forbiddenAction',
  'chat.error.unknown',
  'chat.error.streamInterrupted',
]

const BIDIRECTIONAL_CLIENT_ERROR_KEYS = new Map<string, PlainMessageKey>(
  CLIENT_ERROR_KEYS.flatMap((key) => [[zhCN[key], key] as const, [en[key], key] as const])
)

const extractReasonFromTemplate = (raw: string, template: string): string | null => {
  const marker = '{reason}'
  const idx = template.indexOf(marker)
  if (idx < 0) return null
  const prefix = template.slice(0, idx)
  const suffix = template.slice(idx + marker.length)
  if (!raw.startsWith(prefix) || !raw.endsWith(suffix)) return null
  const reason = raw.slice(prefix.length, suffix.length ? -suffix.length : undefined)
  return reason || null
}

/** Localizes deterministic backend and client run failure texts at the presentation boundary. */
export function localizeRunFailure(message: string): string {
  const raw = message.trim()
  if (!raw) return raw

  const clientKey = BIDIRECTIONAL_CLIENT_ERROR_KEYS.get(raw)
  if (clientKey) return t(clientKey)

  const stopReason =
    extractReasonFromTemplate(raw, zhCN['chat.error.stopUnconfirmed']) ??
    extractReasonFromTemplate(raw, en['chat.error.stopUnconfirmed'])
  if (stopReason) {
    return t('chat.error.stopUnconfirmed', { reason: stopReason })
  }

  const fixedKey = FIXED_FAILURE_KEYS.get(raw)
  if (fixedKey) return t(fixedKey)
  if (locale.value === 'zh-CN') return raw

  let m = CONTENT_FILTERED_RE.exec(raw)
  if (m?.[1]) return t('chat.serverFailure.contentFiltered', { reason: m[1] })

  m = INTERNAL_CAUSE_RE.exec(raw)
  if (m?.[1]) return t('chat.serverFailure.internalWithCause', { cause: m[1] })

  m = FILE_INLINE_LIMIT_RE.exec(raw)
  if (m?.[1] && m[2]) {
    const cause = localizeRunFailure(m[1])
    return t('chat.serverFailure.fileExceedsInline', { cause, limit: m[2] })
  }

  m = IMAGE_UNDELIVERABLE_RE.exec(raw)
  if (m?.[2]) {
    const prefix = m[1]
      ? t('chat.serverFailure.imagePrefixIndexed', { index: m[1] })
      : t('chat.serverFailure.imagePrefixGeneric')
    const localized = localizeImageDetail(prefix, m[2])
    if (localized) return localized
  }

  return raw
}
