package com.mochy.android.features.chat.transcript

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyChip
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyCheckSquareIcon
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.ProvidePromotedQuietInk
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.SiblingForkIndex
import com.mochy.android.domain.session.DisplayPreferences
import com.mochy.android.domain.session.ModelRoutePlan
import com.mochy.android.features.chat.tools.TranscriptToolSlotsColumn
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.markdown.MochyMarkdownText

private val USER_BUBBLE_SHAPE = RoundedCornerShape(MochyRadius.Lg, MochyRadius.Lg, MochyRadius.Sm, MochyRadius.Lg)
private val ASSISTANT_BUBBLE_SHAPE = RoundedCornerShape(
    topStart = MochyRadius.Sm,
    topEnd = MochyRadius.Lg,
    bottomEnd = MochyRadius.Lg,
    bottomStart = MochyRadius.Lg,
)
private val SHARE_SELECTION_ROW_SHAPE = RoundedCornerShape(MochyRadius.Lg)
private val FILE_CHIP_SHAPE = RoundedCornerShape(MochyRadius.Sm)

private data class PartitionedMessageParts(
    val thinkingParts: List<MessagePart.Thinking>,
    val toolUses: List<MessagePart.ToolUse>,
    val images: List<MessagePart.ImageAttachment>,
    val fileRefs: List<MessagePart.FileReference>,
    val combinedText: String,
    val hasLiveText: Boolean,
)

private fun partitionMessageParts(parts: List<MessagePart>): PartitionedMessageParts {
    val thinking = ArrayList<MessagePart.Thinking>()
    val text = ArrayList<MessagePart.Text>()
    val toolUses = ArrayList<MessagePart.ToolUse>()
    val images = ArrayList<MessagePart.ImageAttachment>()
    val fileRefs = ArrayList<MessagePart.FileReference>()
    var hasLiveText = false
    for (part in parts) {
        when (part) {
            is MessagePart.Thinking -> thinking.add(part)
            is MessagePart.Text -> {
                text.add(part)
                if (part.isLive) hasLiveText = true
            }
            is MessagePart.ToolUse -> toolUses.add(part)
            is MessagePart.ImageAttachment -> images.add(part)
            is MessagePart.FileReference -> fileRefs.add(part)
            else -> Unit
        }
    }
    val combinedText = when (text.size) {
        0 -> ""
        1 -> text[0].text.trim()
        else -> text.joinToString("\n\n") { it.text }.trim()
    }
    return PartitionedMessageParts(thinking, toolUses, images, fileRefs, combinedText, hasLiveText)
}

/**
 * Pixel-parity IM message bubble row:
 * - User: right-aligned `12.dp` corners with `4.dp` bottom-right tail (`tokens.bubbleUser`)
 * - Assistant: left-aligned `12.dp` corners with `4.dp` top-left opening (`tokens.bubbleAssistant`)
 * - Zero resting border, [MochyElevation.Bubble] cast shadow, and [ProvidePromotedQuietInk] scope
 * - `400ms` `4%` sink (`scale = 0.96f`) long-press gesture emitting [TactileBoundary.CONTEXT_MENU_LIFT]
 * - Pluggable [imageGroupSlot] so parent screens wire `ChatImagesGroup` without cross-subpackage imports
 */
