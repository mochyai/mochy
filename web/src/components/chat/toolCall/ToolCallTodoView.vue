<script setup lang="ts">
import { t } from '@/shared/i18n'
import { Check, Coffee, Loader2 } from '@/shared/icons'
import type { FriendlyTodoItem } from './toolCallFriendly'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

defineProps<{
  todos: FriendlyTodoItem[]
  isStreaming?: boolean
}>()
</script>

<template>
  <ToolCallPanel>
    <div v-if="todos.length === 0" class="flex items-center gap-1.5 text-meta text-ink-3">
      <Loader2 v-if="isStreaming" class="h-3 w-3 animate-spin" />
      <Coffee v-else class="h-3 w-3" />
      <span>{{ isStreaming ? t('tools.todo.reading') : t('tools.todo.empty') }}</span>
    </div>

    <TransitionGroup v-else tag="ul" name="tool-todo-item" class="relative space-y-1">
      <li
        v-for="(todo, index) in todos"
        :key="todo.id || index"
        class="flex min-w-0 items-start gap-2 py-0.5"
      >
        <span
          :class="[
            'mt-0.5 grid h-4 w-4 shrink-0 place-items-center rounded border',
            todo.status === 'completed'
              ? 'border-ok bg-ok text-on-ok'
              : todo.status === 'in_progress'
                ? 'border-transparent bg-run-soft text-run-ink'
                : 'border-line-strong text-transparent',
          ]"
          aria-hidden="true"
        >
          <Check v-if="todo.status === 'completed'" class="h-3 w-3" />
          <Loader2 v-else-if="todo.status === 'in_progress'" class="h-3 w-3 animate-spin" />
        </span>
        <div class="min-w-0 flex-1">
          <div
            :class="[
              'text-xs leading-relaxed [overflow-wrap:anywhere]',
              todo.status === 'completed'
                ? 'text-ink-2 line-through decoration-ink-3'
                : 'text-ink-soft',
            ]"
          >
            <ToolStreamText :text="todo.content" :streaming="isStreaming" />
          </div>
        </div>
      </li>
    </TransitionGroup>
  </ToolCallPanel>
</template>

<style scoped>
/* A new item fades in where it lands; the pane's height spring opens its room. */
.tool-todo-item-enter-active,
.tool-todo-item-leave-active {
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-fade-duration) var(--motion-fade);
}
/* An outgoing item fades over its place without holding it. */
.tool-todo-item-leave-active {
  position: absolute;
  inset-inline: 0;
}

.tool-todo-item-enter-from,
.tool-todo-item-leave-to {
  opacity: 0;
  transform: translateY(4px);
}
@media (prefers-reduced-motion: reduce) {
  .tool-todo-item-enter-active,
  .tool-todo-item-leave-active {
    transition: none;
  }
}
</style>
