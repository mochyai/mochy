package com.mochy.android.designsystem.tokens

import androidx.compose.ui.graphics.Color

/**
 * Hue-independent semantic status lamps, status paints, thinking slider tokens, terminal screen,
 * and syntax/diff colors ported 1:1 from `web/src/assets/styles/tokens/design-tokens.css`
 * and `web/src/shared/theme/palette.ts`.
 */
data class MochySemanticColors(
    // Emissive status lamps (Display-P3 wide gamut & sRGB variants)
    val lampOk: Color,
    val lampRun: Color,
    val lampRunGlow: Color,
    val lampWarn: Color,
    val lampErr: Color,
    val lampOkSrgb: Color,
    val lampRunSrgb: Color,
    val lampWarnSrgb: Color,
    val lampErrSrgb: Color,
    // Tuned status paints (every *Ink clears >= 4.5:1 across all surfaces and its own *Soft)
    val ok: Color,
    val okInk: Color,
    val okHover: Color,
    val okSoft: Color,
    val onOk: Color,
    val run: Color,
    val runInk: Color,
    val runSoft: Color,
    val onRun: Color,
    val warn: Color,
    val warnInk: Color,
    val warnSoft: Color,
    val onWarn: Color,
    val danger: Color,
    val dangerInk: Color,
    val dangerHover: Color,
    val dangerSoft: Color,
    val onDanger: Color,
    // Thinking tier slider independent sky-blue -> violet palette
    val thinking: Color,
    val thinkingInk: Color,
    val thinkingUltraFrom: Color,
    val thinkingUltraMid: Color,
    val thinkingUltraTo: Color,
    val thinkingUltraInk: Color,
    // Code syntax highlighting & diff bands
    val codeKeyword: Color,
    val codeEntity: Color,
    val codeConstant: Color,
    val codeString: Color,
    val codeBuiltin: Color,
    val codeComment: Color,
    val codeTag: Color,
    val codeBullet: Color,
    val codeAdditionBg: Color,
    val codeDeletionBg: Color,
    // Fixed dark terminal screen & modal scrim
    val terminal: Color,
    val dialogBackdrop: Color,
    val switchThumbOff: Color,
)

/**
 * Raw OKLCH definitions of hue-independent semantic tokens for contrast verification and derivation.
 */
object MochySemanticTokenSpecs {
    val TerminalOklch: Oklch = Oklch(0.129, 0.042, 264.695)

    // sRGB status lamps
    val LampOkSrgb: Oklch = Oklch(0.70, 0.193, 150.0)
    val LampRunSrgb: Oklch = Oklch(0.64, 0.175, 256.0)
    val LampWarnSrgb: Oklch = Oklch(0.78, 0.169, 70.0)
    val LampErrSrgb: Oklch = Oklch(0.62, 0.253, 27.0)

    // Display-P3 status lamps (`@media (color-gamut: p3)`)
    val LampOkP3: Oklch = Oklch(0.70, 0.269, 150.0)
    val LampRunP3: Oklch = Oklch(0.64, 0.215, 256.0)
    val LampWarnP3: Oklch = Oklch(0.78, 0.194, 70.0)
    val LampErrP3: Oklch = Oklch(0.62, 0.285, 27.0)

    data class StatusSchemeOklch(
        val ok: Oklch,
        val okInk: Oklch,
        val okHover: Oklch,
        val okSoft: Oklch,
        val onOk: Oklch,
        val run: Oklch,
        val runInk: Oklch,
        val runSoft: Oklch,
        val onRun: Oklch,
        val warn: Oklch,
        val warnInk: Oklch,
        val warnSoft: Oklch,
        val onWarn: Oklch,
        val danger: Oklch,
        val dangerInk: Oklch,
        val dangerHover: Oklch,
        val dangerSoft: Oklch,
        val onDanger: Oklch,
    )

