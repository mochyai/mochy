<script setup lang="ts">
import { computed } from 'vue'
import { formatPercent, formatTokens, type ConversationUsage } from '@/features/chat/usage'
import { Layers, Loader2 } from '@/shared/icons'

const props = defineProps<{
  usage: ConversationUsage
  showCompact?: boolean
  canCompact?: boolean
  compacting?: boolean
}>()
const emit = defineEmits<{ compact: [] }>()

const thresholdHint = computed(() => {
  const u = props.usage
  if (u.threshold && u.window && u.threshold < u.window) {
    return `模型窗口 ${formatTokens(u.window)} · 达到 ${formatTokens(u.threshold)} 时自动压缩`
  }
  return ''
})
</script>

<template>
  <div class="usage-details" :class="{ 'is-warn': usage.warn }">
    <div v-if="usage.context !== undefined" class="usage-context">
      <span>上下文</span>
      <strong
        >{{ formatTokens(usage.context)
        }}<span v-if="usage.limit" class="of"> / {{ formatTokens(usage.limit) }}</span
        ><template v-if="usage.share !== undefined">
          · {{ formatPercent(usage.share) }}</template
        ></strong
      >
    </div>
    <div v-if="usage.share !== undefined" class="usage-bar" aria-hidden="true">
      <span :style="{ width: `${usage.share * 100}%` }" />
    </div>
    <p v-if="usage.warn" class="usage-note">接近上限，超出时会压缩较早的对话。</p>
    <p v-if="thresholdHint" class="usage-meta">{{ thresholdHint }}</p>
    <p
      v-else-if="!usage.warn && usage.context !== undefined && usage.share === undefined"
      class="usage-note"
    >
      这个模型没有登记上下文窗口，可在模型管理里填写。
    </p>
    <dl class="usage-stats">
      <div>
        <dt>缓存命中</dt>
        <dd>{{ usage.cacheRate !== undefined ? formatPercent(usage.cacheRate) : '—' }}</dd>
      </div>
      <div>
        <dt>输入</dt>
        <dd>{{ formatTokens(usage.input) }}</dd>
      </div>
      <div>
        <dt>输出</dt>
        <dd>{{ formatTokens(usage.output) }}</dd>
      </div>
      <div>
        <dt>模型调用</dt>
        <dd>{{ usage.rounds }} 次</dd>
      </div>
    </dl>
    <div v-if="showCompact" class="usage-actions">
      <button
        type="button"
        class="compact-btn"
        data-testid="compact-context-btn"
        :disabled="!canCompact || compacting"
        @click="emit('compact')"
      >
        <Loader2 v-if="compacting" :size="14" class="animate-spin" />
        <Layers v-else :size="14" />
        {{ compacting ? '正在压缩上下文…' : '压缩上下文' }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.usage-details {
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  color: var(--ink-soft);
}
.usage-context {
  display: flex;
  justify-content: space-between;
  gap: 12px;
}
.usage-context strong,
.usage-stats dd {
  font-weight: 500;
  font-variant-numeric: tabular-nums;
  color: var(--ink);
}
.usage-context .of {
  font-weight: 400;
  color: var(--ink-2);
}
.usage-bar {
  height: 4px;
  margin-top: 8px;
  border-radius: 999px;
  background: var(--fill-2);
  overflow: hidden;
}
.usage-bar span {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--ink-3);
  transition: width var(--motion-layout-duration) var(--motion-layout);
}
.is-warn .usage-bar span {
  background: var(--warn);
}
.usage-note {
  margin: 6px 0 0;
  font-size: var(--text-meta);
  line-height: 1.25rem;
  color: var(--ink-2);
}
.is-warn .usage-note {
  color: var(--warn-ink);
}
.usage-meta {
  margin: 4px 0 0;
  font-size: var(--text-meta);
  line-height: 1.25rem;
  color: var(--ink-2);
}
.usage-actions {
  margin-top: 8px;
}
.compact-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  width: 100%;
  min-height: 30px;
  padding: 0 12px;
  border-radius: var(--radius-md);
  border: 0;
  background: var(--fill-1);
  color: var(--ink-soft);
  font-size: var(--text-xs);
  font-weight: 500;
  cursor: pointer;
  transition:
    background-color 150ms ease,
    color 150ms ease;
}
.compact-btn:hover:not(:disabled) {
  background: var(--fill-2);
  color: var(--ink);
}
.compact-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.usage-stats {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px 14px;
  margin: 10px 0 0;
  padding: 8px 10px;
  border-radius: var(--radius-md);
  background: var(--fill-1);
}
.usage-stats > div {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 6px;
  min-width: 0;
}
.usage-stats dt {
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  color: var(--ink-3);
}
.usage-stats dd {
  margin: 0;
}
@media (prefers-reduced-motion: reduce) {
  .usage-bar span {
    transition: none;
  }
}
</style>
