import { onBeforeUnmount } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { t } from '@/shared/i18n'
import { confirmAction } from './ui/confirm'
import { pageOfRoute } from './useSettingsNav'

/**
 * While `dirty()` holds, leaving the page asks first: any navigation away from the
 * page (back, a link, another settings section, the bottom nav). A navigation that keeps
 * the page (a query of its own, a sheet on it opened or closed by address) passes.
 * Dropped edits are the page's to reset: a page that saved, finished or was cancelled
 * makes `dirty()` false first.
 */
export function useUnsavedGuard(dirty: () => boolean) {
  const route = useRoute()
  const router = useRouter()
  const own = pageOfRoute(route)
  const remove = router.beforeEach((to, from) => {
    if (pageOfRoute(from) !== own || pageOfRoute(to) === own || !dirty()) return true
    return confirmAction({
      title: t('settings.ui.discardTitle'),
      confirm: t('settings.ui.discard'),
      danger: true,
    })
  })
  onBeforeUnmount(remove)
}
