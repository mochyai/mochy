import type { ShallowRef } from 'vue'
import { t } from '@/shared/i18n'
import { legacyToSelection } from '@/shared/lib/legacyAgentSelection'
import { RECORDED_CHAT_ACTIONS, type ChatActions } from './replayActions'

export { legacyToSelection }

type RecordedChatAction = (typeof RECORDED_CHAT_ACTIONS)[number]

// Recordings made before NativeAgentSelection carried flat settings fields or positional
// send arguments; translate them at the replay boundary so production paths stay strictly typed.
const POSITIONAL_SEND = [
  'text',
  'model',
  'thinking',
  'attachments',
  'agent',
  'systemPrompt',
  'agentConfig',
  'mode',
] as const

const normalizeSendArg = (raw: unknown): unknown => {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return raw
  const obj = raw as Record<string, unknown>
  if ('selection' in obj) return raw
  const selection = legacyToSelection(obj)
  return {
    text: obj.text,
    ...(obj.attachments !== undefined ? { attachments: obj.attachments } : {}),
    ...(selection ? { selection } : {}),
  }
}

const normalizeReplayArgs = (name: RecordedChatAction, args: unknown[]): unknown[] => {
  if (name === 'sendMessage') {
    if (typeof args[0] === 'string') {
      const legacy = {
        ...Object.fromEntries(POSITIONAL_SEND.map((field, i) => [field, args[i]])),
        ...(args[8] as object | undefined),
      }
      return [normalizeSendArg(legacy)]
    }
    return args.length ? [normalizeSendArg(args[0])] : args
  }
  if (name === 'regenerateMessage' && args.length >= 3) {
    return [args[0], args[1], legacyToSelection(args[2])]
  }
  if (name === 'continueRun' && args.length >= 2) {
    return [args[0], legacyToSelection(args[1]), ...args.slice(2)]
  }
  if (name === 'editMessage' && args.length >= 4) {
    return [args[0], args[1], args[2], legacyToSelection(args[3]), ...args.slice(4)]
  }
  return args
}

export function replayChatAction(
  slot: ShallowRef<ChatActions | undefined>,
  name: string,
  args: unknown[]
): unknown {
  const actions = slot.value
  if (!actions) throw new Error(t('lab.replay.chatNotMounted'))
  if (!(RECORDED_CHAT_ACTIONS as readonly string[]).includes(name))
    throw new Error(t('lab.replay.unknownChatAction', { name }))
  const recordedName = name as RecordedChatAction
  const action = actions[recordedName] as (...a: unknown[]) => unknown
  return action(...normalizeReplayArgs(recordedName, args))
}
