import Foundation
import MochyCore
import SwiftUI

// Direct port of web/src/shared/theme/palette.ts.
// Color rule: one hue in, every color token out. Neutrals carry a whisper of the preset's hue
// (light chroma <= 0.006, dark <= 0.005, graphite none). Accent uses 80% of the hue's sRGB
// gamut, capped at 0.142 in light and 0.100 in dark.

public extension MochyAccentPresetID {
    var fixedLightness: Double? { self == .champagne ? 0.76 : nil }
    var fixedChroma: Double? { self == .champagne ? 0.07 : nil }
}

/// Display labels for `MochyCore.MochyLightStyle` matching `LightStyle` in `palette.ts`.
public extension MochyLightStyle {
    var displayName: String {
        switch self {
        case .clear: "清透"
        case .classic: "经典"
        }
    }
}

public extension MochyThemeMode {
    var displayName: String {
        switch self {
        case .system: "跟随系统"
        case .light: "浅色"
        case .dark: "深色"
        }
    }

    var colorScheme: ColorScheme? {
        switch self {
        case .system: nil
        case .light: .light
        case .dark: .dark
        }
    }
}

public struct MochyTokens: Sendable {
    public let isDark: Bool
    public let preset: MochyAccentPresetID
    public let lightStyle: MochyLightStyle
    public let showShadow: Bool

    // Surfaces
    public let canvas: Color
    public let plate: Color
    public let plateSolid: Color
    public let tray: Color
    public let traySolid: Color
    public let surface: Color
    public let surfaceSubtle: Color
    public let surfaceCode: Color
    public let inspectorSheet: Color
    public let raised: Color
    public let raisedSolid: Color
    public let field: Color
    public let fill1: Color
    public let fill2: Color
    public let line: Color
    public let lineStrong: Color
    public let edge: Color

    // Glass & material tiers
    public let island: Color
    public let islandHover: Color
    public let islandActive: Color
    public let islandActiveSolid: Color
    public let popoverGlass: Color
    public let noticeGlass: Color
    public let track: Color
    public let thumb: Color
    public let thumbHover: Color
    public let muted: Color

    // Specular rim, buttons, and tags
    public let specStart: Double
    public let specMid: Double
    public let rimFar: Color
    public let primaryButtonBg: Color
    public let primaryButtonFg: Color
    public let primaryButtonHover: Color
    public let quietButtonBg: Color
    public let quietButtonHover: Color
    public let tagBg: Color
    public let tagFg: Color

    // 4 neutral ink tiers + 6% empty-screen watermark
    public let ink: Color
    public let inkSoft: Color
    public let ink2: Color
    public let ink3: Color
    public let watermark: Color

    // Accent
    public let accent: Color
    public let accentHover: Color
    public let onAccent: Color
    public let switchThumbOn: Color
    public let mark: Color
    public let accentInk: Color
    public let accentFill1: Color
    public let accentFill2: Color

    // Chat bubbles
    public let bubbleUser: Color
    public let bubbleAssistant: Color

    /// Selected list row / navigation item surface (`--selected-surface: var(--fill-2)`).
    public var selectedSurface: Color { fill2 }

    /// Open tool surface sits directly on its reply without double darkening (`--surface-tool`).
    public var surfaceTool: Color { .clear }

