package com.mochy.android.designsystem.tokens

import com.mochy.android.domain.session.LightStyle
import com.mochy.android.domain.session.ThemeMode

import android.database.ContentObserver
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.ProvidableCompositionLocal
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalInspectionMode
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/**
 * 4px corner radius grid matching `web/src/assets/styles/tokens/design-tokens.css`.
 * Nested radius = outer radius - inset so concentric shells align without uneven gaps.
 */
object MochyRadius {
    /** `4.dp` — tags, badges, chips, checkboxes, bubble tail corner. */
    val Sm: Dp = 4.dp
    /** `8.dp` — buttons, inputs, menu rows, list rows, pill toggle track. */
    val Md: Dp = 8.dp
    /** `12.dp` — cards, tool cards, chat bubbles, anchored popovers. */
    val Lg: Dp = 12.dp
    /** `16.dp` — panels, composer card, centered modal dialogs. */
    val Xl: Dp = 16.dp
    /** `20.dp` — workspace plates & `8.dp`-inset floating mobile bottom sheets. */
    val Xxl: Dp = 20.dp
}

val LocalMochyTokens: ProvidableCompositionLocal<MochyTokens> = compositionLocalOf {
    MochyPalette.derive(
        preset = AccentPreset.DEFAULT,
        isDark = false,
        lightStyle = LightStyle.CLEAR,
        showShadow = true,
    )
}

val LocalMochyTypography: ProvidableCompositionLocal<MochyTypography> = staticCompositionLocalOf {
    MochyTypography.Default
}

val LocalReducedMotion: ProvidableCompositionLocal<Boolean> = compositionLocalOf { false }

val LocalReducedTransparency: ProvidableCompositionLocal<Boolean> = compositionLocalOf { false }

val LocalShowShadow: ProvidableCompositionLocal<Boolean> = compositionLocalOf { true }

val LocalMochyContentColor: ProvidableCompositionLocal<Color> = compositionLocalOf { Color.Unspecified }

@Composable
private fun rememberObservedBooleanSetting(
    uris: List<Uri>,
    reader: () -> Boolean,
): Boolean {
    if (LocalInspectionMode.current) return false
    val context = LocalContext.current
    val currentReader by rememberUpdatedState(reader)
    var value by remember(context, uris) { mutableStateOf(reader()) }

    DisposableEffect(context, uris) {
        val resolver = context.contentResolver
        val observer = object : ContentObserver(Handler(Looper.getMainLooper())) {
            override fun onChange(selfChange: Boolean) {
                value = currentReader()
            }
        }
        for (uri in uris) {
            resolver.registerContentObserver(uri, false, observer)
        }
        onDispose { resolver.unregisterContentObserver(observer) }
    }
    return value
}

/**
 * Reads and observes Android system `ANIMATOR_DURATION_SCALE == 0f` accessibility setting safely
 * so runtime toggles update animations dynamically.
 */
@Composable
fun rememberSystemReducedMotion(): Boolean {
    if (LocalInspectionMode.current) return false
    val context = LocalContext.current
    val uris = remember { listOfNotNull(Settings.Global.getUriFor(Settings.Global.ANIMATOR_DURATION_SCALE)) }
    return rememberObservedBooleanSetting(uris) {
        Settings.Global.getFloat(context.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) <= 0f
    }
}

/**
 * Reads and observes Android system reduced-transparency preference when exposed by the OS
 * (`accessibility_reduce_transparency` in `Settings.Global` / `Settings.Secure`), defaulting to `false`.
 */
@Composable
fun rememberSystemReducedTransparency(): Boolean {
    if (LocalInspectionMode.current) return false
    val context = LocalContext.current
    val uris = remember {
        listOfNotNull(
            Settings.Global.getUriFor(REDUCED_TRANSPARENCY_KEY),
            Settings.Secure.getUriFor(REDUCED_TRANSPARENCY_KEY),
        )
    }
    return rememberObservedBooleanSetting(uris) {
        Settings.Global.getInt(context.contentResolver, REDUCED_TRANSPARENCY_KEY, 0) != 0 ||
            Settings.Secure.getInt(context.contentResolver, REDUCED_TRANSPARENCY_KEY, 0) != 0
    }
}

private const val REDUCED_TRANSPARENCY_KEY = "accessibility_reduce_transparency"

/**
 * Root Mochy DesignSystem provider supplying derived OKLCH tokens, Plus Jakarta Sans typography,
 * and reduced-motion / reduced-transparency / shadow preferences.
 */
@Composable
fun MochyTheme(
    themeMode: ThemeMode = ThemeMode.SYSTEM,
    accentSelection: AccentSelection = AccentSelection.Preset(AccentPreset.DEFAULT),
    lightStyle: LightStyle = LightStyle.CLEAR,
    showShadow: Boolean = true,
    reducedMotion: Boolean? = null,
    reducedTransparency: Boolean? = null,
    typography: MochyTypography = MochyTypography.Default,
    content: @Composable () -> Unit,
) {
    val systemDark = isSystemInDarkTheme()
    val isDark = when (themeMode) {
        ThemeMode.SYSTEM -> systemDark
        ThemeMode.LIGHT -> false
        ThemeMode.DARK -> true
    }
    val effectiveReducedMotion = reducedMotion ?: rememberSystemReducedMotion()
    val effectiveReducedTransparency = reducedTransparency ?: rememberSystemReducedTransparency()

    val tokens = remember(accentSelection, isDark, lightStyle, showShadow) {
        MochyPalette.derive(
            selection = accentSelection,
            isDark = isDark,
            lightStyle = lightStyle,
            showShadow = showShadow,
        )
    }

    CompositionLocalProvider(
        LocalMochyTokens provides tokens,
        LocalMochyTypography provides typography,
        LocalReducedMotion provides effectiveReducedMotion,
        LocalReducedTransparency provides effectiveReducedTransparency,
        LocalShowShadow provides showShadow,
        LocalMochyContentColor provides tokens.ink,
        content = content,
    )
}

/**
 * Scoped token override promoting quiet `ink3` metadata text to `ink2` (`>= 5.5:1` contrast)
 * inside message bubbles, tool cards, `.nav-selected` rows, pinned sidebar plates, and usage subtotals.
 */
@Composable
fun ProvidePromotedQuietInk(
    content: @Composable () -> Unit,
) {
    val promoted = MochyTheme.tokens.withPromotedQuietInk()
    CompositionLocalProvider(
        LocalMochyTokens provides promoted,
        content = content,
    )
}

/**
 * Convenient Compose read-only accessors for the active Mochy theme context.
 */
object MochyTheme {
    val tokens: MochyTokens
        @Composable
        @ReadOnlyComposable
        get() = LocalMochyTokens.current

    val typography: MochyTypography
        @Composable
        @ReadOnlyComposable
        get() = LocalMochyTypography.current

    val reducedMotion: Boolean
        @Composable
        @ReadOnlyComposable
        get() = LocalReducedMotion.current

    val reducedTransparency: Boolean
        @Composable
        @ReadOnlyComposable
        get() = LocalReducedTransparency.current

    val showShadow: Boolean
        @Composable
        @ReadOnlyComposable
        get() = LocalShowShadow.current
}
