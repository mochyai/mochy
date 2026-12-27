import { springValue } from '@/shared/motion/springValue'
import {
  collapsedConversationSidebarWidth,
  collapsedWorkspaceSidebarWidth,
} from '@/components/chat/conversationListDisplay'
import { HIDDEN_SIDEBAR_WIDTH } from '@/shared/theme/shell'
import { useSidebarResize } from '@/features/chat'
import { computed, onUnmounted, ref, watch, type Ref } from 'vue'
import type { SidebarView } from './useSidebarCapabilities'

export function useDesktopSidebar(
  showChatSidebar: Ref<boolean>,
  sidebarView: Ref<SidebarView>,
  conversationListCompact: Ref<boolean>,
  isMobile: Ref<boolean>,
  slideOut: Ref<boolean>,
  split: () => boolean
) {
  const parkedOffscreen = ref(false)
  const sidebarEl = ref<HTMLElement | null>(null)
  const drawerOpen = ref(false)
  const closeDrawer = () => {
    drawerOpen.value = false
  }

  const {
    sidebarWidth,
    minWidth: sidebarMinWidth,
    maxWidth: sidebarMaxWidth,
    autoHidden,
    drawerWidth,
    isDragging: isDraggingHandle,
    setContainer,
    onPointerDown,
    nudgeWidth: resize,
    toggleCollapse: toggleList,
    hidden: sidebarHidden,
  } = useSidebarResize(showChatSidebar, () => collapsedSidebarWidth.value, split)

  const collapsedSidebarWidth = computed(() =>
    sidebarView.value === 'conversations'
      ? collapsedConversationSidebarWidth(conversationListCompact.value)
      : collapsedWorkspaceSidebarWidth
  )
  const compact = computed(() => !isMobile.value && autoHidden.value)
  watch([compact, sidebarView], closeDrawer)
  const listHidden = computed(() =>
    compact.value ? !drawerOpen.value : sidebarHidden.value && !isMobile.value
  )
  const listExpanded = computed(
    () => drawerOpen.value || (showChatSidebar.value && !listHidden.value)
  )
  const sidebarFootprint = computed(() => {
    if (compact.value || listHidden.value) return HIDDEN_SIDEBAR_WIDTH
    return showChatSidebar.value ? sidebarWidth.value : collapsedSidebarWidth.value
  })

  const toggleCollapse = () => {
    if (compact.value) drawerOpen.value = !drawerOpen.value
    else toggleList()
  }
  const nudgeWidth = (delta: number) => {
    if (compact.value) drawerOpen.value = delta > 0
    else resize(delta)
  }
  const onHandlePointerDown = (event: PointerEvent) => {
    if (!compact.value) onPointerDown(event)
  }
  const hideList = () => {
    if (compact.value) closeDrawer()
    else sidebarHidden.value = true
  }

  const listOffset = ref<number | null>(null)
  let listBase = 0
  const settleListWidth = () => (listOffset.value = null)
  const listSpring = springValue((offset) => (listOffset.value = offset), {
    motion: 'layout',
    onRest: settleListWidth,
  })
  watch([showChatSidebar, compact, sidebarHidden, split, isDraggingHandle], () => {
    const sidebar = sidebarEl.value
    if (
      !sidebar ||
      isDraggingHandle.value ||
      isMobile.value ||
      slideOut.value ||
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      listSpring.stop()
      settleListWidth()
      return
    }
    const width = sidebarFootprint.value
    const shown = listSpring.running ? listBase + listSpring.state().at : sidebar.offsetWidth
    const from = shown - width
    if (!listSpring.running && Math.abs(from) < 0.5) return
    listBase = width
    listOffset.value = from
    listSpring.to(0, { from })
  })
  onUnmounted(() => listSpring.stop())

  const sidebarStyle = computed(() => {
    if (isMobile.value && !slideOut.value) return undefined
    const width = `${sidebarFootprint.value + (listOffset.value ?? 0)}px`
    return { width, marginLeft: parkedOffscreen.value ? `-${width}` : '0px' }
  })

  return {
    parkedOffscreen,
    sidebarEl,
    sidebarStyle,
    sidebarHidden,
    sidebarWidth,
    sidebarMinWidth,
    sidebarMaxWidth,
    listHidden,
    listExpanded,
    isDraggingHandle,
    setContainer,
    onHandlePointerDown,
    nudgeWidth,
    toggleCollapse,
    compact,
    drawerOpen,
    drawerWidth,
    closeDrawer,
    hideList,
  }
}
