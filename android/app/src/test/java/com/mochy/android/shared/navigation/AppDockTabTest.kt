package com.mochy.android.shared.navigation

import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.domain.auth.DeploymentCapabilities
import org.junit.Assert.assertEquals
import org.junit.Test

class AppDockTabTest {

    @Test
    fun nullCapabilitiesOnlyShowPermanentTabs() {
        val tabs = visibleTabs(null)
        assertEquals(listOf(AppDockTab.MESSAGES, AppDockTab.SETTINGS), tabs)
    }

    @Test
    fun disabledOptionalCapabilitiesOnlyShowMessagesAndSettings() {
        val capabilities = DeploymentCapabilities(
            cloudSpace = false,
            sandboxes = emptyList(),
            machinesEnabled = false,
        )
        assertEquals(
            listOf(AppDockTab.MESSAGES, AppDockTab.SETTINGS),
            visibleTabs(capabilities),
        )
    }

    @Test
    fun cloudSpaceOnlyShowsThreeTabsInCanonicalOrder() {
        val capabilities = DeploymentCapabilities(
            cloudSpace = true,
            sandboxes = emptyList(),
            machinesEnabled = false,
        )
        assertEquals(
            listOf(AppDockTab.MESSAGES, AppDockTab.CLOUD_SPACE, AppDockTab.SETTINGS),
            visibleTabs(capabilities),
        )
    }

    @Test
    fun machinesEnabledAloneShowsEnvironmentsTab() {
        val capabilities = DeploymentCapabilities(
            cloudSpace = false,
            sandboxes = emptyList(),
            machinesEnabled = true,
        )
        assertEquals(
            listOf(AppDockTab.MESSAGES, AppDockTab.ENVIRONMENTS, AppDockTab.SETTINGS),
            visibleTabs(capabilities),
        )
    }

    @Test
    fun nonEmptySandboxesAloneShowsEnvironmentsTab() {
        val capabilities = DeploymentCapabilities(
            cloudSpace = false,
            sandboxes = listOf("docker"),
            machinesEnabled = false,
        )
        assertEquals(
            listOf(AppDockTab.MESSAGES, AppDockTab.ENVIRONMENTS, AppDockTab.SETTINGS),
            visibleTabs(capabilities),
        )
    }

    @Test
    fun allCapabilitiesEnabledShowsAllFourTabsInOrder() {
        val capabilities = DeploymentCapabilities(
            cloudSpace = true,
            sandboxes = listOf("docker"),
            machinesEnabled = true,
        )
        assertEquals(
            listOf(
                AppDockTab.MESSAGES,
                AppDockTab.CLOUD_SPACE,
                AppDockTab.ENVIRONMENTS,
                AppDockTab.SETTINGS,
            ),
            visibleTabs(capabilities),
        )
    }

    @Test
    fun resolveActiveDockTabFallsBackToMessagesWhenGatedOff() {
        val minimal = DeploymentCapabilities(
            cloudSpace = false,
            sandboxes = emptyList(),
            machinesEnabled = false,
        )
        assertEquals(
            AppDockTab.MESSAGES,
            resolveActiveDockTab(AppDockTab.CLOUD_SPACE, minimal),
        )
        assertEquals(
            AppDockTab.MESSAGES,
            resolveActiveDockTab(AppDockTab.ENVIRONMENTS, minimal),
        )
        assertEquals(
            AppDockTab.SETTINGS,
            resolveActiveDockTab(AppDockTab.SETTINGS, minimal),
        )
    }

    @Test
    fun tabLabelsAndIconsMatchWebSpecification() {
        assertEquals("消息", AppDockTab.MESSAGES.label)
        assertEquals(MochyIconName.MessageSquare, AppDockTab.MESSAGES.icon)
        assertEquals("文件空间", AppDockTab.CLOUD_SPACE.label)
        assertEquals(MochyIconName.Cloud, AppDockTab.CLOUD_SPACE.icon)
        assertEquals("环境", AppDockTab.ENVIRONMENTS.label)
        assertEquals(MochyIconName.Server, AppDockTab.ENVIRONMENTS.icon)
        assertEquals("设置", AppDockTab.SETTINGS.label)
        assertEquals(MochyIconName.Settings, AppDockTab.SETTINGS.icon)
    }
}
