<template>
  <!-- The channels a request for the model tries, in that order; changes apply at once.
       Follows the global channel list order by default; switching to custom order reveals
       drag handles to reorder for this model. Disabled channels follow dimmed with switches. -->
  <section class="ms-group" aria-labelledby="model-routes">
    <div class="ms-group-head flex-wrap">
      <h3 id="model-routes" class="ms-group-title inline-flex items-center gap-2">
        <span>{{ t('settings.models.routesTitle') }}</span>
        <span v-if="isOverride" class="ms-badge">{{ t('settings.models.customOrderBadge') }}</span>
      </h3>
      <div class="flex items-center gap-3">
        <PillToggle
          v-if="sortable"
          :model-value="orderMode"
          :options="orderOptions"
          :aria-label="t('settings.models.orderModeAria')"
          @update:model-value="onOrderModeChange"
        />
        <button
          v-if="addable.length && routes.length"
          type="button"
          class="ms-link"
          @click="picking = true"
        >
          {{ t('settings.models.addToChannel') }}
        </button>
      </div>
    </div>
    <p v-if="error" role="alert" class="ms-error mx-2 mb-2">{{ error }}</p>

    <MotionList
      v-if="routes.length"
      class="ms-rows"
      :class="{ 'routes-global': sortable && !isOverride }"
      data-reorder-list
    >
      <div
        v-for="(r, index) in routes"
        :key="keyOfRoute(r)"
        data-drag-item
        class="ms-row ms-row-link"
        :class="[isOverride && reorder.itemClass(index), staggering && 'route-stagger']"
        :style="staggering ? { '--route-delay': `${Math.min(index, 5) * 40}ms` } : undefined"
      >
        <button
          v-if="isOverride"
          type="button"
          class="ms-handle"
          data-reorder-handle
          :title="t('settings.models.dragHint')"
          :aria-label="
            t('settings.models.reorderAria', { name: r.channelName, position: index + 1 })
          "
          @pointerdown="reorder.onPointerDown($event, index)"
          @keydown="reorder.onHandleKey($event, index)"
        >
          <GripVertical :size="14" />
        </button>
        <span v-else-if="sortable" class="route-ord" aria-hidden="true">{{ index + 1 }}</span>
        <button type="button" class="ms-row-hit" @click="openChannel(r.channelId)">
          <ChannelAvatar
            :name="r.channelName"
            :base-url="baseUrlOf(r.channelId)"
            :preset-id="presetOf(r.channelId)"
            :official="r.official"
            size="sm"
          />
          <span class="ms-row-main">
            <span class="ms-row-title">
              <span>{{ r.channelName }}</span>
              <span v-if="r.official && officialLabel(r.channelId)" class="ms-badge">{{
                officialLabel(r.channelId)
              }}</span>
            </span>
            <span class="ms-row-sub" :class="r.blocked && 'ms-warn'">
              <span v-if="r.blocked">{{
                t('settings.models.blockedSkipped', { reason: r.blocked })
              }}</span>
              <span v-else
                ><span class="font-mono">{{ r.apiModelId }}</span
                ><template v-if="r.format"> · {{ formatLabel(r.format) }}</template></span
              >
            </span>
          </span>
          <ChevronRight :size="16" class="ms-chevron" aria-hidden="true" />
        </button>
      </div>
    </MotionList>

    <!-- Not tried while their channel is off: shown dimmed, to turn the channel back on. -->
    <MotionList v-if="offBindings.length" class="ms-rows" :class="routes.length && 'mt-0.5'">
      <div
        v-for="{ provider: p, binding: b } in offBindings"
        :key="`${p.id}::${bindingKey(b)}`"
        class="ms-row ms-row-link ms-row-dim"
      >
        <span v-if="isOverride" class="ms-handle invisible" aria-hidden="true" />
        <span v-else-if="sortable" class="route-ord" aria-hidden="true" />
        <button type="button" class="ms-row-hit" @click="openChannel(p.id)">
          <ChannelAvatar :name="p.name" :base-url="p.baseUrl" :preset-id="p.presetId" size="sm" />
          <span class="ms-row-main">
            <span class="ms-row-title"
              ><span>{{ t('settings.models.channelDisabledSuffix', { name: p.name }) }}</span></span
            >
            <span class="ms-row-sub"
              ><span
                ><span class="font-mono">{{ bindingKey(b) }}</span
                ><template v-if="b.supportedFormats[0]">
                  · {{ formatLabel(b.supportedFormats[0]) }}</template
                ></span
              ></span
            >
          </span>
        </button>
        <button
          type="button"
          role="switch"
          class="ui-switch"
          :aria-checked="false"
          :aria-label="t('settings.models.enableChannelAria', { name: p.name })"
          :disabled="switching.has(p.id)"
          @click="enable(p)"
        />
        <ChevronRight :size="16" class="ms-chevron" aria-hidden="true" />
      </div>
    </MotionList>

    <p v-if="sortable" class="ms-group-note">
      {{ isOverride ? t('settings.models.orderNoteCustom') : t('settings.models.orderNoteGlobal') }}
    </p>
    <!-- Nothing tried: the way to add one, under any IDs on disabled channels. -->
    <div v-else-if="!routes.length" class="ms-rows">
      <button
        v-if="addable.length"
        type="button"
        class="ms-row ms-action ms-action-add"
        @click="picking = true"
      >
        <Plus :size="16" />{{ t('settings.models.pickChannelForModel') }}
      </button>
      <button
        v-else-if="!providers.length"
        type="button"
        class="ms-row ms-action ms-action-add"
        @click="openChannel('new')"
      >
        <Plus :size="16" />{{ t('settings.models.addChannelFirst') }}
      </button>
    </div>

    <BaseDialog
      :is-open="picking"
      max-width="md:max-w-sm"
      :labelledby="pickTitle"
      @close="picking = false"
    >
      <div class="px-3 pt-3 pb-4">
        <h3 :id="pickTitle" class="px-2 text-base font-medium text-ink">
          {{ t('settings.models.addToChannel') }}
        </h3>
        <p class="mt-1 mb-3 px-2 text-xs leading-5 text-ink-3">
          {{ t('settings.models.addToChannelHint') }}
        </p>
        <p v-if="pickError" role="alert" class="ms-error mx-2 mb-2">{{ pickError }}</p>
        <div class="ms-rows">
          <button
            v-for="p in addable"
            :key="p.id"
            type="button"
            class="ms-row"
            :class="!p.enabled && 'ms-row-dim'"
            :disabled="adding"
            @click="addTo(p)"
          >
            <ChannelAvatar :name="p.name" :base-url="p.baseUrl" :preset-id="p.presetId" />
            <span class="ms-row-main">
              <span class="ms-row-title"
                ><span>{{ p.name }}</span></span
              >
              <span v-if="!p.enabled" class="ms-row-sub"
                ><span>{{ t('settings.models.channelDisabled') }}</span></span
              >
            </span>
            <Plus :size="16" class="text-ink-3" />
          </button>
        </div>
      </div>
    </BaseDialog>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, useId } from 'vue'
