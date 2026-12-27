<script setup lang="ts">
import { computed, ref } from 'vue'
import BackgroundLayersIcon from '@/components/chat/toolCall/BackgroundLayersIcon.vue'
import ToolCallHeader from '@/components/chat/toolCall/ToolCallHeader.vue'
import { Terminal } from '@/shared/icons'

const modes = [
  { id: 'background', label: '后台运行' },
  { id: 'foreground', label: '前台运行' },
  { id: 'done', label: '完成' },
  { id: 'error', label: '失败' },
] as const
const mode = ref<(typeof modes)[number]['id']>('background')
const paused = ref(false)
const status = computed(() =>
  mode.value === 'done' || mode.value === 'error' ? mode.value : 'running'
)
const label = computed(() => ({ running: '运行中', done: '已完成', error: '失败' })[status.value])
</script>

<template>
  <main class="layers-preview" :class="{ 'layers-preview--paused': paused }">
    <h1>后台状态图标</h1>
    <p>切换状态查看过渡；下方放大展示循环动画。</p>
    <div class="preview-controls">
      <button
        v-for="item in modes"
        :key="item.id"
        :aria-pressed="mode === item.id"
        @click="mode = item.id"
      >
        {{ item.label }}
      </button>
      <button :aria-pressed="paused" @click="paused = !paused">
        {{ paused ? '继续动画' : '暂停动画' }}
      </button>
    </div>
    <section class="preview-card" aria-label="实际尺寸">
      <ToolCallHeader :status="status" :background="mode === 'background'">
        <Terminal class="h-3 w-3 shrink-0 text-primary" />
        <span class="shrink-0 text-xs font-medium">运行命令</span>
        <span class="text-xs text-muted-foreground">{{ label }}</span>
      </ToolCallHeader>
    </section>
    <section class="preview-enlarged" aria-label="四倍放大">
      <BackgroundLayersIcon :animated="true" />
    </section>
    <p>原尺寸 14px · 放大 4 倍 · 循环 1.8 秒 · 抽出 540ms</p>
  </main>
</template>

<style scoped>
.layers-preview {
  max-width: 640px;
  margin: 64px auto;
  padding: 24px;
  color: hsl(var(--foreground));
}
h1 {
  font-size: 22px;
  font-weight: 600;
}
p {
  margin-top: 12px;
  font-size: 13px;
  color: hsl(var(--muted-foreground));
}
.preview-controls {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-block: 24px;
}
button {
  padding: 7px 12px;
  border: 1px solid hsl(var(--border));
  border-radius: 8px;
  font-size: 13px;
}
button[aria-pressed='true'] {
  background: hsl(var(--muted));
  border-color: var(--tool-status-running);
}
.preview-card {
  padding: 24px 32px;
  border: 1px solid hsl(var(--border));
  border-radius: 12px;
}
.preview-enlarged {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 180px;
  margin-top: 20px;
  border: 1px solid hsl(var(--border));
  border-radius: 12px;
  color: var(--tool-status-running);
}
.preview-enlarged :deep(svg) {
  width: 56px;
  height: 56px;
}
.layers-preview--paused :deep(.background-layers-icon__layer) {
  animation-play-state: paused;
}
</style>
