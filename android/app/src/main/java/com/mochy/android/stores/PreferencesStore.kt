package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.session.DisplayPreferences
import com.mochy.android.domain.session.ServerSyncedPreferences
import com.mochy.android.transport.api.SettingsAdminClient
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.local.LocalPreferencesPersistence
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

data class PreferencesUiState(
    val display: DisplayPreferences = DisplayPreferences(),
    val serverSynced: ServerSyncedPreferences = ServerSyncedPreferences(),
    val timeZone: String = "",
    val isSaving: Boolean = false,
    val errorMessage: String? = null,
)

/**
 * Coordinates immediate local [DisplayPreferences] persistence and server-synced preferences
 * (memory settings, experience consent, model settings, and IANA time zone).
 */
class PreferencesStore(
    private val localPersistence: LocalPreferencesPersistence,
    private val settingsClient: SettingsAdminClient,
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)

    private val _state = MutableStateFlow(PreferencesUiState())
    val state: StateFlow<PreferencesUiState> = _state.asStateFlow()

    fun loadLocal() {
        val loaded = localPersistence.load()
        _state.update { it.copy(display = loaded) }
    }

    suspend fun syncFromServer(): ServerSyncedPreferences? = scopeOwner.runInScope { isCurrent ->
        _state.update { it.copy(errorMessage = null) }
        try {
            val synced = settingsClient.fetchServerSyncedPreferences()
            val tz = try {
                settingsClient.fetchTimeZone()
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Optional time-zone fetch failed; keeping previous value", e)
                _state.value.timeZone
            }
            if (!isCurrent()) return@runInScope null
            _state.update {
                it.copy(
                    serverSynced = synced,
                    timeZone = tz,
                    errorMessage = null,
                )
            }
            synced
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Failed to sync server preferences", e)
            if (isCurrent()) _state.update { it.copy(errorMessage = e.message) }
            null
        }
    }

    fun syncFromServerAsync(): Job = scopeOwner.launchGuarded { isCurrent ->
        if (isCurrent()) syncFromServer()
    }

    fun updateDisplay(transform: (DisplayPreferences) -> DisplayPreferences) {
        val updated = transform(_state.value.display)
        localPersistence.save(updated)
        _state.update { it.copy(display = updated) }
    }

    suspend fun updateServerPreferences(
        memoryEnabled: Boolean? = null,
        memoryModel: String? = null,
        experienceImprovementEnabled: Boolean? = null,
        manualChannelSwitch: Boolean? = null,
        defaultImageModel: String? = null,
        titleSummaryEnabled: Boolean? = null,
        titleSummaryModel: String? = null,
    ): Boolean = scopeOwner.runInScope { isCurrent ->
        _state.update { it.copy(isSaving = true, errorMessage = null) }
        try {
            if (memoryEnabled != null || memoryModel != null) {
                settingsClient.updateMemorySettings(enabled = memoryEnabled, model = memoryModel)
            }
            if (experienceImprovementEnabled != null) {
                settingsClient.updateExperienceConsent(enabled = experienceImprovementEnabled)
            }
            if (manualChannelSwitch != null ||
                defaultImageModel != null ||
                titleSummaryEnabled != null ||
                titleSummaryModel != null
            ) {
                settingsClient.updateModelSettings(
                    manualChannelSwitch = manualChannelSwitch,
                    defaultImageModel = defaultImageModel,
                    titleSummaryEnabled = titleSummaryEnabled,
                    titleSummaryModel = titleSummaryModel,
                )
            }
            if (!isCurrent()) return@runInScope false
            _state.update { current ->
                val prev = current.serverSynced
                current.copy(
                    serverSynced = prev.copy(
                        memoryEnabled = memoryEnabled ?: prev.memoryEnabled,
                        memoryModel = memoryModel ?: prev.memoryModel,
                        experienceImprovementEnabled = experienceImprovementEnabled ?: prev.experienceImprovementEnabled,
                        manualChannelSwitch = manualChannelSwitch ?: prev.manualChannelSwitch,
                        defaultImageModel = defaultImageModel ?: prev.defaultImageModel,
                        titleSummaryEnabled = titleSummaryEnabled ?: prev.titleSummaryEnabled,
                        titleSummaryModel = titleSummaryModel ?: prev.titleSummaryModel,
                    ),
                    isSaving = false,
                    errorMessage = null,
                )
            }
            true
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Failed updating server preferences", e)
            if (isCurrent()) _state.update { it.copy(isSaving = false, errorMessage = e.message) }
            false
        }
    }

    fun updateDefaultImageModel(modelId: String?): Job =
        scopeOwner.launchGuarded { isCurrent ->
            if (isCurrent()) updateServerPreferences(defaultImageModel = modelId.orEmpty())
        }

    fun updateServerPreferencesAsync(
        memoryEnabled: Boolean? = null,
        memoryModel: String? = null,
        experienceImprovementEnabled: Boolean? = null,
        manualChannelSwitch: Boolean? = null,
        defaultImageModel: String? = null,
        titleSummaryEnabled: Boolean? = null,
        titleSummaryModel: String? = null,
    ): Job = scopeOwner.launchGuarded { isCurrent ->
        if (isCurrent()) {
            updateServerPreferences(
                memoryEnabled = memoryEnabled,
                memoryModel = memoryModel,
                experienceImprovementEnabled = experienceImprovementEnabled,
                manualChannelSwitch = manualChannelSwitch,
                defaultImageModel = defaultImageModel,
                titleSummaryEnabled = titleSummaryEnabled,
                titleSummaryModel = titleSummaryModel,
            )
        }
    }

    suspend fun syncTimeZone(ianaZone: String): String? {
        val trimmed = ianaZone.trim()
        if (trimmed.isEmpty()) return null
        return scopeOwner.runInScope { isCurrent ->
            _state.update { it.copy(isSaving = true, errorMessage = null) }
            try {
                val saved = settingsClient.updateTimeZone(trimmed)
                if (!isCurrent()) return@runInScope null
                _state.update { it.copy(timeZone = saved, isSaving = false, errorMessage = null) }
                saved
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Failed syncing user time zone", e)
                if (isCurrent()) _state.update { it.copy(isSaving = false, errorMessage = e.message) }
                null
            }
        }
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        scopeOwner.reset()
        val preservedDisplay = _state.value.display
        _state.value = PreferencesUiState(
            display = preservedDisplay,
            serverSynced = ServerSyncedPreferences(),
            timeZone = "",
            isSaving = false,
            errorMessage = null,
        )
        if (scope != null) {
            loadLocal()
        }
    }

    fun close() {
        scopeOwner.close()
    }

    companion object {
        private const val TAG = "PreferencesStore"
    }
}
