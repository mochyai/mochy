package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.transport.api.CapabilitiesClient
import com.mochy.android.transport.http.ApiError
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

data class CapabilitiesUiState(
    val capabilities: DeploymentCapabilities? = null,
    val isLoading: Boolean = false,
    val errorMessage: String? = null,
)

/**
 * Holds deployment capability flags (`/api/capabilities`) that gate Cloud Space, Environments,
 * sandboxes, memory, and push features for the active server.
 */
class CapabilitiesStore(
    private val capabilitiesClient: CapabilitiesClient,
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)

    private val _state = MutableStateFlow(CapabilitiesUiState())
    val state: StateFlow<CapabilitiesUiState> = _state.asStateFlow()

    suspend fun refresh(): DeploymentCapabilities? = scopeOwner.runInScope { isCurrent ->
        _state.update { it.copy(isLoading = true, errorMessage = null) }
        try {
            val fetched = capabilitiesClient.fetchCapabilities()
            if (!isCurrent()) return@runInScope null
            _state.value = CapabilitiesUiState(
                capabilities = fetched,
                isLoading = false,
                errorMessage = null,
            )
            fetched
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Failed to refresh deployment capabilities", e)
            if (isCurrent()) _state.update { it.copy(isLoading = false, errorMessage = e.message) }
            null
        }
    }

    fun refreshAsync(): Job = scopeOwner.launchGuarded { isCurrent ->
        if (isCurrent()) refresh()
    }

    fun applyProbed(capabilities: DeploymentCapabilities) {
        _state.value = CapabilitiesUiState(
            capabilities = capabilities,
            isLoading = false,
            errorMessage = null,
        )
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        scopeOwner.reset()
        if (scope == null) {
            _state.value = CapabilitiesUiState()
        } else {
            _state.update { it.copy(isLoading = false, errorMessage = null) }
        }
    }

    fun close() {
        scopeOwner.close()
    }

    companion object {
        private const val TAG = "CapabilitiesStore"
    }
}
