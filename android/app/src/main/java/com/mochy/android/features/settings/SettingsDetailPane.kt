package com.mochy.android.features.settings

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.widthIn
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.RegularCollapsedGlassNavCapsule
import com.mochy.android.stores.AgentCatalogStore
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.AppSessionStore
import com.mochy.android.stores.PreferencesStore
import com.mochy.android.stores.PreferencesUiState
import com.mochy.android.stores.PushRegistrationStore
import com.mochy.android.stores.SettingsStore
import com.mochy.android.stores.state.SettingsUiState

internal class SettingsSaveController {
    var activeInstanceId by mutableLongStateOf(0L)
        private set
    var currentSubmitVersion by mutableLongStateOf(0L)
        private set
    var isDirty by mutableStateOf(false)
    var validationError by mutableStateOf<String?>(null)
    var isServerError by mutableStateOf(false)
    var onSaveAction by mutableStateOf<(() -> Unit)?>(null)
    var onDiscardAction by mutableStateOf<(() -> Unit)?>(null)

    fun beginInstance(): Long {
        activeInstanceId += 1L
        currentSubmitVersion = 0L
        reset()
        return activeInstanceId
    }

    fun markEdited() {
        clearServerError()
    }

    fun beginSubmit(instanceId: Long = activeInstanceId): Long {
        if (instanceId != activeInstanceId) return -1L
        clearServerError()
        currentSubmitVersion += 1L
        return currentSubmitVersion
    }

    fun invalidatePendingSubmissions() {
        currentSubmitVersion += 1L
    }

    fun isCurrentSubmission(instanceId: Long, submitVersion: Long): Boolean =
        submitVersion > 0L && instanceId == activeInstanceId && submitVersion == currentSubmitVersion

    fun handleSubmissionOutcome(
        instanceId: Long,
        submitVersion: Long,
        ok: Boolean,
        errorMessage: String?,
        editedDuringSave: Boolean = false,
        onSavedWhileEditing: (() -> Unit)? = null,
        onSuccess: () -> Unit,
    ): Boolean {
        if (!isCurrentSubmission(instanceId, submitVersion)) return false
        if (ok) {
            if (!editedDuringSave) {
                onSuccess()
            } else {
                onSavedWhileEditing?.invoke()
            }
        } else {
            showSaveError(errorMessage)
        }
        return true
    }

    fun clearServerError() {
        if (isServerError) {
            isServerError = false
            validationError = null
        }
    }

    fun showSaveError(message: String?) {
        isServerError = true
        validationError = message?.takeIf { it.isNotBlank() } ?: "保存失败，请重试"
    }

    fun reset() {
        isDirty = false
        validationError = null
        isServerError = false
        onSaveAction = null
        onDiscardAction = null
    }
}

internal sealed interface SettingsStackEntry {
    val key: String
    data object Master : SettingsStackEntry { override val key: String = "settings_master" }
    data class Section(val section: SettingsSection) : SettingsStackEntry {
        override val key: String = "settings_section:${section.name}"
    }
    data class Editor(val route: SettingsEditorRoute) : SettingsStackEntry {
        override val key: String = route.stackKey
    }
}

internal sealed interface PendingNavigationAction {
    data object PopOne : PendingNavigationAction
    data object NavigateBack : PendingNavigationAction
    data class SwitchSection(val target: SettingsSection) : PendingNavigationAction
    data class OpenEditor(val route: SettingsEditorRoute) : PendingNavigationAction
}

internal fun SettingsSection.toSlug(): String = when (this) {
    SettingsSection.WEB_SEARCH -> "web-search"
    else -> name.lowercase()
}

internal fun resolveSettingsSectionFromSlug(slug: String?): SettingsSection? = when (slug?.trim()?.lowercase()) {
    "account" -> SettingsSection.ACCOUNT
    "appearance", "display" -> SettingsSection.APPEARANCE
    "general", "features" -> SettingsSection.GENERAL
    "models" -> SettingsSection.MODELS
    "channels", "bindings" -> SettingsSection.CHANNELS
    "agent", "agents" -> SettingsSection.AGENT
    "web-search", "web_search", "search" -> SettingsSection.WEB_SEARCH
    "devices" -> SettingsSection.DEVICES
    "usage" -> SettingsSection.USAGE
    else -> null
}

