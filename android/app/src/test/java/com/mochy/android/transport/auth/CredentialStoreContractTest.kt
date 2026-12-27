package com.mochy.android.transport.auth

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.transport.local.FakeSharedPreferences
import java.security.GeneralSecurityException
import java.util.Base64
import java.util.concurrent.atomic.AtomicInteger
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Shared contract test suite verified identically against both [InMemoryCredentialStore]
 * and [KeystoreCredentialStore].
 */
abstract class CredentialStoreContractTest {

    protected abstract fun createStore(): CredentialStore

    @Test
    fun readMissingReturnsNullAndWriteReadRoundTripsTokens() {
        val store = createStore()
        val scope = ServerIdentityScope(serverId = "srv-1", userSub = "user-alice")

        assertNull(store.readAccessToken(scope))
        assertNull(store.readRefreshToken(scope))

        store.writeAccessToken(scope, token = "access-v1", refreshToken = "refresh-v1")
        assertEquals("access-v1", store.readAccessToken(scope))
        assertEquals("refresh-v1", store.readRefreshToken(scope))
    }

    @Test
    fun overwriteUpdatesAccessAndClearsOmittedRefreshToken() {
        val store = createStore()
        val scope = ServerIdentityScope(serverId = "srv-1", userSub = "user-alice")

        store.writeAccessToken(scope, token = "access-v1", refreshToken = "refresh-v1")
        store.writeAccessToken(scope, token = "access-v2", refreshToken = null)

        assertEquals("access-v2", store.readAccessToken(scope))
        assertNull(store.readRefreshToken(scope))
    }

    @Test
    fun blankTokenWriteClearsExistingCredentials() {
        val store = createStore()
        val scope = ServerIdentityScope(serverId = "srv-1", userSub = "user-alice")

        store.writeAccessToken(scope, token = "access-v1", refreshToken = "refresh-v1")
        store.writeAccessToken(scope, token = "   ")

        assertNull(store.readAccessToken(scope))
        assertNull(store.readRefreshToken(scope))
    }

    @Test
    fun isolatesScopesAndClearsOnlyTargetServer() {
        val store = createStore()
        val s1Alice = ServerIdentityScope(serverId = "srv", userSub = "alice")
        val s1Bob = ServerIdentityScope(serverId = "srv", userSub = "bob")
        val s2Alice = ServerIdentityScope(serverId = "srv.prod", userSub = "alice")

        store.writeAccessToken(s1Alice, token = "tok-s1-a", refreshToken = "ref-s1-a")
        store.writeAccessToken(s1Bob, token = "tok-s1-b", refreshToken = "ref-s1-b")
        store.writeAccessToken(s2Alice, token = "tok-s2-a", refreshToken = "ref-s2-a")

        store.deleteCredentials(s1Alice)
        assertNull(store.readAccessToken(s1Alice))
        assertNull(store.readRefreshToken(s1Alice))
        assertEquals("tok-s1-b", store.readAccessToken(s1Bob))
        assertEquals("tok-s2-a", store.readAccessToken(s2Alice))

        store.clearServer("srv")
        assertNull(store.readAccessToken(s1Bob))
        assertNull(store.readRefreshToken(s1Bob))
        assertEquals("tok-s2-a", store.readAccessToken(s2Alice))
        assertEquals("ref-s2-a", store.readRefreshToken(s2Alice))
    }
}

class InMemoryCredentialStoreContractTest : CredentialStoreContractTest() {
    override fun createStore(): CredentialStore = InMemoryCredentialStore()
}

class KeystoreCredentialStoreContractTest : CredentialStoreContractTest() {
    private fun generateTestAes256Key(): SecretKey =
        KeyGenerator.getInstance("AES").apply { init(256) }.generateKey()

    override fun createStore(): CredentialStore {
        val key = generateTestAes256Key()
        return KeystoreCredentialStore(
            prefs = FakeSharedPreferences(),
            secretKeyProvider = { key },
        )
    }

    @Test
    fun neverPersistsPlaintextAndUsesFreshIvPerWrite() {
        val prefs = FakeSharedPreferences()
        val key = generateTestAes256Key()
        val store = KeystoreCredentialStore(prefs = prefs, secretKeyProvider = { key })
        val scope = ServerIdentityScope(serverId = "srv-enc", userSub = "u-1")
        val secretToken = "mochy_session_plaintext_secret_token"

        store.writeAccessToken(scope, token = secretToken, refreshToken = "mochy_refresh_secret")
        val rawFirst = prefs.getString(KeystoreCredentialStore.accessKey(scope), null)
        assertNotNull(rawFirst)
        assertFalse(rawFirst!!.contains(secretToken))
        assertTrue(prefs.all.values.none { it.toString().contains("mochy_refresh_secret") })

        store.writeAccessToken(scope, token = secretToken)
        val rawSecond = prefs.getString(KeystoreCredentialStore.accessKey(scope), null)
        assertNotNull(rawSecond)
        assertNotEquals("Each write must use a fresh random 12-byte GCM IV", rawFirst, rawSecond)
        assertEquals(secretToken, store.readAccessToken(scope))
    }