import { useRouter } from 'vue-router'
import { storeToRefs } from 'pinia'
import { ChevronRight, GripVertical, Plus } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import MotionList from '@/shared/ui/MotionList.vue'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import {
  bindingKey,
  channelIdProblem,
  useModelCatalogStore,
  useOfficialChannelStore,
  useProviderStore,
  type CatalogModel,
  type Provider,
} from '@/features/provider'
import { settingsLocation } from '@/shared/composables/useDestinationNav'
import { formatLabel } from '@/features/settings/channels/channelRules'
import {
  keyOfRoute,
  priorityOf,
  routesFor,
  type ModelWorld,
} from '@/features/settings/models/modelRules'
import ChannelAvatar from '../ui/ChannelAvatar.vue'
import { useReorder } from '../ui/useReorder'
import { errorText } from '../errorText'

const props = defineProps<{ model: CatalogModel; world: ModelWorld }>()

const { t } = useI18n()
const router = useRouter()
const catalog = useModelCatalogStore()
const providerStore = useProviderStore()
const { providers } = storeToRefs(providerStore)
const officials = useOfficialChannelStore()
const pickTitle = useId()

const routes = computed(() => routesFor(props.world, props.model.id))
const baseUrlOf = (id: string) => providers.value.find((p) => p.id === id)?.baseUrl
const presetOf = (id: string) => providers.value.find((p) => p.id === id)?.presetId
const officialLabel = (id: string) => officials.channels.find((c) => c.id === id)?.label
const openChannel = (id: string) => router.push(settingsLocation('channels', id))

// The user's channels in the channel list's order.
const owned = computed(() => props.world.entries.flatMap((e) => (e.provider ? [e.provider] : [])))
// Its IDs on channels that are off: not tried, so not among the routes.
const offBindings = computed(() =>
  owned.value
    .filter((p) => !p.enabled)
    .flatMap((p) =>
      p.bindings
        .filter((b) => b.modelId === props.model.id)
        .map((binding) => ({ provider: p, binding }))
    )
)

