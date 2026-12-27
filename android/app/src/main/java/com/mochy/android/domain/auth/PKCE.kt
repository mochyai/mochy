package com.mochy.android.domain.auth

import java.net.URI
import java.net.URISyntaxException
import java.net.URLDecoder
import java.net.URLEncoder
import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64
import kotlinx.serialization.Serializable

/**
 * Generated OAuth2 Authorization Code + PKCE (`S256`) parameters for a single interactive login attempt.
 */
@Serializable
data class PKCEChallengePair(
    val codeVerifier: String,
    val codeChallenge: String,
    val state: String,
    val codeChallengeMethod: String = PKCE.CHALLENGE_METHOD_S256,
)

/**
 * Parsed result of a `mochy://auth/callback` redirect URI returned by Custom Tabs or Auth Tab.
 */
sealed interface AuthCallbackOutcome {
    data class Authorized(
        val code: String,
        val state: String,
    ) : AuthCallbackOutcome

    data class ProviderError(
        val error: String,
        val errorDescription: String? = null,
        val state: String? = null,
    ) : AuthCallbackOutcome

    data class InvalidCallback(
        val reason: String,
    ) : AuthCallbackOutcome
}

/**
 * Pure Kotlin RFC 7636 OAuth2 PKCE (`S256`) generator, authorize URL builder, and callback parser.
 * Aligns with `internal/identity/pkce.go` (`43..128` verifier/challenge bounds and `mochy://auth/callback`).
 */
object PKCE {
    const val CLIENT_ID: String = "mochy-android"
    const val REDIRECT_URI: String = "mochy://auth/callback"
    const val REDIRECT_SCHEME: String = "mochy"
    const val REDIRECT_HOST: String = "auth"
    const val REDIRECT_PATH: String = "/callback"
    const val CHALLENGE_METHOD_S256: String = "S256"
    const val MIN_VERIFIER_LENGTH: Int = 43
    const val MAX_VERIFIER_LENGTH: Int = 128
    const val DEFAULT_VERIFIER_LENGTH: Int = 64

    private val secureRandom = SecureRandom()
    private val urlBase64Encoder = Base64.getUrlEncoder().withoutPadding()
    private val urlBase64Decoder = Base64.getUrlDecoder()

    /**
     * Generates a cryptographically random URL-safe Base64 `code_verifier` without padding.
     * Defaults to 64 characters (384 bits of entropy from 48 random bytes).
     */
    fun generateVerifier(length: Int = DEFAULT_VERIFIER_LENGTH): String {
        require(length in MIN_VERIFIER_LENGTH..MAX_VERIFIER_LENGTH) {
            "PKCE verifier length must be in $MIN_VERIFIER_LENGTH..$MAX_VERIFIER_LENGTH, got $length"
        }
        val byteCount = ((length * 3) + 3) / 4
        val entropy = ByteArray(byteCount)
        secureRandom.nextBytes(entropy)
        return urlBase64Encoder.encodeToString(entropy).take(length)
    }

    /**
     * Computes `BASE64URL-ENCODE(SHA256(ASCII(verifier)))` without `=` padding per RFC 7636 Section 4.2.
     */
    fun computeS256Challenge(verifier: String): String {
        require(isValidVerifier(verifier)) {
            "Invalid RFC 7636 PKCE code_verifier"
        }
        val digest = MessageDigest.getInstance("SHA-256")
            .digest(verifier.toByteArray(StandardCharsets.US_ASCII))
        return urlBase64Encoder.encodeToString(digest)
    }

    /**
     * Constant-time verification that [verifier] hashes to [expectedChallenge] under `S256`.
     */
    fun verifyS256Challenge(verifier: String, expectedChallenge: String): Boolean {
        if (!isValidVerifier(verifier) || !isValidChallenge(expectedChallenge)) {
            return false
        }
        val computed = computeS256Challenge(verifier)
        return constantTimeEquals(computed, expectedChallenge)
    }

