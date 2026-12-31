import { t } from '@/shared/i18n'
import type { UserMachine } from '../types'

// Whether a computer can send a provider's model requests right now. Its
// client's capability is only known while it is online.
export type ModelRequestState = 'ready' | 'offline' | 'upgrade'

export const modelRequestState = (m: UserMachine): ModelRequestState => {
  if (!m.online) return 'offline'
  return m.supports_model_requests ? 'ready' : 'upgrade'
}

export const modelRequestStateLabel: Record<ModelRequestState, string> = {
  get ready() {
    return t('devices.online')
  },
  get offline() {
    return t('devices.offline')
  },
  get upgrade() {
    return t('devices.upgradeClient')
  },
}
