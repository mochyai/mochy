package com.mochy.android.domain.auth

import java.net.URI
import java.net.URISyntaxException
import java.util.Locale
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Deterministic server base URL normalizer for self-hosted, LAN, loopback, and cloud origins.
 * Defaults bare hosts to `http://` for loopback and private LAN ranges and `https://` otherwise,
 * while stripping trailing `/` and `/api` suffixes so `/api/...` routes never double-prefix.
 */
object ServerUrlNormalizer {
    private val schemePrefixRegex = Regex("""^([A-Za-z][A-Za-z0-9+.-]*)://(.*)$""")
    private val ipv4Regex = Regex("""^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$""")

    fun normalize(rawInput: String): String? {
        val trimmed = rawInput.trim()
        if (trimmed.isEmpty() || trimmed.any { it.isWhitespace() || it.code < 0x21 }) {
            return null
        }

        val withScheme = applyDefaultSchemeIfMissing(trimmed) ?: return null
        val uri = try {
            URI(withScheme)
        } catch (e: URISyntaxException) {
            return null
        }

        val scheme = uri.scheme?.lowercase(Locale.ROOT) ?: return null
        if (scheme != "http" && scheme != "https") return null
        if (uri.userInfo != null) return null

        val rawHost = uri.host?.lowercase(Locale.ROOT) ?: return null
        if (rawHost.isBlank()) return null

        val port = uri.port
        if (port < -1 || port == 0 || port > 65535) return null
        val effectivePort = when {
            port == -1 -> null
            scheme == "http" && port == 80 -> null
            scheme == "https" && port == 443 -> null
            else -> port
        }

        val normalizedPath = normalizeBasePath(uri.rawPath) ?: return null
        val portSuffix = effectivePort?.let { ":$it" }.orEmpty()
        return "$scheme://$rawHost$portSuffix$normalizedPath"
    }

    /**
     * Returns true when [rawHost] points to loopback, Android emulator host alias, mDNS `.local`,
     * RFC 1918 private IPv4, RFC 6598 Tailscale/CGNAT (`100.64.0.0/10`), link-local, or IPv6 ULA.
     */
    fun isLoopbackOrLanHost(rawHost: String): Boolean {
        val host = rawHost.trim().removeSurrounding("[", "]").lowercase(Locale.ROOT)
        if (host.isEmpty()) return false
        if (host == "localhost" || host.endsWith(".localhost") ||
            host.endsWith(".local") || host.endsWith(".lan") || host.endsWith(".home.arpa")
        ) {
            return true
        }
        if (host == "::1" || host == "0:0:0:0:0:0:0:1") return true
        if (host.contains(':')) {
            return host.startsWith("fc") || host.startsWith("fd") ||
                host.startsWith("fe8") || host.startsWith("fe9") ||
                host.startsWith("fea") || host.startsWith("feb")
        }

        val match = ipv4Regex.matchEntire(host) ?: return false
        val octets = match.groupValues.drop(1).map { it.toIntOrNull() ?: return false }
        if (octets.any { it !in 0..255 }) return false
        val a = octets[0]
        val b = octets[1]
        return when {
            a == 127 -> true
            a == 10 -> true
            a == 192 && b == 168 -> true
            a == 172 && b in 16..31 -> true
            a == 100 && b in 64..127 -> true
            a == 169 && b == 254 -> true
            else -> false
        }
    }

    fun displayHost(baseUrl: String): String {
        val normalized = normalize(baseUrl) ?: return baseUrl.trim()
        return normalized.removePrefix("https://").removePrefix("http://")
    }

    private fun applyDefaultSchemeIfMissing(trimmed: String): String? {
        val match = schemePrefixRegex.matchEntire(trimmed)
        if (match != null) {
            val scheme = match.groupValues[1].lowercase(Locale.ROOT)
            return if (scheme == "http" || scheme == "https") trimmed else null
        }
        if (trimmed.startsWith("/") || trimmed.startsWith(":")) return null

        val authorityPart = trimmed.substringBefore('/').substringBefore('?').substringBefore('#')
        if (authorityPart.isEmpty() || authorityPart.contains('@')) return null

        val hostCandidate = if (authorityPart.startsWith("[")) {
            val closeIdx = authorityPart.indexOf(']')
            if (closeIdx <= 1) return null
            authorityPart.substring(0, closeIdx + 1)
        } else {
            authorityPart.substringBefore(':')
        }
        if (hostCandidate.isEmpty()) return null
        val defaultScheme = if (isLoopbackOrLanHost(hostCandidate)) "http" else "https"
        return "$defaultScheme://$trimmed"
    }

