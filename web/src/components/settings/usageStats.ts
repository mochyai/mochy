import type { UsageCell } from '@/shared/api/usageApi'

const empty = (key: string) => ({
  key,
  calls: 0,
  prompt_tokens: 0,
  completion_tokens: 0,
  total_tokens: 0,
  failures: 0,
})

type Aggregate = ReturnType<typeof empty>
type UserGroup = Aggregate & { label: string; models: UsageCell[] }

function addCell(agg: Aggregate, cell: UsageCell) {
  agg.calls += cell.calls
  agg.prompt_tokens += cell.prompt_tokens
  agg.completion_tokens += cell.completion_tokens
  agg.total_tokens += cell.total_tokens
  agg.failures += cell.failures
}

const byTokens = (a: { total_tokens: number }, b: { total_tokens: number }) =>
  b.total_tokens - a.total_tokens

export function usageStats(cells: UsageCell[]) {
  const users = new Map<string, UserGroup>()
  const models = new Map<string, Aggregate>()
  const totals = empty('')
  for (const cell of cells) {
    // The name snapshot may change between cells. Only the ID is stable.
    let user = users.get(cell.user_id)
    if (!user) {
      user = { ...empty(cell.user_id), label: cell.user_id, models: [] }
      users.set(cell.user_id, user)
    }
    if (cell.user_name) user.label = cell.user_name
    user.models.push(cell)
    const model = models.get(cell.model) ?? empty(cell.model)
    models.set(cell.model, model)
    addCell(user, cell)
    addCell(model, cell)
    addCell(totals, cell)
  }
  const byUser = [...users.values()].sort(byTokens)
  for (const user of byUser) user.models.sort(byTokens)
  return { byUser, byModel: [...models.values()].sort(byTokens), totals }
}
