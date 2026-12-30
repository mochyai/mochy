import type { ExactLocaleShape } from '../../types'
import { zhSettingsRouting } from '../zh-CN/settingsRouting'

const raw = {
  // Shared settings UI & unsaved guard
  'settings.ui.reading': 'Loading',
  'settings.ui.cancel': 'Cancel',
  'settings.ui.save': 'Save',
  'settings.ui.discard': 'Discard',
  'settings.ui.unsavedChanges': 'Unsaved changes',
  'settings.ui.discardTitle': 'Discard unsaved changes?',
  'settings.ui.notifyEnabled': 'Notifications enabled',
  'settings.ui.notifyAllowTitle': 'Allow notifications',
  'settings.ui.notifyAllowHint': 'Click "Allow" in the system prompt',

  // Provider execution / route / bindings / remote probe
  'settings.provider.execServer': 'Server',
  'settings.provider.execClient': 'This browser',
  'settings.provider.execMachine': 'My computer',
  'settings.provider.hopMachineUnavailable': 'Computer offline or client outdated',
  'settings.provider.hopClientUnavailable': 'Current browser disconnected',
  'settings.provider.defaultChannel': 'Default channel',
  'settings.provider.unavailable': 'unavailable',
  'settings.provider.channelNotFound': 'Channel not found',
  'settings.provider.bindingNotFound': 'Binding not found',
  'settings.provider.bindingIdRequired': 'Enter a channel model ID',
  'settings.provider.bindingIdNoSpace': 'Channel model ID cannot contain spaces',
  'settings.provider.bindingIdDuplicate': '{channel} already has {apiId}',
  'settings.provider.probeAuth': 'Channel rejected the key. Check or replace your API key.',
  'settings.provider.probeNetwork': 'Could not reach the channel server',
  'settings.provider.probeRegion': 'Channel rejected requests from the server region',
  'settings.provider.probeQuota': 'Key is valid, but balance is insufficient',
  'settings.provider.probeHttp': 'Channel returned an error',
  'settings.provider.probeHttpStatus': '{base} (HTTP {status})',
  'settings.provider.remoteNetwork': 'Network connection failed. Please try again later.',
  'settings.provider.remoteTimeout': 'Request timed out. Please try again later.',
  'settings.provider.remoteForbidden': 'Access denied',
  'settings.provider.remoteFetchFailed': 'Failed to load model list',

  // Routing policy & duration field
  'settings.routing.off': 'Off',
  'settings.routing.min5Default': '5 min (default)',
  'settings.routing.min5': '5 min',
  'settings.routing.min15': '15 min',
  'settings.routing.min30': '30 min',
  'settings.routing.hour1': '1 hr',
  'settings.routing.sec10': '10s',
  'settings.routing.sec20Default': '20s (default)',
  'settings.routing.sec20': '20s',
  'settings.routing.sec30': '30s',
  'settings.routing.sec60Default': '60s (default)',
  'settings.routing.sec60': '60s',
  'settings.routing.sec120Default': '120s (default)',
  'settings.routing.sec120': '120s',
  'settings.routing.sec180': '180s',
  'settings.routing.sec300Default': '300s (default)',
  'settings.routing.sec300': '300s',
  'settings.routing.formatHours': '{count} hr',
  'settings.routing.formatMinutes': '{count} min',
  'settings.routing.formatSeconds': '{count}s',
  'settings.routing.boundsError': '{label} must be Off (0) or {min}–{max}s',
  'settings.routing.invalidIntDuration': 'Enter a valid whole-number duration',
  'settings.routing.invalidIntSeconds': 'Enter a valid whole number of seconds',
  'settings.routing.hardMustExceedSlow':
    'First-token timeout must be greater than slow first-token threshold',
  'settings.routing.stickyLabel': 'Cache sticky window',
  'settings.routing.slowTtftLabel': 'Slow first-token threshold',
  'settings.routing.firstFrameLabel': 'First-token timeout',
  'settings.routing.autoSwitch': 'Auto switch',
  'settings.routing.manualPrompt': 'Prompt to switch',
  'settings.routing.slowSummary': '{sec} ({action})',
  'settings.routing.summary': 'Sticky {sticky} · Slow TTFT {slow} · Timeout {hard}',
  'settings.routing.warnSlowGeHard':
    'Slow first-token threshold ({slow}) is not below the inherited timeout ({hard}); slow prompts will never fire. Consider raising the timeout.',
  'settings.routing.warnHardLeSlow':
    'First-token timeout ({hard}) is not above the inherited slow threshold ({slow}); slow prompts will never fire. Consider lowering or disabling the slow threshold.',
  'settings.routing.warnManualMode':
    'Global Channel Switching is set to Manual; slow responses will still only prompt for manual switching.',
  'settings.routing.custom': 'Custom',
  'settings.routing.unitSec': 'sec',
  'settings.routing.unitMin': 'min',
  'settings.routing.unitLabel': 'Duration unit',
  'settings.routing.apply': 'Apply',
  'settings.routing.rangeSeconds': '{min}–{max}s',
  'settings.routing.sectionTitle': 'Routing & First-Token Policy',
  'settings.routing.sectionDesc':
    'Default policy for all channels. You can override it per channel on the channel detail page.',
  'settings.routing.stickyDesc':
    'After falling back to a secondary channel, stay on it during this window to preserve prompt cache hits.',
  'settings.routing.stickyInputAria': 'Custom cache sticky window',
  'settings.routing.stickyUnitAria': 'Cache sticky window unit',
  'settings.routing.slowTtftDesc':
    'Triggers slow first-token handling when waiting longer than this for the first token; does not mark the channel failed.',
  'settings.routing.slowTtftInputAria': 'Custom slow first-token threshold',
  'settings.routing.slowActionLabel': 'Slow first-token action',
  'settings.routing.slowActionDesc':
    'When the slow threshold is reached, prompt below the reply to switch manually or auto-switch to the next channel.',
  'settings.routing.slowActionDisabledOff': 'Slow first-token detection is off.',
  'settings.routing.slowActionDisabledManual':
    'Global Channel Switching is Manual; slow responses will only prompt to switch manually.',
  'settings.routing.firstFrameDesc':
    'Cancels the attempt and switches channels if no first token arrives in time; must exceed the slow threshold when enabled.',
  'settings.routing.firstFrameInputAria': 'Custom first-token timeout',
  'settings.routing.saveFailed': 'Failed to save routing policy. Please try again.',
} as const

export const enSettingsRouting: ExactLocaleShape<typeof zhSettingsRouting, typeof raw> = raw
