import { computed, readonly, ref } from 'vue'
import axios, { type AxiosInstance } from 'axios'
import { transportAdapter } from '@/shared/api/transport'
import { ApiClientError } from '@/shared/api/errors'
import { getActiveLocale } from '@/shared/i18n'

// The former DevOps server's path; base URLs saved before it was removed may
// still end with it.
const DEVOPS_API_PREFIX = '/eino/devops'

// Users may provide either an origin ("https://mochy.example.com",
// "http://localhost:52538") or a URL saved with the old DevOps path
// ("https://mochy.example.com/eino/devops"). Both normalize to the origin.
export const normalizeDevopsApiOrigin = (input: string): string => {
  const raw = (input ?? '').trim()
  if (raw === '') return ''

  // Remove trailing slashes first.
  let s = raw.replace(/\/+$/, '')

  // If someone pasted the full DevOps base path, strip it back to the origin.
  if (s.endsWith(DEVOPS_API_PREFIX)) {
    s = s.slice(0, -DEVOPS_API_PREFIX.length)
  }

  // Remove trailing slashes again (in case origin ended with "/").
  return s.replace(/\/+$/, '')
}

// 从环境变量读取 API 基础 URL
// 注意：使用 !== undefined 而不是 || 来允许空字符串作为有效值
const API_BASE_ORIGIN =
  import.meta.env.VITE_API_BASE_URL !== undefined
    ? normalizeDevopsApiOrigin(import.meta.env.VITE_API_BASE_URL)
    : 'http://localhost:52538'

let runtimeApiOrigin = API_BASE_ORIGIN
const runtimeOriginListeners = new Set<(origin: string) => void>()

// Single source of truth for the deployment's runtime identity ('local' | 'builtin' | 'oidc' | '').
// Unknown ('') defaults to auth enabled so unverified requests fail closed until capabilities load.
const runtimeIdentityRef = ref('')
export const runtimeIdentity = readonly(runtimeIdentityRef)
export const isAuthEnabledRef = computed(() => runtimeIdentityRef.value !== 'local')
export let isAuthEnabled = true

export const setRuntimeIdentity = (identity: string): void => {
  runtimeIdentityRef.value = identity
  isAuthEnabled = identity !== 'local'
}

export const getRuntimeIdentity = (): string => runtimeIdentityRef.value

type UnauthorizedHandler = () => void | Promise<void>
let unauthorizedHandler: UnauthorizedHandler | null = null
let isHandlingUnauthorized = false

const runUnauthorizedHandler = async (): Promise<void> => {
  if (!unauthorizedHandler || isHandlingUnauthorized) return
  isHandlingUnauthorized = true
  try {
    await unauthorizedHandler()
  } catch (handlerError) {
    console.error('Error handling 401 unauthorized:', handlerError)
  } finally {
    isHandlingUnauthorized = false
  }
}

export const chatApiClient: AxiosInstance = axios.create({
  adapter: transportAdapter,
  baseURL: runtimeApiOrigin,
  headers: {
    'Content-Type': 'application/json',
  },
})

chatApiClient.interceptors.request.use((config) => {
  if (config.withCredentials === undefined) {
    config.withCredentials = isAuthEnabled
  }
  if (!config.headers.has('Accept-Language')) {
    config.headers.set('Accept-Language', getActiveLocale())
  }
  return config
})

// A JSON call is never answered with a web page: a 2xx HTML body is some proxy's page or
// the dev server's SPA fallback, so the API was not reached and the request failed.
// Callers take their failure path instead of reading fields off the page's text. A call
// with its own responseType (a stored file's bytes, which may be HTML) is left alone.
chatApiClient.interceptors.response.use((response) => {
  const jsonCall = !response.config?.responseType || response.config.responseType === 'json'
  const page = String(response.headers?.['content-type'] ?? '').includes('text/html')
  if (!jsonCall || !page) return response
  return Promise.reject(
    new ApiClientError({
      kind: 'network',
      message: 'The API answered with a web page',
      status: response.status,
      retryable: true,
    })
  )
})

export const setBaseUrl = (url: string): void => {
  const origin = normalizeDevopsApiOrigin(url)
  const changed = origin !== runtimeApiOrigin
  runtimeApiOrigin = origin
  chatApiClient.defaults.baseURL = origin
  if (changed) {
    for (const listener of runtimeOriginListeners) listener(origin)
  }
}

export const getRuntimeApiOrigin = (): string => runtimeApiOrigin

export const getRuntimeApiUrl = (path: string): string => `${runtimeApiOrigin}${path}`

export const hasCustomAuthHeader = (): boolean => {
  const { common, get } = chatApiClient.defaults.headers
  return Object.keys({ ...common, ...get }).some((key) => key.toLowerCase() === 'authorization')
}

export const getRuntimeWebSocketUrl = (path: string): string => {
  const base = runtimeApiOrigin || window.location.origin
  const url = new URL(path, base)
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
  return url.toString()
}

export const onRuntimeApiOriginChange = (listener: (origin: string) => void): (() => void) => {
  runtimeOriginListeners.add(listener)
  return () => runtimeOriginListeners.delete(listener)
}

export const setUnauthorizedHandler = (handler: UnauthorizedHandler | null): void => {
  unauthorizedHandler = handler
}

export const notifyUnauthorized = (): void => {
  void runUnauthorizedHandler()
}

// 认证启用时遇到 401 统一触发未授权回调
const handle401 = async (error: unknown) => {
  if (isAuthEnabled && error && typeof error === 'object' && 'response' in error) {
    const axiosError = error as { response?: { status: number } }
    if (axiosError.response?.status === 401) {
      await runUnauthorizedHandler()
    }
  }
  return Promise.reject(error)
}

chatApiClient.interceptors.response.use((response) => response, handle401)
