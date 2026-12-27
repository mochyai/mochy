package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.workspace.PushDeviceRegistration
import com.mochy.android.transport.api.PushClient
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/**
 * Immutable UI snapshot for Android push notification device registration and foreground
 * active-branch notification banner suppression.
 */
data class PushRegistrationUiState(
    val deviceId: String = "",
    val registeredToken: String? = null,
    val isRegistered: Boolean = false,
    val activeForegroundBranchId: String? = null,
    val lastError: String? = null,
)

/**
 * Domain store managing Android push token registration, unregistration, and active-branch
 * foreground banner suppression.
 */
class PushRegistrationStore(
    private val pushClient: PushClient,
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val scopeLock = Any()
    private val generation = AtomicLong(0L)
    private var activeScope: ServerIdentityScope? = null
    private var coroutineScope: CoroutineScope = CoroutineScope(SupervisorJob() + dispatcher)

    private val _state = MutableStateFlow(PushRegistrationUiState())
    val state: StateFlow<PushRegistrationUiState> = _state.asStateFlow()

    fun registerToken(
        deviceId: String,
        token: String,
        environment: String = PushDeviceRegistration.ENV_PRODUCTION,
    ): Job {
        val gen = generation.get()
        return currentScope().launch {
            if (!isCurrent(gen)) return@launch
            try {
                pushClient.registerDevice(
                    deviceId = deviceId,
                    deviceToken = token,
                    environment = environment,
                )
                if (!isCurrent(gen)) return@launch
                _state.update {
                    it.copy(
                        deviceId = deviceId,
                        registeredToken = token.trim(),
                        isRegistered = true,
                        lastError = null,
                    )
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent(gen)) return@launch
                _state.update {
                    it.copy(lastError = e.message ?: "Failed to register push token")
                }
            }
        }
    }

    fun unregister(deviceId: String = _state.value.deviceId): Job {
        val gen = generation.get()
        return currentScope().launch {
            if (!isCurrent(gen)) return@launch
            try {
                pushClient.unregisterDevice(deviceId = deviceId)
                if (!isCurrent(gen)) return@launch
                _state.update {
                    it.copy(
                        deviceId = deviceId,
                        registeredToken = null,
                        isRegistered = false,
                        lastError = null,
                    )
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent(gen)) return@launch
                _state.update {
                    it.copy(lastError = e.message ?: "Failed to unregister push device")
                }
            }
        }
    }

    fun setActiveForegroundBranch(branchId: String?) {
        val normalized = branchId?.trim()?.takeIf { it.isNotEmpty() }
        _state.update { it.copy(activeForegroundBranchId = normalized) }
    }

    fun shouldSuppressForegroundBanner(incomingBranchId: String?): Boolean {
        val incoming = incomingBranchId?.trim()?.takeIf { it.isNotEmpty() } ?: return false
        return incoming == _state.value.activeForegroundBranchId
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        synchronized(scopeLock) {
            generation.incrementAndGet()
            activeScope = scope
            coroutineScope.cancel()
            coroutineScope = CoroutineScope(SupervisorJob() + dispatcher)
        }
        _state.value = PushRegistrationUiState()
    }

    fun close() {
        synchronized(scopeLock) {
            generation.incrementAndGet()
            activeScope = null
            coroutineScope.cancel()
        }
        _state.value = PushRegistrationUiState()
    }

    private fun currentScope(): CoroutineScope = synchronized(scopeLock) { coroutineScope }

    private fun isCurrent(expectedGen: Long): Boolean = generation.get() == expectedGen
}
