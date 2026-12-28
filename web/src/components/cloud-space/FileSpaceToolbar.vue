<script setup lang="ts">
import { computed } from 'vue'
import PathBreadcrumbs from '@/shared/ui/PathBreadcrumbs.vue'
import { Check, ChevronLeft, Copy, FolderPlus, Search, Upload } from '@/shared/icons'

const props = defineProps<{
  pathSegments: string[]
  currentUri: string
  pathCopied: boolean
  agentKind: 'memories' | 'skills' | null
  inHiddenPath: boolean
  searchQuery: string
  mobile?: boolean
}>()

const emit = defineEmits<{
  back: []
  navigate: [path: string]
  copyPath: []
  'update:searchQuery': [value: string]
  newFolder: []
  uploadFiles: [files: FileList]
}>()

const actionClass = computed(() =>
  props.mobile
    ? 'grid size-11 place-items-center rounded-full text-ink-2 active:bg-fill-2 active:text-ink'
    : 'toolbar-btn inline-flex h-7 shrink-0 items-center gap-1 rounded-md bg-fill-1 px-2.5 text-xs font-medium text-ink-2 hover:bg-fill-2 hover:text-ink'
)

const onFileChange = (e: Event) => {
  const input = e.target as HTMLInputElement
  if (input.files && input.files.length > 0) {
    emit('uploadFiles', input.files)
  }
  input.value = ''
}
</script>

<template>
  <div class="explorer-toolbar flex shrink-0 items-center justify-between gap-2.5">
    <div class="flex min-w-0 flex-1 items-center gap-1">
      <button
        v-if="mobile"
        type="button"
        class="-ml-2 grid h-11 w-11 shrink-0 place-items-center rounded-full text-ink-2 hover:bg-fill-1 hover:text-ink"
        aria-label="返回文件空间目录"
        @click="emit('back')"
      >
        <ChevronLeft :size="20" aria-hidden="true" />
      </button>

      <PathBreadcrumbs :path="currentUri" label="文件空间路径">
        <button
          :key="-1"
          type="button"
          class="crumb shrink-0 rounded px-1.5 py-0.5 text-xs"
          :class="
            pathSegments.length === 0
              ? 'font-medium text-ink'
              : 'text-ink-2 hover:bg-fill-1 hover:text-ink'
          "
          @click="emit('navigate', '')"
        >
          ~
        </button>
        <span
          v-for="(seg, idx) in pathSegments"
          :key="pathSegments.slice(0, idx + 1).join('/')"
          class="inline-flex shrink-0 items-center gap-0.5"
        >
          <span class="shrink-0 text-meta text-ink-3">/</span>
          <button
            type="button"
            class="crumb shrink-0 rounded px-1.5 py-0.5 text-xs"
            :class="
              idx === pathSegments.length - 1
                ? 'font-medium text-ink'
                : 'text-ink-2 hover:bg-fill-1 hover:text-ink'
            "
            @click="emit('navigate', pathSegments.slice(0, idx + 1).join('/'))"
          >
            {{ seg }}
          </button>
        </span>
        <template #copy>
          <button
            type="button"
            class="ml-0.5 grid h-11 w-11 md:h-6 md:w-6 shrink-0 place-items-center rounded text-ink-3 hover:bg-fill-1 hover:text-ink"
            :title="pathCopied ? '已复制路径' : `复制路径 ${currentUri}`"
            aria-label="复制当前路径"
            data-testid="copy-current-path-btn"
            @click="emit('copyPath')"
          >
            <Check v-if="pathCopied" :size="12" class="text-ok-ink" aria-hidden="true" />
            <Copy v-else :size="12" aria-hidden="true" />
          </button>
        </template>
      </PathBreadcrumbs>

      <span v-if="agentKind" class="ms-badge shrink-0">
        {{ agentKind === 'memories' ? '记忆' : '技能' }}
      </span>
      <span v-else-if="inHiddenPath" class="ms-chip shrink-0">隐藏</span>
    </div>

    <div class="flex shrink-0 items-center" :class="{ 'toolbar-actions gap-1.5': !mobile }">
      <div class="toolbar-search relative hidden sm:block w-32">
        <Search
          :size="13"
          class="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 text-ink-3"
          aria-hidden="true"
        />
        <input
          :value="searchQuery"
          type="text"
          role="searchbox"
          :placeholder="
            agentKind === 'memories'
              ? '搜索记忆…'
              : agentKind === 'skills'
                ? '搜索技能…'
                : '筛选文件…'
          "
          aria-label="筛选文件"
          class="surface-input h-7 w-full rounded-md pl-7 pr-2 text-xs text-ink placeholder:text-ink-3"
          @input="emit('update:searchQuery', ($event.target as HTMLInputElement).value)"
        />
      </div>
      <button
        type="button"
        :class="actionClass"
        title="新建文件夹"
        aria-label="新建文件夹"
        data-testid="new-folder-btn"
        @click="emit('newFolder')"
      >
        <FolderPlus :size="mobile ? 18 : 14" aria-hidden="true" />
        <span v-if="!mobile">新建</span>
      </button>
      <label
        class="cursor-pointer has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-accent-ink"
        :class="actionClass"
        title="上传文件"
      >
        <Upload :size="mobile ? 18 : 14" aria-hidden="true" />
        <span v-if="!mobile">上传</span>
        <input type="file" class="sr-only" aria-label="上传文件" multiple @change="onFileChange" />
      </label>
    </div>
  </div>
</template>

<style scoped>
.explorer-toolbar {
  min-height: 40px;
  padding: 0 4px 6px;
}

/* A phone gets a 44px target for every breadcrumb stop. */
@media (max-width: 767px) {
  .crumb {
    display: inline-flex;
    align-items: center;
    min-width: 44px;
    min-height: 44px;
    justify-content: center;
  }
}
/* The toolbar tightens with the pane it sits in, so it never hits its min-content width. */
@container file-pane (max-width: 440px) {
  .toolbar-search {
    width: 6rem;
  }
}

@container file-pane (max-width: 340px) {
  .toolbar-search {
    width: 4.5rem;
  }

  .toolbar-actions {
    gap: 4px;
  }

  .toolbar-btn {
    padding-inline: 8px;
  }
}
</style>
