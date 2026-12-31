import { t } from '@/shared/i18n'
import type { PageResolver } from '../pages'
import FeaturesPage from './FeaturesPage.vue'
import FeaturesRoutingPage from './FeaturesRoutingPage.vue'

/** Feature pages: overview and channel switching & routing policy. */
export function useFeaturePages(): PageResolver {
  return ([sub]) => {
    const featuresTitle = t('settings.features.pageTitle')
    if (sub === 'routing') {
      return {
        key: 'features/routing',
        title: t('settings.features.routingPageTitle'),
        depth: 2,
        backLabel: featuresTitle,
        component: FeaturesRoutingPage,
      }
    }
    return {
      key: 'features',
      title: featuresTitle,
      depth: 1,
      component: FeaturesPage,
    }
  }
}
