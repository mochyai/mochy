import { useOfficialChannelStore, useProviderStore } from '@/features/provider'
import { t } from '@/shared/i18n'
import type { PageResolver } from '../pages'
import ChannelsPage from './ChannelsPage.vue'
import ChannelPresetPicker from './ChannelPresetPicker.vue'
import ChannelNewPage from './ChannelNewPage.vue'
import ChannelDetailPage from './ChannelDetailPage.vue'
import ChannelModelsPage from './ChannelModelsPage.vue'

/**
 * Channels pages: list; add-channel preset picker (new), form (new/<presetId> or new/custom);
 * channel detail (<id>); and model selection (<id>/models).
 */
export function useChannelPages(): PageResolver {
  const providers = useProviderStore()
  const officials = useOfficialChannelStore()
  const nameOf = (id: string) =>
    providers.providers.find((p) => p.id === id)?.name ??
    officials.channels.find((c) => c.id === id)?.name ??
    t('settings.channels.title')

  return ([id, sub]) => {
    if (!id)
      return {
        key: 'channels',
        title: t('settings.channels.title'),
        depth: 1,
        component: ChannelsPage,
        add: { label: t('settings.channels.addChannel'), to: ['new'] },
      }
    if (id === 'new' && !sub)
      return {
        key: 'channels/new',
        title: t('settings.channels.addChannel'),
        depth: 2,
        backLabel: t('settings.channels.title'),
        component: ChannelPresetPicker,
      }
    if (id === 'new')
      return {
        key: `channels/new/${sub}`,
        title:
          sub === 'custom'
            ? t('settings.channels.otherService')
            : t('settings.channels.addChannel'),
        depth: 3,
        backLabel: t('settings.channels.addChannel'),
        component: ChannelNewPage,
        props: sub === 'custom' ? {} : { presetId: sub },
      }
    if (sub === 'models')
      return {
        key: `channels/${id}/models`,
        title: t('settings.channels.selectModels'),
        depth: 3,
        backLabel: nameOf(id),
        component: ChannelModelsPage,
        props: { id },
      }
    return {
      key: `channels/${id}`,
      title: nameOf(id),
      depth: 2,
      backLabel: t('settings.channels.title'),
      component: ChannelDetailPage,
      props: { id },
    }
  }
}
