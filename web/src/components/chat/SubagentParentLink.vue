<script setup lang="ts">
import { computed } from 'vue'
import { storeToRefs } from 'pinia'
import { t } from '@/shared/i18n'
import { ArrowLeft } from '@/shared/icons'
import type { Conversation } from '@/features/chat'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useRouter } from 'vue-router'
import { subagentStarter } from './conversationListDisplay'

// A sub-agent conversation links back to the conversation that started it.
const props = defineProps<{ conversation?: Conversation | null }>()
const { conversations } = storeToRefs(useChatStore())
const router = useRouter()

const parentId = computed(() => props.conversation?.origin?.parent_session_id ?? '')
const label = computed(
  () =>
    (props.conversation && subagentStarter(props.conversation, conversations.value)) ||
    t('chatUi.parent.fallback')
)
const hint = computed(() => t('chatUi.parent.backHint', { title: label.value }))
</script>

<template>
  <button
    v-if="parentId"
    type="button"
    data-parent-conversation
    class="workspace-island header-island-btn header-island-btn-collapse max-w-64"
    :aria-label="hint"
    :title="hint"
    @click="router.push({ name: 'conversation', params: { id: parentId } })"
  >
    <ArrowLeft class="h-4 w-4 shrink-0" />
    <span class="truncate">{{ label }}</span>
  </button>
</template>
