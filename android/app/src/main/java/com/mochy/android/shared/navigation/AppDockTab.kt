package com.mochy.android.shared.navigation

import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.domain.auth.DeploymentCapabilities

/**
 * Primary top-level destinations hosted by [FloatingGlassDock] (`NAV-05`).
 * Visibility of [CLOUD_SPACE] and [ENVIRONMENTS] is strictly gated by [DeploymentCapabilities].
 */
enum class AppDockTab(
    val label: String,
    val icon: MochyIconName,
) {
    MESSAGES(label = "消息", icon = MochyIconName.MessageSquare),
    CLOUD_SPACE(label = "文件空间", icon = MochyIconName.Cloud),
    ENVIRONMENTS(label = "环境", icon = MochyIconName.Server),
    SETTINGS(label = "设置", icon = MochyIconName.Settings),
}

/**
 * Computes the capability-gated visible tabs in canonical Web order.
 *
 * When [capabilities] is `null` (initial cold connect before first probe completes), optional
 * destinations stay hidden so the dock never flashes tabs that disappear once capabilities arrive.
 */
fun visibleTabs(capabilities: DeploymentCapabilities?): List<AppDockTab> = buildList(4) {
    add(AppDockTab.MESSAGES)
    if (capabilities?.showCloudSpaceTab == true) {
        add(AppDockTab.CLOUD_SPACE)
    }
    if (capabilities?.showEnvironmentsTab == true) {
        add(AppDockTab.ENVIRONMENTS)
    }
    add(AppDockTab.SETTINGS)
}

/**
 * Ensures the active tab remains within [visibleTabs]; falls back to [AppDockTab.MESSAGES]
 * when switching to a deployment that disables the previously active tab.
 */
fun resolveActiveDockTab(
    selectedTab: AppDockTab,
    capabilities: DeploymentCapabilities?,
): AppDockTab {
    val available = visibleTabs(capabilities)
    return if (selectedTab in available) selectedTab else AppDockTab.MESSAGES
}
