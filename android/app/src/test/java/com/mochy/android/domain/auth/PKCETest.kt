package com.mochy.android.domain.auth

import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class PKCETest {
    private val json = Json { ignoreUnknownKeys = true }

    @Test
    fun rfc7636AppendixBKnownVectorProducesExactS256Challenge() {
        val rfcVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
        val expectedChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"

        assertTrue(PKCE.isValidVerifier(rfcVerifier))
        assertEquals(expectedChallenge, PKCE.computeS256Challenge(rfcVerifier))
        assertTrue(PKCE.verifyS256Challenge(rfcVerifier, expectedChallenge))
        assertFalse(PKCE.verifyS256Challenge(rfcVerifier, "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cX"))
    }

    @Test
    fun generatedVerifierAndChallengePairSatisfyBackendBoundsAndNoPadding() {
        val pair = PKCE.generateChallengePair()
        assertEquals(64, pair.codeVerifier.length)
        assertEquals(43, pair.codeChallenge.length)
        assertEquals(43, pair.state.length)
        assertEquals("S256", pair.codeChallengeMethod)
        assertFalse(pair.codeVerifier.contains("="))
        assertFalse(pair.codeChallenge.contains("="))
        assertTrue(PKCE.isValidVerifier(pair.codeVerifier))
        assertTrue(PKCE.isValidChallenge(pair.codeChallenge))
        assertTrue(PKCE.verifyS256Challenge(pair.codeVerifier, pair.codeChallenge))

        assertFalse(PKCE.isValidVerifier("too-short-verifier"))
        assertFalse(PKCE.isValidVerifier("a".repeat(129)))
        assertFalse(PKCE.isValidVerifier("a".repeat(42) + "+"))
    }

    @Test
    fun buildAuthorizeUrlIncludesAllRequiredNativePkceParameters() {
        val pair = PKCE.generateChallengePair()
        val url = PKCE.buildAuthorizeUrl(
            baseUrl = "https://mochy.example.com/api/",
            codeChallenge = pair.codeChallenge,
            state = pair.state,
        )
        assertTrue(url.startsWith("https://mochy.example.com/api/auth/authorize?"))
        assertTrue(url.contains("response_type=code"))
        assertTrue(url.contains("client_id=mochy-android"))
        assertTrue(url.contains("redirect_uri=mochy%3A%2F%2Fauth%2Fcallback"))
        assertTrue(url.contains("code_challenge=${pair.codeChallenge}"))
        assertTrue(url.contains("code_challenge_method=S256"))
        assertTrue(url.contains("state=${pair.state}"))
    }

    @Test
    fun parseAuthCallbackValidatesSchemeHostPathStateCodeAndProviderErrors() {
        val ok = PKCE.parseAuthCallback(
            uriString = "mochy://auth/callback?code=one_time_code_123&state=state_abc",
            expectedState = "state_abc",
        )
        assertEquals(AuthCallbackOutcome.Authorized(code = "one_time_code_123", state = "state_abc"), ok)

        val mismatch = PKCE.parseAuthCallback(
            uriString = "mochy://auth/callback?code=one_time_code_123&state=wrong_state",
            expectedState = "state_abc",
        )
        assertTrue(mismatch is AuthCallbackOutcome.InvalidCallback)

        val providerErr = PKCE.parseAuthCallback(
            uriString = "mochy://auth/callback?error=access_denied&error_description=User%20cancelled&state=state_abc",
            expectedState = "state_abc",
        )
        assertEquals(
            AuthCallbackOutcome.ProviderError(
                error = "access_denied",
                errorDescription = "User cancelled",
                state = "state_abc",
            ),
            providerErr,
        )

        assertTrue(PKCE.parseAuthCallback("https://auth/callback?code=1&state=2") is AuthCallbackOutcome.InvalidCallback)
        assertTrue(PKCE.parseAuthCallback("mochy://other/callback?code=1&state=2") is AuthCallbackOutcome.InvalidCallback)
        assertTrue(PKCE.parseAuthCallback("mochy://auth/wrong?code=1&state=2") is AuthCallbackOutcome.InvalidCallback)
        assertTrue(PKCE.parseAuthCallback("mochy://auth/callback?state=only_state") is AuthCallbackOutcome.InvalidCallback)
        assertTrue(PKCE.parseAuthCallback("mochy://auth/callback?code=only_code") is AuthCallbackOutcome.InvalidCallback)
    }

    @Test
    fun parseAuthCallbackRejectsDuplicateParamsEmptyWhitespaceStateAndIgnoresFragment() {
        val dupState = PKCE.parseAuthCallback(
            uriString = "mochy://auth/callback?code=ok&state=expected&state=forged",
            expectedState = "expected",
        )
        assertTrue(dupState is AuthCallbackOutcome.InvalidCallback)
        assertTrue((dupState as AuthCallbackOutcome.InvalidCallback).reason.contains("duplicate state"))

        val dupCode = PKCE.parseAuthCallback(
            uriString = "mochy://auth/callback?code=first&code=second&state=expected",
            expectedState = "expected",
        )
        assertTrue(dupCode is AuthCallbackOutcome.InvalidCallback)
        assertTrue((dupCode as AuthCallbackOutcome.InvalidCallback).reason.contains("duplicate authorization code"))

        val emptyState = PKCE.parseAuthCallback(
            uriString = "mochy://auth/callback?code=ok&state=",
            expectedState = null,
        )
        assertTrue(emptyState is AuthCallbackOutcome.InvalidCallback)

        val whitespaceState = PKCE.parseAuthCallback(
            uriString = "mochy://auth/callback?code=ok&state=%20%20",
            expectedState = "  ",
        )
        assertTrue(whitespaceState is AuthCallbackOutcome.InvalidCallback)

        val withFragment = PKCE.parseAuthCallback(
            uriString = "mochy://auth/callback?code=one_time&state=state_ok#section",
            expectedState = "state_ok",
        )
        assertEquals(AuthCallbackOutcome.Authorized(code = "one_time", state = "state_ok"), withFragment)
    }

    @Test
    fun serverUrlNormalizerHandlesHttpsDefaultLanHttpAndTrailingApiRemoval() {
        assertEquals("https://mochy.example.com", ServerUrlNormalizer.normalize("  mochy.example.com/  "))
        assertEquals("https://mochy.example.com", ServerUrlNormalizer.normalize("https://MOCHY.example.com:443/api/"))
        assertEquals("https://mochy.example.com/sub", ServerUrlNormalizer.normalize("https://mochy.example.com/sub/api"))
        assertEquals("http://localhost:8080", ServerUrlNormalizer.normalize("localhost:8080/api/"))
        assertEquals("http://127.0.0.1:9000", ServerUrlNormalizer.normalize("127.0.0.1:9000/"))
        assertEquals("http://192.168.1.42:3000", ServerUrlNormalizer.normalize("192.168.1.42:3000/api"))
        assertEquals("http://10.0.2.2:8080", ServerUrlNormalizer.normalize("10.0.2.2:8080"))
        assertEquals("http://100.90.12.4:8080", ServerUrlNormalizer.normalize("100.90.12.4:8080"))
        assertEquals("http://[::1]:8080", ServerUrlNormalizer.normalize("[::1]:8080/api"))
        assertEquals("http://homelab.local:8080", ServerUrlNormalizer.normalize("homelab.local:8080"))

        assertNull(ServerUrlNormalizer.normalize("   "))
        assertNull(ServerUrlNormalizer.normalize("ftp://mochy.example.com"))
        assertNull(ServerUrlNormalizer.normalize("https://user:secret@mochy.example.com"))
        assertNull(ServerUrlNormalizer.normalize("https://mochy.example.com/../etc"))
    }

    @Test
    fun deploymentCapabilitiesDetectLocalDesktopModeAndFeatureTabs() {
        val localCaps = json.decodeFromString<DeploymentCapabilities>(
            """
            {
              "form": "desktop",
              "identity": "local",
              "sandboxes": [],
              "cloud_space": false,
              "machines_enabled": true,
              "push": false
            }
            """.trimIndent(),
        )
        assertTrue(localCaps.isLocalDesktopOnly)
        assertFalse(localCaps.showCloudSpaceTab)
        assertTrue(localCaps.showEnvironmentsTab)
        assertEquals("桌面端", localCaps.formDisplayLabel)
        assertEquals("本地", localCaps.identityDisplayLabel)

        val cloudCaps = json.decodeFromString<DeploymentCapabilities>(
            """
            {
              "form": "cloud",
              "identity": "oidc",
              "sandboxes": ["e2b"],
              "sandbox_tiers": ["standard", "heavy"],
              "sandbox_profiles": ["default"],
              "preview_mode": "isolated_proxy",
              "isolation_available": true,
              "strong_isolation": true,
              "web_search": true,
              "blob_public_url": true,
              "cloud_space": true,
              "memory": true,
              "machines_enabled": true,
              "push": true
            }
            """.trimIndent(),
        )
        assertFalse(cloudCaps.isLocalDesktopOnly)
        assertTrue(cloudCaps.showCloudSpaceTab)
        assertTrue(cloudCaps.showEnvironmentsTab)
        assertTrue(cloudCaps.push)
        assertNotNull(cloudCaps.sandboxes.singleOrNull())
    }
}
