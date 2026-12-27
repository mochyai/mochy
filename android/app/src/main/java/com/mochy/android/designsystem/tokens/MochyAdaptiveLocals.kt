package com.mochy.android.designsystem.tokens

import androidx.compose.runtime.ProvidableCompositionLocal
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.staticCompositionLocalOf
import com.mochy.android.domain.layout.AdaptiveLayoutCalculator
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics

/**
 * Provides the active viewport's [AdaptiveLayoutMetrics] down the Compose tree so shells,
 * chat layouts, and overlays respond to foldable posture and freeform resizing uniformly.
 */
val LocalMochyAdaptiveMetrics: ProvidableCompositionLocal<AdaptiveLayoutMetrics> =
    staticCompositionLocalOf { AdaptiveLayoutCalculator.COMPACT_DEFAULT }

/**
 * Canonical visual Z-order priorities for the unified Escape registry. Higher priority runs
 * first; equal priorities unwind in LIFO registration order.
 */
object EscapePriority {
    const val ROOT_MODAL: Int = 700
    const val MESSAGE_MENU: Int = 650
    const val MODAL_DIALOG: Int = 600
    const val FULL_SCREEN_OVERLAY: Int = 550
    const val SHEET: Int = 450
    const val OVERLAY_MASTER_SEARCH: Int = 435
    const val OVERLAY_MASTER: Int = 430
    const val MAP_DETAIL: Int = 420
    const val MAP_OVERVIEW: Int = 400
    const val DOCKED_INSPECTOR: Int = 200
    const val SEARCH_OR_SELECTION: Int = 150
}

/**
 * Synchronous Escape handler registrar provided at the root shell (and narrowed per tab for
 * tab-scoped layers) so dialogs, sheets, menus, inspectors, and overlay masters unwind in
 * exact visual Z-order.
 */
fun interface MochyEscapeRegistrar {
    fun register(priority: Int, handler: () -> Boolean): () -> Unit
}

val LocalMochyEscapeRegistrar: ProvidableCompositionLocal<MochyEscapeRegistrar?> =
    staticCompositionLocalOf { null }

/**
 * Reports active IME composition state from focused text inputs (`ComposerBar`,
 * `MochyInputDialog`, etc.) to the root key dispatcher so `Key.Escape` and hardware shortcuts
 * never cancel active CJK composition or dismiss dialogs underneath.
 */
fun interface MochyImeComposingReporter {
    fun reportComposing(sourceKey: Any, isComposing: Boolean)
}

val LocalMochyImeComposingReporter: ProvidableCompositionLocal<MochyImeComposingReporter?> =
    staticCompositionLocalOf { null }

/**
 * Reactive flag reflecting whether any mounted text input currently holds active IME composition,
 * allowing dialogs, sheets, and shortcut handlers to avoid interrupting CJK composition.
 */
val LocalMochyIsImeComposing: ProvidableCompositionLocal<Boolean> =
    compositionLocalOf { false }

/**
 * Reactive flag provided as `true` inside a Regular split layout's detail pane whenever an overlay
 * master drawer is open above it so underlying detail shortcuts and focus handlers stay contained.
 */
val LocalMochyIsCoveredByOverlayMaster: ProvidableCompositionLocal<Boolean> =
    compositionLocalOf { false }
