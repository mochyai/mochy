import type { AskUserPrompt } from '@/features/chat/types'
import { locale, t } from '@/shared/i18n'

export interface LocalizedApprovalOption {
  /** Exact wire token submitted back to ApprovalPrompt.Verdict(label). */
  value: string
  /** Localized display label shown in the button. */
  displayLabel: string
  description: string
}

export interface LocalizedApprovalPrompt {
  header: string
  question: string
  detail: string
  defaultValue: string
  options: LocalizedApprovalOption[]
}

const MOUNT_HEADER = '使用电脑' // i18n-match
const MOUNT_ALLOW = '允许' // i18n-match
const MOUNT_DENY = '拒绝' // i18n-match
const MOUNT_QUESTION_RE = /^是否允许本会话使用你的电脑「(.+)」？$/ // i18n-match
const MOUNT_KEEP_CURRENT_RE = /；已挂载的「(.+)」也会保留$/ // i18n-match
const MOUNT_DENY_CURRENT_RE = /^本会话仍使用「(.+)」$/ // i18n-match
const FULLWIDTH_HOST_PARENS_RE = /（([^（）]+)）$/ // i18n-match

const formatMachineForEn = (name: string): string => name.replace(FULLWIDTH_HOST_PARENS_RE, ' ($1)')

/**
 * Separates wire verdict tokens (`value`) from displayed text so backend
 * `mountPrompt` approval cards render live in English while submitting exact
 * wire labels back to `ApprovalPrompt.Verdict`.
 */
export function localizeApprovalPrompt(prompt: AskUserPrompt): LocalizedApprovalPrompt {
  const passthrough: LocalizedApprovalPrompt = {
    header: prompt.header || '',
    question: prompt.question,
    detail: prompt.detail,
    defaultValue: prompt.default,
    options: prompt.options.map((opt) => ({
      value: opt.label,
      displayLabel: opt.label,
      description: opt.description,
    })),
  }
  if (locale.value === 'zh-CN' || prompt.header !== MOUNT_HEADER) return passthrough

  const qMatch = MOUNT_QUESTION_RE.exec(prompt.question)
  if (!qMatch?.[1]) return passthrough
  const machine = formatMachineForEn(qMatch[1])

  const allowOpt = prompt.options.find((opt) => opt.label === MOUNT_ALLOW)
  const denyOpt = prompt.options.find((opt) => opt.label === MOUNT_DENY)
  const currentMatch =
    (allowOpt?.description ? MOUNT_KEEP_CURRENT_RE.exec(allowOpt.description) : null) ??
    (denyOpt?.description ? MOUNT_DENY_CURRENT_RE.exec(denyOpt.description) : null)
  const currentMachine = currentMatch?.[1] ? formatMachineForEn(currentMatch[1]) : undefined

  const allowDesc = currentMachine
    ? t('tools.mount.allowDescKeepCurrent', { current: currentMachine })
    : t('tools.mount.allowDesc')
  const denyDesc = currentMachine
    ? t('tools.mount.denyDescKeepCurrent', { current: currentMachine })
    : t('tools.mount.denyDesc')

  return {
    header: t('tools.mount.header'),
    question: t('tools.mount.question', { machine }),
    detail: prompt.detail ? t('tools.mount.detail', { allow: allowDesc, deny: denyDesc }) : '',
    defaultValue: prompt.default,
    options: prompt.options.map((opt) => {
      if (opt.label === MOUNT_ALLOW) {
        return { value: opt.label, displayLabel: t('tools.mount.allow'), description: allowDesc }
      }
      if (opt.label === MOUNT_DENY) {
        return { value: opt.label, displayLabel: t('tools.mount.deny'), description: denyDesc }
      }
      return { value: opt.label, displayLabel: opt.label, description: opt.description }
    }),
  }
}