    val LightStatus: StatusSchemeOklch = StatusSchemeOklch(
        ok = Oklch(0.54, 0.135, 155.0),
        okInk = Oklch(0.495, 0.115, 156.0),
        okHover = Oklch(0.485, 0.13, 155.0),
        okSoft = Oklch(0.62, 0.13, 155.0, alpha = 0.11),
        onOk = Oklch(0.995, 0.0, 0.0),
        run = Oklch(0.55, 0.175, 258.0),
        runInk = Oklch(0.495, 0.165, 258.0),
        runSoft = Oklch(0.58, 0.175, 258.0, alpha = 0.10),
        onRun = Oklch(0.995, 0.0, 0.0),
        warn = Oklch(0.70, 0.14, 70.0),
        warnInk = Oklch(0.50, 0.13, 62.0),
        warnSoft = Oklch(0.72, 0.145, 70.0, alpha = 0.13),
        onWarn = Oklch(0.23, 0.0, 0.0),
        danger = Oklch(0.56, 0.19, 25.0),
        dangerInk = Oklch(0.515, 0.185, 24.0),
        dangerHover = Oklch(0.50, 0.19, 25.0),
        dangerSoft = Oklch(0.56, 0.195, 24.0, alpha = 0.10),
        onDanger = Oklch(0.99, 0.0, 0.0),
    )

    val DarkStatus: StatusSchemeOklch = StatusSchemeOklch(
        ok = Oklch(0.72, 0.12, 155.0),
        okInk = Oklch(0.775, 0.142, 152.0),
        okHover = Oklch(0.78, 0.11, 155.0),
        okSoft = Oklch(0.73, 0.145, 152.0, alpha = 0.15),
        onOk = Oklch(0.20, 0.03, 155.0),
        run = Oklch(0.73, 0.135, 256.0),
        runInk = Oklch(0.775, 0.132, 256.0),
        runSoft = Oklch(0.73, 0.135, 256.0, alpha = 0.16),
        onRun = Oklch(0.20, 0.03, 256.0),
        warn = Oklch(0.78, 0.13, 75.0),
        warnInk = Oklch(0.825, 0.135, 74.0),
        warnSoft = Oklch(0.79, 0.14, 74.0, alpha = 0.15),
        onWarn = Oklch(0.23, 0.0, 0.0),
        danger = Oklch(0.68, 0.17, 25.0),
        dangerInk = Oklch(0.75, 0.155, 24.0),
        dangerHover = Oklch(0.74, 0.15, 25.0),
        dangerSoft = Oklch(0.68, 0.175, 24.0, alpha = 0.15),
        onDanger = Oklch(0.20, 0.03, 25.0),
    )

