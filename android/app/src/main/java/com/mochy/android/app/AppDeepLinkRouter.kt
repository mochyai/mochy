package com.mochy.android.app

import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.workspace.MediaPathRules
import com.mochy.android.domain.workspace.PushDeepLinkPayload
import com.mochy.android.shared.navigation.AppDockTab
import java.net.URI
import java.net.URISyntaxException
import java.net.URLDecoder
import java.nio.charset.StandardCharsets

/**
 * Outcome of routing an inbound `mochy://` deep-link URI.
 */
sealed interface DeepLinkRouteResult {
    data class BranchOpened(val branchId: String) : DeepLinkRouteResult
    data class BranchDeferred(val branchId: String) : DeepLinkRouteResult
    data object NewDraftOpened : DeepLinkRouteResult
    data class FilesOpened(val path: String) : DeepLinkRouteResult
    data object EnvironmentsOpened : DeepLinkRouteResult
    data class SettingsOpened(val section: String?) : DeepLinkRouteResult
    data class QuoteRequested(val text: String?, val paths: List<String>) : DeepLinkRouteResult
    data object ShareRequested : DeepLinkRouteResult
    data class AuthCallback(val uriString: String) : DeepLinkRouteResult
    data object Ignored : DeepLinkRouteResult
}

internal enum class DeepLinkHost {
    BRANCH,
    CHAT,
    FILES,
    ENVIRONMENTS,
    SETTINGS,
    QUOTE,
    SHARE,
}

internal data class ParsedDeepLink(
    val host: DeepLinkHost,
    val branchId: String? = null,
    val pathSegment: String = "",
    val query: Map<String, String> = emptyMap(),
)

/**
 * Pure URI parser and validator for `mochy://` deep-link routes (`branch`, `chat/new`, `files`,
 * `environments`, `settings/:section`, `quote`, `share`, and auth callbacks).
 */
internal object AppDeepLinkRouter {
    fun isAuthCallbackUri(uriString: String): Boolean =
        MediaPathRules.isAuthCallbackUri(uriString)

    fun isSafeBranchDeepLinkId(branchId: String): Boolean {
        if (branchId.isBlank()) return false
        if (branchId == "." || branchId == "..") return false
        if (branchId.contains('/') || branchId.contains('\\')) return false
        return branchId.none { it.isWhitespace() || it.isISOControl() }
    }

    fun parse(uriString: String): ParsedDeepLink? {
        val trimmed = uriString.trim()
        if (trimmed.isEmpty()) return null
        val withoutFragment = trimmed.substringBefore('#')
        val qIdx = withoutFragment.indexOf('?')
        val basePart = if (qIdx >= 0) withoutFragment.substring(0, qIdx) else withoutFragment
        val rawQuery = if (qIdx >= 0) withoutFragment.substring(qIdx + 1) else null
        val uri = try {
            URI(basePart)
        } catch (invalidUri: URISyntaxException) {
            return null
        }
        if (!uri.scheme.equals("mochy", ignoreCase = true)) return null

        val host = when (uri.host?.lowercase()) {
            "branch" -> DeepLinkHost.BRANCH
            "chat" -> DeepLinkHost.CHAT
            "files" -> DeepLinkHost.FILES
            "environments" -> DeepLinkHost.ENVIRONMENTS
            "settings" -> DeepLinkHost.SETTINGS
            "quote" -> DeepLinkHost.QUOTE
            "share" -> DeepLinkHost.SHARE
            else -> return null
        }
        val pathSegment = uri.path?.trim('/').orEmpty()
        val query = parseQueryParams(rawQuery)
        val branchId = if (host == DeepLinkHost.BRANCH) {
            PushDeepLinkPayload.parseBranchIdFromUri(withoutFragment)?.takeIf { isSafeBranchDeepLinkId(it) }
        } else {
            null
        }
        return ParsedDeepLink(
            host = host,
            branchId = branchId,
            pathSegment = pathSegment,
            query = query,
        )
    }

