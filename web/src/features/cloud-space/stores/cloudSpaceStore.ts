import { ref, computed, onScopeDispose } from 'vue'
import { defineStore } from 'pinia'
import { onAccountReset } from '@/shared/lib/accountReset'
import { reconcileKeyedList } from '@/shared/lib/reconcileList'
import type { CloudFile, FileReference } from '../types'

export const useCloudSpaceStore = defineStore('cloudSpace', () => {
  const files = ref<CloudFile[]>([])
  const isLoading = ref(false)
  const loadError = ref('')
  const searchQuery = ref('')
  const total = ref(0)
  const page = ref(1)
  const pageSize = ref(20)
  const currentPath = ref('')
  const activeReferences = ref<FileReference[]>([])
  const activeReferenceFileId = ref<string | null>(null)
  const referencesLoading = ref(false)
  let filesGeneration = 0
  let referencesGeneration = 0

  const nextFilesGeneration = () => ++filesGeneration
  const isFilesGenerationCurrent = (gen: number) => gen === filesGeneration
  const nextReferencesGeneration = () => ++referencesGeneration
  const isReferencesGenerationCurrent = (gen: number) => gen === referencesGeneration

  const totalPages = computed(() => Math.max(1, Math.ceil(total.value / pageSize.value)))

  const breadcrumbs = computed(() => {
    if (!currentPath.value) return []
    const parts = currentPath.value.split('/').filter(Boolean)
    return parts.map((name, index) => ({
      name,
      path: parts.slice(0, index + 1).join('/'),
    }))
  })

  const setFiles = (newFiles: CloudFile[]) => {
    files.value = reconcileKeyedList(files.value, newFiles, (f) => f.id)
  }

  const setTotal = (n: number) => {
    if (total.value !== n) total.value = n
  }

  const setLoading = (loading: boolean) => {
    isLoading.value = loading
  }

  const setLoadError = (message: string) => {
    loadError.value = message
  }

  const setReferences = (refs: FileReference[]) => {
    activeReferences.value = refs
  }

  const setReferencesLoading = (loading: boolean) => {
    referencesLoading.value = loading
  }

  const clearReferences = () => {
    nextReferencesGeneration()
    activeReferenceFileId.value = null
    activeReferences.value = []
    referencesLoading.value = false
  }

  const navigateTo = (path: string) => {
    nextFilesGeneration()
    currentPath.value = path
    page.value = 1
    searchQuery.value = ''
    files.value = []
    total.value = 0
    loadError.value = ''
  }

  const navigateUp = () => {
    const parts = currentPath.value.split('/').filter(Boolean)
    parts.pop()
    navigateTo(parts.join('/'))
  }

  const reset = () => {
    nextFilesGeneration()
    nextReferencesGeneration()
    files.value = []
    isLoading.value = false
    loadError.value = ''
    searchQuery.value = ''
    total.value = 0
    page.value = 1
    currentPath.value = ''
    activeReferences.value = []
    activeReferenceFileId.value = null
    referencesLoading.value = false
  }
  onScopeDispose(onAccountReset(reset), true)

  return {
    files,
    isLoading,
    loadError,
    searchQuery,
    total,
    page,
    pageSize,
    totalPages,
    currentPath,
    breadcrumbs,
    activeReferences,
    activeReferenceFileId,
    referencesLoading,
    nextFilesGeneration,
    isFilesGenerationCurrent,
    nextReferencesGeneration,
    isReferencesGenerationCurrent,
    setFiles,
    setTotal,
    setLoading,
    setLoadError,
    setReferences,
    setReferencesLoading,
    clearReferences,
    navigateTo,
    navigateUp,
    reset,
  }
})
