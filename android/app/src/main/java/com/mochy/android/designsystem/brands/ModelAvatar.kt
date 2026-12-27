package com.mochy.android.designsystem.brands

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.spring
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.zIndex
import com.mochy.android.designsystem.icons.MochyConversationIcon
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.symbols.AgentSymbolState

/** One responder entry rendered inside [ModelAvatar] (`ModelAvatar.vue`). */
data class AvatarEntry(
    val kind: Kind = Kind.MODEL,
    val modelId: String? = null,
    val displayName: String? = null,
) {
    enum class Kind {
        MODEL,
        AGENT,
    }
}

/** Standard Web-aligned avatar sizes (`ModelAvatar.vue` + Hero). */
enum class AvatarSize(val diameter: Dp) {
    List(32.dp),
    Title(28.dp),
    Compact(24.dp),
    Message(20.dp),
    Hero(48.dp);

    internal val bubbleSize: Dp
        get() = when (this) {
            List, Title -> 16.dp
            Compact, Message -> 14.dp
            Hero -> 24.dp
        }

    internal val bareSymbolSize: Dp
        get() = when (this) {
            List, Title -> 17.dp
            Compact -> 18.dp
            Message -> 15.dp
            Hero -> 26.dp
        }

    internal val markDiameter: Dp
        get() = when (this) {
            List -> 15.dp; Title -> 14.dp; Compact -> 13.dp; Message -> 11.dp; Hero -> 20.dp
        }

    internal val markSymbolSize: Dp
        get() = when (this) {
            List -> 12.dp; Title -> 11.dp; Compact -> 10.dp; Message -> 8.dp; Hero -> 15.dp
        }

    internal val haloScale: Float
        get() = if (this == Compact) 19f / 24f else 26f / 32f

    internal val haloRingWidth: Dp
        get() = if (this == Compact) 1.5.dp else 2.0.dp
}

/**
 * Single-model convenience overload: resolves [ModelVendor] via [ModelIconResolver] and renders
 * [BrandMark], or falls back to a deterministic OKLCH initial badge ([ModelAvatarHasher]).
 */
@Composable
fun ModelAvatar(
    modelId: String?,
    isDark: Boolean,
    modifier: Modifier = Modifier,
    displayName: String? = null,
    size: Dp = 32.dp,
    isAgent: Boolean = false,
    agentState: AgentSymbolState = AgentSymbolState.REST,
    showRunningHalo: Boolean = false,
    reducedMotion: Boolean = false,
    accentColor: Color = if (isDark) Color(0xFFB39DFF) else Color(0xFF6E56CF),
    accentFillColor: Color = if (isDark) Color(0x24B39DFF) else Color(0x146E56CF),
    plateColor: Color = if (isDark) Color(0xFF1F1F23) else Color(0xFFFCFCFD),
    lampRunColor: Color = Color(0xFF3B82F6),
) {
    val entries = remember(modelId, displayName, isAgent) {
        if (modelId.isNullOrBlank() && displayName.isNullOrBlank() && !isAgent) {
            emptyList()
        } else {
            val kind = if (isAgent) AvatarEntry.Kind.AGENT else AvatarEntry.Kind.MODEL
            listOf(AvatarEntry(kind = kind, modelId = modelId, displayName = displayName))
        }
    }
    val mappedSize = when {
        size <= 21.dp -> AvatarSize.Message
        size <= 25.dp -> AvatarSize.Compact
        size <= 29.dp -> AvatarSize.Title
        size >= 40.dp -> AvatarSize.Hero
        else -> AvatarSize.List
    }
    ModelAvatar(
        entries = entries, isDark = isDark, modifier = modifier, avatarSize = mappedSize,
        diameterOverride = size, agentState = agentState, showRunningHalo = showRunningHalo,
        reducedMotion = reducedMotion, accentColor = accentColor, accentFillColor = accentFillColor,
        plateColor = plateColor, lampRunColor = lampRunColor,
    )
}

/**
 * Full Web-aligned single / 2x2 pinwheel group avatar with optional `0.85s` orbiting blue
 * running halo (`ModelAvatar.vue`, `AgentAvatar.vue`, `ConversationSidebarItem.vue`).
 */
