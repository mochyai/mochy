package com.mochy.android.features.environments

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.PortPreviewEntry
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.shared.navigation.MochyPageHeader
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * Port previews list with port badges, title/URL rows, create preview sheet, revoke action,
 * ticket URL resolution, and external opening via [onOpenExternalUrl].
 */
@Composable
fun EnvironmentPortsTab(
    previews: List<PortPreviewEntry>,
    isLoading: Boolean,
    isSleeping: Boolean,
    isOffline: Boolean,
    onRefresh: () -> Unit,
    onCreatePreview: (port: Int, title: String, initialPath: String) -> Unit,
    onRevokePreview: (previewId: String) -> Unit,
    onResolveOpenUrl: suspend (previewId: String) -> String?,
    onOpenExternalUrl: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    var showCreateSheet by remember { mutableStateOf(false) }
    var openingPreviewId by remember { mutableStateOf<String?>(null) }
    var copiedPreviewId by remember { mutableStateOf<String?>(null) }
    var actionError by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(copiedPreviewId) {
        if (copiedPreviewId != null) {
            delay(1_800L)
            copiedPreviewId = null
        }
    }

    Box(modifier = modifier.fillMaxSize()) {
        Column(modifier = Modifier.fillMaxSize()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(
                    text = "活跃端口预览 (${previews.count { !it.expired }})",
                    style = MochyTheme.typography.captionMedium,
                    color = tokens.ink2,
                    modifier = Modifier.weight(1f),
                )
                MochyIconButton(
                    onClick = onRefresh,
                    contentDescription = "刷新端口预览",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.RefreshCw, tint = tokens.ink2, size = 16.dp)
                }
                MochyButton(
                    text = "暴露端口",
                    onClick = { showCreateSheet = true },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Sm,
                    enabled = !isSleeping && !isOffline,
                    leadingIcon = {
                        MochyHugeicon(name = MochyIconName.Plus, tint = tokens.ink, size = 14.dp)
                    },
                )
            }

            EnvironmentErrorBanner(message = actionError, onDismiss = { actionError = null })

            if (previews.isEmpty()) {
                val emptyText = when {
                    isOffline -> "电脑已离线，暂无法查看端口预览"
                    isSleeping -> "环境已休眠，唤醒后可暴露端口"
                    isLoading -> "正在加载端口预览…"
                    else -> "暂无端口预览，点击上方「暴露端口」创建临时入口"
                }
                EnvironmentCenteredStateCard(
                    icon = MochyIconName.Globe,
                    title = "端口预览",
                    body = emptyText,
                    modifier = Modifier.weight(1f),
                )
            } else {
                LazyColumn(
                    modifier = Modifier.fillMaxWidth().weight(1f),
                    contentPadding = PaddingValues(horizontal = 16.dp, vertical = 6.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    items(previews, key = { it.id }) { entry ->
                        PortPreviewCard(
                            entry = entry,
                            isOpening = openingPreviewId == entry.id,
                            isCopied = copiedPreviewId == entry.id,
                            onOpen = {
                                if (entry.expired) return@PortPreviewCard
                                actionError = null
                                openingPreviewId = entry.id
                                scope.launch {
                                    val url = onResolveOpenUrl(entry.id)
                                    openingPreviewId = null
                                    if (!url.isNullOrBlank()) onOpenExternalUrl(url)
                                    else actionError = "未能获取端口 ${entry.port} 的预览访问地址"
                                }
                            },
                            onCopy = {
                                if (entry.expired) return@PortPreviewCard
                                actionError = null
                                scope.launch {
                                    val url = onResolveOpenUrl(entry.id)
                                    if (!url.isNullOrBlank()) {
                                        val copied = MediaShareSaver.copyTextToClipboard(context, "Port Preview URL", url)
                                        if (copied.isSuccess) {
                                            copiedPreviewId = entry.id
                                        } else {
                                            actionError = copied.exceptionOrNull()?.message ?: "未能复制端口 ${entry.port} 的预览地址"
                                        }
                                    } else {
                                        actionError = "未能复制端口 ${entry.port} 的预览地址"
                                    }
                                }
                            },
                            onRevoke = { onRevokePreview(entry.id) },
                        )
                    }
                }
            }
        }

        CreatePortPreviewSheet(
            visible = showCreateSheet,
            onDismiss = { showCreateSheet = false },
            onCreate = { port, title, initialPath ->
                showCreateSheet = false
                onCreatePreview(port, title, initialPath)
            },
        )
    }
}