@Composable
fun MessageBubbleRow(
    message: ChatMessage,
    preferences: DisplayPreferences,
    modifier: Modifier = Modifier,
    showSenderHeader: Boolean = false,
    isAgentMode: Boolean = true,
    isStreamingActive: Boolean = false,
    isTextSelectionActive: Boolean = false,
    shareSelectionMode: Boolean = false,
    isSelectedForShare: Boolean = false,
    siblingIndex: SiblingForkIndex? = null,
    toolOutputsByCallId: Map<String, MessagePart.ToolOutput> = emptyMap(),
    troubleRunPhase: RunPhase? = null,
    troubleErrorMessage: String? = null,
    troubleErrorCode: String? = null,
    routePlan: ModelRoutePlan? = null,
    onRetryMessage: ((ChatMessage) -> Unit)? = null,
    onContinueRun: (() -> Unit)? = null,
    onSwitchChannel: ((channelId: String) -> Unit)? = null,
    onToggleShareSelection: (String) -> Unit = {},
    onLongPressMenu: (ChatMessage, Offset) -> Unit = { _, _ -> },
    onLongPressMenuAnchored: ((ChatMessage, Offset, LayoutCoordinates?, Offset) -> Unit)? = null,
    onOpenToolSource: (MessagePart.ToolUse) -> Unit = {},
    onOpenFilePreview: (String) -> Unit = {},
    onOpenFromSession: ((String) -> Unit)? = null,
    onSelectBranch: (String) -> Unit = {},
    onLinkClick: (String) -> Unit = {},
    onCopyCode: ((String) -> Unit)? = null,
    imageGroupSlot: @Composable (List<MessagePart.ImageAttachment>) -> Unit = {},
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    val isUser = message.role == MessageRole.USER
    val partitioned = remember(message.parts) { partitionMessageParts(message.parts) }
    val thinkingParts = partitioned.thinkingParts
    val toolUses = partitioned.toolUses
    val images = partitioned.images
    val fileRefs = partitioned.fileRefs
    val hasLiveText = partitioned.hasLiveText
    val combinedText = partitioned.combinedText
    val hasBubbleBody = combinedText.isNotEmpty() || toolUses.isNotEmpty() || fileRefs.isNotEmpty()

    var isSunk by remember(message.id) { mutableStateOf(false) }
    var sinkOrigin by remember(message.id) { mutableStateOf(TransformOrigin.Center) }
    var bubbleCoords by remember { mutableStateOf<LayoutCoordinates?>(null) }

    val sinkScale by animateFloatAsState(
        targetValue = if (isSunk && !reducedMotion) MochyMotion.SINK_SCALE_MIN else 1f,
        animationSpec = if (isSunk) MochyMotion.sinkPress else MochyMotion.sinkRelease,
        label = "message_bubble_sink_scale",
    )

    val bubbleShape = if (isUser) USER_BUBBLE_SHAPE else ASSISTANT_BUBBLE_SHAPE
    val bubbleBg = if (isUser) tokens.bubbleUser else tokens.bubbleAssistant
    val compactSingleToolPadding = !isUser && combinedText.isEmpty() && fileRefs.isEmpty() &&
        toolUses.isNotEmpty() && preferences.toolCallCompact && !preferences.mergeToolCalls

    Row(
        modifier = modifier
            .fillMaxWidth()
            .let { mod ->
                if (shareSelectionMode) {
                    mod.mochyClickable(
                        feedback = MochyPressFeedback.NeutralFill,
                        shape = SHARE_SELECTION_ROW_SHAPE,
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onToggleShareSelection(message.id)
                        },
                    )
                } else {
                    mod
                }
            },
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.Top,
    ) {
        if (shareSelectionMode) {
            Box(
                modifier = Modifier
                    .padding(top = 8.dp)
                    .defaultMinSize(minWidth = 28.dp, minHeight = 28.dp),
                contentAlignment = Alignment.Center,
            ) {
                MochyCheckSquareIcon(
                    tint = if (isSelectedForShare) tokens.accent else tokens.ink3,
                    checked = isSelectedForShare,
                    size = 18.dp,
                    reducedMotion = reducedMotion,
                )
            }
        }

        Column(
            modifier = Modifier.weight(1f),
            horizontalAlignment = if (isUser) Alignment.End else Alignment.Start,
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            if (!isUser && showSenderHeader) {
                MessageSenderHeader(
                    message = message,
                    isAgentMode = isAgentMode,
                    showRunningHalo = isStreamingActive && preferences.conversationRunningHalo,
                )
            }

            if (isUser && images.isNotEmpty()) {
                imageGroupSlot(images)
            }

            if (!isUser && thinkingParts.isNotEmpty()) {
                thinkingParts.forEachIndexed { index, thinking ->
                    ThinkingBlock(
                        thinking = thinking,
                        stableKey = thinking.id.ifBlank { "${message.id}_thinking_$index" },
                        reasoningShowHeader = preferences.reasoningShowHeader,
                        autoCollapse = preferences.secondaryLongContentAutoCollapse,
                        onLinkClick = onLinkClick,
                        onCopyCode = onCopyCode,
                    )
                }
            }

            if (hasBubbleBody) {
                Box(
                    modifier = Modifier
                        .padding(start = if (isUser) 44.dp else 0.dp, end = if (isUser) 0.dp else 20.dp)
                        .widthIn(min = 44.dp)
                        .onGloballyPositioned { bubbleCoords = it }
                        .graphicsLayer {
                            transformOrigin = sinkOrigin
                            scaleX = sinkScale
                            scaleY = sinkScale
                        }
                        .messageLongPressSinkDetector(
                            key = message.id,
                            enabled = !shareSelectionMode && !isTextSelectionActive,
                            coordsProvider = { bubbleCoords },
                            onSinkChanged = { sunk, origin ->
                                sinkOrigin = origin
                                isSunk = sunk
                            },
                            onLongPressTriggered = { anchorInRoot ->
                                tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                                onLongPressMenu(message, anchorInRoot)
                            },
                            onLongPressAnchored = onLongPressMenuAnchored?.let { anchored ->
                                { anchorInRoot, localDownPos ->
                                    tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                                    anchored(message, anchorInRoot, bubbleCoords, localDownPos)
                                }
                            },
                        )
                        .mochyElevation(
                            tier = if (isSunk) MochyElevation.Contact else MochyElevation.Bubble,
                            shape = bubbleShape,
                        )
                        .clip(bubbleShape)
                        .background(bubbleBg, bubbleShape)
                        .padding(
                            horizontal = 16.dp,
                            vertical = if (compactSingleToolPadding) 4.dp else 8.dp,
                        ),
                ) {
                    ProvidePromotedQuietInk {
                        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            if (toolUses.isNotEmpty()) {
                                TranscriptToolSlotsColumn(
                                    toolUses = toolUses,
                                    outputsByCallId = toolOutputsByCallId,
                                    toolCallCompact = preferences.toolCallCompact,
                                    autoExpandStreamingTools = preferences.autoExpandStreamingTools,
                                    mergeConsecutiveFileTools = true,
                                    onOpenToolSource = onOpenToolSource,
                                    onOpenFilePreview = onOpenFilePreview,
                                    onCopyCode = onCopyCode,
                                )
                            }
                            if (combinedText.isNotEmpty()) {
                                BubbleTextBody(
                                    markdown = combinedText,
                                    isLive = hasLiveText,
                                    selectable = isTextSelectionActive,
                                    onLinkClick = onLinkClick,
                                    onCopyCode = onCopyCode,
                                )
                            }
                            if (fileRefs.isNotEmpty()) {
                                FileAttachmentChipsRow(fileRefs, onOpenFilePreview)
                            }
                        }
                    }
                }
            }

            if (!isUser && images.isNotEmpty()) {
                imageGroupSlot(images)
            }

            if (!isUser && !shareSelectionMode && troubleRunPhase != null) {
                RunTroubleRow(
                    runPhase = troubleRunPhase,
                    errorMessage = troubleErrorMessage,
                    errorCode = troubleErrorCode,
                    routePlan = routePlan,
                    onRetryMessage = onRetryMessage?.let { retry -> { retry(message) } },
                    onContinueRun = onContinueRun,
                    onSwitchChannel = onSwitchChannel,
                )
            }

            val fromSession = message.fromSessionId
            if (!fromSession.isNullOrBlank() && onOpenFromSession != null) {
                MochyTextLink(text = "来自会话 $fromSession", onClick = { onOpenFromSession(fromSession) })
            }

            if (siblingIndex != null && siblingIndex.totalSiblings > 1 && !shareSelectionMode) {
                BranchSwitcherRow(
                    siblingIndex = siblingIndex,
                    isUser = isUser,
                    enabled = !isStreamingActive,
                    onSelectBranch = onSelectBranch,
                )
            }
        }
    }
}