    private fun parseQueryParams(rawQuery: String?): Map<String, String> {
        if (rawQuery.isNullOrBlank()) return emptyMap()
        return buildMap {
            rawQuery.split('&').forEach { pair ->
                val idx = pair.indexOf('=')
                if (idx > 0) {
                    val key = decodeQueryComponent(pair.substring(0, idx)) ?: return@forEach
                    val value = decodeQueryComponent(pair.substring(idx + 1)) ?: return@forEach
                    put(key, value)
                }
            }
        }
    }

    private fun decodeQueryComponent(raw: String): String? = try {
        URLDecoder.decode(raw, StandardCharsets.UTF_8.name())
    } catch (e: IllegalArgumentException) {
        null
    }

    /**
     * Pure snapshot reducer for inbound `mochy://` URIs, returning the updated
     * [AppNavigationSnapshot] alongside its [DeepLinkRouteResult].
     */
    fun reduceDeepLinkUri(
        current: AppNavigationSnapshot,
        uriString: String,
        isAuthenticated: Boolean,
        capabilities: DeploymentCapabilities?,
    ): Pair<AppNavigationSnapshot, DeepLinkRouteResult> {
        val trimmed = uriString.trim()
        if (trimmed.isEmpty()) return current to DeepLinkRouteResult.Ignored
        if (isAuthCallbackUri(trimmed)) return current to DeepLinkRouteResult.AuthCallback(trimmed)
        val parsed = parse(trimmed) ?: return current to DeepLinkRouteResult.Ignored
        return when (parsed.host) {
            DeepLinkHost.BRANCH -> {
                val branchId = parsed.branchId ?: return current to DeepLinkRouteResult.Ignored
                if (isAuthenticated) {
                    current.withOpenedBranch(branchId) to DeepLinkRouteResult.BranchOpened(branchId)
                } else {
                    current.copy(pendingDeepLink = PendingDeepLink.Branch(branchId)) to
                        DeepLinkRouteResult.BranchDeferred(branchId)
                }
            }
            DeepLinkHost.CHAT -> {
                if (parsed.pathSegment.isNotEmpty() && !parsed.pathSegment.equals("new", ignoreCase = true)) {
                    return current to DeepLinkRouteResult.Ignored
                }
                if (!isAuthenticated) {
                    current.copy(pendingDeepLink = PendingDeepLink.NewDraft) to DeepLinkRouteResult.Ignored
                } else {
                    current.withNewDraftOpened() to DeepLinkRouteResult.NewDraftOpened
                }
            }
            DeepLinkHost.FILES -> {
                val targetPath = parsed.query["path"].orEmpty().trim()
                if (!isAuthenticated || capabilities == null) {
                    current.copy(pendingDeepLink = PendingDeepLink.Files(targetPath)) to DeepLinkRouteResult.Ignored
                } else if (!capabilities.showCloudSpaceTab) {
                    current to DeepLinkRouteResult.Ignored
                } else {
                    current.withDestinationTab(AppDockTab.CLOUD_SPACE, cloudSpacePath = targetPath) to
                        DeepLinkRouteResult.FilesOpened(targetPath)
                }
            }
            DeepLinkHost.ENVIRONMENTS -> {
                if (!isAuthenticated || capabilities == null) {
                    current.copy(pendingDeepLink = PendingDeepLink.Environments) to DeepLinkRouteResult.Ignored
                } else if (!capabilities.showEnvironmentsTab) {
                    current to DeepLinkRouteResult.Ignored
                } else {
                    current.withDestinationTab(AppDockTab.ENVIRONMENTS) to DeepLinkRouteResult.EnvironmentsOpened
                }
            }
            DeepLinkHost.SETTINGS -> {
                val section = parsed.pathSegment.takeIf { it.isNotBlank() }
                    ?: parsed.query["section"]?.takeIf { it.isNotBlank() }
                if (!isAuthenticated) {
                    current.copy(pendingDeepLink = PendingDeepLink.Settings(section)) to DeepLinkRouteResult.Ignored
                } else {
                    current.withDestinationTab(AppDockTab.SETTINGS, settingsSection = section) to
                        DeepLinkRouteResult.SettingsOpened(section)
                }
            }
            DeepLinkHost.QUOTE -> {
                val quoteText = parsed.query["text"]?.takeIf { it.isNotBlank() }
                val quotePaths = parsed.query["path"]?.takeIf { it.isNotBlank() }?.let { listOf(it) }.orEmpty()
                if (!isAuthenticated) {
                    current.copy(pendingDeepLink = PendingDeepLink.Quote(quoteText, quotePaths)) to
                        DeepLinkRouteResult.Ignored
                } else {
                    current.copy(pendingDeepLink = null) to
                        DeepLinkRouteResult.QuoteRequested(text = quoteText, paths = quotePaths)
                }
            }
            DeepLinkHost.SHARE -> current to DeepLinkRouteResult.ShareRequested
        }
    }