internal fun filterVisibleSettingsSections(
    isAdmin: Boolean,
    capabilities: DeploymentCapabilities?,
): List<SettingsSection> = SettingsSection.entries.filter { section ->
    when (section) {
        SettingsSection.WEB_SEARCH -> capabilities?.webSearch == true
        SettingsSection.DEVICES -> capabilities?.let { it.machinesEnabled || it.push } == true
        SettingsSection.USAGE -> isAdmin
        else -> !section.adminOnly || isAdmin
    }
}

@Composable
internal fun SettingsDetailPane(
    section: SettingsSection,
    showBackButton: Boolean,
    onBack: () -> Unit,
    appSessionStore: AppSessionStore,
    preferencesStore: PreferencesStore,
    settingsStore: SettingsStore,
    agentCatalogStore: AgentCatalogStore,
    pushRegistrationStore: PushRegistrationStore,
    saveController: SettingsSaveController,
    discardSignal: Int,
    defaultServerUrl: String,
    onLaunchAuthorizeUrl: (String) -> Unit,
    onReregisterPush: () -> Unit,
    onOpenEditor: (SettingsEditorRoute) -> Unit,
    modifier: Modifier = Modifier,
    showMasterToggle: Boolean = false,
    isMasterVisible: Boolean = true,
    onToggleMaster: (() -> Unit)? = null,
) {
    Column(modifier = modifier.fillMaxSize()) {
        MochyPageHeader(
            title = section.titleZh,
            subtitle = section.subtitleZh,
            onBack = if (showBackButton) onBack else null,
            applyStatusBarPadding = showBackButton,
            leadingContent = if (!showBackButton && showMasterToggle) {
                {
                    RegularCollapsedGlassNavCapsule()
                }
            } else {
                null
            },
        )
        Box(
            modifier = Modifier.weight(1f).fillMaxWidth(),
            contentAlignment = Alignment.TopCenter,
        ) {
            Box(modifier = Modifier.widthIn(max = SETTINGS_PADDED_CONTAINER_MAX_WIDTH).fillMaxSize()) {
                when (section) {
                    SettingsSection.ACCOUNT -> AccountServersPage(appSessionStore, settingsStore, defaultServerUrl, onLaunchAuthorizeUrl)
                    SettingsSection.APPEARANCE -> AppearanceDisplayPage(preferencesStore = preferencesStore)
                    SettingsSection.GENERAL -> GeneralFeaturesPage(preferencesStore, settingsStore, saveController, discardSignal)
                    SettingsSection.MODELS -> ModelsSettingsPage(settingsStore = settingsStore, onOpenEditor = onOpenEditor)
                    SettingsSection.CHANNELS -> ChannelsBindingsPage(settingsStore = settingsStore, onOpenEditor = onOpenEditor)
                    SettingsSection.AGENT -> AgentSettingsPage(agentCatalogStore, preferencesStore, settingsStore, onOpenEditor = onOpenEditor)
                    SettingsSection.WEB_SEARCH -> WebSearchSettingsPage(settingsStore, saveController, discardSignal)
                    SettingsSection.DEVICES -> DevicesSettingsPage(settingsStore, pushRegistrationStore, onReregisterPush)
                    SettingsSection.USAGE -> UsageStatsPage(settingsStore = settingsStore)
                }
            }
        }
    }
}

