package com.mochy.android.features.settings

import com.mochy.android.domain.auth.DeploymentCapabilities
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SettingsSectionGatingTest {

    @Test
    fun webSearchAndDevices_areGatedByLoadedCapabilitiesRatherThanAdminRole() {
        val disabledCaps = DeploymentCapabilities(
            webSearch = false,
            machinesEnabled = false,
            push = false,
        )
        val adminWithDisabledCaps = filterVisibleSettingsSections(isAdmin = true, capabilities = disabledCaps)
        assertFalse(SettingsSection.WEB_SEARCH in adminWithDisabledCaps)
        assertFalse(SettingsSection.DEVICES in adminWithDisabledCaps)
        assertTrue(SettingsSection.USAGE in adminWithDisabledCaps)

        val enabledCaps = DeploymentCapabilities(
            webSearch = true,
            machinesEnabled = true,
            push = false,
        )
        val userWithEnabledCaps = filterVisibleSettingsSections(isAdmin = false, capabilities = enabledCaps)
        assertTrue(SettingsSection.WEB_SEARCH in userWithEnabledCaps)
        assertTrue(SettingsSection.DEVICES in userWithEnabledCaps)
        assertFalse(SettingsSection.USAGE in userWithEnabledCaps)

        val pushOnlyCaps = DeploymentCapabilities(
            webSearch = false,
            machinesEnabled = false,
            push = true,
        )
        val userWithPushOnly = filterVisibleSettingsSections(isAdmin = false, capabilities = pushOnlyCaps)
        assertFalse(SettingsSection.WEB_SEARCH in userWithPushOnly)
        assertTrue(SettingsSection.DEVICES in userWithPushOnly)

        val loadingCaps = filterVisibleSettingsSections(isAdmin = true, capabilities = null)
        assertFalse(SettingsSection.WEB_SEARCH in loadingCaps)
        assertFalse(SettingsSection.DEVICES in loadingCaps)
    }
}