    /// Promotes `ink3` to `ink2` for tinted surfaces (message bubbles, selected rows, pinned decks,
    /// usage tables) matching `message-bubble-surface.css` and `nav-selected.css`.
    public func withPromotedQuietInk() -> MochyTokens {
        MochyTokens(
            isDark: isDark, preset: preset, lightStyle: lightStyle, showShadow: showShadow,
            canvas: canvas, plate: plate, plateSolid: plateSolid, tray: tray, traySolid: traySolid,
            surface: surface, surfaceSubtle: surfaceSubtle, surfaceCode: surfaceCode,
            inspectorSheet: inspectorSheet, raised: raised, raisedSolid: raisedSolid, field: field,
            fill1: fill1, fill2: fill2, line: line, lineStrong: lineStrong, edge: edge,
            island: island, islandHover: islandHover, islandActive: islandActive,
            islandActiveSolid: islandActiveSolid, popoverGlass: popoverGlass,
            noticeGlass: noticeGlass, track: track, thumb: thumb, thumbHover: thumbHover,
            muted: muted, specStart: specStart, specMid: specMid, rimFar: rimFar,
            primaryButtonBg: primaryButtonBg, primaryButtonFg: primaryButtonFg,
            primaryButtonHover: primaryButtonHover, quietButtonBg: quietButtonBg,
            quietButtonHover: quietButtonHover, tagBg: tagBg, tagFg: tagFg,
            ink: ink, inkSoft: inkSoft, ink2: ink2, ink3: ink2, watermark: watermark,
            accent: accent, accentHover: accentHover, onAccent: onAccent,
            switchThumbOn: switchThumbOn, mark: mark, accentInk: accentInk,
            accentFill1: accentFill1, accentFill2: accentFill2,
            bubbleUser: bubbleUser, bubbleAssistant: bubbleAssistant
        )
    }

    public static func resolve(
        preset: MochyAccentPresetID,
        isDark: Bool,
        lightStyle: MochyLightStyle = .clear,
        showShadow: Bool = true
    ) -> MochyTokens {
        derive(preset: preset, isDark: isDark, lightStyle: lightStyle, showShadow: showShadow)
    }

