<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import ChatCard from '@/components/chat/ChatCard.vue'
import BackgroundToolStatus from '@/components/chat/toolCall/BackgroundToolStatus.vue'
import { useBackgroundTasks } from '@/features/chat/composables/backgroundTasks'
import { useChat } from '@/features/chat/composables/useChat'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import { useConversationActivity } from '@/features/chat/composables/useConversationActivity'
import { useConversationSync } from '@/features/chat/composables/useConversationSync'

const chat = useChat()
const drafts = useDraftStore()
const newChat = () => drafts.open(drafts.ensureEmptyDraft().key)
const activityFeed = useConversationActivity()
useConversationSync(chat.syncActiveActivity, activityFeed.snapshots)
const model = ref('deepseek-v4.1-flash')
const error = ref('')
const tree = chat.activeConversationId
const background = useBackgroundTasks(tree)
// A new chat is a draft until its 202: what shows is the draft's, by its key.
const shown = computed(() => tree.value ?? drafts.openKey)
const messages = computed(() => chat.displayMessages(shown.value) ?? [])
const running = computed(() => chat.isConversationRunning(shown.value))
const streaming = computed(() => chat.isConversationStreaming(shown.value))

watch(tree, (id) => {
  if (!id) return
  const url = new URL(window.location.href)
  url.searchParams.set('tree', id)
  window.history.replaceState(null, '', url)
})

const DEFAULT_PROMPT =
  '你正在演示后台命令。严格按用户给定参数调用一次 exec_command，不增删参数。返回会话 ID 后简短说明仍在运行并结束本轮；收到完成通知再报告真实结果。对于普通聊天直接回答，不调用工具。不要查询进度、轮询或等待。'
const INTERACTIVE_PROMPT =
  '你正在演示可交互的后台命令。严格按用户给定参数调用 exec_command。若输出停在提示符或通知说命令可能在等待输入，用 write_stdin 回答提示后报告输出；收到完成通知再报告结果。'
const send = async (text: string, systemPrompt = DEFAULT_PROMPT) => {
  error.value = ''
  try {
    await chat.sendMessage({
      text,
      attachments: [],
      selection: {
        kind: 'temporary',
        chat: false,
        model: model.value,
        thinking: 'off',
        inline: {
          tools: ['runner'],
          skills: [],
          instructions: systemPrompt,
        },
      },
    })
  } catch (reason) {
    error.value = reason instanceof Error ? reason.message : String(reason)
  }
}
// yieldMs set: the call hands back a session at once; unset: the default yield time.
const launch = (seconds: number, yieldMs?: number) => {
  const parameters: Record<string, unknown> = { cmd: `sleep ${seconds}; echo '后台任务执行完成'` }
  if (yieldMs !== undefined) parameters.yield_time_ms = yieldMs
  return send(
    `请调用一次 exec_command，参数严格为 ${JSON.stringify(parameters)}。返回会话 ID 后立即结束当前回复，等完成通知再继续。`
  )
}
const launchInteractive = () =>
  send(
    `请调用一次 exec_command，参数严格为 ${JSON.stringify({ cmd: "printf 'Continue? [y/N] '; read x; echo got $x", tty: true })}。命令问是否继续时回答 y。`,
    INTERACTIVE_PROMPT
  )
onMounted(async () => {
  const saved = new URL(window.location.href).searchParams.get('tree')
  await chat.loadSessions()
  if (saved) await chat.selectConversation(saved)
  else newChat()
})
</script>

<template>
  <main class="h-dvh bg-background text-foreground flex flex-col p-4 gap-3 max-w-5xl mx-auto">
    <div class="shrink-0 space-y-2">
      <h1 class="text-base font-semibold">普通异步工具 · 本地演示</h1>
      <p class="text-sm text-muted-foreground">
        真实模型与命令执行。启动后可以继续聊天、刷新页面，或在工具卡片上停止任务。
      </p>
      <div class="flex flex-wrap gap-2 items-center text-sm">
        <label
          >模型 <input v-model="model" class="border rounded px-2 py-1 w-40 bg-background"
        /></label>
        <button
          :disabled="running"
          class="rounded border px-3 py-1 disabled:opacity-50"
          @click="launch(30, 250)"
        >
          立即转后台（30 秒）
        </button>
        <button
          :disabled="running"
          class="rounded border px-3 py-1 disabled:opacity-50"
          @click="launch(30)"
        >
          等待时间结束转后台（30 秒）
        </button>
        <button
          :disabled="running"
          class="rounded border px-3 py-1 disabled:opacity-50"
          @click="launch(90, 250)"
        >
          启动可取消任务
        </button>
        <button
          :disabled="running"
          class="rounded border px-3 py-1 disabled:opacity-50"
          @click="launchInteractive()"
        >
          交互命令
        </button>
        <button class="rounded border px-3 py-1" @click="send('先回答我：17 加 25 等于多少？')">
          继续对话
        </button>
        <button
          :disabled="running"
          class="rounded border px-3 py-1 disabled:opacity-50"
          @click="newChat()"
        >
          新会话
        </button>
      </div>
      <p v-if="error" role="alert" class="text-sm text-destructive">{{ error }}</p>
      <section
        v-if="background.tasks.value.length"
        class="rounded-xl border bg-background p-3 space-y-3"
        aria-label="后台任务控制"
      >
        <p class="text-sm font-medium">后台任务 · 点击任务右侧「停止」即可取消</p>
        <div
          v-for="task in background.tasks.value"
          :key="task.id"
          class="flex items-center gap-2 text-xs"
        >
          <span class="font-medium">{{ task.tool }}</span>
          <span class="min-w-0 truncate text-muted-foreground" :title="task.id">{{ task.id }}</span>
          <BackgroundToolStatus :task-id="task.id" />
        </div>
      </section>
    </div>
    <ChatCard
      class="min-h-0 flex-1"
      :messages="messages"
      :conversation-id="tree"
      :draft-key="tree ? null : drafts.openKey"
      conversation-title="异步工具体验"
      :is-streaming="streaming"
      :is-running="running"
      :history-loading="chat.isLoadingMessages.value"
      @send="send($event.text)"
      @stop="chat.stopStreaming()"
    />
  </main>
</template>