@Composable
private fun BubbleTextBody(
    markdown: String,
    isLive: Boolean,
    selectable: Boolean,
    onLinkClick: (String) -> Unit,
    onCopyCode: ((String) -> Unit)?,
) {
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        if (selectable) {
            SelectionContainer {
                MochyMarkdownText(markdown = markdown, onLinkClick = onLinkClick, onCopyCode = onCopyCode)
            }
        } else {
            MochyMarkdownText(markdown = markdown, onLinkClick = onLinkClick, onCopyCode = onCopyCode)
        }
        if (isLive) StreamCursorOverlay(isLive = true)
    }
}

@Composable
private fun FileAttachmentChipsRow(
    fileRefs: List<MessagePart.FileReference>,
    onOpenFilePreview: (String) -> Unit,
) {
    val tokens = MochyTheme.tokens
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        fileRefs.forEach { ref ->
            MochyChip(
                text = if (ref.deleted) "${ref.name}（已删除）" else ref.name,
                leadingIcon = {
                    MochyHugeicon(
                        name = if (ref.deleted) MochyIconName.FileQuestion else MochyIconName.FileText,
                        tint = tokens.ink2,
                        size = 12.dp,
                    )
                },
                modifier = if (!ref.deleted) {
                    Modifier.mochyClickable(
                        feedback = MochyPressFeedback.NeutralFill,
                        shape = FILE_CHIP_SHAPE,
                        onClick = { onOpenFilePreview(ref.path) },
                    )
                } else {
                    Modifier
                },
            )
        }
    }
}
