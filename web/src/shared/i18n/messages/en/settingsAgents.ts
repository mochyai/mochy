import type { ExactLocaleShape } from '../../types'
import { zhSettingsAgents } from '../zh-CN/settingsAgents'

const raw = {
  'settings.agents.nameRequired': 'Enter a name',
  'settings.agents.nameTaken': 'An agent with this name already exists',
  'settings.agents.toolCount': '{count} {count|tool|tools}',
  'settings.agents.noModelSelected': 'No model selected — choose one',

  // Pages & list
  'settings.agents.pageTitle': 'Agents',
  'settings.agents.addAgent': 'Add Agent',
  'settings.agents.lead':
    'Saved agents appear in the chat selector in this order. You can also save an adjusted chat setup as an Agent.',
  'settings.agents.loadFailed': 'Failed to load agents.',
  'settings.agents.retry': 'Retry',
  'settings.agents.searchPlaceholder': 'Search agents',
  'settings.agents.reorderAria': 'Reorder {name}, currently #{position}',
  'settings.agents.noMatching': 'No matching agents',

  // Model picker sheet
  'settings.agents.pickModelTitle': 'Choose Model',
  'settings.agents.searchModelsPlaceholder': 'Search models',
  'settings.agents.modelsListAria': 'Models',
  'settings.agents.noMatchingModels': 'No matching models',
  'settings.agents.noModels': 'No models yet.',

  // Agent detail
  'settings.agents.newAgentFallback': 'New Agent',
  'settings.agents.basicSection': 'Basics',
  'settings.agents.nameLabel': 'Name',
  'settings.agents.namePlaceholder': 'Code Assistant',
  'settings.agents.descLabel': 'Description',
  'settings.agents.descPlaceholder': 'Brief summary of purpose',
  'settings.agents.descHint': 'Used by the primary agent when delegating subtasks.',
  'settings.agents.modelSection': 'Model',
  'settings.agents.modelSettings': 'Model settings',
  'settings.agents.unselectedModel': 'No model selected',
  'settings.agents.preferredChannel': 'Prefers {channel}',
  'settings.agents.change': 'Change',
  'settings.agents.choose': 'Choose',
  'settings.agents.thinkingLabel': 'Thinking',
  'settings.agents.thinkingHint':
    "Levels come from the model's thinking ladder; click the bulb to toggle Auto.",
  'settings.agents.thinkingNone': 'This model has no configurable thinking levels.',
  'settings.agents.thinkingNeedModel': 'Choose a model to configure thinking levels.',
  'settings.agents.systemPromptSection': 'System Prompt',
  'settings.agents.charCount': '{count} {count|char|chars}',
  'settings.agents.systemPromptPlaceholder': "Define the agent's role, workflow, and boundaries",
  'settings.agents.toolsTitle': 'Tools · {selected}/{total} selected',
  'settings.agents.deselectAll': 'Deselect all',
  'settings.agents.selectAll': 'Select all',
  'settings.agents.noTools': 'No available tools.',
  'settings.agents.legacyImageModel': 'Legacy dedicated image model: {name}',
  'settings.agents.useGlobalDefault': 'Use global default',
  'settings.agents.skillsTitle': 'Skills · {selected}/{total} selected',
  'settings.agents.skillsNote':
    'Selected skills are loaded on demand by this agent; unselected ones are unavailable.',
  'settings.agents.noSkills': 'No available skills.',
  'settings.agents.skillCountSuffix': '{summary} · {count} {count|skill|skills}',
  'settings.agents.memorySection': 'Memory Sections',
  'settings.agents.memorySectionCount': 'Memory Sections · {selected}/{total} selected',
  'settings.agents.memoryMissing': 'No longer exists (uncheck to remove)',
  'settings.agents.memoryOff': 'Memory is turned off; takes effect when enabled.',
  'settings.agents.memoryNoteChat': 'Chat mode does not read memory.',
  'settings.agents.memoryNoteDeployment': 'Memory is not enabled on this deployment.',
  'settings.agents.memoryNoteFailed':
    'Could not load section list; selected sections are still preserved.',
  'settings.agents.memoryNoteEmpty':
    'No sections yet; they are created automatically during memory consolidation.',
  'settings.agents.memoryNoteLoads':
    'Selected sections load their summaries when a conversation starts.',
  'settings.agents.memoryNoteLoadsOnDemand':
    'Selected sections load their summaries when a conversation starts. Other sections can be read on demand.',
  'settings.agents.envPolicySection': 'Execution Environment',
  'settings.agents.defaultLockTitle': 'Lock environment by default',
  'settings.agents.defaultLockDesc':
    'Starts new chats in an isolated sandbox with environment lock on: cannot request or switch to unmounted computers or persistent VMs (temporary sandboxes allowed), and File Space is read-only.',
  'settings.agents.envPolicyChat': 'Chat mode does not run tools or use an execution environment.',
  'settings.agents.envPolicyDeployment':
    'Default environment lock requires sandboxes, which are not enabled on this deployment; your saved setting is preserved.',
  'settings.agents.envPolicyLoading':
    'Loading deployment capabilities; your saved setting is preserved.',
  'settings.agents.deleteButton': 'Delete Agent',
  'settings.agents.unsavedLabel': 'Unsaved changes',
  'settings.agents.unsavedMessage': 'You have unsaved changes',
  'settings.agents.addAction': 'Add',
  'settings.agents.saveAction': 'Save',
  'settings.agents.cancelAction': 'Cancel',
  'settings.agents.discardAction': 'Discard',
  'settings.agents.loading': 'Loading…',
  'settings.agents.notFoundOrDeleted': 'This agent does not exist or was deleted.',
  'settings.agents.blockerNeedNameCreate': 'Enter a name to add',
  'settings.agents.blockerNeedName': 'Name cannot be empty',
  'settings.agents.blockerNeedModel': 'Choose a model',
  'settings.agents.versionMissing': 'Agent version missing; refresh and try again',
  'settings.agents.addFailed': 'Failed to add agent',
  'settings.agents.saveFailed': 'Failed to save',
  'settings.agents.deleteConfirmTitle': 'Delete "{name}"?',
  'settings.agents.deleteConfirmBody': 'This action cannot be undone.',
  'settings.agents.deleteFailed': 'Failed to delete agent',
} as const

export const enSettingsAgents: ExactLocaleShape<typeof zhSettingsAgents, typeof raw> = raw
