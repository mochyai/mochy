import type { ExactLocaleShape } from '../../types'
import { zhChat } from '../zh-CN/chat'

const raw = {
  'chat.untitled': 'New Chat',
  'chat.messageFallback': 'Message',
  'chat.agent.conflict': 'This agent was modified elsewhere. Refresh and try again.',
  'chat.agent.nameTaken': 'An agent with this name already exists',
  'chat.agent.saveConflict': 'Save conflict. Refresh and try again.',
  'chat.agent.temporaryName': 'Temporary Agent',
  'chat.agent.statusModified': 'Modified',
  'chat.agent.statusDefault': 'Default',
  'chat.agent.statusUnsaved': 'Unsaved changes',
  'chat.agent.statusSaved': 'Saved',
  'chat.agent.toolDefaultDesc': 'Allow the agent to use as needed',
  'chat.agent.notSavedCannotUpdate': 'Cannot update an unsaved agent.',
  'chat.agent.deletedCannotUpdate': 'This agent has been deleted and cannot be updated.',
  'chat.agent.noChangesToSave': 'No changes to save.',
  'chat.agent.configLoadFailed': 'Failed to load configuration. Please try again.',
  'chat.agent.tool.agent.name': 'Sub-agents',
  'chat.agent.tool.agent.desc': 'Delegate independent tasks to sub-agents in parallel',
  'chat.agent.tool.web.name': 'Web search',
  'chat.agent.tool.web.desc': 'Search and fetch web pages',
  'chat.agent.tool.s3.name': 'File Space',
  'chat.agent.tool.s3.desc': 'Read and manage cloud files',
  'chat.agent.tool.runner.name': 'Workspace',
  'chat.agent.tool.runner.desc': 'Run code, edit files, and execute tasks',
  'chat.agent.tool.image.name': 'Image generation',
  'chat.agent.tool.image.desc': 'Generate and edit images on demand',
  'chat.thinking.summary': 'Thinking {level}',
  'chat.error.streamInterrupted': 'Stream connection interrupted. Please send again.',
  'chat.error.runActive':
    'This conversation is still running. Wait for it to finish or stop it first.',
  'chat.error.nothingToContinue': 'Nothing to continue',
  'chat.error.imageUndeliverable': 'Unable to send image to the model',
  'chat.error.noConversationAccess': 'No permission to access this conversation',
  'chat.error.stopUnconfirmed': 'Stop not yet confirmed: {reason}',
  'chat.error.forbiddenAction': 'No permission to perform this action',
  'chat.error.unknown': 'Unknown error',
  'chat.error.cannotCompact': 'This conversation cannot be compacted',
  'chat.error.mapSyncFailed': 'Map sync failed. Retrying automatically.',
  'chat.error.storageFullInbox': 'Local storage is full. Confirm queued status before refreshing.',
  'chat.error.imageRefusal': 'Only PNG, JPEG, WebP, and GIF images are supported',
  'chat.error.imageFileFallback': 'Image',
  'chat.error.imageFileRefusal': '{name}: {reason}',
  'chat.inbox.cannotConfirmQueue': 'Unable to verify queued status. Please try again.',
  'chat.inbox.queueRejectedRestored': 'Failed to queue message. Content restored to composer.',
  'chat.inbox.sendUncertain': 'Delivery unconfirmed. Retry safely without duplicating.',
  'chat.inbox.tooManyQueued': 'Too many queued messages. Wait for delivery or withdraw one first.',
  'chat.inbox.withdrawUncertain': 'Withdrawal unconfirmed. Refresh queue status.',
  'chat.inbox.deliveryUncertain': 'Delivery timing unconfirmed. Refresh queue status.',
  'chat.notify.finished': 'Completed',
  'chat.notify.failed': 'Run failed',
  'chat.notify.failedWithError': 'Run failed: {error}',
  'chat.notify.waitingReply': 'Waiting for your reply',
  'chat.trouble.defaultChannel': 'Default channel',
  'chat.trouble.previousChannel': 'Previous channel',
  'chat.trouble.retryMachineDisconnected': 'Connection lost, retrying',
  'chat.trouble.retrySlowTtft': 'Waiting for first token (slow response)',
  'chat.trouble.retryRequestFailed': 'Request failed, retrying...',
  'chat.trouble.retryRequestFailedCount': 'Request failed, retrying ({attempt}/{max})...',
  'chat.map.status.running': 'Running',
  'chat.map.status.succeeded': 'Completed',
  'chat.map.status.failed': 'Failed',
  'chat.map.status.cancelled': 'Stopped',
  'chat.map.status.interrupted': 'Stopped',
  'chat.map.generating': 'Generating',
  'chat.map.noNewReply': 'No new reply',
  'chat.map.toolCallSummary': '{count} {count|tool call|tool calls} · {names}',
  'chat.share.downloadUnsupported':
    'Direct download is not supported here. Copy the image or open in browser to save.',
  'chat.share.downloadFailed': 'Failed to save to Downloads. Try copying instead.',
  'chat.share.shareSheetFailed':
    'Failed to open share sheet. Copy the image or open in browser to save.',
  'chat.share.emptySelection': 'Select at least one message',
  'chat.share.clipboardUnsupported': 'This browser cannot copy JPG images. Use Download instead.',
  'chat.share.clipboardFailed': 'Copy failed. Use Download instead.',
  'chat.share.renderFailed': 'Failed to render JPG. Please try again.',
  'chat.share.statusRendering': 'Rendering JPG...',
  'chat.share.statusCopied': 'JPG copied to clipboard',
  'chat.share.statusDownloaded': 'JPG download started',
  'chat.share.statusShared': 'System share sheet opened',
  'chat.share.statusEmpty': 'No messages to share',
  'chat.share.selectedSummary': 'Selected {selected} / {total}',
  'chat.share.selectedSummaryStreaming':
    'Selected {selected} / {total} · Uses content displayed so far',
  'chat.serverFailure.machineUnavailable':
    'Paired computer is offline or client is outdated; unable to send model request',
  'chat.serverFailure.subagentCapacity':
    'Too many sub-agents are running in this conversation. Wait for some to finish and try again.',
  'chat.serverFailure.machineDisconnected': 'Computer connection lost',
  'chat.serverFailure.thinkingSignatureInvalid':
    'Model provider rejected the signature of previous reasoning content',
  'chat.serverFailure.creditsExhausted': 'Channel balance exhausted',
  'chat.serverFailure.noModelChannel': 'No available channel for this model. Add one in Settings.',
  'chat.serverFailure.noOtherChannel': 'No other channel available to switch to',
  'chat.serverFailure.unknownChannel': 'This channel does not provide the current model',
  'chat.serverFailure.outputTruncated': 'Output reached limit and was truncated',
  'chat.serverFailure.windowTruncated': 'Context window full; output was truncated',
  'chat.serverFailure.contentFiltered': 'Output stopped early ({reason})',
  'chat.serverFailure.internal': 'Internal server error',
  'chat.serverFailure.internalWithCause': 'Internal server error: {cause}',
  'chat.serverFailure.fileUndeliverable': 'File attachment cannot be sent to the model',
  'chat.serverFailure.fileUnsupported':
    'File attachment cannot be sent to the model; this channel does not support this delivery method',
  'chat.serverFailure.fileUpstreamUnreadable':
    'File attachment cannot be sent to the model; upstream could not fetch the attachment URL',
  'chat.serverFailure.fileExceedsInline':
    '{cause}; file exceeds the {limit} MiB inline limit and has no reachable URL',
  'chat.serverFailure.imagePrefixGeneric': 'Image',
  'chat.serverFailure.imagePrefixIndexed': 'Image #{index}',
  'chat.serverFailure.imageTooLargeBoth':
    '{prefix} could not be sent to the model: size {size} exceeds the {limit} limit',
  'chat.serverFailure.imageTooLargeLimit':
    '{prefix} could not be sent to the model: size exceeds the {limit} limit',
  'chat.serverFailure.imageTooLarge': '{prefix} could not be sent to the model: file is too large',
  'chat.serverFailure.imageMaxDim':
    '{prefix} could not be sent to the model: dimension exceeds the {dim}px decode limit',
  'chat.serverFailure.imageMaxPixels':
    '{prefix} could not be sent to the model: pixel count exceeds the {tenThousands}×10k pixel decode limit',
  'chat.serverFailure.imagePixels':
    '{prefix} could not be sent to the model: pixel dimensions exceed decode limit',
  'chat.serverFailure.imageDecodeFailed':
    '{prefix} could not be sent to the model: image data is corrupted or unsupported',
  'chat.serverFailure.imageIncompressibleLimit':
    '{prefix} could not be sent to the model: still exceeds {limit} after compression',
  'chat.serverFailure.imageIncompressible':
    '{prefix} could not be sent to the model: could not compress within size limit',
  'chat.serverFailure.imageNotFound':
    '{prefix} could not be sent to the model: image file is missing or deleted',
  'chat.serverFailure.imageForbidden': '{prefix} could not be sent to the model: permission denied',
  'chat.serverFailure.imageReadFailed':
    '{prefix} could not be sent to the model: failed to read image',
} as const

export const enChat: ExactLocaleShape<typeof zhChat, typeof raw> = raw
