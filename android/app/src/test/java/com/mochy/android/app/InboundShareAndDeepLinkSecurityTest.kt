package com.mochy.android.app

import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.workspace.MediaPathRules
import com.mochy.android.shared.navigation.AppDockTab
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class InboundShareAndDeepLinkSecurityTest {

    @Test
    fun malformedPercentEncodingInQuoteDeepLinkDoesNotCrash() {
        val nav = AppNavigationState()
        val result = nav.handleDeepLinkUri("mochy://quote?text=100%", isAuthenticated = true)
        assertEquals(DeepLinkRouteResult.QuoteRequested(text = null, paths = emptyList()), result)

        val partial = nav.handleDeepLinkUri("mochy://quote?text=100%&path=docs%2Fa.md", isAuthenticated = true)
        assertEquals(DeepLinkRouteResult.QuoteRequested(text = null, paths = listOf("docs/a.md")), partial)
    }

    @Test
    fun branchDeepLinkAndShortcutIdsRejectWhitespaceAndControlChars() {
        assertTrue(AppDeepLinkRouter.isSafeBranchDeepLinkId("br_valid-123"))
        assertFalse(AppDeepLinkRouter.isSafeBranchDeepLinkId("br_with space"))
        assertFalse(AppDeepLinkRouter.isSafeBranchDeepLinkId("br_with\nnewline"))
        assertFalse(AppDeepLinkRouter.isSafeBranchDeepLinkId("br_with\tTab"))
        assertFalse(AppDeepLinkRouter.isSafeBranchDeepLinkId("br_\u0000null"))
        assertFalse(AppDeepLinkRouter.isSafeBranchDeepLinkId("../escape"))

        assertNull(ShortcutPublisher.branchIdFromShortcutId("branch_br with space"))
        assertNull(ShortcutPublisher.branchIdFromShortcutId("branch_br\u0007bell"))
        assertNull(ShortcutPublisher.branchIdFromShortcutId("branch_a/b"))
        assertEquals("br_ok_1", ShortcutPublisher.branchIdFromShortcutId("branch_br_ok_1"))
    }

    @Test
    fun filesAndEnvironmentsDeepLinksDeferWhenAuthenticatedWithNullCapabilities() {
        val fullCaps = DeploymentCapabilities(cloudSpace = true, sandboxes = listOf("docker"), machinesEnabled = true)
        val disabledCaps = DeploymentCapabilities(cloudSpace = false, sandboxes = emptyList(), machinesEnabled = false)

        val navFiles = AppNavigationState()
        assertEquals(
            DeepLinkRouteResult.Ignored,
            navFiles.handleDeepLinkUri("mochy://files?path=docs", isAuthenticated = true, capabilities = null),
        )
        assertEquals(PendingDeepLink.Files("docs"), navFiles.state.value.pendingDeepLink)
        assertEquals(AppDockTab.MESSAGES, navFiles.state.value.selectedTab)
        assertNull(navFiles.state.value.requestedCloudSpacePath)
        assertEquals(
            DeepLinkRouteResult.FilesOpened("docs"),
            navFiles.consumePendingDeepLink(isAuthenticated = true, capabilities = fullCaps),
        )
        assertEquals(AppDockTab.CLOUD_SPACE, navFiles.state.value.selectedTab)

        val navEnv = AppNavigationState()
        assertEquals(
            DeepLinkRouteResult.Ignored,
            navEnv.handleDeepLinkUri("mochy://environments", isAuthenticated = true, capabilities = null),
        )
        assertEquals(PendingDeepLink.Environments, navEnv.state.value.pendingDeepLink)
        assertEquals(
            DeepLinkRouteResult.EnvironmentsOpened,
            navEnv.consumePendingDeepLink(isAuthenticated = true, capabilities = fullCaps),
        )
        assertEquals(AppDockTab.ENVIRONMENTS, navEnv.state.value.selectedTab)

        assertEquals(
            DeepLinkRouteResult.Ignored,
            navFiles.handleDeepLinkUri("mochy://files?path=docs", isAuthenticated = true, capabilities = disabledCaps),
        )
        assertEquals(
            DeepLinkRouteResult.Ignored,
            navEnv.handleDeepLinkUri("mochy://environments", isAuthenticated = true, capabilities = disabledCaps),
        )
    }

    @Test
    fun inboundShareAllowlistRejectsFileSchemeOwnPackageAndPrivatePaths() {
        val pkg = "com.mochy.android"
        assertFalse(MediaPathRules.isAllowedExternalContentUri("file", "", "/sdcard/photo.jpg", pkg))
        assertFalse(MediaPathRules.isAllowedExternalContentUri("content", pkg, "/shared/a.png", pkg))
        assertFalse(MediaPathRules.isAllowedExternalContentUri("content", "$pkg.fileprovider", "/shared_media/a.png", pkg))
        assertFalse(MediaPathRules.isAllowedExternalContentUri("content", "other.provider", "/data/data/$pkg/files/secret", pkg))
        assertFalse(MediaPathRules.isAllowedExternalContentUri("content", "other.provider", "/data/user/0/$pkg/cache/a", pkg))
        assertFalse(MediaPathRules.isAllowedExternalContentUri("content", "other.provider", "/Android/data/$pkg/files/a", pkg))
        assertFalse(MediaPathRules.isAllowedExternalContentUri("content", "other.provider", "/Android/data/other.app/files/a", pkg))
        assertFalse(MediaPathRules.isAllowedExternalContentUri("content", "", "/media/1", pkg))

        assertTrue(MediaPathRules.isAllowedExternalContentUri("content", "media", "/external/images/media/42", pkg))
        assertTrue(MediaPathRules.isAllowedExternalContentUri("content", "com.android.providers.downloads.documents", "/document/99", pkg))
    }

    @Test
    fun inboundShareCapsMultipleItemsAtMaxLimit() {
        assertEquals(0 to 0, InboundShareParser.capSharedItemsCount(0))
        assertEquals(3 to 0, InboundShareParser.capSharedItemsCount(3))
        assertEquals(InboundShareParser.MAX_SHARED_ITEMS to 0, InboundShareParser.capSharedItemsCount(InboundShareParser.MAX_SHARED_ITEMS))
        assertEquals(
            InboundShareParser.MAX_SHARED_ITEMS to 4,
            InboundShareParser.capSharedItemsCount(InboundShareParser.MAX_SHARED_ITEMS + 4),
        )
    }

    @Test
    fun shortcutPublisherReservesSlotsForStaticShortcuts() {
        assertEquals(4, ShortcutPublisher.computeDynamicShortcutLimit(maxPerActivity = 5, staticCount = 1))
        assertEquals(2, ShortcutPublisher.computeDynamicShortcutLimit(maxPerActivity = 4, staticCount = 2))
        assertEquals(0, ShortcutPublisher.computeDynamicShortcutLimit(maxPerActivity = 1, staticCount = 1))
        assertEquals(0, ShortcutPublisher.computeDynamicShortcutLimit(maxPerActivity = 1, staticCount = 3))
    }

    @Test
    fun filterManagedShortcutIdsKeepsOnlyPrefixedDistinctIds() {
        assertEquals(
            listOf("branch_a", "branch_b"),
            ShortcutPublisher.filterManagedShortcutIds(listOf("new_chat", "branch_a", "other", "branch_b", "branch_a")),
        )
    }

    @Test
    fun purgeOrphanShareCachePreservesReferencedFilesAndDeletesOrphans() {
        val tempRoot = java.nio.file.Files.createTempDirectory("mochy-share-orphan-test").toFile()
        try {
            val scopeDir = java.io.File(tempRoot, "inbound_share/scope1").apply { mkdirs() }
            val kept = java.io.File(scopeDir, "share_kept").apply { writeText("keep") }
            val orphan = java.io.File(scopeDir, "share_orphan").apply { writeText("drop") }

            InboundShareParser.purgeOrphanShareCache(tempRoot, setOf(kept.toURI().toString()))
            assertTrue(kept.exists())
            assertFalse(orphan.exists())
        } finally {
            tempRoot.deleteRecursively()
        }
    }
}