    /**
     * Replays any deferred cold-start [PendingDeepLink] once authentication and capabilities are
     * available. Returns `null` when nothing is pending or capabilities are still loading.
     */
    fun reducePendingDeepLink(
        current: AppNavigationSnapshot,
        isAuthenticated: Boolean,
        capabilities: DeploymentCapabilities?,
    ): Pair<AppNavigationSnapshot, DeepLinkRouteResult>? {
        if (!isAuthenticated) return null
        return when (val pending = current.pendingDeepLink ?: return null) {
            is PendingDeepLink.Branch ->
                current.withOpenedBranch(pending.branchId) to DeepLinkRouteResult.BranchOpened(pending.branchId)
            PendingDeepLink.NewDraft ->
                current.withNewDraftOpened() to DeepLinkRouteResult.NewDraftOpened
            is PendingDeepLink.Files -> when {
                capabilities == null -> null
                !capabilities.showCloudSpaceTab -> current.copy(pendingDeepLink = null) to DeepLinkRouteResult.Ignored
                else -> current.withDestinationTab(AppDockTab.CLOUD_SPACE, cloudSpacePath = pending.path) to
                    DeepLinkRouteResult.FilesOpened(pending.path)
            }
            PendingDeepLink.Environments -> when {
                capabilities == null -> null
                !capabilities.showEnvironmentsTab -> current.copy(pendingDeepLink = null) to DeepLinkRouteResult.Ignored
                else -> current.withDestinationTab(AppDockTab.ENVIRONMENTS) to DeepLinkRouteResult.EnvironmentsOpened
            }
            is PendingDeepLink.Settings ->
                current.withDestinationTab(AppDockTab.SETTINGS, settingsSection = pending.section) to
                    DeepLinkRouteResult.SettingsOpened(pending.section)
            is PendingDeepLink.Quote ->
                current.copy(pendingDeepLink = null) to
                    DeepLinkRouteResult.QuoteRequested(text = pending.text, paths = pending.paths)
        }
    }

    internal fun AppNavigationSnapshot.withOpenedBranch(branchId: String): AppNavigationSnapshot = copy(
        selectedTab = AppDockTab.MESSAGES,
        activeBranchId = branchId,
        rememberedChatBranchId = branchId,
        isComposingNewDraft = false,
        isExplicitNewDraft = false,
        skipSidebarEnterAnimation = false,
        workspaceOverlaysByTab = workspaceOverlaysByTab - AppDockTab.MESSAGES,
        lightboxState = null,
        isPairingSheetOpen = false,
        isChatMapOpen = false,
        pendingDeepLink = null,
    )

    internal fun AppNavigationSnapshot.withNewDraftOpened(): AppNavigationSnapshot = copy(
        selectedTab = AppDockTab.MESSAGES,
        activeBranchId = null,
        rememberedChatBranchId = null,
        isComposingNewDraft = true,
        isExplicitNewDraft = true,
        skipSidebarEnterAnimation = false,
        workspaceOverlaysByTab = workspaceOverlaysByTab - AppDockTab.MESSAGES,
        lightboxState = null,
        isPairingSheetOpen = false,
        isChatMapOpen = false,
        pendingDeepLink = null,
    )

    private fun AppNavigationSnapshot.withDestinationTab(
        tab: AppDockTab,
        cloudSpacePath: String? = null,
        settingsSection: String? = null,
    ): AppNavigationSnapshot = copy(
        selectedTab = tab,
        requestedCloudSpacePath = cloudSpacePath ?: requestedCloudSpacePath,
        requestedSettingsSection = settingsSection ?: requestedSettingsSection,
        lightboxState = null,
        isPairingSheetOpen = false,
        isChatMapOpen = false,
        pendingDeepLink = null,
    )
}
