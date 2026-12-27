package com.mochy.android.features.settings

import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelPreset
import com.mochy.android.domain.session.CompactionThresholdMode
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelChannelBinding
import com.mochy.android.domain.session.ModelPriorityRef
import com.mochy.android.domain.session.ThinkingLadderRules
import com.mochy.android.stores.state.SettingsAgentDraft
import com.mochy.android.stores.state.SettingsBindingDraft
import com.mochy.android.stores.state.SettingsChannelDraft
import com.mochy.android.stores.state.SettingsModelDraft
import java.util.UUID
import kotlin.math.roundToInt

internal val SETTINGS_CONTENT_MAX_WIDTH: Dp = 672.dp
internal val SETTINGS_CONTENT_HORIZONTAL_PADDING: Dp = 16.dp
internal val SETTINGS_PADDED_CONTAINER_MAX_WIDTH: Dp =
    SETTINGS_CONTENT_MAX_WIDTH + SETTINGS_CONTENT_HORIZONTAL_PADDING * 2

internal fun createInitialChannelDraft(
    routeKey: String,
    initialChannel: ChannelConfig?,
    preset: ChannelPreset?,
    draftInstanceId: String = UUID.randomUUID().toString(),
): SettingsChannelDraft {
    val formats = (initialChannel?.requestFormats ?: preset?.requestFormats)
        ?.takeIf { it.isNotEmpty() }
        ?: listOf("openai")
    return SettingsChannelDraft(
        routeKey = routeKey,
        draftInstanceId = draftInstanceId,
        resourceId = initialChannel?.id,
        resourceVersion = initialChannel?.version,
        isEdit = initialChannel != null,
        readOnlyManaged = initialChannel?.serverManaged == true,
        initialName = initialChannel?.name ?: preset?.name.orEmpty(),
        initialBaseUrl = initialChannel?.baseUrl ?: preset?.defaultBaseUrl.orEmpty(),
        initialFormats = formats,
        initialInlineImages = initialChannel?.inlineImages ?: true,
    )
}

internal fun createInitialModelDraft(
    routeKey: String,
    initialModel: ModelCatalogEntry?,
    draftInstanceId: String = UUID.randomUUID().toString(),
): SettingsModelDraft {
    val parsedWindow = (initialModel?.contextWindow ?: 128_000).coerceAtLeast(4_000)
    val defaultSweet = initialModel?.sweetSpotTokens ?: (parsedWindow * 0.72f).roundToInt()
    val rungs = initialModel?.thinkingLadder?.ifEmpty { null } ?: listOf("off", "low", "medium", "high")
    return SettingsModelDraft(
        routeKey = routeKey,
        draftInstanceId = draftInstanceId,
        resourceId = initialModel?.id,
        resourceVersion = initialModel?.version,
        isEdit = initialModel != null,
        initialKey = initialModel?.id.orEmpty(),
        initialName = initialModel?.name.orEmpty(),
        initialDesc = initialModel?.description.orEmpty(),
        initialWindowText = (initialModel?.contextWindow ?: 128_000).toString(),
        initialMode = initialModel?.compactionMode ?: CompactionThresholdMode.SWEET_SPOT,
        initialThreshold = initialModel?.compactionThresholdTokens ?: defaultSweet,
        initialRungs = rungs,
        initialInstructions = initialModel?.developerInstructions.orEmpty(),
        selectedTier = ThinkingLadderRules.snapTierToLadder("high", rungs),
    )
}

internal fun createInitialAgentDraft(
    routeKey: String,
    initialPreset: AgentPreset?,
    defaultModelId: String,
    defaultTools: Set<String>,
    draftInstanceId: String = UUID.randomUUID().toString(),
): SettingsAgentDraft {
    val initialEnv = if (initialPreset?.spec?.locksEnvironmentByDefault == true) {
        AgentEnvironmentPolicy.ISOLATED
    } else {
        AgentEnvironmentPolicy.DEFAULT
    }
    val initialMemory = initialPreset?.spec?.memorySections
    return SettingsAgentDraft(
        routeKey = routeKey,
        draftInstanceId = draftInstanceId,
        resourceId = initialPreset?.id,
        resourceVersion = initialPreset?.version ?: 1L,
        isEdit = initialPreset != null,
        initialName = initialPreset?.spec?.name.orEmpty(),
        initialDescription = initialPreset?.spec?.description.orEmpty(),
        initialModelId = initialPreset?.spec?.modelId?.takeIf { it.isNotBlank() } ?: defaultModelId,
        initialThinkingTier = initialPreset?.spec?.thinkingTier ?: "auto",
        initialSystemPrompt = initialPreset?.spec?.systemPrompt.orEmpty(),
        initialTools = initialPreset?.spec?.tools?.toSet() ?: defaultTools,
        initialSkills = initialPreset?.spec?.skills.orEmpty(),
        initialMemory = initialMemory,
        initialEnvPolicy = initialEnv,
        selectedMemorySections = initialMemory?.toSet().orEmpty(),
        hasUserEditedModel = initialPreset != null,
        hasUserEditedTools = initialPreset != null,
    )
}

internal fun createInitialBindingDraft(
    routeKey: String,
    model: ModelCatalogEntry,
    channels: List<ChannelConfig>,
    priorityOrder: List<ModelPriorityRef>,
): SettingsBindingDraft {
    val resolved = resolveInitialBindings(model.id, channels, priorityOrder)
    return SettingsBindingDraft(
        routeKey = routeKey,
        modelId = model.id,
        modelVersion = model.version,
        initialPriorityEnabled = model.customRouteOrder,
        initialBindings = resolved,
    )
}

internal fun resolveInitialBindings(
    modelId: String,
    channels: List<ChannelConfig>,
    priorityOrder: List<ModelPriorityRef>,
): List<ModelChannelBinding> {
    val channelPosById = channels.withIndex().associate { (idx, ch) -> ch.id to (ch.priority.takeIf { it != 0 } ?: idx) }
    val allForModel = channels.flatMap { ch ->
        ch.bindings.filter { it.modelId == modelId }.map { binding ->
            binding.copy(
                modelId = modelId,
                upstreamModelId = binding.upstreamModelId.trim().ifEmpty { modelId },
            )
        }
    }
    if (priorityOrder.isEmpty()) {
        return allForModel
            .sortedBy { channelPosById[it.channelId] ?: Int.MAX_VALUE }
            .mapIndexed { idx, b -> b.copy(priority = idx) }
    }
    val byKey = allForModel.associateBy { it.channelId to it.upstreamModelId }.toMutableMap()
    val ordered = ArrayList<ModelChannelBinding>(allForModel.size)
    for (ref in priorityOrder) {
        val normalizedUpstream = ref.upstreamModelId.trim().ifEmpty { modelId }
        val match = byKey.remove(ref.channelId to normalizedUpstream)
            ?: byKey.entries.firstOrNull { it.key.first == ref.channelId }?.let { byKey.remove(it.key) }
        if (match != null) ordered.add(match)
    }
    ordered.addAll(byKey.values.sortedBy { channelPosById[it.channelId] ?: Int.MAX_VALUE })
    return ordered.mapIndexed { idx, b -> b.copy(priority = idx) }
}
