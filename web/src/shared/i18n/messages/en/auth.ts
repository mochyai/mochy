import type { ExactLocaleShape } from '../../types'
import { zhAuth } from '../zh-CN/auth'

const raw = {
  'login.title': 'Sign in to Mochy',
  'login.subtitle': 'Enter your access password to continue',
  'login.passwordLabel': 'Access password',
  'login.passwordPlaceholder': 'Access password',
  'login.showPassword': 'Show password',
  'login.hidePassword': 'Hide password',
  'login.submit': 'Sign in',
  'login.submitting': 'Signing in…',
  'login.languageSwitch': 'Interface language',
  'login.langZh': '中文',
  'login.langEn': 'EN',
  'login.errorWrongPassword': 'Incorrect password. Please try again.',
  'login.errorRateLimited': 'Too many attempts. Please try again shortly.',
  'login.errorServiceUnavailable': 'Authentication service unavailable. Please try again shortly.',
  'login.errorNetwork': 'Network error. Check your connection and try again.',
  'login.errorGeneric': 'Sign-in failed. Please try again.',
  'forbidden.undeterminedTitle': 'Unable to verify identity',
  'forbidden.undeterminedBody': 'Refresh the page once your connection is restored.',
  'forbidden.adminRequiredTitle': 'Administrator access required',
  'forbidden.adminRequiredBody':
    'Session replay diagnostics are restricted to administrators. Contact your administrator for access.',
  'forbidden.backToChat': 'Back to Chat',
  'notFound.title': 'Page not found',
  'notFound.body': 'Check the URL or return to the home page to continue.',
  'notFound.backHome': 'Back to Home',
  'auth.checkStatusFailed': 'Unable to verify authentication status',
  'auth.confirmLoginFailed': 'Failed to confirm sign-in status',
} as const

export const enAuth: ExactLocaleShape<typeof zhAuth, typeof raw> = raw