const error = ref('')

// --- Order: explicit 跟随全局 / 单独排序 switch ---
const sortable = computed(() => routes.value.length > 1)
const isOverride = computed(() => sortable.value && props.model.providerPriorityEnabled)
const orderMode = computed(() => (props.model.providerPriorityEnabled ? 'custom' : 'global'))
const orderOptions = computed<PillOption[]>(() => [
  { value: 'global', label: t('settings.models.orderGlobal') },
  { value: 'custom', label: t('settings.models.orderCustom') },
])

// Synchronous staggered row entrance on mode toggle while keeping stable row keys
// so MotionList glide and drag pointer capture stay intact.
const staggering = ref(false)
let staggerTimer: ReturnType<typeof setTimeout> | null = null
const STAGGER_CLEAR_MS = 480

const armStagger = () => {
  staggering.value = true
  staggerTimer = setTimeout(() => {
    staggering.value = false
    staggerTimer = null
  }, STAGGER_CLEAR_MS)
}

const triggerStagger = () => {
  if (staggerTimer !== null) {
    clearTimeout(staggerTimer)
    staggerTimer = null
  }
  if (staggering.value) {
    staggering.value = false
    void nextTick(armStagger)
    return
  }
  armStagger()
}

onBeforeUnmount(() => {
  if (staggerTimer !== null) clearTimeout(staggerTimer)
})

const reorder = useReorder(
  (from, to) => {
    const list = [...routes.value]
    const [moved] = list.splice(from, 1)
    if (!moved) return
    list.splice(to, 0, moved)
    void saveOrder(priorityOf(list))
  },
  () => routes.value.length
)
const saveOrder = async (priority: ReturnType<typeof priorityOf> | null): Promise<boolean> => {
  error.value = ''
  try {
    await catalog.setChannelOrder(props.model.id, priority)
    return true
  } catch (err) {
    error.value = errorText(t('settings.models.saveOrderFailed'), err)
    return false
  }
}
const followChannelOrder = () => saveOrder(null)
const onOrderModeChange = async (value: string | number | boolean) => {
  const nextCustom = value === 'custom'
  if (nextCustom === props.model.providerPriorityEnabled) return
  triggerStagger()
  await (nextCustom ? saveOrder(priorityOf(routes.value)) : followChannelOrder())
}

// --- A disabled channel, back on ---
const switching = reactive(new Set<string>())
const enable = async (p: Provider) => {
  error.value = ''
  switching.add(p.id)
  try {
    await providerStore.setProviderEnabled(p.id, true)
  } catch (err) {
    error.value = errorText(t('settings.models.enableChannelFailed', { name: p.name }), err)
  } finally {
    switching.delete(p.id)
  }
}

// --- Added to a channel: under the model's own ID ---
const picking = ref(false)
const adding = ref(false)
const pickError = ref('')
// A channel already serving it is not offered, nor one whose same ID is another model's.
const addable = computed(() =>
  owned.value.filter(
    (p) =>
      !p.bindings.some((b) => b.modelId === props.model.id) && !channelIdProblem(p, props.model.id)
  )
)
const addTo = async (p: Provider) => {
  pickError.value = ''
  adding.value = true
  try {
    await providerStore.attach(p.id, props.model.id, props.model.id)
    picking.value = false
  } catch (err) {
    pickError.value = errorText(t('settings.models.addToChannelFailed', { name: p.name }), err)
  } finally {
    adding.value = false
  }
}
</script>

<style scoped>
.route-ord {
  width: 20px;
  flex-shrink: 0;
  text-align: center;
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  font-variant-numeric: tabular-nums;
  color: var(--ink-3);
}
.routes-global .ms-row-title {
  color: var(--ink-2);
  transition: color var(--motion-fade-duration) var(--motion-fade);
}
.routes-global .ms-row-link:hover .ms-row-title {
  color: var(--ink);
}
.route-stagger {
  animation: route-enter var(--motion-fade-duration) var(--motion-pop) var(--route-delay, 0ms) both;
}
@keyframes route-enter {
  from {
    opacity: 0;
    transform: translateY(6px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}
@media (prefers-reduced-motion: reduce) {
  .routes-global .ms-row-title {
    transition: none;
  }
  .route-stagger {
    animation: none;
  }
}
</style>
