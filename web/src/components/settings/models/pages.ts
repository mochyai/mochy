import { useModelCatalogStore } from '@/features/provider'
import { t } from '@/shared/i18n'
import type { PageResolver } from '../pages'
import ModelsPage from './ModelsPage.vue'
import ModelDetailPage from './ModelDetailPage.vue'

/** Model pages: list, add model (new), or a model by id. */
export function useModelPages(): PageResolver {
  const catalog = useModelCatalogStore()
  return ([id]) => {
    const modelsTitle = t('settings.models.pageTitle')
    const addTitle = t('settings.models.addModel')
    if (!id)
      return {
        key: 'models',
        title: modelsTitle,
        depth: 1,
        component: ModelsPage,
        add: { label: addTitle, to: ['new'] },
      }
    if (id === 'new')
      return {
        key: 'models/new',
        title: addTitle,
        depth: 2,
        backLabel: modelsTitle,
        component: ModelDetailPage,
      }
    return {
      key: `models/${id}`,
      title: catalog.getModelById(id)?.name ?? id,
      depth: 2,
      backLabel: modelsTitle,
      component: ModelDetailPage,
      props: { id },
    }
  }
}