    public static func derive(
        preset: MochyAccentPresetID,
        isDark: Bool,
        lightStyle: MochyLightStyle = .clear,
        showShadow: Bool = true
    ) -> MochyTokens {
        let h = preset.hue
        let k: Double = preset.isNeutral ? 0.0 : 1.0
        let accentChromaCap = isDark ? 0.100 : 0.142

        func surfaceChroma(_ l: Double, scale: Double = 1.0) -> Double {
            guard !preset.isNeutral else { return 0 }
            let limit = OKLCHMath.maxChroma(l: l, h: h) * 0.8
            return isDark
                ? min(0.018 * l * scale, 0.005, limit)
                : min(0.095 * max(0.0, 1.0 - l) * scale, 0.006, limit)
        }
        func m(_ l: Double, alpha: Double = 1.0, scale: Double = 1.0) -> OKLCHColor {
            OKLCHColor(l: l, c: surfaceChroma(l, scale: scale), h: h, alpha: alpha)
        }
        func inkColor(_ l: Double, cScale: Double = 1.0) -> OKLCHColor {
            OKLCHColor(l: l, c: k * 0.0045 * cScale, h: h)
        }
        func accC(_ l: Double) -> Double {
            k * min(preset.fixedChroma ?? .infinity, accentChromaCap, 0.8 * OKLCHMath.maxChroma(l: l, h: h))
        }
        func acc(_ l: Double) -> OKLCHColor { OKLCHColor(l: l, c: accC(l), h: h) }
        func srgb(_ rgb: OKLCHMath.RGB, alpha: Double = 1.0) -> Color {
            Color(.sRGB, red: rgb.r, green: rgb.g, blue: rgb.b, opacity: alpha)
        }

        // Window-light gain matching palette.ts windowColors()
        let warm = 80.0
        let warmth = cos((h - warm) * .pi / 180.0)
        let strength = lightStyle == .classic ? 1.0 : (0.4 + 0.6 * pow((1.0 - warmth) / 2.0, 2.0))
        let lightGain = preset.isNeutral ? 0.0 : (isDark ? 1.0 : strength)
        func materialChroma(_ l: Double) -> Double {
            if isDark { return surfaceChroma(l) }
            return (round(surfaceChroma(l) * 10000.0) / 10000.0) * lightGain
        }
        let canvasL = isDark ? 0.158 : 0.948
        let canvasColor = OKLCHColor(l: canvasL, c: materialChroma(canvasL), h: h)

        let onLightY = OKLCHMath.luminance(l: 0.995, c: 0, h: 0)
        let onDarkY = OKLCHMath.luminance(l: 0.195, c: 0, h: 0)
        var accL: Double = preset.isNeutral ? (isDark ? 0.93 : 0.22) : (preset.fixedLightness ?? (isDark ? 0.75 : 0.52))
        if !isDark && k > 0 && preset.fixedLightness == nil {
            while OKLCHMath.contrast(OKLCHMath.luminance(l: accL, c: accC(accL), h: h), onLightY) < 4.8 && accL > 0.14 {
                accL -= 0.005
            }
        }
        let accentOklch = acc(accL)
        let hoverL = isDark ? min(0.96, accL + 0.04) : (accL < 0.35 ? accL + 0.06 : accL - 0.045)
        let accentY = OKLCHMath.luminance(l: accentOklch.l, c: accentOklch.c, h: accentOklch.h)
        let onAccentOklch = OKLCHMath.contrast(accentY, onLightY) >= OKLCHMath.contrast(accentY, onDarkY)
            ? inkColor(0.995, cScale: 0) : inkColor(0.195, cScale: 0.5)
        let switchThumbOnOklch = isDark ? onAccentOklch : inkColor(0.995, cScale: 0)

        let fillAlphas: (Double, Double) = isDark
            ? (preset.isNeutral ? (0.105, 0.165) : (0.14, 0.22))
            : (preset.isNeutral ? (0.095, 0.155) : (preset.fixedLightness != nil ? (0.14, 0.22) : (0.08, 0.145)))
        func accentFill(_ alpha: Double) -> OKLCHColor {
            (preset.isNeutral && !isDark)
                ? OKLCHColor(l: 0.32, c: 0, h: h, alpha: alpha)
                : OKLCHColor(l: accentOklch.l, c: accentOklch.c, h: accentOklch.h, alpha: alpha)
        }
        let accentFill1 = accentFill(fillAlphas.0)
        let accentFill2 = accentFill(fillAlphas.1)

        // Scheme surface & ink ramp
        let paneOklch = isDark
            ? OKLCHColor(l: 0.215, c: k > 0 ? min(0.004, OKLCHMath.maxChroma(l: 0.215, h: h) * 0.8) : 0, h: h, alpha: 0.72)
            : OKLCHColor(l: 0.99, c: min(0.002 * lightGain, OKLCHMath.maxChroma(l: 0.99, h: h) * 0.8), h: h, alpha: 0.72)
        let trayOklch = isDark ? m(0.172, alpha: 0.72, scale: 0.9) : m(0.946, alpha: 0.62, scale: 0.9)
        let traySolidOklch = isDark ? m(0.181, scale: 0.9) : m(0.958, scale: 0.85)
        let surfaceOklch = isDark ? m(0.246, scale: 0.9) : OKLCHColor(l: 1.0, c: 0, h: h)
        let surfaceSubtleOklch = isDark ? m(0.222, scale: 0.9) : m(0.98, scale: 0.7)
        let surfaceCodeOklch = isDark ? OKLCHColor(l: 0, c: 0, h: 0, alpha: 0.18) : m(0.32, alpha: 0.045, scale: 0.45)
        let inspectorSheetOklch = isDark ? m(0.258, alpha: 0.84, scale: 0.9) : OKLCHColor(l: 1.0, c: 0, h: h, alpha: 0.78)
        let raisedOklch = isDark ? m(0.294, alpha: 0.94, scale: 0.9) : OKLCHColor(l: 0.996, c: 0, h: h, alpha: 0.94)
        let raisedSolidOklch = isDark ? m(0.294, scale: 0.9) : OKLCHColor(l: 1.0, c: 0, h: h)
        let fieldOklch = isDark ? m(0.3, alpha: 0.5) : OKLCHColor(l: 1.0, c: 0, h: h, alpha: 0.56)
        let fill1Oklch = isDark ? m(0.92, alpha: 0.06, scale: 0.35) : m(0.32, alpha: 0.048, scale: 0.45)
        let fill2Oklch = isDark ? m(0.85, alpha: 0.09, scale: 0.35) : m(0.45, alpha: 0.10, scale: 0.45)
        let lineOklch = isDark ? m(0.95, alpha: 0.08, scale: 0.3) : m(0.24, alpha: 0.07, scale: 0.4)
        let lineStrongOklch = isDark ? m(0.95, alpha: 0.15, scale: 0.3) : m(0.24, alpha: 0.145, scale: 0.4)
        let edgeOklch = isDark ? m(0.95, alpha: 0.06, scale: 0.3) : m(0.24, alpha: 0.055, scale: 0.4)
        let inkPrimary = isDark ? inkColor(0.938, cScale: 0.4) : inkColor(0.265, cScale: 0.7)
        let inkSoftOklch = isDark ? inkColor(0.845, cScale: 0.7) : inkColor(0.395, cScale: 0.95)
        let ink2Oklch = isDark ? inkColor(0.78, cScale: 0.95) : inkColor(0.45, cScale: 1.0)
        let ink3Oklch = isDark ? inkColor(0.70, cScale: 0.95) : inkColor(0.53, cScale: 0.95)
        let bubbleAssistantOklch = isDark ? m(0.92, alpha: 0.042, scale: 0.35) : m(0.32, alpha: 0.052, scale: 0.45)

        let canvasRgb = OKLCHMath.toGammaSRGB(canvasColor)
        let paneRgb = OKLCHMath.over(top: paneOklch, back: canvasRgb)
        let paneLch = OKLCHMath.rgbToOklch(paneRgb)
        let paneSolidOklch = preset.isNeutral
            ? OKLCHColor(l: paneLch.l, c: 0, h: 0)
            : OKLCHColor(l: paneLch.l, c: min(paneLch.c, materialChroma(paneLch.l)), h: h)
        let cardRgb = OKLCHMath.toGammaSRGB(surfaceOklch)
        let raisedRgb = OKLCHMath.toGammaSRGB(raisedSolidOklch)

        // Uniform distant-light canvas: pane composites directly over `canvasRgb` everywhere.
        let worstPaneRgb = paneRgb

        let tintAlpha = 0.3
        let bubbleK = isDark ? 0.3 : 0.22
        let share = (!isDark && accentOklch.c > 0) ? bubbleK * sqrt(0.142 / accentOklch.c) : bubbleK
        let bubbleTarget = OKLCHMath.tintFromAccent(OKLCHMath.toGammaSRGB(accentOklch), k: share, targetL: isDark ? 0.275 : 0.927)
        let bubbleLayer = OKLCHMath.rgbToOklch(OKLCHMath.layer(target: bubbleTarget, back: paneRgb, alpha: tintAlpha))
        let bubbleUserOklch = preset.isNeutral
            ? OKLCHColor(l: bubbleLayer.l, c: 0, h: 0, alpha: tintAlpha)
            : OKLCHColor(l: bubbleLayer.l, c: bubbleLayer.c, h: bubbleLayer.h, alpha: tintAlpha)

        let inkBacks = [
            isDark ? raisedRgb : canvasRgb,
            OKLCHMath.over(top: accentFill1, back: isDark ? raisedRgb : canvasRgb),
            OKLCHMath.over(top: accentFill1, back: paneRgb),
            OKLCHMath.over(top: accentFill1, back: cardRgb),
            OKLCHMath.over(top: fill2Oklch, back: isDark ? paneRgb : canvasRgb),
            worstPaneRgb
        ].map(OKLCHMath.rgbLuminance)
        func fit(_ target: Double, backs: [Double]) -> OKLCHColor {
            var l = accL
            while backs.contains(where: { OKLCHMath.contrast(OKLCHMath.luminance(l: l, c: accC(l), h: h), $0) < target }) && l > 0.14 && l < 0.96 {
                l += isDark ? 0.005 : -0.005
            }
            return acc(l)
        }
        let accentInkOklch = fit(4.65, backs: inkBacks)
        let markOklch = fit(3.15, backs: Array(inkBacks.prefix(1)))
        let islandActiveRgb = OKLCHMath.over(top: accentFill1, back: raisedRgb)

        return MochyTokens(
            isDark: isDark, preset: preset, lightStyle: lightStyle, showShadow: showShadow,
            canvas: canvasColor.swiftUIColor, plate: paneOklch.swiftUIColor, plateSolid: paneSolidOklch.swiftUIColor,
            tray: trayOklch.swiftUIColor, traySolid: traySolidOklch.swiftUIColor,
            surface: surfaceOklch.swiftUIColor, surfaceSubtle: surfaceSubtleOklch.swiftUIColor,
            surfaceCode: surfaceCodeOklch.swiftUIColor, inspectorSheet: inspectorSheetOklch.swiftUIColor,
            raised: raisedOklch.swiftUIColor, raisedSolid: raisedSolidOklch.swiftUIColor,
            field: fieldOklch.swiftUIColor, fill1: fill1Oklch.swiftUIColor, fill2: fill2Oklch.swiftUIColor,
            line: lineOklch.swiftUIColor, lineStrong: lineStrongOklch.swiftUIColor, edge: edgeOklch.swiftUIColor,
            island: srgb(raisedRgb, alpha: isDark ? 0.48 : 0.42),
            islandHover: srgb(OKLCHMath.over(top: fill1Oklch, back: raisedRgb), alpha: isDark ? 0.66 : 0.62),
            islandActive: srgb(islandActiveRgb, alpha: isDark ? 0.66 : 0.62),
            islandActiveSolid: srgb(islandActiveRgb),
            popoverGlass: srgb(raisedRgb, alpha: isDark ? 0.80 : 0.74),
            noticeGlass: srgb(paneRgb, alpha: isDark ? 0.20 : 0.22),
            track: OKLCHColor(l: isDark ? 0.173 : 0.943, c: 0, h: 0, alpha: 0.82).swiftUIColor,
            thumb: srgb(raisedRgb, alpha: 0.45), thumbHover: srgb(raisedRgb, alpha: 0.72),
            muted: srgb(OKLCHMath.over(top: fill2Oklch, back: raisedRgb)),
            specStart: isDark ? 0.14 : 0.86, specMid: isDark ? 0.05 : 0.32,
            rimFar: Color.white.opacity(isDark ? 0.075 : 0.55),
            primaryButtonBg: inkPrimary.swiftUIColor,
            primaryButtonFg: (isDark ? m(0.155, scale: 0.8) : OKLCHColor(l: 0.995, c: 0, h: 0)).swiftUIColor,
            primaryButtonHover: (isDark ? inkColor(0.875, cScale: 0.4) : inkColor(0.335, cScale: 0.7)).swiftUIColor,
            quietButtonBg: fill1Oklch.swiftUIColor, quietButtonHover: fill2Oklch.swiftUIColor,
            tagBg: inkColor(isDark ? 0.92 : 0.22, cScale: 0.5).swiftUIColor,
            tagFg: m(isDark ? 0.18 : 0.99, scale: 0.5).swiftUIColor,
            ink: inkPrimary.swiftUIColor, inkSoft: inkSoftOklch.swiftUIColor,
            ink2: ink2Oklch.swiftUIColor, ink3: ink3Oklch.swiftUIColor,
            watermark: OKLCHColor(l: inkPrimary.l, c: inkPrimary.c, h: inkPrimary.h, alpha: 0.06).swiftUIColor,
            accent: accentOklch.swiftUIColor, accentHover: acc(hoverL).swiftUIColor,
            onAccent: onAccentOklch.swiftUIColor, switchThumbOn: switchThumbOnOklch.swiftUIColor,
            mark: markOklch.swiftUIColor, accentInk: accentInkOklch.swiftUIColor,
            accentFill1: accentFill1.swiftUIColor, accentFill2: accentFill2.swiftUIColor,
            bubbleUser: bubbleUserOklch.swiftUIColor, bubbleAssistant: bubbleAssistantOklch.swiftUIColor
        )
    }
}
