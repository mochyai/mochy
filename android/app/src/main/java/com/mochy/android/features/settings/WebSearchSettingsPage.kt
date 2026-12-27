package com.mochy.android.features.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.WebSearchPreferences
import com.mochy.android.stores.SettingsStore
import com.mochy.android.stores.state.SettingsDraftSlots
import com.mochy.android.stores.state.WebSearchSettingsDraft

internal val DEFAULT_SEARCH_PROVIDER_IDS: List<String> = listOf("brave", "deepseek", "exa", "firecrawl", "tavily")
internal val DEFAULT_FETCH_PROVIDER_IDS: List<String> = listOf("deepseek", "exa", "firecrawl", "jina", "tavily")

private fun providerDisplayName(raw: String): String = when (raw.lowercase()) {
    "brave" -> "Brave"
    "deepseek" -> "DeepSeek"
    "exa" -> "Exa"
    "firecrawl" -> "Firecrawl"
    "jina" -> "Jina"
    "tavily" -> "Tavily"
    else -> raw
}

internal fun resolveWebSearchProviderOptions(
    serverProviders: List<String>,
    defaults: List<String>,
    selectedProvider: String,
): List<Pair<String, String>> {
    val base = serverProviders.map { it.trim() }.filter { it.isNotEmpty() }.ifEmpty { defaults }
    val ordered = LinkedHashSet<String>(base.size + 1)
    base.forEach { ordered.add(it) }
    val cleanSelected = selectedProvider.trim()
    if (cleanSelected.isNotEmpty()) ordered.add(cleanSelected)
    return ordered.map { id -> id to providerDisplayName(id) }
}

