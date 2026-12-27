package com.mochy.android.features.settings

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.AccentPreset
import com.mochy.android.designsystem.tokens.AccentSelection
import com.mochy.android.designsystem.tokens.MochyPalette
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.LightStyle
import com.mochy.android.domain.session.SessionPanelLayout
import com.mochy.android.domain.session.ThemeMode
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.stores.PreferencesStore

/**
 * Section 2 — Theme mode, light window style, the 9 canonical Web OKLCH accent presets,
 * live chat bubble preview card, and mobile display switches.
 *
 * Unapproved custom OKLCH hue picker UI is hidden (`docs/mobile-design-system.md` §1.1);
 * `AccentSelection.Custom` and `customAccentHex` remain in the data model for wire pass-through.
 * Desktop-only dead toggles (`conversationPeek`, `fileInspectorStyle`) are omitted from UI
 * while remaining intact in `DisplayPreferences` JSON storage.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun AppearanceDisplayPage(
    preferencesStore: PreferencesStore,
    modifier: Modifier = Modifier,
) {
    val prefsState by preferencesStore.state.collectAsStateWithLifecycle()
    val display = prefsState.display
    val tokens = MochyTheme.tokens
    val tactile = LocalTactileEngine.current

    val currentSelection = remember(display.accentPresetId, display.customAccentHex) {
        if (!display.customAccentHex.isNullOrBlank()) {
            AccentSelection.parseStored(display.customAccentHex)
        } else {
            AccentSelection.parseStored(display.accentPresetId)
        }
    }

    Box(modifier = modifier.fillMaxSize()) {
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 112.dp),
            verticalArrangement = Arrangement.spacedBy(24.dp),
        ) {
            item(key = "preview") { LiveBubblePreviewCard() }

            item(key = "appearance_group") {
                MochySettingsGroup(title = "外观") {
                    MochySettingsPillRow(
                        title = "主题",
                        options = listOf(
                            MochyPillOption(
                                value = ThemeMode.LIGHT,
                                label = "浅色",
                                leadingIcon = { MochyHugeicon(MochyIconName.Sun, tokens.ink2, size = 14.dp) },
                            ),
                            MochyPillOption(
                                value = ThemeMode.DARK,
                                label = "深色",
                                leadingIcon = { MochyHugeicon(MochyIconName.Moon, tokens.ink2, size = 14.dp) },
                            ),
                            MochyPillOption(
                                value = ThemeMode.SYSTEM,
                                label = "跟随系统",
                                leadingIcon = { MochyHugeicon(MochyIconName.Monitor, tokens.ink2, size = 14.dp) },
                            ),
                        ),
                        selectedValue = display.themeMode,
                        onSelect = { mode -> preferencesStore.updateDisplay { it.copy(themeMode = mode) } },
                    )

                    Column(
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 8.dp),
                        verticalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            MochyText(text = "主题色", style = MochyTheme.typography.body, color = tokens.ink)
                            MochyText(
                                text = currentSelection.labelZh,
                                style = MochyTheme.typography.caption,
                                color = tokens.accentInk,
                            )
                        }

                        FlowRow(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            AccentPreset.entries.forEach { preset ->
                                val derived = remember(preset, tokens.isDark, display.lightStyle) {
                                    MochyPalette.derive(
                                        preset = preset,
                                        isDark = tokens.isDark,
                                        lightStyle = display.lightStyle,
                                    )
                                }
                                val selected = display.customAccentHex.isNullOrBlank() &&
                                    display.accentPresetId == preset.id
                                AccentSwatchButton(
                                    label = preset.labelZh,
                                    swatchColor = derived.accent,
                                    selected = selected,
                                    onClick = {
                                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                        preferencesStore.updateDisplay {
                                            it.copy(accentPresetId = preset.id, customAccentHex = null)
                                        }
                                    },
                                )
                            }
                        }
                    }

                    MochySettingsPillRow(
                        title = "浅色风格",
                        subtitle = "调整浅色画布与窗光的暖色衰减强度",
                        options = listOf(
                            MochyPillOption(LightStyle.CLEAR, "清透"),
                            MochyPillOption(LightStyle.CLASSIC, "经典"),
                        ),
                        selectedValue = display.lightStyle,
                        onSelect = { style -> preferencesStore.updateDisplay { it.copy(lightStyle = style) } },
                    )

                    MochySettingsSwitchRow(
                        title = "界面阴影",
                        subtitle = "关闭后隐藏悬浮卡外阴影，仅保留接触与凹槽层",
                        checked = display.showShadow,
                        onCheckedChange = { checked -> preferencesStore.updateDisplay { it.copy(showShadow = checked) } },
                    )
                }
            }

            item(key = "mobile_layout_group") {
                MochySettingsGroup(title = "移动界面与会话列表") {
                    MochySettingsPillRow(
                        title = "移动端样式",
                        options = listOf(MochyPillOption(true, "沉浸"), MochyPillOption(false, "卡片")),
                        selectedValue = display.immersiveChat,
                        onSelect = { immersive -> preferencesStore.updateDisplay { it.copy(immersiveChat = immersive) } },
                    )
                    MochySettingsPillRow(
                        title = "会话列表",
                        subtitle = "紧凑模式下，每项仅显示一行",
                        options = listOf(MochyPillOption(false, "标准"), MochyPillOption(true, "紧凑")),
                        selectedValue = display.conversationListCompact,
                        onSelect = { compact -> preferencesStore.updateDisplay { it.copy(conversationListCompact = compact) } },
                    )
                    MochySettingsPillRow(
                        title = "子任务会话",
                        subtitle = "由 Agent 启动的会话是否出现在会话列表",
                        options = listOf(MochyPillOption(false, "显示"), MochyPillOption(true, "隐藏")),
                        selectedValue = display.hideSubagentConversations,
                        onSelect = { hide -> preferencesStore.updateDisplay { it.copy(hideSubagentConversations = hide) } },
                    )
                    MochySettingsPillRow(
                        title = "运行状态样式",
                        subtitle = "会话运行时使用头像光圈或普通转圈提示",
                        options = listOf(MochyPillOption(true, "光圈"), MochyPillOption(false, "普通转圈")),
                        selectedValue = display.conversationRunningHalo,
                        onSelect = { halo -> preferencesStore.updateDisplay { it.copy(conversationRunningHalo = halo) } },
                    )
                    MochySettingsPillRow(
                        title = "会话面板样式",
                        subtitle = "右上角会话面板以磁贴浮层或侧栏抽屉打开",
                        options = listOf(
                            MochyPillOption(SessionPanelLayout.TILES, "磁贴"),
                            MochyPillOption(SessionPanelLayout.DRAWER, "侧栏"),
                        ),
                        selectedValue = display.sessionPanelLayout,
                        onSelect = { layout -> preferencesStore.updateDisplay { it.copy(sessionPanelLayout = layout) } },
                    )
                }
            }
        }
    }
}
