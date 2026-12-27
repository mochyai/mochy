package com.mochy.android.domain

import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ServerIdentityScopeTest {
    @Test
    fun storageKeyCombinesServerAndUserSub() {
        val scope = ServerIdentityScope(serverId = "srv-main", userSub = "usr-42")
        assertEquals("srv-main::usr-42", scope.storageKey)
    }

    @Test(expected = IllegalArgumentException::class)
    fun blankServerIdIsRejected() {
        ServerIdentityScope(serverId = "   ", userSub = "usr-42")
    }

    @Test(expected = IllegalArgumentException::class)
    fun blankUserSubIsRejected() {
        ServerIdentityScope(serverId = "srv-main", userSub = "")
    }

    @Test
    fun capabilitiesRecognizeDesktopLocalIdentity() {
        val json = Json { ignoreUnknownKeys = true }
        val local = json.decodeFromString<ServerCapabilitiesSnapshot>(
            """{"identity":"local","cloud_space":false,"machines_enabled":true}""",
        )
        assertTrue(local.isDesktopLocalOnly)
        assertTrue(local.machinesEnabled)
        assertFalse(local.cloudSpace)

        val oidc = json.decodeFromString<ServerCapabilitiesSnapshot>(
            """{"identity":"oidc","cloud_space":true,"machines_enabled":true}""",
        )
        assertFalse(oidc.isDesktopLocalOnly)
        assertTrue(oidc.cloudSpace)
    }
}