/**
 * Section 7 — Web search & fetch backend preferences, shared per-provider write-only API keys,
 * and full floating `MochySaveBar` integration.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun WebSearchSettingsPage(
    settingsStore: SettingsStore,
    saveController: SettingsSaveController,
    discardSignal: Int,
    modifier: Modifier = Modifier,
) {
    val state by settingsStore.state.collectAsStateWithLifecycle()
    val isLoaded = state.hasLoadedWebSearch
    val serverPrefs = state.webSearch
    val activeDraft = state.webSearchDraft

    val method = activeDraft?.method ?: serverPrefs.method
    val model = activeDraft?.model ?: serverPrefs.model
    val provider = activeDraft?.provider ?: serverPrefs.provider
    val fetchMethod = activeDraft?.fetchMethod ?: serverPrefs.fetchMethod
    val fetchProvider = activeDraft?.fetchProvider ?: serverPrefs.fetchProvider
    val apiKeyInputs = activeDraft?.apiKeyInputs ?: emptyMap()
    val clearedProviders = activeDraft?.clearedProviders ?: emptySet()

    val searchProviders = remember(serverPrefs.searchProviders, serverPrefs.provider) {
        resolveWebSearchProviderOptions(
            serverProviders = serverPrefs.searchProviders,
            defaults = DEFAULT_SEARCH_PROVIDER_IDS,
            selectedProvider = serverPrefs.provider,
        )
    }
    val fetchProviders = remember(serverPrefs.fetchProviders, serverPrefs.fetchProvider) {
        resolveWebSearchProviderOptions(
            serverProviders = serverPrefs.fetchProviders,
            defaults = DEFAULT_FETCH_PROVIDER_IDS,
            selectedProvider = serverPrefs.fetchProvider,
        )
    }

    fun updateDraft(
        nextMethod: String = method,
        nextModel: String = model,
        nextProvider: String = provider,
        nextFetchMethod: String = fetchMethod,
        nextFetchProvider: String = fetchProvider,
        nextApiKeyInputs: Map<String, String> = apiKeyInputs,
        nextClearedProviders: Set<String> = clearedProviders,
    ) {
        if (!isLoaded) return
        saveController.markEdited()
        val nextDraft = WebSearchSettingsDraft(
            method = nextMethod,
            model = nextModel,
            provider = nextProvider,
            fetchMethod = nextFetchMethod,
            fetchProvider = nextFetchProvider,
            apiKeyInputs = nextApiKeyInputs,
            clearedProviders = nextClearedProviders,
        )
        val matchesBase = !nextDraft.isDirtyAgainst(serverPrefs)
        // Retain explicit user edits while a save is in flight so mid-save reverts are not dropped.
        settingsStore.updateWebSearchDraft(if (matchesBase && !state.isSaving) null else nextDraft)
    }

    fun updateProviderKey(providerId: String, nextKey: String) {
        val cleanProv = providerId.trim()
        if (cleanProv.isEmpty()) return
        val nextInputs = if (nextKey.isEmpty()) apiKeyInputs - cleanProv else apiKeyInputs + (cleanProv to nextKey)
        val nextCleared = if (nextKey.isNotBlank()) clearedProviders - cleanProv else clearedProviders
        updateDraft(nextApiKeyInputs = nextInputs, nextClearedProviders = nextCleared)
    }

    fun clearSavedProviderKey(providerId: String) {
        val cleanProv = providerId.trim()
        if (cleanProv.isEmpty()) return
        updateDraft(
            nextApiKeyInputs = apiKeyInputs - cleanProv,
            nextClearedProviders = clearedProviders + cleanProv,
        )
    }

    val currentDraft = WebSearchSettingsDraft(
        method = method,
        model = model,
        provider = provider,
        fetchMethod = fetchMethod,
        fetchProvider = fetchProvider,
        apiKeyInputs = apiKeyInputs,
        clearedProviders = clearedProviders,
    )
    val draftPrefs = WebSearchPreferences(
        method = method,
        model = model,
        provider = provider,
        fetchMethod = fetchMethod,
        fetchProvider = fetchProvider,
        savedKeyProviders = serverPrefs.savedKeyProviders,
    )
    val effectiveKeys = currentDraft.effectiveUpdatedKeys()
    val validationError = when {
        method == "provider" && provider.isBlank() -> "请选择一个搜索提供商"
        fetchMethod == "provider" && fetchProvider.isBlank() -> "请选择一个抓取提供商"
        else -> null
    }
    val isDirty = isLoaded && currentDraft.isDirtyAgainst(serverPrefs)

    LaunchedEffect(isLoaded, isDirty, validationError, draftPrefs, effectiveKeys, discardSignal) {
        saveController.isDirty = isDirty
        if (!saveController.isServerError || validationError != null || !isDirty) {
            saveController.validationError = if (isDirty) validationError else null
        }
        settingsStore.markDirty(isDirty)
        val boundInstance = saveController.activeInstanceId
        saveController.onSaveAction = {
            if (isLoaded && validationError == null) {
                val submittedRev = settingsStore.state.value.draftRevisionFor(SettingsDraftSlots.WEB_SEARCH)
                val boundSubmit = saveController.beginSubmit(boundInstance)
                settingsStore.saveWebSearch(
                    preferences = draftPrefs,
                    updatedKeys = effectiveKeys,
                    submittedDraftRevision = submittedRev,
                    onComplete = { ok, err ->
                        if (saveController.isCurrentSubmission(boundInstance, boundSubmit) && !ok) {
                            saveController.showSaveError(err)
                        }
                    },
                )
            }
        }
        saveController.onDiscardAction = {
            settingsStore.updateWebSearchDraft(null)
        }
    }

    LazyColumn(
        modifier = modifier.fillMaxSize(),
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 112.dp),
        verticalArrangement = Arrangement.spacedBy(24.dp),
    ) {
        val statusMsg = state.errorMessage ?: state.statusMessage
        if (!statusMsg.isNullOrBlank()) {
            item(key = "banner") {
                SettingsStatusBanner(
                    message = statusMsg,
                    isError = !state.errorMessage.isNullOrBlank(),
                    onDismiss = settingsStore::clearMessages,
                )
            }
        }

        item(key = "search_method") {
            MochySettingsGroup(title = "搜索方式", enabled = isLoaded) {
                MochySettingsPillRow(
                    title = "网页搜索后端",
                    subtitle = "决定 Agent 调用网页搜索时的执行策略",
                    options = listOf(
                        MochyPillOption("auto", "自动"),
                        MochyPillOption("model", "模型搜索"),
                        MochyPillOption("provider", "搜索提供商"),
                    ),
                    selectedValue = method,
                    enabled = isLoaded,
                    onSelect = { updateDraft(nextMethod = it) },
                )
            }
        }

        item(key = "search_model") {
            val active = isLoaded && method == "model"
            MochySettingsGroup(title = "搜索模型", enabled = active) {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    MochySelectableChip("当前对话的模型", selected = model.isBlank(), enabled = active) { updateDraft(nextModel = "") }
                    state.models.filter { !it.outputsImage }.forEach { entry ->
                        MochySelectableChip(entry.name, selected = model == entry.id, enabled = active) { updateDraft(nextModel = entry.id) }
                    }
                }
            }
        }

        item(key = "search_provider") {
            val active = isLoaded && method == "provider"
            MochySettingsGroup(title = "搜索提供商", enabled = active) {
                ProviderSelectorAndKeyCard(
                    providers = searchProviders,
                    selectedProvider = provider,
                    savedKeyProviders = serverPrefs.savedKeyProviders,
                    clearedKeys = clearedProviders,
                    keyDraft = apiKeyInputs[provider].orEmpty(),
                    enabled = active,
                    onSelectProvider = { updateDraft(nextProvider = it) },
                    onKeyDraftChange = { nextKey -> updateProviderKey(provider, nextKey) },
                    onClearSavedKey = ::clearSavedProviderKey,
                )
            }
        }

        item(key = "fetch_method") {
            MochySettingsGroup(title = "抓取方式", enabled = isLoaded) {
                MochySettingsPillRow(
                    title = "网页正文抓取",
                    subtitle = "控制读取网页正文时的抓取通道",
                    options = listOf(
                        MochyPillOption("auto", "自动"),
                        MochyPillOption("direct", "直接抓取"),
                        MochyPillOption("provider", "抓取提供商"),
                    ),
                    selectedValue = fetchMethod,
                    enabled = isLoaded,
                    onSelect = { updateDraft(nextFetchMethod = it) },
                )
            }
        }

        item(key = "fetch_provider") {
            val active = isLoaded && fetchMethod == "provider"
            MochySettingsGroup(title = "抓取提供商（与搜索共享密钥）", enabled = active) {
                ProviderSelectorAndKeyCard(
                    providers = fetchProviders,
                    selectedProvider = fetchProvider,
                    savedKeyProviders = serverPrefs.savedKeyProviders,
                    clearedKeys = clearedProviders,
                    keyDraft = apiKeyInputs[fetchProvider].orEmpty(),
                    enabled = active,
                    onSelectProvider = { updateDraft(nextFetchProvider = it) },
                    onKeyDraftChange = { nextKey -> updateProviderKey(fetchProvider, nextKey) },
                    onClearSavedKey = ::clearSavedProviderKey,
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ProviderSelectorAndKeyCard(
    providers: List<Pair<String, String>>,
    selectedProvider: String,
    savedKeyProviders: Set<String>,
    clearedKeys: Set<String>,
    keyDraft: String,
    enabled: Boolean,
    onSelectProvider: (String) -> Unit,
    onKeyDraftChange: (String) -> Unit,
    onClearSavedKey: (String) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val isKeySaved = selectedProvider.isNotBlank() &&
        selectedProvider in savedKeyProviders &&
        selectedProvider !in clearedKeys

    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            providers.forEach { (id, label) ->
                val hasKey = id in savedKeyProviders && id !in clearedKeys
                MochySelectableChip(
                    label = if (hasKey) "$label · 已配置" else label,
                    selected = selectedProvider == id,
                    enabled = enabled,
                    onClick = { onSelectProvider(id) },
                )
            }
        }

        if (selectedProvider.isNotBlank()) {
            val cardShape = RoundedCornerShape(MochyRadius.Lg)
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(cardShape)
                    .background(tokens.fill1, cardShape)
                    .padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyText(
                        text = "${providerDisplayName(selectedProvider)} API Key",
                        style = typography.captionMedium,
                        color = tokens.inkSoft,
                    )
                    if (isKeySaved) {
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            MochyBadge(
                                text = "已保存",
                                variant = MochyBadgeVariant.Ok,
                                leadingIcon = { MochyHugeicon(MochyIconName.ShieldCheck, tokens.okInk, size = 11.dp) },
                            )
                            MochyTextLink(text = "清除", enabled = enabled, onClick = { onClearSavedKey(selectedProvider) })
                        }
                    }
                }
                MochySurfaceInput(
                    value = keyDraft,
                    onValueChange = onKeyDraftChange,
                    placeholder = if (isKeySaved) "留空保留现有密钥，或输入新密钥覆盖" else "输入只写 API Key…",
                    enabled = enabled,
                    textStyle = typography.codeSmall,
                    visualTransformation = PasswordVisualTransformation(),
                )
            }
        }
    }
}
