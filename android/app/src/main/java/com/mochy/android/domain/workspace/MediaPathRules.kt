package com.mochy.android.domain.workspace

import java.net.URI
import java.net.URISyntaxException
import java.util.Locale

/**
 * Classification of media/file source strings for transport routing and URL resolution.
 */
enum class PreviewSourceKind {
    DIRECT_URL,
    API_PATH,
    RELATIVE_PATH,
    STORAGE_KEY,
    UNKNOWN,
}

/**
 * Pure URI, storage-key, direct-URL, and file-preview classification rules shared across
 * stores and app routing without duplicating prefix checks.
 */
object MediaPathRules {
    /**
     * Maximum UTF-8 byte count decoded for inline text/code/markdown/JSON/CSV previews.
     */
    const val MAX_TEXT_PREVIEW_BYTES: Int = 512 * 1024

    private const val MOCHY_SCHEME = "mochy"
    private const val AUTH_HOST = "auth"
    private const val AUTH_CALLBACK_PATH = "/callback"
    private const val API_PREFIX = "/api"

    /**
     * Returns true for absolute `http://` or `https://` URLs.
     */
    fun isDirectHttpUrl(raw: String): Boolean {
        val trimmed = raw.trim()
        return trimmed.startsWith("http://", ignoreCase = true) ||
            trimmed.startsWith("https://", ignoreCase = true)
    }

    /**
     * Returns true for root-relative backend API paths (`/api` or `/api/...`).
     */
    fun isApiPath(raw: String): Boolean {
        val trimmed = raw.trim()
        return trimmed.equals(API_PREFIX, ignoreCase = true) ||
            trimmed.startsWith("$API_PREFIX/", ignoreCase = true)
    }

    /**
     * Returns true when [raw] looks like an opaque object-storage key rather than a URL,
     * root-relative path, or scheme-qualified URI (`content://`, `file://`, `mochy://`, etc.).
     */
    fun isStorageKey(raw: String): Boolean =
        classifyPreviewSourceKind(raw) == PreviewSourceKind.STORAGE_KEY

    /**
     * Returns true for `mochy://auth/callback` (with or without trailing subpaths/query/fragment).
     */
    fun isAuthCallbackUri(raw: String): Boolean {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return false
        val uri = try {
            URI(trimmed)
        } catch (e: URISyntaxException) {
            return false
        }
        if (!MOCHY_SCHEME.equals(uri.scheme, ignoreCase = true)) return false
        if (!AUTH_HOST.equals(uri.host, ignoreCase = true)) return false
        val path = uri.rawPath.orEmpty()
        return path == AUTH_CALLBACK_PATH || path.startsWith("$AUTH_CALLBACK_PATH/")
    }

    /**
     * Pure URI allowlist enforcing `content://` only, rejecting `file://`, empty authorities,
     * own-package authorities (`${ownPackageName}` / `${ownPackageName}.*`), and private app
     * filesystem paths.
     */
    fun isAllowedExternalContentUri(
        scheme: String?,
        authority: String?,
        path: String?,
        ownPackageName: String,
    ): Boolean {
        if (!"content".equals(scheme, ignoreCase = true)) return false
        val normalizedAuthority = authority?.trim()?.lowercase(Locale.ROOT).orEmpty()
        if (normalizedAuthority.isEmpty()) return false
        val pkg = ownPackageName.trim().lowercase(Locale.ROOT)
        if (pkg.isNotEmpty() && (normalizedAuthority == pkg || normalizedAuthority.startsWith("$pkg."))) {
            return false
        }
        val normalizedPath = path?.trim()?.lowercase(Locale.ROOT).orEmpty()
        return !(normalizedPath.contains("/data/data/") ||
            normalizedPath.contains("/data/user/") ||
            normalizedPath.contains("/android/data/"))
    }

    /**
     * Classifies a media or preview target string into direct URL, API path, relative path,
     * storage key, or unknown/invalid.
     */
    fun classifyPreviewSourceKind(raw: String): PreviewSourceKind {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return PreviewSourceKind.UNKNOWN
        return when {
            isDirectHttpUrl(trimmed) -> PreviewSourceKind.DIRECT_URL
            isApiPath(trimmed) -> PreviewSourceKind.API_PATH
            trimmed.startsWith("/") -> PreviewSourceKind.RELATIVE_PATH
            trimmed.contains("://") -> PreviewSourceKind.UNKNOWN
            else -> PreviewSourceKind.STORAGE_KEY
        }
    }

    /**
     * Returns true when [raw] must be exchanged for a signed download URL before HTTP GET.
     */
    fun requiresUrlResolution(raw: String): Boolean =
        classifyPreviewSourceKind(raw) == PreviewSourceKind.STORAGE_KEY

    /**
     * Delegates file preview categorization to [CloudSpacePathRules] so extension rules have
     * a single source of truth.
     */
    fun classifyPreviewKind(fileName: String, mimeType: String = ""): FilePreviewKind =
        CloudSpacePathRules.classifyPreviewKind(fileName, mimeType)

    /**
     * Returns true for preview categories rendered directly from raw bytes or metadata.
     */
    fun isBinaryPreviewKind(kind: FilePreviewKind): Boolean =
        kind == FilePreviewKind.IMAGE ||
            kind == FilePreviewKind.PDF ||
            kind == FilePreviewKind.BINARY

    /**
     * Returns true for preview categories decoded as bounded UTF-8 text.
     */
    fun isTextPreviewKind(kind: FilePreviewKind): Boolean = !isBinaryPreviewKind(kind)
}
