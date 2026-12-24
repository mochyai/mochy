<script setup lang="ts">
import { defineAsyncComponent, ref } from 'vue'
import { useDeploymentUI } from '@/extensions/ui'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { useMachineStore } from '@/features/machines/stores/machineStore'
const PairDeviceModal = defineAsyncComponent(
  () => import('@/components/environments/PairDeviceModal.vue')
)
const capabilities = useCapabilitiesStore()
const machines = useMachineStore()
const ui = useDeploymentUI()
const pairing = ref(false)
</script>
<template>
  <div v-if="machines.sandboxLocked" class="flex flex-wrap items-center gap-1.5 text-xs text-ink-2">
    <span>当前账号暂不可用云端沙箱</span>
    <component :is="ui.sandboxActions" v-if="ui?.sandboxActions" />
    <button
      v-if="capabilities.machinesEnabled && machines.pairing"
      type="button"
      class="h-6 rounded-full bg-fill-1 px-2.5 text-ink hover:bg-fill-2"
      @click.stop="pairing = true"
    >
      配对我的电脑
    </button>
    <PairDeviceModal
      v-if="pairing"
      :is-open="pairing"
      @close="pairing = false"
      @paired="pairing = false"
    />
  </div>
</template>
