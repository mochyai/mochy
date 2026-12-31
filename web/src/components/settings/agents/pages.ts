import { useAgentStore } from '@/features/agent'
import { t } from '@/shared/i18n'
import type { PageResolver } from '../pages'
import AgentsPage from './AgentsPage.vue'
import AgentDetailPage from './AgentDetailPage.vue'

/** Agent pages: list, add agent (new), or an agent by id. */
export function useAgentPages(): PageResolver {
  const store = useAgentStore()
  return ([id]) => {
    const agentsTitle = t('settings.agents.pageTitle')
    const addTitle = t('settings.agents.addAgent')
    if (!id)
      return {
        key: 'agents',
        title: agentsTitle,
        depth: 1,
        component: AgentsPage,
        add: { label: addTitle, to: ['new'] },
      }
    if (id === 'new')
      return {
        key: 'agents/new',
        title: addTitle,
        depth: 2,
        backLabel: agentsTitle,
        component: AgentDetailPage,
      }
    return {
      key: `agents/${id}`,
      title: store.agents.find((a) => a.id === id)?.name ?? agentsTitle,
      depth: 2,
      backLabel: agentsTitle,
      component: AgentDetailPage,
      props: { id },
    }
  }
}