@Composable
fun ModelAvatar(
    entries: kotlin.collections.List<AvatarEntry>,
    isDark: Boolean,
    modifier: Modifier = Modifier,
    avatarSize: AvatarSize = AvatarSize.List,
    diameterOverride: Dp? = null,
    agentState: AgentSymbolState = AgentSymbolState.REST,
    showRunningHalo: Boolean = false,
    reducedMotion: Boolean = false,
    accentColor: Color = if (isDark) Color(0xFFB39DFF) else Color(0xFF6E56CF),
    accentFillColor: Color = if (isDark) Color(0x24B39DFF) else Color(0x146E56CF),
    fill1Color: Color = if (isDark) Color(0x14FFFFFF) else Color(0x0D000000),
    plateColor: Color = if (isDark) Color(0xFF1F1F23) else Color(0xFFFCFCFD),
    lampRunColor: Color = Color(0xFF3B82F6),
) {
    val box = diameterOverride ?: avatarSize.diameter
    val targetScale = if (showRunningHalo) avatarSize.haloScale else 1f
    val innerScale by animateFloatAsState(
        targetValue = targetScale,
        animationSpec = if (reducedMotion) spring(stiffness = 10_000f) else spring(dampingRatio = 1f, stiffness = 400f),
        label = "avatarRunningScale",
    )

    Box(modifier = modifier.size(box), contentAlignment = Alignment.Center) {
        if (showRunningHalo) {
            OrbitingRunningHalo(
                diameter = box,
                ringWidth = avatarSize.haloRingWidth,
                lampRunColor = lampRunColor,
                reducedMotion = reducedMotion,
            )
        }

        Box(
            modifier = Modifier
                .size(box)
                .graphicsLayer {
                    scaleX = innerScale
                    scaleY = innerScale
                },
            contentAlignment = Alignment.Center,
        ) {
            when {
                entries.isEmpty() -> Box(
                    modifier = Modifier.size(box).background(color = accentFillColor, shape = CircleShape),
                    contentAlignment = Alignment.Center,
                ) {
                    MochyConversationIcon(tint = accentColor, size = avatarSize.bubbleSize)
                }
                entries.size == 1 -> SingleAvatarBody(
                    entry = entries[0], box = box, avatarSize = avatarSize, isDark = isDark,
                    agentState = agentState, counterBadgeScale = if (innerScale > 0.01f) 1f / innerScale else 1f,
                    reducedMotion = reducedMotion, accentColor = accentColor,
                    accentFillColor = accentFillColor, plateColor = plateColor,
                )
                else -> PinwheelGroupBody(
                    cells = entries.take(4), box = box, avatarSize = avatarSize, isDark = isDark,
                    reducedMotion = reducedMotion, accentColor = accentColor,
                    fill1Color = fill1Color, plateColor = plateColor,
                )
            }
        }
    }
}

