<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import MessageBubble from '@/components/chat/MessageBubble.vue'
import type { Message, RunTrouble } from '@/features/chat/types'

type Phase = 'idle' | 'connecting' | 'fallback' | 'typing' | 'done'

const CONV_ID = 'provider-fallback-demo'
const answer =
  'B 渠道已经接管并开始输出。用户可以继续看到完整回答，同时在气泡下方知道刚才发生了渠道切换。'

const phase = ref<Phase>('idle')
const elapsed = ref(0)
const messages = ref<Message[]>([])
const timers: ReturnType<typeof setTimeout>[] = []

const phaseLabel = computed(() => {
  if (phase.value === 'connecting') return `AiHubMix 连接中 ${elapsed.value}s`
  if (phase.value === 'fallback') return 'AiHubMix 无响应，切换到 OpenRouter'
  if (phase.value === 'typing') return 'OpenRouter 正在输出'
  if (phase.value === 'done') return 'OpenRouter 输出完成'
  return '准备播放'
})

const phaseItems = computed(() => [
  { label: 'A 渠道连接', active: phase.value === 'connecting', done: phase.value !== 'idle' },
  {
    label: '断开并切 B',
    active: phase.value === 'fallback',
    done: phase.value === 'typing' || phase.value === 'done',
  },
  { label: 'B 渠道打字', active: phase.value === 'typing', done: phase.value === 'done' },
])

function clearTimers() {
  while (timers.length) {
    const timer = timers.pop()
    if (timer) clearTimeout(timer)
  }
}

function schedule(fn: () => void, ms: number) {
  const timer = setTimeout(fn, ms)
  timers.push(timer)
}

function initialMessages(): Message[] {
  return [
    {
      id: 'demo-user',
      conversationId: CONV_ID,
      role: 'user',
      content: '帮我总结一下这个模型渠道 fallback 的表现。',
      timestamp: Date.now() - 30000,
      status: 'sent',
    },
    {
      id: 'demo-assistant',
      conversationId: CONV_ID,
      role: 'assistant',
      content: '',
      timestamp: Date.now(),
      status: 'streaming',
      model: 'deepseek/deepseek-v3.2',
    },
  ]
}

// The reply's trouble line once the run left A for B.
const switched = (): RunTrouble => ({
  state: 'switched',
  from: 'AiHubMix',
  channel: 'OpenRouter',
  attempts: [{ at: Date.now(), channel: 'AiHubMix', error: '上游无响应' }],
})

function assistantMessage() {
  return messages.value.find((message) => message.id === 'demo-assistant')
}

function typeAnswer(index = 0) {
  const msg = assistantMessage()
  if (!msg) return
  phase.value = 'typing'
  msg.model = 'openrouter/deepseek-v3.2'

  if (index >= answer.length) {
    msg.status = 'sent'
    phase.value = 'done'
    return
  }

  msg.content += answer[index]
  schedule(() => typeAnswer(index + 1), 70)
}

function play() {
  clearTimers()
  elapsed.value = 0
  phase.value = 'connecting'
  messages.value = initialMessages()

  schedule(() => {
    elapsed.value = 1
  }, 1000)
  schedule(() => {
    elapsed.value = 2
  }, 2000)
  schedule(() => {
    const msg = assistantMessage()
    if (!msg) return
    phase.value = 'fallback'
    msg.trouble = switched()
  }, 2600)
  schedule(() => typeAnswer(), 3300)
}

function jumpToFallback() {
  clearTimers()
  elapsed.value = 2
  phase.value = 'fallback'
  messages.value = initialMessages()
  const msg = assistantMessage()
  if (msg) msg.trouble = switched()
  schedule(() => typeAnswer(), 700)
}

onMounted(play)

onBeforeUnmount(clearTimers)
</script>

<template>
  <main class="min-h-screen bg-background text-foreground">
    <div class="mx-auto flex w-full max-w-4xl flex-col gap-5 px-6 py-6">
      <header
        class="flex flex-col gap-4 border-b border-border/60 pb-4 sm:flex-row sm:items-center sm:justify-between"
      >
        <div>
          <h1 class="text-base font-semibold">Provider Fallback Demo</h1>
          <p class="mt-1 text-sm text-muted-foreground">
            模拟 A 渠道等待后断开，随后切到 B 渠道并开始打字。
          </p>
        </div>

        <div class="flex flex-wrap items-center gap-2">
          <button
            type="button"
            class="rounded-md border border-border bg-background px-3 py-1.5 text-sm hover:bg-muted/60"
            @click="play"
          >
            重新播放
          </button>
          <button
            type="button"
            class="rounded-md border border-border bg-background px-3 py-1.5 text-sm hover:bg-muted/60"
            @click="jumpToFallback"
          >
            跳到切换
          </button>
        </div>
      </header>

      <section class="rounded-lg border border-border/70 bg-muted/20 px-4 py-3">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div class="text-sm font-medium">{{ phaseLabel }}</div>
          <div class="flex flex-wrap items-center gap-2">
            <div
              v-for="item in phaseItems"
              :key="item.label"
              class="rounded-md border px-2.5 py-1 text-xs"
              :class="
                item.active
                  ? 'border-primary/50 bg-primary/10 text-foreground'
                  : item.done
                    ? 'border-border bg-background text-muted-foreground'
                    : 'border-border/70 text-muted-foreground/60'
              "
            >
              {{ item.label }}
            </div>
          </div>
        </div>
      </section>

      <section
        class="flex min-h-[520px] flex-col gap-5 rounded-lg border border-border/70 bg-background px-4 py-5"
      >
        <MessageBubble
          v-for="message in messages"
          :key="message.id"
          :message="message"
          hide-actions
        />
      </section>
    </div>
  </main>
</template>