@Composable
internal fun SettingsStackEntryHost(
    entry: SettingsStackEntry,
    showBack: Boolean,
    showMasterToggle: Boolean,
    isMasterVisible: Boolean,
    onToggleMaster: (() -> Unit)?,
    visibleSections: List<SettingsSection>,
    activeUserLabel: String,
    activeServerHost: String,
    isAdmin: Boolean,
    masterBackHandler: (() -> Unit)?,
    appSessionStore: AppSessionStore,
    preferencesStore: PreferencesStore,
    settingsStore: SettingsStore,
    agentCatalogStore: AgentCatalogStore,
    pushRegistrationStore: PushRegistrationStore,
    settingsState: SettingsUiState,
    catalogState: AgentCatalogUiState,
    prefsState: PreferencesUiState,
    saveController: SettingsSaveController,
    discardSignal: Int,
    modelsLoaded: Boolean,
    channelsLoaded: Boolean,
    defaultServerUrl: String,
    onLaunchAuthorizeUrl: (String) -> Unit,
    onReregisterPush: () -> Unit,
    onRetryLoadBindings: () -> Unit,
    onRequestNavigation: (PendingNavigationAction) -> Unit,
    onEditorCompleted: () -> Unit,
    onRequestDeleteModel: (ModelCatalogEntry) -> Unit,
) {
    when (entry) {
        SettingsStackEntry.Master -> SettingsMasterPane(
            sections = visibleSections,
            selectedSection = null,
            activeUserLabel = activeUserLabel,
            activeServerHost = activeServerHost,
            isAdmin = isAdmin,
            onSelectSection = { onRequestNavigation(PendingNavigationAction.SwitchSection(it)) },
            onNavigateBack = masterBackHandler,
            modifier = Modifier.fillMaxSize(),
        )
        is SettingsStackEntry.Section -> SettingsDetailPane(
            section = entry.section,
            showBackButton = showBack,
            onBack = { onRequestNavigation(PendingNavigationAction.PopOne) },
            appSessionStore = appSessionStore,
            preferencesStore = preferencesStore,
            settingsStore = settingsStore,
            agentCatalogStore = agentCatalogStore,
            pushRegistrationStore = pushRegistrationStore,
            saveController = saveController,
            discardSignal = discardSignal,
            defaultServerUrl = defaultServerUrl,
            onLaunchAuthorizeUrl = onLaunchAuthorizeUrl,
            onReregisterPush = onReregisterPush,
            onOpenEditor = { route -> onRequestNavigation(PendingNavigationAction.OpenEditor(route)) },
            showMasterToggle = showMasterToggle,
            isMasterVisible = isMasterVisible,
            onToggleMaster = onToggleMaster,
        )
        is SettingsStackEntry.Editor -> SettingsEditorHost(
            route = entry.route,
            settingsState = settingsState,
            catalogState = catalogState,
            prefsState = prefsState,
            settingsStore = settingsStore,
            agentCatalogStore = agentCatalogStore,
            saveController = saveController,
            modelsLoaded = modelsLoaded,
            channelsLoaded = channelsLoaded,
            showMasterToggle = showMasterToggle,
            onRetryLoadBindings = onRetryLoadBindings,
            onBack = { onRequestNavigation(PendingNavigationAction.PopOne) },
            onEditorCompleted = onEditorCompleted,
            onRequestDeleteModel = onRequestDeleteModel,
        )
    }
}

@Composable
internal fun SettingsConfirmDialogs(
    pendingAction: PendingNavigationAction?,
    pendingModelDelete: ModelCatalogEntry?,
    onConfirmDiscard: () -> Unit,
    onDismissDiscard: () -> Unit,
    onConfirmDeleteModel: () -> Unit,
    onDismissDeleteModel: () -> Unit,
) {
    MochyConfirmDialog(
        visible = pendingAction != null,
        title = "放弃未保存的修改？",
        body = "当前页面有尚未保存的更改，离开后这些修改将不会生效。",
        confirmLabel = "放弃修改",
        cancelLabel = "继续编辑",
        isDanger = true,
        onConfirm = onConfirmDiscard,
        onDismissRequest = onDismissDiscard,
    )

    MochyConfirmDialog(
        visible = pendingModelDelete != null,
        title = "删除模型「${pendingModelDelete?.name.orEmpty()}」？",
        body = "删除后该模型将从模型目录移除，已关联渠道上的上游模型会转为未关联状态。",
        confirmLabel = "删除模型",
        isDanger = true,
        onConfirm = onConfirmDeleteModel,
        onDismissRequest = onDismissDeleteModel,
    )
}
