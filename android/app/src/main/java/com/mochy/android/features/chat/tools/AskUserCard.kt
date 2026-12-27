package com.mochy.android.features.chat.tools

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.PendingQuestion
import com.mochy.android.domain.chat.QuestionLifecycleStatus
import com.mochy.android.domain.chat.QuestionOption
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.markdown.MochyCodeBlockWell

private const val MAX_CUSTOM_ANSWER_LENGTH: Int = 2000

/**
 * Interactive [PendingQuestion] card supporting single-choice pills, multi-choice checkboxes,
 * optional custom free-text [MochySurfaceInput], [MochyButtonVariant.Primary] submission,
 * presence-lease engagement callbacks (`10s` lease), and read-only terminal states.
 */
@Composable
fun AskUserCard(
    question: PendingQuestion,
    onSubmitAnswer: (questionId: String, selectedOptionIds: List<String>, customAnswer: String?) -> Unit,
    onQuestionEngaged: (String) -> Unit,
    modifier: Modifier = Modifier,
    isSubmitting: Boolean = false,
    submitError: String? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current

    var selectedIds by remember(question.questionId) {
        mutableStateOf(question.answeredOptionIds)
    }
    var customText by rememberSaveable(question.questionId) {
        mutableStateOf(question.customAnswer.orEmpty())
    }

    val effectiveSelectedIds = if (question.isPending) selectedIds else question.answeredOptionIds
    val effectiveCustomText = if (question.isPending) customText else question.customAnswer.orEmpty()
    val canSubmit = question.isPending && !isSubmitting &&
        (effectiveSelectedIds.isNotEmpty() || (question.allowCustomText && effectiveCustomText.isNotBlank()))

    val isDimmedTerminal = question.status == QuestionLifecycleStatus.CANCELLED ||
        question.status == QuestionLifecycleStatus.SUPERSEDED
    val cardShape = RoundedCornerShape(MochyRadius.Lg)

    fun submitNow() {
        if (!canSubmit) return
        tactile?.trigger(TactileBoundary.SEND_LANDING)
        onSubmitAnswer(
            question.questionId,
            effectiveSelectedIds,
            effectiveCustomText.trim().takeIf { it.isNotEmpty() },
        )
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .graphicsLayer { alpha = if (isDimmedTerminal) 0.70f else 1f }
            .clip(cardShape)
            .background(tokens.surfaceSubtle, cardShape)
            .border(width = 1.dp, color = tokens.line, shape = cardShape)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(name = MochyIconName.MessageQuestion, tint = tokens.accent, size = 14.dp)
            if (!question.header.isNullOrBlank()) {
                MochyBadge(text = question.header, variant = MochyBadgeVariant.Brand)
            } else {
                MochyText(text = "向你提问", style = typography.captionMedium, color = tokens.ink2)
            }
            if (question.allowMultiple) {
                MochyText(text = "可多选", style = typography.meta, color = tokens.ink3)
            }
            Box(modifier = Modifier.weight(1f))
            if (!question.isPending) AskUserStatusBadge(status = question.status)
        }

        MochyText(text = question.prompt, style = typography.bodyMedium, color = tokens.ink)

        if (question.options.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                question.options.forEach { option ->
                    val isSelected = option.id in effectiveSelectedIds || option.label in effectiveSelectedIds
                    AskUserOptionRow(
                        option = option,
                        selected = isSelected,
                        allowMultiple = question.allowMultiple,
                        enabled = question.isPending && !isSubmitting,
                        readOnlyUnselected = !question.isPending && !isSelected,
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onQuestionEngaged(question.questionId)
                            selectedIds = if (question.allowMultiple) {
                                if (option.id in selectedIds) selectedIds - option.id else selectedIds + option.id
                            } else {
                                customText = ""
                                listOf(option.id)
                            }
                        },
                    )
                }
            }
        }

        val showCustomInput = question.allowCustomText && (question.isPending || effectiveCustomText.isNotBlank())
        if (showCustomInput) {
            MochySurfaceInput(
                value = effectiveCustomText,
                onValueChange = { incoming ->
                    val clamped = incoming.take(MAX_CUSTOM_ANSWER_LENGTH)
                    onQuestionEngaged(question.questionId)
                    customText = clamped
                    if (!question.allowMultiple && clamped.isNotBlank()) {
                        selectedIds = emptyList()
                    }
                },
                placeholder = "其他，输入你的回答",
                enabled = question.isPending && !isSubmitting,
                readOnly = !question.isPending,
                singleLine = false,
                maxLines = 4,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                keyboardActions = KeyboardActions(onSend = { submitNow() }),
            )
        }

        if (!submitError.isNullOrBlank()) {
            MochyText(text = submitError, style = typography.caption, color = tokens.dangerInk)
        }

        if (question.isPending) {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                MochyButton(
                    text = if (isSubmitting) "提交中…" else "提交",
                    onClick = ::submitNow,
                    variant = MochyButtonVariant.Primary,
                    size = MochyButtonSize.Sm,
                    enabled = canSubmit,
                )
            }
        } else {
            val terminalCaption = when (question.status) {
                QuestionLifecycleStatus.ANSWERED -> "已回答"
                QuestionLifecycleStatus.TIMED_OUT -> "无人作答，模型已自行判断继续"
                QuestionLifecycleStatus.CANCELLED -> "已取消"
                QuestionLifecycleStatus.SUPERSEDED -> "你发送了新消息，此问题已关闭"
                QuestionLifecycleStatus.PENDING -> ""
            }
            if (terminalCaption.isNotEmpty()) {
                MochyText(text = terminalCaption, style = typography.meta, color = tokens.ink3)
            }
        }
    }
}