    @Test
    fun detectsCiphertextAndIvTamperingWithAesGcm() {
        val prefs = FakeSharedPreferences()
        val key = generateTestAes256Key()
        val store = KeystoreCredentialStore(prefs = prefs, secretKeyProvider = { key })
        val scope = ServerIdentityScope(serverId = "srv-tamper", userSub = "u-1")

        store.writeAccessToken(scope, token = "valid-session-token")
        val prefKey = KeystoreCredentialStore.accessKey(scope)
        val stored = prefs.getString(prefKey, null)!!
        val parts = stored.split(':')
        assertEquals(2, parts.size)

        // Flip one bit in ciphertext bytes.
        val cipherBytes = Base64.getDecoder().decode(parts[1])
        cipherBytes[0] = (cipherBytes[0].toInt() xor 0x01).toByte()
        val tamperedCipher = "${parts[0]}:${Base64.getEncoder().encodeToString(cipherBytes)}"
        prefs.edit().putString(prefKey, tamperedCipher).apply()
        assertNull(store.readAccessToken(scope))

        // Flip one bit in IV bytes.
        val ivBytes = Base64.getDecoder().decode(parts[0])
        ivBytes[0] = (ivBytes[0].toInt() xor 0x80).toByte()
        val tamperedIv = "${Base64.getEncoder().encodeToString(ivBytes)}:${parts[1]}"
        prefs.edit().putString(prefKey, tamperedIv).apply()
        assertNull(store.readAccessToken(scope))

        // Wrong key cannot decrypt.
        val otherKey = generateTestAes256Key()
        assertNull(KeystoreCredentialStore.decryptAesGcm(stored, otherKey))
    }

    @Test
    fun rejectsMalformedBase64AndDelimiterCorruption() {
        val key = generateTestAes256Key()
        val validIv = Base64.getEncoder().encodeToString(ByteArray(12) { 1 })
        val validCipher = Base64.getEncoder().encodeToString(ByteArray(24) { 2 })

        assertNull(KeystoreCredentialStore.decryptAesGcm("", key))
        assertNull(KeystoreCredentialStore.decryptAesGcm("no-delimiter-at-all", key))
        assertNull(KeystoreCredentialStore.decryptAesGcm("$validIv:$validCipher:extra", key))
        assertNull(KeystoreCredentialStore.decryptAesGcm(":$validCipher", key))
        assertNull(KeystoreCredentialStore.decryptAesGcm("$validIv:", key))
        assertNull(KeystoreCredentialStore.decryptAesGcm("!!!bad-base64!!!:$validCipher", key))
        assertNull(KeystoreCredentialStore.decryptAesGcm("$validIv:%%%bad%%%", key))

        val shortIv = Base64.getEncoder().encodeToString(ByteArray(8) { 1 })
        val shortCipher = Base64.getEncoder().encodeToString(ByteArray(16) { 2 })
        assertNull(KeystoreCredentialStore.decryptAesGcm("$shortIv:$validCipher", key))
        assertNull(KeystoreCredentialStore.decryptAesGcm("$validIv:$shortCipher", key))
    }

    @Test
    fun writeAccessTokenResetsKeyAndRetriesOnceOnGeneralSecurityException() {
        val prefs = FakeSharedPreferences()
        val freshKey = generateTestAes256Key()
        val providerCalls = AtomicInteger(0)
        val resetCalls = AtomicInteger(0)
        val store = KeystoreCredentialStore(
            prefs = prefs,
            secretKeyProvider = {
                if (providerCalls.incrementAndGet() == 1) {
                    throw GeneralSecurityException("Key permanently invalidated")
                }
                freshKey
            },
            keyResetter = { resetCalls.incrementAndGet() },
        )
        val scope = ServerIdentityScope(serverId = "srv-rotate", userSub = "u-1")

        store.writeAccessToken(scope, token = "recovered-access", refreshToken = "recovered-refresh")

        assertEquals(1, resetCalls.get())
        assertEquals(2, providerCalls.get())
        assertEquals("recovered-access", store.readAccessToken(scope))
        assertEquals("recovered-refresh", store.readRefreshToken(scope))
    }

    @Test
    fun writeAccessTokenDoesNotCrashOrPersistPlaintextWhenRetryAlsoFails() {
        val prefs = FakeSharedPreferences()
        val resetCalls = AtomicInteger(0)
        val store = KeystoreCredentialStore(
            prefs = prefs,
            secretKeyProvider = { throw GeneralSecurityException("Hardware keystore unavailable") },
            keyResetter = { resetCalls.incrementAndGet() },
        )
        val scope = ServerIdentityScope(serverId = "srv-fail", userSub = "u-1")

        store.writeAccessToken(scope, token = "never-persist-plaintext", refreshToken = "ref-secret")

        assertEquals(1, resetCalls.get())
        assertTrue(prefs.all.isEmpty())
    }
}