    /**
     * Generates a 32-byte (43-character unpadded base64url) anti-CSRF OAuth2 `state` token.
     */
    fun generateState(byteCount: Int = 32): String {
        require(byteCount in 16..96) { "state byteCount must be in 16..96, got $byteCount" }
        val entropy = ByteArray(byteCount)
        secureRandom.nextBytes(entropy)
        return urlBase64Encoder.encodeToString(entropy)
    }

    /**
     * Generates a complete `(codeVerifier, codeChallenge, state)` tuple for an interactive login handshake.
     */
    fun generateChallengePair(verifierLength: Int = DEFAULT_VERIFIER_LENGTH): PKCEChallengePair {
        val verifier = generateVerifier(verifierLength)
        val challenge = computeS256Challenge(verifier)
        val state = generateState()
        return PKCEChallengePair(
            codeVerifier = verifier,
            codeChallenge = challenge,
            state = state,
        )
    }

    /**
     * Validates RFC 7636 Section 4.1 unreserved character set `[A-Za-z0-9\-._~]` and `43..128` length.
     */
    fun isValidVerifier(verifier: String): Boolean {
        if (verifier.length !in MIN_VERIFIER_LENGTH..MAX_VERIFIER_LENGTH) return false
        return verifier.all { ch ->
            ch in 'A'..'Z' || ch in 'a'..'z' || ch in '0'..'9' ||
                ch == '-' || ch == '.' || ch == '_' || ch == '~'
        }
    }

    /**
     * Validates unpadded base64url S256 challenge (`43..128` characters in `[A-Za-z0-9\-_]`).
     */
    fun isValidChallenge(challenge: String): Boolean {
        if (challenge.length !in MIN_VERIFIER_LENGTH..MAX_VERIFIER_LENGTH) return false
        if (!challenge.all { ch -> ch in 'A'..'Z' || ch in 'a'..'z' || ch in '0'..'9' || ch == '-' || ch == '_' }) {
            return false
        }
        return try {
            urlBase64Decoder.decode(challenge).isNotEmpty()
        } catch (e: IllegalArgumentException) {
            false
        }
    }

    /**
     * Constant-time UTF-8 string comparison backed by [MessageDigest.isEqual].
     */
    fun constantTimeEquals(left: String, right: String): Boolean =
        MessageDigest.isEqual(
            left.toByteArray(StandardCharsets.UTF_8),
            right.toByteArray(StandardCharsets.UTF_8),
        )

    /**
     * Builds `{normalizedBaseUrl}/api/auth/authorize?...` for Custom Tabs / Auth Tab launch.
     */
    fun buildAuthorizeUrl(
        baseUrl: String,
        codeChallenge: String,
        state: String,
        clientId: String = CLIENT_ID,
        redirectUri: String = REDIRECT_URI,
    ): String {
        val normalizedBase = ServerUrlNormalizer.normalize(baseUrl)
            ?: throw IllegalArgumentException("Invalid server baseUrl: $baseUrl")
        require(isValidChallenge(codeChallenge)) { "Invalid S256 codeChallenge" }
        require(isValidPrintableAscii(state, maxLength = 512, allowSpace = true)) { "Invalid OAuth2 state" }
        require(isValidPrintableAscii(clientId, maxLength = 128, allowSpace = false)) { "Invalid OAuth2 client_id" }
        require(redirectUri == REDIRECT_URI) { "redirect_uri must be $REDIRECT_URI" }

        val query = listOf(
            "response_type" to "code",
            "client_id" to clientId,
            "redirect_uri" to redirectUri,
            "code_challenge" to codeChallenge,
            "code_challenge_method" to CHALLENGE_METHOD_S256,
            "state" to state,
        ).joinToString("&") { (k, v) -> "${percentEncode(k)}=${percentEncode(v)}" }

        return "$normalizedBase/api/auth/authorize?$query"
    }

