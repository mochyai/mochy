package com.mochy.android.domain.workspace

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class CloudSpacePathRulesTest {

    @Test
    fun pathNormalizationRejectsDotDotTraversalAndEncodesMochySpaceUris() {
        assertEquals("", CloudSpacePathRules.normalizePath("/"))
        assertEquals("", CloudSpacePathRules.normalizePath("~"))
        assertEquals("Documents/2026/设计稿.pdf", CloudSpacePathRules.normalizePath("/Documents//2026/./设计稿.pdf/"))

        assertNull(CloudSpacePathRules.normalizePath(".."))
        assertNull(CloudSpacePathRules.normalizePath("Documents/../../etc/passwd"))
        assertNull(CloudSpacePathRules.normalizePath("Documents\\secret.txt"))
        assertNull(CloudSpacePathRules.parseMochySpaceUri("mochy://space/Documents/%2e%2e/secret"))
        assertNull(CloudSpacePathRules.parseMochySpaceUri("space:/Documents/../secret"))

        val uri = CloudSpacePathRules.buildMochySpaceUri("Documents/My Notes/报告 1.md")
        assertEquals("mochy://space/Documents/My%20Notes/%E6%8A%A5%E5%91%8A%201.md", uri)
        assertEquals("Documents/My Notes/报告 1.md", CloudSpacePathRules.parseMochySpaceUri(uri!!))
        assertEquals("Documents/spec.md", CloudSpacePathRules.parseMochySpaceUri("space:/Documents/spec.md"))

        val crumbs = CloudSpacePathRules.buildBreadcrumbs("Projects/mochy/README.md")!!
        assertEquals(listOf("~", "Projects", "mochy", "README.md"), crumbs.map { it.label })
        assertEquals(listOf("", "Projects", "Projects/mochy", "Projects/mochy/README.md"), crumbs.map { it.normalizedPath })
    }

    @Test
    fun previewKindClassifierCoversAllEightCategories() {
        assertEquals(FilePreviewKind.MARKDOWN, CloudSpacePathRules.classifyPreviewKind("README.md"))
        assertEquals(FilePreviewKind.CODE, CloudSpacePathRules.classifyPreviewKind("MainActivity.kt"))
        assertEquals(FilePreviewKind.CODE, CloudSpacePathRules.classifyPreviewKind("Dockerfile"))
        assertEquals(FilePreviewKind.IMAGE, CloudSpacePathRules.classifyPreviewKind("poster.webp"))
        assertEquals(FilePreviewKind.PDF, CloudSpacePathRules.classifyPreviewKind("manual.pdf"))
        assertEquals(FilePreviewKind.CSV, CloudSpacePathRules.classifyPreviewKind("metrics.csv"))
        assertEquals(FilePreviewKind.JSON, CloudSpacePathRules.classifyPreviewKind("package.json"))
        assertEquals(FilePreviewKind.TEXT, CloudSpacePathRules.classifyPreviewKind("server.log"))
        assertEquals(FilePreviewKind.BINARY, CloudSpacePathRules.classifyPreviewKind("archive.tar.zst"))
    }

    @Test
    fun conflictAutoRenameAndRootSortingFollowSpecInvariants() {
        val existing = setOf("report.pdf", "report (1).pdf", ".env", "Makefile")
        assertEquals("fresh.pdf", CloudSpacePathRules.resolveConflictAutoRename("fresh.pdf", existing))
        assertEquals("report (2).pdf", CloudSpacePathRules.resolveConflictAutoRename("report.pdf", existing))
        assertEquals(".env (1)", CloudSpacePathRules.resolveConflictAutoRename(".env", existing))
        assertEquals("Makefile (1)", CloudSpacePathRules.resolveConflictAutoRename("Makefile", existing))

        val entries = listOf(
            CloudSpaceEntry(id = "1", name = ".agents", path = ".agents", isDir = true),
            CloudSpaceEntry(id = "2", name = "notes.md", path = "notes.md", isDir = false),
            CloudSpaceEntry(id = "3", name = "Uploads", path = "Uploads", isDir = true),
            CloudSpaceEntry(id = "4", name = "Archive", path = "Archive", isDir = true),
            CloudSpaceEntry(id = "5", name = "Documents", path = "Documents", isDir = true),
        )
        val sortedRoot = CloudSpacePathRules.sortEntries(entries, isRootDirectory = true)
        assertEquals(listOf("Documents", "Uploads", "Archive", "notes.md", ".agents"), sortedRoot.map { it.name })
    }

    @Test
    fun pairingFormatterWorldBusyAndPushLiveNotificationModelsEnforceInvariants() {
        assertEquals("ABCD-1234", PairingCodeFormatter.normalizeAndFormat(" abcd 1234-extra "))
        assertTrue(PairingCodeFormatter.isCompleteCode("abcd1234"))
        assertFalse(PairingCodeFormatter.isCompleteCode("abc12"))

        assertEquals("对话运行中、终端会话", WorldBusyHoldInfo.formatHoldSummary(listOf("run", "terminal")))

        val mixedCaseRegistrationId = "SampleAndroidReg_CaseCheck:AaBb1122-CcDd3344_EeFf5566.GgHh7788"
        assertEquals(
            mixedCaseRegistrationId,
            PushDeviceRegistration.normalizeAndValidateAndroidToken(mixedCaseRegistrationId),
        )
        assertNull(PushDeviceRegistration.normalizeAndValidateAndroidToken("short_token"))
        assertTrue(PushDeviceRegistration.isValidDeviceId("550e8400-e29b-41d4-a716-446655440000"))

        val deepLink = PushDeepLinkPayload(branchId = "br-main-42").toDeepLinkUri()
        assertEquals("mochy://branch/br-main-42", deepLink)
        assertEquals("br-main-42", PushDeepLinkPayload.parseBranchIdFromUri(deepLink))

        val liveState = LiveRunNotificationState(
            branchId = "br-main-42",
            conversationTitle = "重构存储层",
            phase = LiveRunNotificationPhase.RUNNING_TOOL,
            startedAtEpochMs = 1_000L,
            activeFriendlyToolVerb = "编辑文件",
            activeToolTargetSummary = "Store.kt",
        )
        assertEquals("执行工具", liveState.shortCriticalChipText)
        assertEquals("正在执行：编辑文件 Store.kt", liveState.notificationContentText)
        assertTrue(liveState.shouldSuppressHeadsUpAlert(isAppResumedInForeground = true, foregroundActiveBranchId = "br-main-42"))
        assertFalse(liveState.shouldSuppressHeadsUpAlert(isAppResumedInForeground = true, foregroundActiveBranchId = "br-other"))
    }
}
