package com.mochy.android.app

import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEvent
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isAltPressed
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.type
import com.mochy.android.designsystem.tokens.MochyImeComposingReporter
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics
import com.mochy.android.shared.navigation.AppDockTab
import java.util.concurrent.ConcurrentHashMap

/**
 * Tracks active IME composition across all mounted text inputs (`ComposerBar`, `MochyInputDialog`,
 * etc.) by source identity so root key dispatch never cancels CJK composition or dismisses
 * underlying modals/inspectors.
 */
internal class MochyImeComposingTracker : MochyImeComposingReporter {
    private val activeSources = ConcurrentHashMap<Any, Boolean>()
    private val composingState = mutableStateOf(false)

    val isAnyComposing: Boolean
        get() = composingState.value

    override fun reportComposing(sourceKey: Any, isComposing: Boolean) {
        if (isComposing) {
            activeSources[sourceKey] = true
        } else {
            activeSources.remove(sourceKey)
        }
        val next = activeSources.isNotEmpty()
        if (composingState.value != next) {
            composingState.value = next
        }
    }

    fun clear() {
        activeSources.clear()
        if (composingState.value) {
            composingState.value = false
        }
    }
}

/**
 * Common root key dispatcher installed above Compact, Regular, and Layer-3 overlays:
 * - Returns `false` during active CJK IME composition so Escape and modifier shortcuts never
 *   interrupt composition or dismiss dialogs/inspectors underneath.
 * - Routes `Key.Escape` through [AppNavigationState.dispatchEscape] everywhere (Compact, Regular,
 *   root modals, lightbox, full-screen previews, sidebar dialogs, secondary tabs, inspectors).
 * - Gates Regular navigation shortcuts (`Ctrl/Meta + N/F/1..4/,/Shift+S`) on
 *   `metrics.isRegularShell && !hasBlockingModal && !isAnyImeComposing`.
 */
internal fun handleRootKeyEvent(
    event: KeyEvent,
    container: AppContainer,
    metrics: AdaptiveLayoutMetrics,
    navState: AppNavigationSnapshot,
    presentation: WorkspaceOverlayPresentation = resolveWorkspaceOverlayPresentation(metrics, navState),
    tabs: List<AppDockTab>,
    capabilities: DeploymentCapabilities?,
    hasBlockingModal: Boolean,
    isAnyImeComposing: Boolean = false,
    onRequestProtectedNavigation: (() -> Unit) -> Unit = { it() },
): Boolean {
    if (event.type != KeyEventType.KeyDown) return false
    if (event.nativeKeyEvent.repeatCount > 0) return false
    if (event.isAltPressed) return false
    if (isAnyImeComposing) return false

    if (event.key == Key.Escape) {
        return container.navigationState.dispatchEscape(
            metrics = metrics,
            presentation = presentation,
            activeTab = navState.selectedTab,
            isImeComposing = false,
        )
    }
    if (!metrics.isRegularShell || hasBlockingModal) return false
    if (!event.isCtrlPressed && !event.isMetaPressed) return false
    return when (event.key) {
        Key.N -> if (!event.isShiftPressed) {
            onRequestProtectedNavigation {
                container.openNewDraft()
                if (metrics.prefersOverlayMasterWhenExpanded) {
                    container.navigationState.setMasterOverlayOpen(AppDockTab.MESSAGES, false)
                }
            }
            true
        } else {
            false
        }
        Key.S -> if (event.isShiftPressed) {
            container.navigationState.toggleMaster(
                tab = navState.selectedTab,
                prefersOverlayMaster = metrics.prefersOverlayMasterWhenExpanded,
            )
            true
        } else {
            false
        }
        Key.F -> if (!event.isShiftPressed) {
            onRequestProtectedNavigation {
                if (navState.selectedTab != AppDockTab.MESSAGES) {
                    container.navigationState.selectTab(AppDockTab.MESSAGES, capabilities)
                }
                if (metrics.prefersOverlayMasterWhenExpanded) {
                    container.navigationState.setMasterOverlayOpen(AppDockTab.MESSAGES, true)
                } else {
                    container.navigationState.setMasterCollapsed(AppDockTab.MESSAGES, false)
                }
                container.navigationState.requestSearchFocus()
            }
            true
        } else {
            false
        }
        Key.Comma -> if (!event.isShiftPressed && AppDockTab.SETTINGS in tabs) {
            if (navState.selectedTab != AppDockTab.SETTINGS) {
                onRequestProtectedNavigation {
                    container.navigationState.selectTab(AppDockTab.SETTINGS, capabilities)
                }
            }
            true
        } else {
            false
        }
        Key.One -> if (!event.isShiftPressed) selectDestination(container, navState, tabs, AppDockTab.MESSAGES, capabilities, onRequestProtectedNavigation) else false
        Key.Two -> if (!event.isShiftPressed) selectDestination(container, navState, tabs, AppDockTab.CLOUD_SPACE, capabilities, onRequestProtectedNavigation) else false
        Key.Three -> if (!event.isShiftPressed) selectDestination(container, navState, tabs, AppDockTab.ENVIRONMENTS, capabilities, onRequestProtectedNavigation) else false
        Key.Four -> if (!event.isShiftPressed) selectDestination(container, navState, tabs, AppDockTab.SETTINGS, capabilities, onRequestProtectedNavigation) else false
        else -> false
    }
}

private fun selectDestination(
    container: AppContainer,
    navState: AppNavigationSnapshot,
    tabs: List<AppDockTab>,
    target: AppDockTab,
    capabilities: DeploymentCapabilities?,
    onRequestProtectedNavigation: (() -> Unit) -> Unit,
): Boolean {
    if (target !in tabs) return false
    if (navState.selectedTab != target) {
        onRequestProtectedNavigation {
            container.navigationState.selectTab(target, capabilities)
        }
    }
    return true
}
