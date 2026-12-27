package com.mochy.android.transport.auth

import android.content.Context
import android.content.SharedPreferences
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import java.io.IOException
import java.nio.charset.StandardCharsets
import java.security.GeneralSecurityException
import java.security.KeyStore
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Hardware-backed Android Keystore [CredentialStore] encrypting Bearer and refresh tokens with
 * `AES/GCM/NoPadding` (256-bit key, fresh 12-byte IV per write, 128-bit authentication tag).
 * Plaintext credentials are never written to [SharedPreferences].
 */
class KeystoreCredentialStore internal constructor(
    private val prefs: SharedPreferences,
    private val secretKeyProvider: () -> SecretKey,
    private val keyResetter: () -> Unit = {},
) : CredentialStore {

    constructor(
        context: Context,
        prefsName: String = DEFAULT_PREFS_NAME,
        keyAlias: String = DEFAULT_KEY_ALIAS,
    ) : this(
        prefs = context.getSharedPreferences(prefsName, Context.MODE_PRIVATE),
        secretKeyProvider = { getOrCreateAndroidKeystoreKey(keyAlias) },
        keyResetter = { deleteAndroidKeystoreKey(keyAlias) },
    )

    private val lock = Any()

    override fun readAccessToken(scope: ServerIdentityScope): String? = synchronized(lock) {
        readDecrypted(accessKey(scope))
    }

    override fun writeAccessToken(
        scope: ServerIdentityScope,
        token: String,
        refreshToken: String?,
    ) {
        synchronized(lock) {
            if (token.isBlank()) {
                deleteLocked(scope)
                return
            }
            val encryptedPair = try {
                encryptTokenPair(token, refreshToken)
            } catch (e: GeneralSecurityException) {
                Log.w(TAG, "Keystore encryption failed; recreating key alias and retrying once", e)
                recreateKeyAndRetry(token, refreshToken)
            } catch (e: IOException) {
                Log.e(TAG, "Keystore I/O failure while writing credential", e)
                null
            } catch (e: IllegalStateException) {
                Log.e(TAG, "Keystore unavailable while writing credential", e)
                null
            } ?: return

            val editor = prefs.edit().putString(accessKey(scope), encryptedPair.first)
            if (encryptedPair.second != null) {
                editor.putString(refreshKey(scope), encryptedPair.second)
            } else {
                editor.remove(refreshKey(scope))
            }
            editor.apply()
        }
    }

    override fun readRefreshToken(scope: ServerIdentityScope): String? = synchronized(lock) {
        readDecrypted(refreshKey(scope))
    }

    override fun deleteCredentials(scope: ServerIdentityScope) {
        synchronized(lock) {
            deleteLocked(scope)
        }
    }

    override fun clearServer(serverId: String) {
        synchronized(lock) {
            val serverSegment = encodeKeySegment(serverId)
            val accessPrefix = "$ACCESS_PREFIX$serverSegment."
            val refreshPrefix = "$REFRESH_PREFIX$serverSegment."
            val matchingKeys = prefs.all.keys.filter { key ->
                key.startsWith(accessPrefix) || key.startsWith(refreshPrefix)
            }
            if (matchingKeys.isEmpty()) return
            val editor = prefs.edit()
            for (key in matchingKeys) {
                editor.remove(key)
            }
            editor.apply()
        }
    }

    private fun encryptTokenPair(token: String, refreshToken: String?): Pair<String, String?> {
        val secretKey = secretKeyProvider()
        val encryptedAccess = encryptAesGcm(token, secretKey)
        val normalizedRefresh = refreshToken?.takeIf { it.isNotBlank() }
        val encryptedRefresh = normalizedRefresh?.let { encryptAesGcm(it, secretKey) }
        return encryptedAccess to encryptedRefresh
    }

    private fun recreateKeyAndRetry(token: String, refreshToken: String?): Pair<String, String?>? = try {
        keyResetter()
        encryptTokenPair(token, refreshToken)
    } catch (e: GeneralSecurityException) {
        Log.e(TAG, "Keystore retry failed after recreating key alias", e)
        null
    } catch (e: IOException) {
        Log.e(TAG, "Keystore I/O failure on write retry", e)
        null
    } catch (e: IllegalStateException) {
        Log.e(TAG, "Keystore unavailable on write retry", e)
        null
    }

    private fun deleteLocked(scope: ServerIdentityScope) {
        prefs.edit()
            .remove(accessKey(scope))
            .remove(refreshKey(scope))
            .apply()
    }

    private fun readDecrypted(prefKey: String): String? {
        val encoded = prefs.getString(prefKey, null) ?: return null
        val secretKey = try {
            secretKeyProvider()
        } catch (e: GeneralSecurityException) {
            Log.w(TAG, "Failed to obtain Keystore secret key for credential read", e)
            return null
        } catch (e: IOException) {
            Log.w(TAG, "Keystore I/O failure while reading credential", e)
            return null
        } catch (e: IllegalStateException) {
            Log.w(TAG, "Keystore unavailable while reading credential", e)
            return null
        }
        return decryptAesGcm(encoded, secretKey)?.takeIf { it.isNotBlank() }
    }

    companion object {
        private const val TAG = "KeystoreCredentialStore"
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val AES_GCM_TRANSFORMATION = "AES/GCM/NoPadding"
        private const val AES_KEY_SIZE_BITS = 256
        private const val GCM_IV_BYTES = 12
        private const val GCM_TAG_LENGTH_BITS = 128
        private const val GCM_TAG_BYTES = GCM_TAG_LENGTH_BITS / 8
        private const val ACCESS_PREFIX = "cred.access."
        private const val REFRESH_PREFIX = "cred.refresh."

        const val DEFAULT_PREFS_NAME: String = "mochy_encrypted_credentials"
        const val DEFAULT_KEY_ALIAS: String = "mochy.android.credentials.aes256.v1"

        private val base64Encoder = Base64.getEncoder()
        private val base64Decoder = Base64.getDecoder()
        private val urlKeyEncoder = Base64.getUrlEncoder().withoutPadding()

        internal fun accessKey(scope: ServerIdentityScope): String =
            "$ACCESS_PREFIX${encodeKeySegment(scope.serverId)}.${encodeKeySegment(scope.userSub)}"

        internal fun refreshKey(scope: ServerIdentityScope): String =
            "$REFRESH_PREFIX${encodeKeySegment(scope.serverId)}.${encodeKeySegment(scope.userSub)}"

        private fun encodeKeySegment(raw: String): String =
            urlKeyEncoder.encodeToString(raw.toByteArray(StandardCharsets.UTF_8))

        /**
         * Encrypts [plaintext] using AES/GCM/NoPadding without a caller-supplied IV so Android
         * Keystore randomized encryption generates a fresh 12-byte IV per invocation.
         */
        internal fun encryptAesGcm(plaintext: String, secretKey: SecretKey): String {
            val cipher = Cipher.getInstance(AES_GCM_TRANSFORMATION)
            cipher.init(Cipher.ENCRYPT_MODE, secretKey)
            val iv = cipher.iv
            require(iv != null && iv.size == GCM_IV_BYTES) {
                "Expected $GCM_IV_BYTES-byte GCM IV from cipher"
            }
            val ciphertext = cipher.doFinal(plaintext.toByteArray(StandardCharsets.UTF_8))
            return "${base64Encoder.encodeToString(iv)}:${base64Encoder.encodeToString(ciphertext)}"
        }

        /**
         * Decrypts an `iv:ciphertext` Base64 envelope, returning `null` if malformed or tampered.
         */
        internal fun decryptAesGcm(encoded: String, secretKey: SecretKey): String? {
            val parts = encoded.split(':')
            if (parts.size != 2 || parts[0].isEmpty() || parts[1].isEmpty()) {
                Log.w(TAG, "Malformed encrypted credential envelope")
                return null
            }
            return try {
                val iv = base64Decoder.decode(parts[0])
                val ciphertext = base64Decoder.decode(parts[1])
                if (iv.size != GCM_IV_BYTES || ciphertext.size <= GCM_TAG_BYTES) {
                    Log.w(TAG, "Invalid GCM IV or ciphertext length")
                    return null
                }
                val cipher = Cipher.getInstance(AES_GCM_TRANSFORMATION)
                cipher.init(Cipher.DECRYPT_MODE, secretKey, GCMParameterSpec(GCM_TAG_LENGTH_BITS, iv))
                val plaintext = cipher.doFinal(ciphertext)
                String(plaintext, StandardCharsets.UTF_8)
            } catch (e: GeneralSecurityException) {
                Log.w(TAG, "AES-GCM credential decryption failed (tampered or rotated key)", e)
                null
            } catch (e: IllegalArgumentException) {
                Log.w(TAG, "Invalid Base64 in encrypted credential payload", e)
                null
            }
        }

        private fun deleteAndroidKeystoreKey(keyAlias: String) {
            try {
                val keyStore = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
                if (keyStore.containsAlias(keyAlias)) {
                    keyStore.deleteEntry(keyAlias)
                }
            } catch (e: GeneralSecurityException) {
                Log.w(TAG, "Failed to delete invalidated Keystore alias", e)
            } catch (e: IOException) {
                Log.w(TAG, "Keystore I/O failure while deleting alias", e)
            }
        }

        private fun getOrCreateAndroidKeystoreKey(keyAlias: String): SecretKey {
            val keyStore = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
            val existing = keyStore.getEntry(keyAlias, null) as? KeyStore.SecretKeyEntry
            if (existing != null) {
                return existing.secretKey
            }

            val keyGenerator = KeyGenerator.getInstance(
                KeyProperties.KEY_ALGORITHM_AES,
                ANDROID_KEYSTORE,
            )
            val spec = KeyGenParameterSpec.Builder(
                keyAlias,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(AES_KEY_SIZE_BITS)
                .setRandomizedEncryptionRequired(true)
                .build()
            keyGenerator.init(spec)
            return keyGenerator.generateKey()
        }
    }
}