    fun resolve(isDark: Boolean, wideGamutLamps: Boolean = true): MochySemanticColors {
        val st = if (isDark) DarkStatus else LightStatus
        val glowAlpha = if (isDark) 0.60f else 0.35f
        val lampOkSrgbColor = LampOkSrgb.toComposeColor()
        val lampRunSrgbColor = LampRunSrgb.toComposeColor()
        val lampWarnSrgbColor = LampWarnSrgb.toComposeColor()
        val lampErrSrgbColor = LampErrSrgb.toComposeColor()

        val lampOkColor = if (wideGamutLamps) LampOkP3.toDisplayP3ComposeColor() else lampOkSrgbColor
        val lampRunColor = if (wideGamutLamps) LampRunP3.toDisplayP3ComposeColor() else lampRunSrgbColor
        val lampWarnColor = if (wideGamutLamps) LampWarnP3.toDisplayP3ComposeColor() else lampWarnSrgbColor
        val lampErrColor = if (wideGamutLamps) LampErrP3.toDisplayP3ComposeColor() else lampErrSrgbColor
        val lampRunGlowColor = if (wideGamutLamps) {
            LampRunP3.toDisplayP3ComposeColor(alphaOverride = glowAlpha)
        } else {
            LampRunSrgb.toComposeColor(alphaOverride = glowAlpha)
        }

        // Dialog scrim: light `hsl(232 6% 30% / 0.22)` -> rgb(72, 73, 81) @ 0.22; dark `black @ 0.45`
        val backdrop = if (isDark) {
            Color.Black.copy(alpha = 0.45f)
        } else {
            Color(red = 0.282f, green = 0.2868f, blue = 0.318f, alpha = 0.22f)
        }

        return MochySemanticColors(
            lampOk = lampOkColor,
            lampRun = lampRunColor,
            lampRunGlow = lampRunGlowColor,
            lampWarn = lampWarnColor,
            lampErr = lampErrColor,
            lampOkSrgb = lampOkSrgbColor,
            lampRunSrgb = lampRunSrgbColor,
            lampWarnSrgb = lampWarnSrgbColor,
            lampErrSrgb = lampErrSrgbColor,
            ok = st.ok.toComposeColor(),
            okInk = st.okInk.toComposeColor(),
            okHover = st.okHover.toComposeColor(),
            okSoft = st.okSoft.toComposeColor(),
            onOk = st.onOk.toComposeColor(),
            run = st.run.toComposeColor(),
            runInk = st.runInk.toComposeColor(),
            runSoft = st.runSoft.toComposeColor(),
            onRun = st.onRun.toComposeColor(),
            warn = st.warn.toComposeColor(),
            warnInk = st.warnInk.toComposeColor(),
            warnSoft = st.warnSoft.toComposeColor(),
            onWarn = st.onWarn.toComposeColor(),
            danger = st.danger.toComposeColor(),
            dangerInk = st.dangerInk.toComposeColor(),
            dangerHover = st.dangerHover.toComposeColor(),
            dangerSoft = st.dangerSoft.toComposeColor(),
            onDanger = st.onDanger.toComposeColor(),
            thinking = Oklch(0.595, 0.2031, 261.3).toComposeColor(),
            thinkingInk = (if (isDark) Oklch(0.72, 0.155, 261.3) else Oklch(0.51, 0.19, 261.3)).toComposeColor(),
            thinkingUltraFrom = Oklch(0.417, 0.1874, 268.5).toComposeColor(),
            thinkingUltraMid = (if (isDark) Oklch(0.665, 0.1945, 294.0) else Oklch(0.60, 0.21, 294.0)).toComposeColor(),
            thinkingUltraTo = (if (isDark) Oklch(0.584, 0.1867, 287.0) else Oklch(0.56, 0.19, 287.0)).toComposeColor(),
            thinkingUltraInk = (if (isDark) Oklch(0.74, 0.15, 294.0) else Oklch(0.50, 0.205, 294.0)).toComposeColor(),
            codeKeyword = if (isDark) Color(0xFFFF7B72) else Oklch(0.485, 0.16, 25.0).toComposeColor(),
            codeEntity = if (isDark) Color(0xFFD2A8FF) else Oklch(0.485, 0.16, 300.0).toComposeColor(),
            codeConstant = if (isDark) Color(0xFF79C0FF) else Oklch(0.47, 0.15, 255.0).toComposeColor(),
            codeString = if (isDark) Color(0xFFA5D6FF) else Oklch(0.42, 0.11, 250.0).toComposeColor(),
            codeBuiltin = if (isDark) Color(0xFFFFA657) else Oklch(0.48, 0.125, 50.0).toComposeColor(),
            codeComment = if (isDark) Color(0xFF8B949E) else Oklch(0.465, 0.012, 260.0).toComposeColor(),
            codeTag = if (isDark) Color(0xFF7EE787) else Oklch(0.455, 0.14, 145.0).toComposeColor(),
            codeBullet = if (isDark) Color(0xFFF2CC60) else Oklch(0.47, 0.095, 85.0).toComposeColor(),
            codeAdditionBg = if (isDark) Color(0x2E2EA043) else Oklch(0.95, 0.045, 145.0).toComposeColor(),
            codeDeletionBg = if (isDark) Color(0x2EF85149) else Oklch(0.95, 0.035, 20.0).toComposeColor(),
            terminal = TerminalOklch.toComposeColor(),
            dialogBackdrop = backdrop,
            switchThumbOff = (if (isDark) Oklch(0.92, 0.0, 0.0) else Oklch(1.0, 0.0, 0.0)).toComposeColor(),
        )
    }
}
