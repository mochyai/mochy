import axios, { type AxiosInstance } from 'axios'
import type { UserInfo } from '@/shared/types'
import { getRuntimeApiOrigin, getRuntimeApiUrl } from '@/shared/api/base'
import { UPLOAD_IDLE_MS } from '@/shared/api/fileUploadApi'
import { requestWithPolicy, touchRequestProgress } from '@/shared/api/request'
import { getNavigation } from '@/shared/composables/useNavigation'
import { getActiveLocale } from '@/shared/i18n'

const authClient: AxiosInstance = axios.create({
  withCredentials: true, // 关键：发送 httpOnly cookies
  headers: {
    'Content-Type': 'application/json',
  },
})

authClient.interceptors.request.use((config) => {
  if (!config.headers.has('Accept-Language')) {
    config.headers.set('Accept-Language', getActiveLocale())
  }
  return config
})

/**
 * 检查认证状态并获取用户信息
 * 如果已认证返回用户信息，否则抛出错误
 */
export const getUserInfo = async (): Promise<UserInfo> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await authClient.get<UserInfo>(getRuntimeApiUrl('/api/auth/userinfo'), {
        signal,
      })
      return response.data
    },
    {
      // Retry network/timeout failures (NOT 401 — `unauthorized` is non-retryable in
      // errors.ts, so a confirmed logged-out state still fails fast). This covers the
      // mobile PWA cold-start window where the SW serves the cached shell instantly but
      // the radio isn't ready yet, so the first XHR rejects at the network layer.
      retryCount: 2,
      retryDelayMs: 400,
      timeoutMs: 10000,
    }
  )
}

/**
 * 发起 OIDC 登录流程
 * 重定向到 ZITADEL 登录页面
 */
export const login = (): void => {
  const navigation = getNavigation()
  navigation.assign(getRuntimeApiUrl('/api/auth/login'))
}

/**
 * 提交极简内建登录密码，由服务端校验并写入 httpOnly 会话 Cookie
 */
export const loginWithPassword = async (password: string): Promise<void> => {
  await requestWithPolicy(
    async (signal) => {
      await authClient.post(getRuntimeApiUrl('/api/auth/login'), { password }, { signal })
    },
    {
      retryCount: 0,
      timeoutMs: 10000,
    }
  )
}

export const getUserAvatarUrl = (sub: string): string =>
  `${getRuntimeApiOrigin()}/api/user/${encodeURIComponent(sub)}/avatar`

// authClient is not on the transport seam, so its upload progress restarts the
// idle limit here rather than in the seam's adapter. Under authClient's JSON
// content type axios would send the form as JSON; multipart keeps the file.
export const uploadAvatar = async (file: File): Promise<void> => {
  const form = new FormData()
  form.append('file', file)
  await requestWithPolicy(
    async (signal) => {
      await authClient.post(getRuntimeApiUrl('/api/user/avatar'), form, {
        signal,
        headers: { 'Content-Type': 'multipart/form-data' },
        onUploadProgress: () => touchRequestProgress(signal),
      })
    },
    { retryCount: 0, timeoutMs: UPLOAD_IDLE_MS }
  )
}

/**
 * 登出当前用户
 * 清除服务端 cookie 并重定向到首页
 */
export const logout = async (): Promise<void> => {
  await requestWithPolicy(
    async (signal) => {
      await authClient.post(getRuntimeApiUrl('/api/auth/logout'), undefined, { signal })
    },
    {
      retryCount: 0,
      timeoutMs: 10000,
    }
  )
  // 登出后重定向到首页（路由守卫会处理重定向到登录）
  const navigation = getNavigation()
  navigation.assign('/')
}
