import type { ExactLocaleShape } from '../../types'
import { zhWorkspaces } from '../zh-CN/workspaces'

const raw = {
  // Devices & machine pairing
  'devices.leadPairing':
    'Paired computers appear in Environments and are only available to agents in sessions where you mount them.',
  'devices.leadLocalOnly':
    'This computer can be mounted for agents in sessions. Only this host can connect here; pairing other computers is disabled.',
  'devices.addDevice': 'Add Device',
  'devices.cancelAddAria': 'Cancel adding device',
  'devices.closeAddAria': 'Close add device dialog',
  'devices.runInTerminalPrefix': 'Open ',
  'devices.shellPowerShell': 'PowerShell',
  'devices.shellTerminal': 'Terminal',
  'devices.runInTerminalSuffix': ' on the computer you want to add and run:',
  'devices.runInTerminalModalSuffix': ' on the computer to add and run:',
  'devices.loadCommandFailedReopen':
    'Failed to load install command. Reopen "Add Device" to try again.',
  'devices.loadCommandFailedRetry': 'Failed to load install command. Please try again.',
  'devices.loadingCommand': 'Loading install command…',
  'devices.copied': 'Copied',
  'devices.copyCommand': 'Copy command',
  'devices.installHintPrefix': 'This installs ',
  'devices.installHintMid':
    ' and opens a confirmation page in your browser. If already installed, just run ',
  'devices.installHintSuffix': '.',
  'devices.modalInstallHintPrefix':
    'Opens the confirmation page automatically; if already installed, run ',
  'devices.modalInstallHintSuffix': '.',
  'devices.useMacLinux': 'Use macOS / Linux command',
  'devices.useWindows': 'Use Windows command',
  'devices.fallbackCodePrompt':
    'Browser did not open? Enter the pairing code shown in your terminal:',
  'devices.pairCodeLabel': 'Pairing code',
  'devices.nextStep': 'Next',
  'devices.verifyPrompt':
    'Verify these details match what your terminal displays before confirming.',
  'devices.verifyPromptShort': 'Verify these match your terminal before confirming.',
  'devices.linkWarning':
    'Confirm only if you just ran mochy on this computer. Once confirmed, agents in sessions where you mount it can run commands on this computer.',
  'devices.linkWarningModal':
    'Confirm only if you just ran mochy on this computer. Sessions with this device mounted can execute commands on it.',
  'devices.noSandboxNotice':
    'This server has no sandbox; agents will run commands on this computer by default.',
  'devices.noSandboxNoticeModal':
    'No sandbox on this server; agents will run commands on this computer by default.',
  'devices.hostname': 'Hostname',
  'devices.system': 'System',
  'devices.systemArch': 'OS / Arch',
  'devices.fingerprint': 'Fingerprint',
  'devices.deviceFingerprint': 'Device fingerprint',
  'devices.deviceNameOptional': 'Device name (optional)',
  'devices.prevStep': 'Back',
  'devices.confirmAdd': 'Confirm & Add',
  'devices.connecting': 'Connecting…',
  'devices.connectingHint': 'The device will appear in the list below once connected.',
  'devices.connectingHintModal': 'The device will appear in the list once connected.',
  'devices.confirmInTerminal': 'Confirm pairing in your terminal',
  'devices.confirmInTerminalHint':
    'Type y in the terminal to confirm; the device will appear below automatically.',
  'devices.confirmInTerminalModal': 'Type y in your terminal to confirm pairing',
  'devices.confirmInTerminalModalHint': 'The device will appear in the list once confirmed.',
  'devices.addedDevice': 'Added {name}',
  'devices.thisDevice': 'This computer',
  'devices.online': 'Online',
  'devices.offline': 'Offline',
  'devices.upgradeClient': 'Client update required',
  'devices.pairedListAria': 'Paired devices',
  'devices.deviceNameLabel': 'Device name',
  'devices.saveNameAria': 'Save name',
  'devices.cancelRenameAria': 'Cancel rename',
  'devices.currentlyOnline': 'Online now',
  'devices.lastSeenAt': 'Last seen {time}',
  'devices.renameAria': 'Rename {name}',
  'devices.renameTitle': 'Rename',
  'devices.revokeAria': 'Revoke {name}',
  'devices.revokeTitle': 'Revoke device',
  'devices.revokeWarning':
    'Revoking disconnects this device immediately; it will need to be paired again.',
  'devices.cancel': 'Cancel',
  'devices.confirmRevoke': 'Revoke',
  'devices.emptyTitle': 'No paired devices yet',
  'devices.emptyDesc': 'Add your computer to mount it for agents during chat sessions.',
  'devices.lastSeenUnknown': 'Unknown',
  'devices.lastSeenJustNow': 'Just now',
  'devices.lastSeenMinutesAgo': '{count}m ago',
  'devices.lastSeenHoursAgo': '{count}h ago',
  'devices.lastSeenDaysAgo': '{count}d ago',

  // Machine store errors
  'devices.errLinkExpired':
    'Confirmation link expired or already used. Run mochy again on your computer.',
  'devices.errCodeInvalid': 'Invalid or expired pairing code. Run mochy again on your computer.',
  'devices.errRateLimited': 'Too many attempts. Please try again later.',
  'devices.errRequestFailed': 'Request failed. Please try again.',
  'devices.errIsolatedRefused': 'Personal computers cannot be mounted in an isolated environment',
  'devices.errNoPermission': 'No permission to use this device in this session',
  'devices.errRevoked': 'This device has been revoked',
  'devices.errMountFailed': 'Failed to mount',
  'devices.errLoadListFailed': 'Failed to load devices',
  'devices.errLoadHostFailed': 'Failed to load host info',
  'devices.errRenameFailed': 'Failed to rename',
  'devices.errRevokeFailed': 'Failed to revoke',
  'devices.errCodeFormat': 'Pairing code must be in XXXX-XXXX format',
  'devices.errLoadMountFailed': 'Failed to load mount state',
  'devices.errMountedFocusFailed': 'Device mounted, but failed to switch focus',
  'devices.errUnmountMachineFailed': 'Failed to unmount device',
  'devices.errMountWorldFailed': 'Failed to mount environment',
  'devices.errUnmountWorldFailed': 'Failed to unmount environment',
  'devices.errSwitchFocusFailed': 'Failed to switch focus environment',
  'devices.errToggleEnvLockFailed': 'Failed to toggle environment lock',
  'devices.errLoadDefaultFailed': 'Failed to load default computer',
} as const

export const enWorkspaces: ExactLocaleShape<typeof zhWorkspaces, typeof raw> = raw