    /**
     * Parses and validates a `mochy://auth/callback?...` URI, checking scheme, host, path, error, code, and state.
     */
    fun parseAuthCallback(
        uriString: String,
        expectedState: String? = null,
    ): AuthCallbackOutcome {
        val trimmed = uriString.trim()
        if (trimmed.isEmpty()) {
            return AuthCallbackOutcome.InvalidCallback("empty callback URI")
        }
        val uri = try {
            URI(trimmed)
        } catch (e: URISyntaxException) {
            return AuthCallbackOutcome.InvalidCallback("malformed callback URI: ${e.reason}")
        }

        if (!REDIRECT_SCHEME.equals(uri.scheme, ignoreCase = true)) {
            return AuthCallbackOutcome.InvalidCallback("unexpected callback scheme: ${uri.scheme}")
        }
        if (!REDIRECT_HOST.equals(uri.host, ignoreCase = true)) {
            return AuthCallbackOutcome.InvalidCallback("unexpected callback host: ${uri.host}")
        }
        val normalizedPath = uri.path?.trimEnd('/')?.ifEmpty { "/" } ?: ""
        if (normalizedPath != REDIRECT_PATH) {
            return AuthCallbackOutcome.InvalidCallback("unexpected callback path: ${uri.path}")
        }

        val params = parseQueryParams(uri.rawQuery)
        if ((params["state"]?.size ?: 0) > 1) {
            return AuthCallbackOutcome.InvalidCallback("duplicate state parameter")
        }
        if ((params["code"]?.size ?: 0) > 1) {
            return AuthCallbackOutcome.InvalidCallback("duplicate authorization code parameter")
        }
        val callbackState = params["state"]?.singleOrNull()
        if (expectedState != null) {
            if (callbackState.isNullOrBlank() || !constantTimeEquals(callbackState, expectedState)) {
                return AuthCallbackOutcome.InvalidCallback("OAuth2 state mismatch")
            }
        }

        val errorCode = params["error"]?.firstOrNull()?.trim()
        if (!errorCode.isNullOrEmpty()) {
            return AuthCallbackOutcome.ProviderError(
                error = errorCode,
                errorDescription = params["error_description"]?.firstOrNull()?.trim()?.ifEmpty { null },
                state = callbackState,
            )
        }

        val code = params["code"]?.singleOrNull()?.trim().orEmpty()
        val state = callbackState?.trim().orEmpty()
        if (code.isEmpty()) {
            return AuthCallbackOutcome.InvalidCallback("missing authorization code")
        }
        if (state.isEmpty()) {
            return AuthCallbackOutcome.InvalidCallback("missing state parameter")
        }
        return AuthCallbackOutcome.Authorized(code = code, state = state)
    }

    private fun parseQueryParams(rawQuery: String?): Map<String, List<String>> {
        if (rawQuery.isNullOrEmpty()) return emptyMap()
        val map = LinkedHashMap<String, MutableList<String>>()
        for (pair in rawQuery.split('&')) {
            if (pair.isEmpty()) continue
            val eqIdx = pair.indexOf('=')
            val rawKey = if (eqIdx >= 0) pair.substring(0, eqIdx) else pair
            val rawVal = if (eqIdx >= 0) pair.substring(eqIdx + 1) else ""
            val key = decodeComponent(rawKey) ?: continue
            val value = decodeComponent(rawVal) ?: continue
            if (key.isNotEmpty()) {
                map.getOrPut(key) { ArrayList(1) }.add(value)
            }
        }
        return map
    }

    private fun decodeComponent(raw: String): String? =
        try {
            URLDecoder.decode(raw, StandardCharsets.UTF_8)
        } catch (e: IllegalArgumentException) {
            null
        }

    private fun percentEncode(value: String): String =
        URLEncoder.encode(value, StandardCharsets.UTF_8).replace("+", "%20")

    private fun isValidPrintableAscii(value: String, maxLength: Int, allowSpace: Boolean): Boolean {
        if (value.isEmpty() || value.length > maxLength) return false
        val minChar = if (allowSpace) 0x20 else 0x21
        return value.all { ch -> ch.code in minChar..0x7E }
    }
}