@Composable
private fun AskUserOptionRow(
    option: QuestionOption,
    selected: Boolean,
    allowMultiple: Boolean,
    enabled: Boolean,
    readOnlyUnselected: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Md)
    val bg = if (selected) tokens.accentFill1 else tokens.fill1

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .graphicsLayer { alpha = if (readOnlyUnselected) 0.60f else 1f }
            .clip(shape)
            .background(bg, shape)
            .let { mod ->
                if (selected) {
                    mod.border(width = 1.dp, color = tokens.accent.copy(alpha = 0.45f), shape = shape)
                } else {
                    mod
                }
            }
            .mochyClickable(
                enabled = enabled,
                feedback = MochyPressFeedback.None,
                shape = shape,
                onClick = onClick,
            )
            .padding(10.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.Top,
        ) {
            OptionSelectionIndicator(
                selected = selected,
                allowMultiple = allowMultiple,
                modifier = Modifier.padding(top = 2.dp),
            )
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                MochyText(
                    text = option.label,
                    style = typography.captionMedium,
                    color = if (selected) tokens.accentInk else tokens.ink,
                )
                if (option.description.isNotBlank()) {
                    MochyText(
                        text = option.description,
                        style = typography.meta,
                        color = tokens.ink3,
                    )
                }
            }
        }

        if (selected && !option.preview.isNullOrBlank()) {
            MochyCodeBlockWell(
                code = option.preview,
                showHeader = false,
                modifier = Modifier.heightIn(max = 240.dp),
            )
        }
    }
}

@Composable
private fun OptionSelectionIndicator(
    selected: Boolean,
    allowMultiple: Boolean,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    Canvas(modifier = modifier.size(14.dp)) {
        val strokePx = 1.4.dp.toPx()
        if (allowMultiple) {
            val radius = CornerRadius(3.dp.toPx(), 3.dp.toPx())
            if (selected) {
                drawRoundRect(color = tokens.accent, cornerRadius = radius)
                val check = Path().apply {
                    moveTo(size.width * 0.24f, size.height * 0.52f)
                    lineTo(size.width * 0.44f, size.height * 0.72f)
                    lineTo(size.width * 0.76f, size.height * 0.30f)
                }
                drawPath(
                    path = check,
                    color = tokens.onAccent,
                    style = Stroke(width = 1.6.dp.toPx(), cap = StrokeCap.Round, join = StrokeJoin.Round),
                )
            } else {
                drawRoundRect(
                    color = tokens.lineStrong,
                    topLeft = Offset(strokePx / 2f, strokePx / 2f),
                    size = Size(size.width - strokePx, size.height - strokePx),
                    cornerRadius = radius,
                    style = Stroke(width = strokePx),
                )
            }
        } else {
            val center = Offset(size.width / 2f, size.height / 2f)
            val outerR = (size.minDimension - strokePx) / 2f
            drawCircle(
                color = if (selected) tokens.accent else tokens.lineStrong,
                radius = outerR,
                center = center,
                style = Stroke(width = strokePx),
            )
            if (selected) {
                drawCircle(
                    color = tokens.accent,
                    radius = outerR * 0.52f,
                    center = center,
                )
            }
        }
    }
}

@Composable
private fun AskUserStatusBadge(status: QuestionLifecycleStatus) {
    val (label, variant) = when (status) {
        QuestionLifecycleStatus.ANSWERED -> "已回答" to MochyBadgeVariant.Ok
        QuestionLifecycleStatus.TIMED_OUT -> "已跳过" to MochyBadgeVariant.Warn
        QuestionLifecycleStatus.CANCELLED -> "已取消" to MochyBadgeVariant.Neutral
        QuestionLifecycleStatus.SUPERSEDED -> "已关闭" to MochyBadgeVariant.Neutral
        QuestionLifecycleStatus.PENDING -> "待回答" to MochyBadgeVariant.Brand
    }
    MochyBadge(text = label, variant = variant)
}
