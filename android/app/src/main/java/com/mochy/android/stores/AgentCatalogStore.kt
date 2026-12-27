package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelPresetSpec
import com.mochy.android.domain.session.ModelRoutePlan
import com.mochy.android.domain.session.SkillDescriptor
import com.mochy.android.domain.session.ToolCapabilityDescriptor
import com.mochy.android.transport.api.AgentCatalogClient
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/**
 * Immutable UI snapshot for the model, preset, agent, skill, tool capability, and route catalog.
 */
data class AgentCatalogUiState(
    val models: List<ModelCatalogEntry> = emptyList(),
    val modelPresets: List<ModelPresetSpec> = emptyList(),
    val agents: List<AgentSpec> = emptyList(),
    val agentPresets: List<AgentPreset> = emptyList(),
    val defaultAgentSpec: AgentSpec? = null,
    val skills: List<SkillDescriptor> = emptyList(),
    val toolCapabilities: List<ToolCapabilityDescriptor> = emptyList(),
    val routePlan: ModelRoutePlan? = null,
    val isLoading: Boolean = false,
    val errorMessage: String? = null,
)

/**
 * Domain store owning catalog reads and custom agent CRUD under an isolated session coroutine scope.
 */
class AgentCatalogStore(
    private val catalogClient: AgentCatalogClient,
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val scopeLock = Any()
    private val generation = AtomicLong(0L)
    private var activeScope: ServerIdentityScope? = null
    private var coroutineScope: CoroutineScope = CoroutineScope(SupervisorJob() + dispatcher)
    private var refreshJob: Job? = null
    private var routePlanJob: Job? = null

    private val _state = MutableStateFlow(AgentCatalogUiState())
    val state: StateFlow<AgentCatalogUiState> = _state.asStateFlow()

    fun refreshCatalog(): Job {
        val gen = generation.get()
        val scope = currentScope()
        refreshJob?.cancel()
        val job = scope.launch {
            if (!isCurrent(gen)) return@launch
            _state.update { it.copy(isLoading = true, errorMessage = null) }
            try {
                val loaded = coroutineScope {
                    val modelsDeferred = async { catalogClient.fetchModelsCatalog() }
                    val presetsDeferred = async { catalogClient.fetchModelPresets() }
                    val agentsDeferred = async { catalogClient.fetchAgents() }
                    val skillsDeferred = async { catalogClient.fetchSkills() }
                    val toolsDeferred = async { catalogClient.fetchToolCapabilities() }
                    CatalogBundle(
                        models = modelsDeferred.await(),
                        modelPresets = presetsDeferred.await(),
                        agentPresets = agentsDeferred.await().presets,
                        defaultAgentSpec = agentsDeferred.await().defaultSpec,
                        skills = skillsDeferred.await(),
                        tools = toolsDeferred.await(),
                    )
                }
                if (!isCurrent(gen)) return@launch
                _state.update {
                    it.copy(
                        models = loaded.models,
                        modelPresets = loaded.modelPresets,
                        agents = loaded.agentPresets.map { preset -> preset.spec },
                        agentPresets = loaded.agentPresets,
                        defaultAgentSpec = loaded.defaultAgentSpec,
                        skills = loaded.skills,
                        toolCapabilities = loaded.tools,
                        isLoading = false,
                        errorMessage = null,
                    )
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent(gen)) return@launch
                _state.update {
                    it.copy(
                        isLoading = false,
                        errorMessage = e.message ?: "Failed to load agent catalog",
                    )
                }
            }
        }
        refreshJob = job
        return job
    }

    fun loadRoutePlan(
        modelId: String,
        branchId: String? = null,
        thinking: String? = null,
    ): Job {
        val gen = generation.get()
        val scope = currentScope()
        routePlanJob?.cancel()
        val job = scope.launch {
            if (!isCurrent(gen)) return@launch
            try {
                val plan = catalogClient.fetchModelRoutePlan(
                    modelId = modelId,
                    branchId = branchId,
                    thinking = thinking,
                )
                if (!isCurrent(gen)) return@launch
                _state.update { it.copy(routePlan = plan, errorMessage = null) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent(gen)) return@launch
                _state.update {
                    it.copy(errorMessage = e.message ?: "Failed to load route plan")
                }
            }
        }
        routePlanJob = job
        return job
    }

    fun saveCustomAgent(
        spec: AgentSpec,
        id: String? = null,
        onComplete: ((success: Boolean, errorMessage: String?) -> Unit)? = null,
    ): Job {
        val gen = generation.get()
        return currentScope().launch {
            if (!isCurrent(gen)) return@launch
            _state.update { it.copy(isLoading = true, errorMessage = null) }
            try {
                val created = catalogClient.createCustomAgent(spec = spec, id = id)
                if (!isCurrent(gen)) return@launch
                _state.update { current ->
                    val updatedPresets = current.agentPresets.filterNot { it.id == created.id } + created
                    current.copy(
                        agentPresets = updatedPresets,
                        agents = updatedPresets.map { it.spec },
                        isLoading = false,
                        errorMessage = null,
                    )
                }
                onComplete?.invoke(true, null)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent(gen)) return@launch
                val message = e.message ?: "Failed to save custom agent"
                _state.update {
                    it.copy(
                        isLoading = false,
                        errorMessage = message,
                    )
                }
                onComplete?.invoke(false, message)
            }
        }
    }

    fun updateCustomAgent(
        id: String,
        version: Long,
        spec: AgentSpec,
        onComplete: ((success: Boolean, errorMessage: String?) -> Unit)? = null,
    ): Job {
        val gen = generation.get()
        return currentScope().launch {
            if (!isCurrent(gen)) return@launch
            _state.update { it.copy(isLoading = true, errorMessage = null) }
            try {
                val updated = catalogClient.updateCustomAgent(id = id, version = version, spec = spec)
                if (!isCurrent(gen)) return@launch
                _state.update { current ->
                    val replaced = if (current.agentPresets.any { it.id == updated.id }) {
                        current.agentPresets.map { if (it.id == updated.id) updated else it }
                    } else {
                        current.agentPresets + updated
                    }
                    current.copy(
                        agentPresets = replaced,
                        agents = replaced.map { it.spec },
                        isLoading = false,
                        errorMessage = null,
                    )
                }
                onComplete?.invoke(true, null)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent(gen)) return@launch
                val message = e.message ?: "Failed to update custom agent"
                _state.update {
                    it.copy(
                        isLoading = false,
                        errorMessage = message,
                    )
                }
                onComplete?.invoke(false, message)
            }
        }
    }

    /**
     * Creates or updates a custom agent preset on the store's own coroutine scope and awaits the
     * typed [Result] so Save-As-Agent flows survive layout transitions and keep dialogs open with
     * inline errors on server rejection.
     */
    suspend fun saveAgentPresetAwait(
        spec: AgentSpec,
        id: String? = null,
        version: Long? = null,
    ): Result<AgentPreset> {
        val gen = generation.get()
        val deferred = CompletableDeferred<Result<AgentPreset>>()
        val job = currentScope().launch {
            if (!isCurrent(gen)) {
                deferred.complete(Result.failure(IllegalStateException("Account scope changed")))
                return@launch
            }
            _state.update { it.copy(isLoading = true, errorMessage = null) }
            try {
                val saved = if (!id.isNullOrBlank() && version != null) {
                    catalogClient.updateCustomAgent(id = id, version = version, spec = spec)
                } else {
                    catalogClient.createCustomAgent(spec = spec, id = id?.takeIf { it.isNotBlank() })
                }
                if (!isCurrent(gen)) {
                    deferred.complete(Result.failure(IllegalStateException("Account scope changed")))
                    return@launch
                }
                _state.update { current ->
                    val replaced = if (current.agentPresets.any { it.id == saved.id }) {
                        current.agentPresets.map { if (it.id == saved.id) saved else it }
                    } else {
                        current.agentPresets + saved
                    }
                    current.copy(
                        agentPresets = replaced,
                        agents = replaced.map { it.spec },
                        isLoading = false,
                        errorMessage = null,
                    )
                }
                deferred.complete(Result.success(saved))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                val message = e.message ?: "Failed to save custom agent"
                if (isCurrent(gen)) {
                    _state.update { it.copy(isLoading = false, errorMessage = message) }
                }
                deferred.complete(Result.failure(e))
            }
        }
        job.invokeOnCompletion { cause ->
            if (!deferred.isCompleted) {
                val failure = cause ?: IllegalStateException("Agent save cancelled")
                deferred.complete(Result.failure(failure))
            }
        }
        return deferred.await()
    }

    fun deleteCustomAgent(id: String, version: Long): Job {
        val gen = generation.get()
        return currentScope().launch {
            if (!isCurrent(gen)) return@launch
            _state.update { it.copy(isLoading = true, errorMessage = null) }
            try {
                catalogClient.deleteCustomAgent(id = id, version = version)
                if (!isCurrent(gen)) return@launch
                _state.update { current ->
                    val remaining = current.agentPresets.filterNot { it.id == id }
                    current.copy(
                        agentPresets = remaining,
                        agents = remaining.map { it.spec },
                        isLoading = false,
                        errorMessage = null,
                    )
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent(gen)) return@launch
                _state.update {
                    it.copy(
                        isLoading = false,
                        errorMessage = e.message ?: "Failed to delete custom agent",
                    )
                }
            }
        }
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        synchronized(scopeLock) {
            generation.incrementAndGet()
            activeScope = scope
            refreshJob = null
            routePlanJob = null
            coroutineScope.cancel()
            coroutineScope = CoroutineScope(SupervisorJob() + dispatcher)
        }
        _state.value = AgentCatalogUiState()
    }

    fun close() {
        synchronized(scopeLock) {
            generation.incrementAndGet()
            activeScope = null
            refreshJob = null
            routePlanJob = null
            coroutineScope.cancel()
        }
        _state.value = AgentCatalogUiState()
    }

    private fun currentScope(): CoroutineScope = synchronized(scopeLock) { coroutineScope }

    private fun isCurrent(expectedGen: Long): Boolean = generation.get() == expectedGen

    private data class CatalogBundle(
        val models: List<ModelCatalogEntry>,
        val modelPresets: List<ModelPresetSpec>,
        val agentPresets: List<AgentPreset>,
        val defaultAgentSpec: AgentSpec?,
        val skills: List<SkillDescriptor>,
        val tools: List<ToolCapabilityDescriptor>,
    )
}