    private fun normalizeBasePath(rawPath: String?): String? {
        if (rawPath.isNullOrEmpty() || rawPath == "/") return ""
        val segments = rawPath.split('/').filter { it.isNotEmpty() }
        if (segments.any { it == "." || it == ".." }) return null
        val trimmedSegments = if (segments.lastOrNull()?.equals("api", ignoreCase = true) == true) {
            segments.dropLast(1)
        } else {
            segments
        }
        return if (trimmedSegments.isEmpty()) "" else "/" + trimmedSegments.joinToString("/")
    }
}

/**
 * Saved server connection profile persisted in the local server registry.
 */
@Serializable
data class ServerProfile(
    val id: String,
    @SerialName("display_name")
    val displayName: String,
    @SerialName("base_url")
    val baseUrl: String,
    @SerialName("identity_kind")
    val identityKind: String = "oidc",
    @SerialName("last_connected_at_epoch_ms")
    val lastConnectedAtEpochMs: Long = 0L,
    @SerialName("last_user_sub")
    val lastUserSub: String? = null,
    @SerialName("last_user_label")
    val lastUserLabel: String? = null,
) {
    val effectiveLabel: String
        get() = displayName.ifBlank { ServerUrlNormalizer.displayHost(baseUrl) }
}

/**
 * Public server capability facts returned by `GET /api/capabilities` (`internal/host/httpapi`).
 */
@Serializable
data class DeploymentCapabilities(
    val form: String = "single",
    val identity: String = "builtin",
    val sandboxes: List<String> = emptyList(),
    @SerialName("sandbox_tiers")
    val sandboxTiers: List<String> = emptyList(),
    @SerialName("sandbox_profiles")
    val sandboxProfiles: List<String> = emptyList(),
    @SerialName("preview_mode")
    val previewMode: String = "disabled",
    @SerialName("isolation_available")
    val isolationAvailable: Boolean = false,
    @SerialName("strong_isolation")
    val strongIsolation: Boolean = false,
    @SerialName("web_search")
    val webSearch: Boolean = false,
    @SerialName("blob_public_url")
    val blobPublicUrl: Boolean = false,
    @SerialName("cloud_space")
    val cloudSpace: Boolean = false,
    val memory: Boolean = false,
    @SerialName("machines_enabled")
    val machinesEnabled: Boolean = false,
    val push: Boolean = false,
    val extensions: List<String> = emptyList(),
) {
    val isLocalDesktopOnly: Boolean
        get() = identity == "local"

    val showCloudSpaceTab: Boolean
        get() = cloudSpace

    val showEnvironmentsTab: Boolean
        get() = sandboxes.isNotEmpty() || machinesEnabled

    val formDisplayLabel: String
        get() = when (form) {
            "single" -> "单机服务"
            "cloud" -> "云端多实例"
            "desktop" -> "桌面端"
            else -> form
        }

    val identityDisplayLabel: String
        get() = when (identity) {
            "builtin" -> "单密码"
            "oidc" -> "OIDC"
            "local" -> "本地"
            "none" -> "免登录"
            else -> identity
        }
}

/**
 * Authenticated user profile returned by `GET /api/auth/userinfo`.
 */
@Serializable
data class UserInfo(
    val sub: String,
    val name: String = "",
    val email: String = "",
    @SerialName("email_verified")
    val emailVerified: Boolean = false,
    @SerialName("avatar_url")
    val avatarUrl: String? = null,
    @SerialName("is_admin")
    val isAdmin: Boolean = false,
    @SerialName("time_zone")
    val timeZone: String = "",
)

/**
 * Request payload for `POST /api/auth/token`.
 */
@Serializable
data class TokenExchangeRequest(
    @SerialName("grant_type")
    val grantType: String = "authorization_code",
    val code: String,
    @SerialName("code_verifier")
    val codeVerifier: String,
    @SerialName("redirect_uri")
    val redirectUri: String = PKCE.REDIRECT_URI,
    @SerialName("client_id")
    val clientId: String = PKCE.CLIENT_ID,
)

/**
 * Session Bearer token response from `POST /api/auth/token`.
 */
@Serializable
data class TokenResponse(
    @SerialName("access_token")
    val accessToken: String,
    @SerialName("token_type")
    val tokenType: String = "Bearer",
    @SerialName("expires_in")
    val expiresIn: Long = 0L,
)