@Composable
private fun PortPreviewCard(
    entry: PortPreviewEntry,
    isOpening: Boolean,
    isCopied: Boolean,
    onOpen: () -> Unit,
    onCopy: () -> Unit,
    onRevoke: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val cardShape = RoundedCornerShape(MochyRadius.Lg)
    val surfaceModifier = if (entry.expired) {
        Modifier.clip(cardShape).border(width = 1.dp, color = tokens.line, shape = cardShape)
    } else {
        Modifier.clip(cardShape).background(tokens.fill1, cardShape)
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .then(surfaceModifier)
            .mochyClickable(
                enabled = !entry.expired && !isOpening,
                role = Role.Button,
                feedback = if (entry.expired) MochyPressFeedback.None else MochyPressFeedback.RaisedNeutralFill,
                shape = cardShape,
                onClick = onOpen,
            )
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            StatusLamp(state = if (entry.expired) StatusLampState.Offline else StatusLampState.Ok)
            MochyText(
                text = entry.title.ifBlank { "端口 ${entry.port}" },
                style = typography.bodyMedium,
                color = if (entry.expired) tokens.ink3 else tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            MochyBadge(
                text = entry.portPathChipLabel,
                variant = if (entry.expired) MochyBadgeVariant.Neutral else MochyBadgeVariant.Brand,
            )
        }

        MochyText(
            text = if (entry.expired) "预览入口已过期" else "目标端口 ${entry.portPathChipLabel}",
            style = typography.metaMono,
            color = tokens.ink3,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (!entry.expired) {
                MochyButton(
                    text = if (isCopied) "已复制" else "复制链接",
                    onClick = onCopy,
                    variant = MochyButtonVariant.Ghost,
                    size = MochyButtonSize.Sm,
                )
                MochyButton(
                    text = if (isOpening) "正在打开…" else "打开预览",
                    onClick = onOpen,
                    variant = MochyButtonVariant.Primary,
                    size = MochyButtonSize.Sm,
                    enabled = !isOpening,
                    trailingIcon = {
                        MochyHugeicon(name = MochyIconName.ArrowUpRight, tint = tokens.btnPrimaryFg, size = 14.dp)
                    },
                )
            }
            MochyButton(
                text = "停止",
                onClick = onRevoke,
                variant = MochyButtonVariant.GhostDanger,
                size = MochyButtonSize.Sm,
            )
        }
    }
}

@Composable
private fun CreatePortPreviewSheet(
    visible: Boolean,
    onDismiss: () -> Unit,
    onCreate: (port: Int, title: String, initialPath: String) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    var portInput by remember(visible) { mutableStateOf("") }
    var pathInput by remember(visible) { mutableStateOf("/") }
    var titleInput by remember(visible) { mutableStateOf("") }
    var validationError by remember(visible) { mutableStateOf<String?>(null) }

    MochySheetScaffold(visible = visible, onDismissRequest = onDismiss, sheetTitle = "暴露端口预览") {
        MochyPageHeader(
            title = "暴露端口预览",
            applyStatusBarPadding = false,
            actions = {
                MochyButton(text = "取消", onClick = onDismiss, variant = MochyButtonVariant.Ghost, size = MochyButtonSize.Sm)
            },
        )
        Column(
            modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            MochySurfaceInput(
                value = portInput,
                onValueChange = {
                    portInput = it.filter(Char::isDigit).take(5)
                    validationError = null
                },
                placeholder = "端口号 (1–65535，例如 3000)",
                textStyle = typography.code,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number, imeAction = ImeAction.Next),
            )
            MochySurfaceInput(
                value = pathInput,
                onValueChange = {
                    pathInput = it
                    validationError = null
                },
                placeholder = "初始路径（例如 /）",
                textStyle = typography.code,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Next),
            )
            MochySurfaceInput(
                value = titleInput,
                onValueChange = { titleInput = it.take(64) },
                placeholder = "标题（可选）",
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
            )
            if (!validationError.isNullOrBlank()) {
                MochyText(text = validationError.orEmpty(), style = typography.caption, color = tokens.dangerInk)
            }
            MochyButton(
                text = "创建端口预览",
                onClick = {
                    val parsedPort = portInput.toIntOrNull()
                    val normalizedPath = pathInput.trim().ifBlank { "/" }
                    when {
                        parsedPort == null || parsedPort !in 1..65535 ->
                            validationError = "请输入 1 到 65535 之间的有效端口号"
                        !normalizedPath.startsWith("/") ->
                            validationError = "初始路径必须以 / 开头"
                        else -> onCreate(parsedPort, titleInput.trim(), normalizedPath)
                    }
                },
                variant = MochyButtonVariant.Primary,
                size = MochyButtonSize.Large,
                fullWidth = true,
            )
        }
    }
}
