package com.mochy.android.features.settings

import android.content.ClipData
import android.content.ClipboardManager
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.BuildConfig
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.MochyPageHeader

/** All 9 Web-aligned Settings navigation sections. */
enum class SettingsSection(
    val titleZh: String,
    val subtitleZh: String,
    val icon: MochyIconName,
    val adminOnly: Boolean = false,
) {
    ACCOUNT("账户", "个人资料与服务器连接", MochyIconName.User),
    APPEARANCE("显示", "主题、色彩与界面样式", MochyIconName.Palette),
    GENERAL("功能", "消息阅读、路由与本设备反馈", MochyIconName.SlidersHorizontal),
    MODELS("模型", "目录、压缩阈值与思考档位", MochyIconName.Boxes),
    CHANNELS("渠道", "服务商配置、探测与优先级绑定", MochyIconName.Layers),
    AGENT("Agent", "预设、能力覆盖与记忆管理", MochyIconName.Zap),
    WEB_SEARCH("网页搜索", "搜索与抓取后端及密钥", MochyIconName.Globe2),
    DEVICES("我的设备", "已配对电脑与推送登记", MochyIconName.Laptop),
    USAGE("用量统计", "调用量、Token 与成本汇总", MochyIconName.BarChart3, adminOnly = true),
}

/**
 * Master section index for Settings with active-row neutral `selectedSurface` (`fill2`),
 * admin badge gating, and tappable diagnostic version footer.
 */
@Composable
internal fun SettingsMasterPane(
    sections: List<SettingsSection>,
    selectedSection: SettingsSection?,
    activeUserLabel: String,
    activeServerHost: String,
    isAdmin: Boolean,
    onSelectSection: (SettingsSection) -> Unit,
    onNavigateBack: (() -> Unit)?,
    modifier: Modifier = Modifier,
    isRegularSplit: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val context = LocalContext.current
    val tactile = LocalTactileEngine.current
    var copiedFooter by remember { mutableStateOf(false) }

    Column(modifier = modifier) {
        if (!isRegularSplit) {
            MochyPageHeader(
                title = "设置",
                onBack = onNavigateBack,
                applyStatusBarPadding = true,
            )
        }

        LazyColumn(
            modifier = Modifier.weight(1f),
            contentPadding = PaddingValues(start = 10.dp, end = 10.dp, top = 4.dp, bottom = 16.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            items(sections, key = { it.name }) { section ->
                val isSelected = section == selectedSection
                val rowShape = RoundedCornerShape(MochyRadius.Md)
                val subtitle = if (section == SettingsSection.ACCOUNT) {
                    listOf(activeUserLabel, activeServerHost)
                        .filter { it.isNotBlank() }
                        .joinToString(" · ")
                } else {
                    section.subtitleZh
                }

                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = 52.dp)
                        .let { mod ->
                            if (isSelected) {
                                mod.mochyElevation(MochyElevation.Elev0, rowShape)
                                    .clip(rowShape)
                                    .background(tokens.selectedSurface, rowShape)
                            } else {
                                mod
                            }
                        }
                        .mochyClickable(
                            feedback = MochyPressFeedback.NeutralFill,
                            shape = rowShape,
                            onClick = {
                                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                onSelectSection(section)
                            },
                        )
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyHugeicon(
                        name = section.icon,
                        tint = if (isSelected) tokens.accentInk else tokens.ink2,
                        size = 18.dp,
                    )
                    Column(
                        modifier = Modifier.weight(1f),
                        verticalArrangement = Arrangement.spacedBy(1.dp),
                    ) {
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            MochyText(
                                text = section.titleZh,
                                style = typography.bodyMedium,
                                color = if (isSelected) tokens.accentInk else tokens.ink,
                            )
                            if (section == SettingsSection.ACCOUNT && isAdmin) {
                                MochyBadge(text = "管理员", variant = MochyBadgeVariant.Brand)
                            }
                        }
                        MochyText(
                            text = subtitle,
                            style = typography.caption,
                            color = tokens.ink3,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    MochyHugeicon(name = MochyIconName.ChevronRight, tint = tokens.ink3, size = 15.dp)
                }
            }
        }

        Box(modifier = Modifier.fillMaxWidth().height(0.5.dp).background(tokens.edge))
        val footerText = remember(activeServerHost) {
            val host = activeServerHost.ifBlank { "未连接" }
            "v${BuildConfig.VERSION_NAME} (${BuildConfig.VERSION_CODE}) · $host"
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .let { if (isRegularSplit) it else it.windowInsetsPadding(WindowInsets.navigationBars) }
                .padding(bottom = if (isRegularSplit) 8.dp else 84.dp)
                .mochyClickable(
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = RoundedCornerShape(MochyRadius.Md),
                    onClick = {
                        val cm = context.getSystemService(ClipboardManager::class.java)
                        cm?.setPrimaryClip(ClipData.newPlainText("Mochy version", footerText))
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        copiedFooter = true
                    },
                )
                .padding(horizontal = 16.dp, vertical = 10.dp),
            contentAlignment = Alignment.Center,
        ) {
            MochyText(
                text = if (copiedFooter) "已复制诊断信息 · $footerText" else footerText,
                style = typography.metaMono,
                color = tokens.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}
