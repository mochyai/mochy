import { chatApiClient, getRuntimeApiUrl, hasCustomAuthHeader } from '@/shared/api/base'
import { normalizeApiError } from '@/shared/api/errors'
import { openOnHost, saveOnHost } from '@/shared/api/hostUiApi'
import { hostUi } from '@/shared/services/hostUi'
import { triggerBlobDownload } from './saveImage'
import { isDirectSignedTarget, parseSafeHttpUrl, type SignedTransferTarget } from './signedUrl'

const triggerAnchorDownload = (href: string, name: string) => {
  const anchor = document.createElement('a')
  anchor.href = href
  anchor.download = name
  anchor.rel = 'noopener noreferrer'
  document.body.append(anchor)
  try {
    anchor.click()
  } finally {
    anchor.remove()
  }
}

export async function downloadCloudContent(
  id: string,
  name: string,
  sign: () => Promise<SignedTransferTarget | undefined>
): Promise<void> {
  const host = hostUi.available
  const requiresHeader = hasCustomAuthHeader()

  // Standard browser session-cookie auth: click synchronously before any await
  // so the server's 302 redirect (or streamed attachment) starts in 1 gesture.
  if (!host && !requiresHeader) {
    triggerAnchorDownload(
      getRuntimeApiUrl(`/api/cloud-space/files/${encodeURIComponent(id)}/download`),
      name
    )
    return
  }

  const contentPath = `/api/cloud-space/files/${encodeURIComponent(id)}/content?download=1`

  try {
    const target = await sign()
    if (target?.url && (target.expiresIn === undefined || target.expiresIn > 0)) {
      const parsed = parseSafeHttpUrl(target.url)
      if (parsed) {
        if (host) {
          await openOnHost(parsed.href)
          return
        }
        if (isDirectSignedTarget(target, parsed)) {
          triggerAnchorDownload(parsed.href, name)
          return
        }
      }
    }
  } catch (error) {
    const { kind, status } = normalizeApiError(error)
    if (kind === 'abort') return
    if (kind === 'unauthorized' || kind === 'forbidden' || status === 404 || status === 410) {
      throw error
    }
  }

  const { data } = await chatApiClient.get<Blob>(contentPath, { responseType: 'blob' })
  if (host) {
    await saveOnHost(name, data)
    return
  }
  triggerBlobDownload(data, name)
}
