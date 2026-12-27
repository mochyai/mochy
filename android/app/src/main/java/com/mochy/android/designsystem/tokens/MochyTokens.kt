package com.mochy.android.designsystem.tokens

import com.mochy.android.domain.session.LightStyle

import androidx.compose.ui.graphics.Color

/**
 * Complete derived semantic token table for Light (`CLEAR` and `CLASSIC`) and Dark schemes,
 * matching `web/src/shared/theme/palette.ts` and `web/src/assets/styles/tokens/design-tokens.css`.
 */
data class MochyTokens(
    val isDark: Boolean,
    val accentSelection: AccentSelection,
    val lightStyle: LightStyle,
    val showShadow: Boolean,

    // 4-tier neutral ink + empty-screen 6% decorative watermark
    val ink: Color,
    val inkSoft: Color,
    val ink2: Color,
    val ink3: Color,
    val watermark: Color,

    // Contrast-fitted accent ladder
    val accent: Color,
    val accentHover: Color,
    val onAccent: Color,
    val switchThumbOn: Color,
    val switchThumbOff: Color,
    val accentInk: Color,
    val accentFill1: Color,
    val accentFill2: Color,
    val mark: Color,

    // Layer-0 uniform distant-light window canvas
    val canvas: Color,

    // Workspace & surface ladder
    val plate: Color,
    val plateSolid: Color,
    val tray: Color,
    val traySolid: Color,
    val surface: Color,
    val surfaceSubtle: Color,
    val surfaceTool: Color,
    val surfaceCode: Color,
    val inspectorSheet: Color,
    val raised: Color,
    val raisedSolid: Color,
    val field: Color,
    val fill1: Color,
    val fill2: Color,
    val selectedSurface: Color,
    val line: Color,
    val lineStrong: Color,
    val edge: Color,
    val muted: Color,
    val terminal: Color,

    // Frosted glass tiers & recessed controls
    val island: Color,
    val islandHover: Color,
    val islandActive: Color,
    val islandActiveSolid: Color,
    val popoverGlass: Color,
    val glassTrack: Color,
    val glassThumb: Color,
    val glassThumbHover: Color,
    val dialogBackdrop: Color,

    // Chat message bubbles (resting borders are always Color.Transparent)
    val bubbleUser: Color,
    val bubbleAssistant: Color,

    // Primary & quiet button fills (primary uses foreground ink slab, never accent-filled)
    val btnPrimaryBg: Color,
    val btnPrimaryFg: Color,
    val btnPrimaryHover: Color,
    val btnQuietBg: Color,
    val btnQuietHover: Color,
    val tagBg: Color,
    val tagFg: Color,

    // 135° directional 1.dp continuous specular rim stops
    val specularTop: Color,
    val specularMid: Color,
    val specularBottom: Color,
    val specStart: Float,
    val specMid: Float,
    val rimFarAlpha: Float,

    // Semantic status & notice tokens
    val ok: Color,
    val okInk: Color,
    val okHover: Color,
    val okSoft: Color,
    val onOk: Color,
    val warn: Color,
    val warnInk: Color,
    val warnSoft: Color,
    val onWarn: Color,
    val danger: Color,
    val dangerInk: Color,
    val dangerHover: Color,
    val dangerSoft: Color,
    val onDanger: Color,
    val run: Color,
    val runInk: Color,
    val runSoft: Color,
    val onRun: Color,
    val noticeGlass: Color,
    val noticeRim: Color,
    val noticeRimMid: Color,

    // Emissive status lamps
    val lampOk: Color,
    val lampRun: Color,
    val lampRunGlow: Color,
    val lampWarn: Color,
    val lampErr: Color,

    // Full semantic table (thinking slider & syntax highlight colors)
    val semantic: MochySemanticColors,
) {
    /**
     * Promotes `ink3` to `ink2` (`>= 5.5:1`) inside message bubbles, tool cards/code wells,
     * `.nav-selected` rows, pinned sidebar backing plates, and usage subtotal rows.
     */
    fun withPromotedQuietInk(): MochyTokens = copy(ink3 = ink2)

    companion object {
        internal fun fromRaw(
            selection: AccentSelection,
            lightStyle: LightStyle,
            showShadow: Boolean,
            raw: MochyRawPalette,
            semantic: MochySemanticColors,
            btnPrimaryFg: Oklch,
            btnPrimaryHover: Oklch,
            tagBg: Oklch,
            tagFg: Oklch,
        ): MochyTokens {
            val isDark = raw.isDark
            val islandAlpha = if (isDark) 0.48f else 0.42f
            val islandHoverAlpha = if (isDark) 0.66f else 0.62f
            val islandHoverRgb = OKLCHMath.over(raw.fill1, raw.raisedRgb)
            val islandActiveRgb = OKLCHMath.over(raw.accentFill1, raw.raisedRgb)
            val popoverAlpha = if (isDark) 0.80f else 0.74f
            val mutedRgb = OKLCHMath.over(raw.fill2, raw.raisedRgb)
            val specStart = if (isDark) 0.14f else 0.86f
            val specMid = if (isDark) 0.05f else 0.32f
            val rimFarAlpha = if (isDark) 0.075f else 0.55f

            val fill2Color = raw.fill2.toComposeColor()
            val fill1Color = raw.fill1.toComposeColor()
            val inkColor = raw.ink.toComposeColor()

            return MochyTokens(
                isDark = isDark,
                accentSelection = selection,
                lightStyle = lightStyle,
                showShadow = showShadow,
                ink = inkColor,
                inkSoft = raw.inkSoft.toComposeColor(),
                ink2 = raw.ink2.toComposeColor(),
                ink3 = raw.ink3.toComposeColor(),
                watermark = raw.watermark.toComposeColor(),
                accent = raw.accent.toComposeColor(),
                accentHover = raw.accentHover.toComposeColor(),
                onAccent = raw.onAccent.toComposeColor(),
                switchThumbOn = raw.switchThumbOn.toComposeColor(),
                switchThumbOff = semantic.switchThumbOff,
                accentInk = raw.accentInk.toComposeColor(),
                accentFill1 = raw.accentFill1.toComposeColor(),
                accentFill2 = raw.accentFill2.toComposeColor(),
                mark = raw.mark.toComposeColor(),
                canvas = raw.canvas.toComposeColor(),
                plate = raw.plate.toComposeColor(),
                plateSolid = raw.plateSolid.toComposeColor(),
                tray = raw.tray.toComposeColor(),
                traySolid = raw.traySolid.toComposeColor(),
                surface = raw.surface.toComposeColor(),
                surfaceSubtle = raw.surfaceSubtle.toComposeColor(),
                surfaceTool = Color.Transparent,
                surfaceCode = raw.surfaceCode.toComposeColor(),
                inspectorSheet = raw.inspectorSheet.toComposeColor(),
                raised = raw.raised.toComposeColor(),
                raisedSolid = raw.raisedSolid.toComposeColor(),
                field = raw.field.toComposeColor(),
                fill1 = fill1Color,
                fill2 = fill2Color,
                selectedSurface = fill2Color,
                line = raw.line.toComposeColor(),
                lineStrong = raw.lineStrong.toComposeColor(),
                edge = raw.edge.toComposeColor(),
                muted = mutedRgb.toComposeColor(),
                terminal = semantic.terminal,
                island = raw.raisedRgb.toComposeColor(alpha = islandAlpha),
                islandHover = islandHoverRgb.toComposeColor(alpha = islandHoverAlpha),
                islandActive = islandActiveRgb.toComposeColor(alpha = islandHoverAlpha),
                islandActiveSolid = islandActiveRgb.toComposeColor(alpha = 1f),
                popoverGlass = raw.raisedRgb.toComposeColor(alpha = popoverAlpha),
                glassTrack = raw.trackRgb.toComposeColor(alpha = raw.trackAlpha.toFloat()),
                glassThumb = raw.thumbRgb.toComposeColor(alpha = raw.thumbAlpha.toFloat()),
                glassThumbHover = raw.thumbRgb.toComposeColor(alpha = raw.thumbHoverAlpha.toFloat()),
                dialogBackdrop = semantic.dialogBackdrop,
                bubbleUser = raw.bubbleUser.toComposeColor(),
                bubbleAssistant = raw.bubbleAssistant.toComposeColor(),
                btnPrimaryBg = inkColor,
                btnPrimaryFg = btnPrimaryFg.toComposeColor(),
                btnPrimaryHover = btnPrimaryHover.toComposeColor(),
                btnQuietBg = fill1Color,
                btnQuietHover = fill2Color,
                tagBg = tagBg.toComposeColor(),
                tagFg = tagFg.toComposeColor(),
                specularTop = Color.White.copy(alpha = specStart),
                specularMid = Color.White.copy(alpha = specMid),
                specularBottom = Color.White.copy(alpha = rimFarAlpha),
                specStart = specStart,
                specMid = specMid,
                rimFarAlpha = rimFarAlpha,
                ok = semantic.ok,
                okInk = semantic.okInk,
                okHover = semantic.okHover,
                okSoft = semantic.okSoft,
                onOk = semantic.onOk,
                warn = semantic.warn,
                warnInk = semantic.warnInk,
                warnSoft = semantic.warnSoft,
                onWarn = semantic.onWarn,
                danger = semantic.danger,
                dangerInk = semantic.dangerInk,
                dangerHover = semantic.dangerHover,
                dangerSoft = semantic.dangerSoft,
                onDanger = semantic.onDanger,
                run = semantic.run,
                runInk = semantic.runInk,
                runSoft = semantic.runSoft,
                onRun = semantic.onRun,
                noticeGlass = raw.noticeGlassRgb.toComposeColor(alpha = raw.noticeGlassAlpha.toFloat()),
                noticeRim = Color.White.copy(alpha = if (isDark) 0.24f else 0.68f),
                noticeRimMid = Color.White.copy(alpha = if (isDark) 0.08f else 0.26f),
                lampOk = semantic.lampOk,
                lampRun = semantic.lampRun,
                lampRunGlow = semantic.lampRunGlow,
                lampWarn = semantic.lampWarn,
                lampErr = semantic.lampErr,
                semantic = semantic,
            )
        }
    }
}
