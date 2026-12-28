import { computed } from 'vue'
import { useChatStore } from '@/features/chat/stores/chatStore'
import type { CloudFile } from '@/features/cloud-space'
import { resolveUploadFolderTitle } from './fileSpaceState'

// The page contains labels for older trees outside the live conversation window.
// Only a server binding identifies a conversation folder, never the name alone.
export function useUploadTitle(entry: () => CloudFile) {
  const chat = useChatStore()
  return computed(() => resolveUploadFolderTitle(entry(), chat.treeActivities))
}