@Composable
private fun SingleAvatarBody(
    entry: AvatarEntry,
    box: Dp,
    avatarSize: AvatarSize,
    isDark: Boolean,
    agentState: AgentSymbolState,
    counterBadgeScale: Float,
    reducedMotion: Boolean,
    accentColor: Color,
    accentFillColor: Color,
    plateColor: Color,
) {
    val vendor = remember(entry.modelId, entry.displayName) { resolveEntryVendor(entry) }
    val isBareAgent = entry.kind == AvatarEntry.Kind.AGENT && vendor == null && entry.modelId.isNullOrBlank()

    Box(modifier = Modifier.size(box), contentAlignment = Alignment.Center) {
        when {
            vendor != null -> BrandMark(vendor = vendor, isDark = isDark, size = box, isTile = false)
            isBareAgent -> Box(
                modifier = Modifier.size(box).background(accentFillColor, CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                AgentSymbol(
                    tint = accentColor.copy(alpha = 0.8f),
                    size = avatarSize.bareSymbolSize,
                    state = agentState,
                    reducedMotion = reducedMotion,
                )
            }
            else -> DeterministicInitialBadge(
                seed = entry.modelId ?: entry.displayName.orEmpty(),
                labelSource = entry.displayName ?: entry.modelId.orEmpty(),
                diameter = box,
                isDark = isDark,
            )
        }

        if (entry.kind == AvatarEntry.Kind.AGENT && !isBareAgent) {
            val yOff = if (avatarSize == AvatarSize.List || avatarSize == AvatarSize.Hero) 3.dp else 2.dp
            Box(
                modifier = Modifier
                    .align(Alignment.BottomEnd)
                    .offset(x = 3.dp, y = yOff)
                    .graphicsLayer {
                        scaleX = counterBadgeScale
                        scaleY = counterBadgeScale
                    }
                    .size(avatarSize.markDiameter)
                    .background(plateColor, CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                AgentSymbol(
                    tint = accentColor.copy(alpha = 0.85f),
                    size = avatarSize.markSymbolSize,
                    state = agentState,
                    reducedMotion = reducedMotion,
                )
            }
        }
    }
}

@Composable
private fun PinwheelGroupBody(
    cells: kotlin.collections.List<AvatarEntry>,
    box: Dp,
    avatarSize: AvatarSize,
    isDark: Boolean,
    reducedMotion: Boolean,
    accentColor: Color,
    fill1Color: Color,
    plateColor: Color,
) {
    val cellSize = box * (5f / 8f)
    val shift = box * (3f / 16f)
    val yShift = if (cells.size == 2) 0.dp else shift
    val showCellMark = avatarSize == AvatarSize.List || avatarSize == AvatarSize.Hero
    val cornerShape = RoundedCornerShape(cellSize * 0.5f)
    val offsets = listOf(
        Triple(-shift, -yShift, 1f),
        Triple(shift, -yShift, 2f),
        Triple(-shift, yShift, 4f),
        Triple(shift, yShift, 3f),
    )

    Box(
        modifier = Modifier.size(box).clip(cornerShape).background(fill1Color, cornerShape),
        contentAlignment = Alignment.Center,
    ) {
        cells.forEachIndexed { idx, entry ->
            val (dx, dy, z) = offsets[idx]
            val vendor = resolveEntryVendor(entry)
            val isBareAgent = entry.kind == AvatarEntry.Kind.AGENT && vendor == null && entry.modelId.isNullOrBlank()
            Box(
                modifier = Modifier.zIndex(z).offset(x = dx, y = dy).size(cellSize),
                contentAlignment = Alignment.Center,
            ) {
                when {
                    vendor != null -> BrandMark(vendor = vendor, isDark = isDark, size = cellSize, isTile = false)
                    isBareAgent -> Box(
                        modifier = Modifier.size(cellSize).background(fill1Color, CircleShape),
                        contentAlignment = Alignment.Center,
                    ) {
                        AgentSymbol(tint = accentColor.copy(alpha = 0.75f), size = 10.dp, reducedMotion = reducedMotion)
                    }
                    else -> DeterministicInitialBadge(
                        seed = entry.modelId ?: entry.displayName.orEmpty(),
                        labelSource = entry.displayName ?: entry.modelId.orEmpty(),
                        diameter = cellSize,
                        isDark = isDark,
                    )
                }
                if (showCellMark && entry.kind == AvatarEntry.Kind.AGENT && !isBareAgent) {
                    Box(
                        modifier = Modifier
                            .align(Alignment.BottomEnd)
                            .offset(x = 1.5.dp, y = 1.5.dp)
                            .size(10.dp)
                            .background(plateColor, CircleShape),
                        contentAlignment = Alignment.Center,
                    ) {
                        AgentSymbol(tint = accentColor.copy(alpha = 0.85f), size = 7.dp, reducedMotion = reducedMotion)
                    }
                }
            }
        }
    }
}

@Composable
private fun DeterministicInitialBadge(
    seed: String,
    labelSource: String,
    diameter: Dp,
    isDark: Boolean,
) {
    val badge = remember(seed, isDark) { ModelAvatarHasher.badgeColorsFor(seed, isDark) }
    val initial = remember(labelSource) { ModelAvatarHasher.initialFor(labelSource) }

    Box(
        modifier = Modifier
            .size(diameter)
            .background(badge.backgroundColor, CircleShape)
            .clearAndSetSemantics {},
        contentAlignment = Alignment.Center,
    ) {
        if (initial.isNotEmpty()) {
            BasicText(
                text = initial,
                maxLines = 1,
                style = TextStyle(
                    color = badge.foregroundColor,
                    fontSize = (diameter.value * 0.5f).sp,
                    lineHeight = (diameter.value * 0.5f).sp,
                    fontWeight = FontWeight.SemiBold,
                    fontFeatureSettings = "liga 0, clig 0, calt 0",
                ),
            )
        }
    }
}

private fun resolveEntryVendor(entry: AvatarEntry): ModelVendor? {
    if (!entry.modelId.isNullOrBlank()) {
        ModelIconResolver.resolveModel(entry.modelId)?.let { return it }
    }
    if (!entry.displayName.isNullOrBlank()) {
        ModelIconResolver.resolveModel(entry.displayName)?.let { return it }
    }
    return null
}
