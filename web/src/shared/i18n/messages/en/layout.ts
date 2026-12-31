import type { ExactLocaleShape } from '../../types'
import { zhLayout } from '../zh-CN/layout'

const raw = {
  'nav.primary': 'Primary navigation',
  'nav.sidebarRegion': 'Navigation sidebar',
  'nav.messages': 'Chats',
  'nav.fileSpace': 'Files',
  'nav.environments': 'Environments',
  'nav.settings': 'Settings',
  'layout.collapseSidebar': 'Collapse sidebar',
  'layout.expandSidebar': 'Expand sidebar',
  'layout.resizeSidebar': 'Resize sidebar',
  'layout.resizeSidebarHint': 'Drag to resize, click to collapse',
  'layout.storeInitError': 'Failed to load configuration. Some features may be unavailable.',
  'layout.resumeConversation': 'Return to current conversation',
  'layout.syncingConfig': 'Syncing configuration',
  'workspace.filePreview': 'File preview',
  'workspace.toolDetails': 'Tool details',
  'workspace.terminal': 'Terminal',
  'workspace.default': 'Workspace',
  'workspace.resizePreview': 'Resize preview pane',
} as const

export const enLayout: ExactLocaleShape<typeof zhLayout, typeof raw> = raw
