<template>
  <!-- Admin-only usage statistics. Rendered as the 'usage' settings section, so
       the enclosing SettingsPanel owns the header + scroll container. Cells come
       per (user, model) with server-computed cost; we roll them up client-side. -->
  <div class="py-5 md:py-6 space-y-4">
    <!-- Dimension switch -->
    <div class="flex items-center justify-between">
      <span class="text-sm text-ink">{{ t('chatUi.stats.byDimension') }}</span>
      <PillToggle
        :model-value="dimension"
        :options="dimensionOptions"
        :aria-label="t('chatUi.stats.byDimension')"
        @update:model-value="setDimension"
      />
    </div>

    <!-- Loading -->
    <div v-if="loading" class="py-10 flex justify-center">
      <Loader2 :size="22" class="animate-spin text-ink-3" />
    </div>

    <!-- Error -->
    <p v-else-if="error" class="py-8 text-center text-sm text-danger-ink">{{ error }}</p>

    <!-- Empty -->
    <p v-else-if="!report?.byUser.length" class="py-8 text-center text-xs text-ink-3">
      {{ t('chatUi.stats.empty') }}
    </p>

    <!-- Table: the one ruled list in settings. Its dense rows of figures need a line to read
         across, so it keeps full-width rules and no frame round it. The figure columns pad
         8px a side so all seven, with the model marks, fit the 42rem column unscrolled. -->
    <div v-else class="overflow-x-auto">
      <table class="w-full text-sm">
        <thead>
          <tr class="text-left text-xs text-ink-3 border-b border-line">
            <th class="px-3 py-2 font-normal">
              {{
                dimension === 'user' ? t('chatUi.stats.colUserModel') : t('chatUi.stats.colModel')
              }}
            </th>
            <th class="px-2 py-2 font-normal text-right">{{ t('chatUi.stats.colCalls') }}</th>
            <th class="px-2 py-2 font-normal text-right">{{ t('chatUi.stats.colInput') }}</th>
            <th class="px-2 py-2 font-normal text-right">{{ t('chatUi.stats.colOutput') }}</th>
            <th class="px-2 py-2 font-normal text-right">{{ t('chatUi.stats.colTotalTokens') }}</th>
            <th class="px-2 py-2 font-normal text-right">{{ t('chatUi.stats.colEstCost') }}</th>
            <th class="px-2 py-2 font-normal text-right">{{ t('chatUi.stats.colErrors') }}</th>
          </tr>
        </thead>

        <!-- By model: one flat row per model. -->
        <tbody v-if="dimension === 'model'">
          <tr
            v-for="row in report.byModel"
            :key="row.key"
            class="h-9 border-b border-edge last:border-0 hover:bg-fill-1 hover:[--ink-3:var(--ink-2)]"
          >
            <td class="px-3 py-1 text-xs text-ink truncate max-w-[14rem]">
              <AgentAvatar
                :model-id="row.key"
                size="sm"
                :mark="false"
                class="mr-2 align-middle"
              /><span class="font-mono">{{ row.key || '—' }}</span>
            </td>
            <td class="px-2 py-1 text-right tabular-nums">{{ fmt(row.calls) }}</td>
            <td class="px-2 py-1 text-right tabular-nums text-ink-2">
              {{ fmt(row.prompt_tokens) }}
            </td>
            <td class="px-2 py-1 text-right tabular-nums text-ink-2">
              {{ fmt(row.completion_tokens) }}
            </td>
            <td class="px-2 py-1 text-right tabular-nums">{{ fmt(row.total_tokens) }}</td>
            <td class="px-2 py-1 text-right tabular-nums">${{ row.cost_usd.toFixed(3) }}</td>
            <td
              class="px-2 py-1 text-right tabular-nums"
              :class="row.failures > 0 ? 'text-danger-ink' : 'text-ink-3'"
            >
              {{ fmt(row.failures) }}
            </td>
          </tr>
        </tbody>

        <!-- By user: a subtotal row per user, then its per-model breakdown indented. -->
        <tbody v-else>
          <template v-for="group in report.byUser" :key="group.key">
            <tr class="h-9 border-b border-edge bg-fill-1 [--ink-3:var(--ink-2)]">
              <td class="px-3 py-1 font-medium text-ink truncate max-w-[14rem]">
                {{ group.label || '—' }}
              </td>
              <td class="px-2 py-1 text-right tabular-nums font-medium">
                {{ fmt(group.calls) }}
              </td>
              <td class="px-2 py-1 text-right tabular-nums">{{ fmt(group.prompt_tokens) }}</td>
              <td class="px-2 py-1 text-right tabular-nums">
                {{ fmt(group.completion_tokens) }}
              </td>
              <td class="px-2 py-1 text-right tabular-nums font-medium">
                {{ fmt(group.total_tokens) }}
              </td>
              <td class="px-2 py-1 text-right tabular-nums font-medium">
                ${{ group.cost_usd.toFixed(3) }}
              </td>
              <td
                class="px-2 py-1 text-right tabular-nums"
                :class="group.failures > 0 ? 'text-danger-ink' : 'text-ink-3'"
              >
                {{ fmt(group.failures) }}
              </td>
            </tr>
            <tr
              v-for="m in group.models"
              :key="group.key + '|' + m.model"
              class="h-9 border-b border-edge last:border-0 hover:bg-fill-1 hover:[--ink-3:var(--ink-2)]"
            >
              <td class="pl-7 pr-3 py-1 text-xs text-ink-2 truncate max-w-[14rem]">
                <AgentAvatar
                  :model-id="m.model"
                  size="sm"
                  :mark="false"
                  class="mr-2 align-middle"
                /><span class="font-mono">{{ m.model || '—' }}</span>
              </td>
              <td class="px-2 py-1 text-right tabular-nums text-ink-2">
                {{ fmt(m.calls) }}
              </td>
              <td class="px-2 py-1 text-right tabular-nums text-ink-2">
                {{ fmt(m.prompt_tokens) }}
              </td>
              <td class="px-2 py-1 text-right tabular-nums text-ink-2">
                {{ fmt(m.completion_tokens) }}
              </td>
              <td class="px-2 py-1 text-right tabular-nums">{{ fmt(m.total_tokens) }}</td>
              <td class="px-2 py-1 text-right tabular-nums text-ink-2">
                ${{ m.cost_usd.toFixed(3) }}
              </td>
              <td
                class="px-2 py-1 text-right tabular-nums"
                :class="m.failures > 0 ? 'text-danger-ink' : 'text-ink-3'"
              >
                {{ fmt(m.failures) }}
              </td>
            </tr>
          </template>
        </tbody>

        <tfoot>
          <tr class="h-9 text-xs font-medium border-t border-edge bg-fill-1">
            <td class="px-3 py-1">{{ t('chatUi.stats.total') }}</td>
            <td class="px-2 py-1 text-right tabular-nums">{{ fmt(report.totals.calls) }}</td>
            <td class="px-2 py-1 text-right tabular-nums">
              {{ fmt(report.totals.prompt_tokens) }}
            </td>
            <td class="px-2 py-1 text-right tabular-nums">
              {{ fmt(report.totals.completion_tokens) }}
            </td>
            <td class="px-2 py-1 text-right tabular-nums">{{ fmt(report.totals.total_tokens) }}</td>
            <td class="px-2 py-1 text-right tabular-nums">
              ${{ report.totals.cost_usd.toFixed(3) }}
            </td>
            <td class="px-2 py-1 text-right tabular-nums">{{ fmt(report.totals.failures) }}</td>
          </tr>
        </tfoot>
      </table>
    </div>

    <p class="text-xs text-ink-3 leading-relaxed">
      {{ t('chatUi.stats.costDisclaimer') }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, shallowRef, onMounted } from 'vue'
import { t } from '@/shared/i18n'
import { Loader2 } from '@/shared/icons'
import { getUsageSummary } from '@/shared/api/usageApi'
import type { usageStats } from '@/components/settings/usageStats'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import PillToggle from '@/shared/ui/PillToggle.vue'

type Dimension = 'user' | 'model'

const dimension = ref<Dimension>('user')
const report = shallowRef<ReturnType<typeof usageStats>>()
const loading = ref(true)
const error = ref('')

const dimensionOptions = computed(() => [
  { value: 'user', label: t('chatUi.stats.dimUser') },
  { value: 'model', label: t('chatUi.stats.dimModel') },
])

const fmt = (n: number): string => new Intl.NumberFormat('en-US').format(n)

const setDimension = (v: unknown) => {
  dimension.value = v as Dimension
}

onMounted(async () => {
  try {
    // Load the admin-only aggregation alongside the data, keeping the panel itself synchronous.
    const [cells, { usageStats }] = await Promise.all([
      getUsageSummary(),
      import('@/components/settings/usageStats'),
    ])
    report.value = usageStats(cells)
  } catch {
    error.value = t('chatUi.stats.loadFailed')
  } finally {
    loading.value = false
  }
})
</script>
