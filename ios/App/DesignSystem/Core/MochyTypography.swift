import SwiftUI

/// Typography scale matching web/src/assets/styles/tokens/design-tokens.css.
/// Latin glyphs render in self-hosted variable Plus Jakarta Sans (with ligatures stripped);
/// CoreText automatically cascades CJK glyphs to PingFang SC. Monospace uses system SF Mono.
public enum MochyFont {
    public static let familyName = "Plus Jakarta Sans"

    public static func custom(
        size: CGFloat,
        weight: Font.Weight = .regular,
        relativeTo textStyle: Font.TextStyle = .body
    ) -> Font {
        Font.custom(familyName, size: size, relativeTo: textStyle).weight(weight)
    }

    public static func mono(size: CGFloat, weight: Font.Weight = .regular) -> Font {
        .system(size: size, weight: weight, design: .monospaced)
    }

    /// Empty-screen poster title (static default 34pt / 500; prefer `displayPoster(forWidth:)`).
    public static let displayPoster: Font = custom(size: 34, weight: .medium, relativeTo: .largeTitle)

    /// Dynamic empty-screen poster size matching `clamp(32px, 16.4px + 4cqi, 44px)` across 390..690pt.
    public static func displayPosterSize(forWidth width: CGFloat) -> CGFloat {
        min(44, max(32, 16.4 + 0.04 * width))
    }

    /// Dynamic empty-screen poster line height (`size + 8pt`, matching `calc(var(--text-display) + 0.5rem)`).
    public static func displayPosterLineHeight(forWidth width: CGFloat) -> CGFloat {
        displayPosterSize(forWidth: width) + 8
    }

    /// Dynamic empty-screen poster font interpolated across container width.
    public static func displayPoster(forWidth width: CGFloat) -> Font {
        custom(size: displayPosterSize(forWidth: width), weight: .medium, relativeTo: .largeTitle)
    }

    /// Large display figure / Markdown H1 (24pt / 600).
    public static let display2XL: Font = custom(size: 24, weight: .semibold, relativeTo: .title)
    /// Section display / Markdown H2 (20pt / 600).
    public static let displayXL: Font = custom(size: 20, weight: .semibold, relativeTo: .title2)
    /// Settings page title (18pt / 500).
    public static let pageTitle: Font = custom(size: 18, weight: .medium, relativeTo: .title3)
    /// Surface / block heading (16pt / 500).
    public static let heading: Font = custom(size: 16, weight: .medium, relativeTo: .headline)

    /// Primary body copy (14pt / 400).
    public static let body: Font = custom(size: 14, weight: .regular, relativeTo: .body)
    /// Emphasized body copy, buttons, list titles (14pt / 500).
    public static let bodyMedium: Font = custom(size: 14, weight: .medium, relativeTo: .body)

    /// Monospace identifier beside 14pt body (13pt default, Dynamic Type scaled).
    public static let code: Font = .system(.footnote, design: .monospaced, weight: .regular)
    /// Semibold monospace inline code beside 14pt body (600 weight).
    public static let codeSemibold: Font = .system(.footnote, design: .monospaced, weight: .semibold)
    /// Compact monospace code inside blocks and tool wells (12pt default, Dynamic Type scaled).
    public static let codeSmall: Font = .system(.caption, design: .monospaced, weight: .regular)
    /// Compact semibold monospace inline code inside thinking/table cells (600 weight).
    public static let codeSmallSemibold: Font = .system(.caption, design: .monospaced, weight: .semibold)

    /// Caption and base-12 block content (12pt / 400).
    public static let caption: Font = custom(size: 12, weight: .regular, relativeTo: .footnote)
    /// Emphasized caption, island buttons, segmented labels (12pt / 500).
    public static let captionMedium: Font = custom(size: 12, weight: .medium, relativeTo: .footnote)

    /// Base-12 auxiliary copy and metadata digits (11pt / 400).
    public static let meta: Font = custom(size: 11, weight: .regular, relativeTo: .caption2)
    /// Emphasized metadata / compact status pills (11pt / 500).
    public static let metaMedium: Font = custom(size: 11, weight: .medium, relativeTo: .caption2)
    /// Monospace timestamps and counters (11pt default, tabular digits, Dynamic Type scaled; pair with `0.22pt` tracking).
    public static let metaMono: Font = .system(.caption2, design: .monospaced, weight: .regular).monospacedDigit()

    /// Short tag beside an icon or popover row hint (10pt / 500).
    public static let labelSm: Font = custom(size: 10, weight: .medium, relativeTo: .caption2)
}

/// Complete typographic roles binding font, exact Web line height, tracking, and tabular numerals.
public enum MochyTextStyle: Sendable {
    case displayPoster(width: CGFloat)
    case display2XL
    case displayXL
    case pageTitle
    case heading
    case body
    case bodyMedium
    case code
    case codeSmall
    case caption
    case captionMedium
    case meta
    case metaMedium
    case metaMono
    case labelSm

    public var font: Font {
        switch self {
        case .displayPoster(let width): MochyFont.displayPoster(forWidth: width)
        case .display2XL: MochyFont.display2XL
        case .displayXL: MochyFont.displayXL
        case .pageTitle: MochyFont.pageTitle
        case .heading: MochyFont.heading
        case .body: MochyFont.body
        case .bodyMedium: MochyFont.bodyMedium
        case .code: MochyFont.code
        case .codeSmall: MochyFont.codeSmall
        case .caption: MochyFont.caption
        case .captionMedium: MochyFont.captionMedium
        case .meta: MochyFont.meta
        case .metaMedium: MochyFont.metaMedium
        case .metaMono: MochyFont.metaMono
        case .labelSm: MochyFont.labelSm
        }
    }

    public var fontSize: CGFloat {
        switch self {
        case .displayPoster(let width): MochyFont.displayPosterSize(forWidth: width)
        case .display2XL: 24
        case .displayXL: 20
        case .pageTitle: 18
        case .heading: 16
        case .body, .bodyMedium: 14
        case .code: 13
        case .codeSmall, .caption, .captionMedium: 12
        case .meta, .metaMedium, .metaMono: 11
        case .labelSm: 10
        }
    }

    public var lineHeight: CGFloat {
        switch self {
        case .displayPoster(let width): MochyFont.displayPosterLineHeight(forWidth: width)
        case .display2XL: 32
        case .displayXL: 28
        case .pageTitle: 26
        case .heading: 24
        case .body, .bodyMedium: 22
        case .code: 20
        case .codeSmall: 18
        case .caption, .captionMedium, .meta, .metaMedium, .metaMono, .labelSm: 16
        }
    }

    public var tracking: CGFloat {
        switch self {
        case .metaMono: 0.22
        default: 0
        }
    }

    public var textStyle: Font.TextStyle {
        switch self {
        case .displayPoster: .largeTitle
        case .display2XL: .title
        case .displayXL: .title2
        case .pageTitle: .title3
        case .heading: .headline
        case .body, .bodyMedium: .body
        case .code, .caption, .captionMedium: .footnote
        case .codeSmall: .caption
        case .meta, .metaMedium, .metaMono, .labelSm: .caption2
        }
    }

    public var usesMonospace: Bool {
        switch self {
        case .code, .codeSmall, .metaMono: true
        default: false
        }
    }

    public var usesTabularDigits: Bool {
        switch self {
        case .metaMono: true
        default: false
        }
    }
}

private struct MochyTextStyleModifier: ViewModifier {
    let style: MochyTextStyle
    let tabularDigits: Bool
    @ScaledMetric private var scaledSize: CGFloat
    @ScaledMetric private var scaledLineHeight: CGFloat

    init(style: MochyTextStyle, tabularDigits: Bool) {
        self.style = style
        self.tabularDigits = tabularDigits
        _scaledSize = ScaledMetric(wrappedValue: style.fontSize, relativeTo: style.textStyle)
        _scaledLineHeight = ScaledMetric(wrappedValue: style.lineHeight, relativeTo: style.textStyle)
    }

    func body(content: Content) -> some View {
        let resolvedFont: Font = style.usesMonospace
            ? .system(size: scaledSize, weight: .regular, design: .monospaced)
            : style.font
        let finalFont = (tabularDigits || style.usesTabularDigits)
            ? resolvedFont.monospacedDigit()
            : resolvedFont
        // Approximate natural font line box (~1.26 * fontSize) to match exact CSS line-height.
        let extraSpacing = max(0, scaledLineHeight - scaledSize * 1.26)
        content
            .font(finalFont)
            .tracking(style.tracking)
            .lineSpacing(extraSpacing)
    }
}

public extension View {
    func mochyTextStyle(_ style: MochyTextStyle, tabularDigits: Bool = false) -> some View {
        modifier(MochyTextStyleModifier(style: style, tabularDigits: tabularDigits))
    }
}

// MARK: - OKLCH Wide-Gamut & Gradient Helpers

public extension OKLCHColor {
    /// Converts OKLCH to Display-P3 wide gamut Color using the CSS Color 4 D65 matrix.
    var displayP3Color: Color {
        let s = OKLCHMath.linearSRGB(l: l, c: c, h: h)
        let pr = 0.8224619687 * s.r + 0.1775380313 * s.g
        let pg = 0.0331941989 * s.r + 0.9668058011 * s.g
        let pb = 0.0170826307 * s.r + 0.0723974407 * s.g + 0.9105199286 * s.b
        return Color(
            .displayP3,
            red: OKLCHMath.encode(OKLCHMath.clamp01(pr)),
            green: OKLCHMath.encode(OKLCHMath.clamp01(pg)),
            blue: OKLCHMath.encode(OKLCHMath.clamp01(pb)),
            opacity: alpha
        )
    }

    /// Zero-alpha copy preserving identical RGB channels so gradients never interpolate through black.
    var zeroAlphaColor: Color {
        OKLCHColor(l: l, c: c, h: h, alpha: 0).swiftUIColor
    }
}

// MARK: - Hue-Independent Status, Lamp, Code, Thinking & Brand Tokens

private struct MochySchemeConstants: Sendable {
    let lampOk, lampRun, lampRunGlow, lampWarn, lampErr: Color
    let ok, okInk, okHover, okSoft, onOk: Color
    let run, runInk, runSoft: Color
    let warn, warnInk, warnSoft, onWarn: Color
    let danger, dangerInk, dangerHover, dangerSoft, onDanger: Color
    let switchThumbOff, terminal: Color
    let codeKeyword, codeEntity, codeConstant, codeString, codeBuiltin: Color
    let codeComment, codeTag, codeBullet, codeAdditionBg, codeDeletionBg: Color
    let thinking, thinkingInk, thinkingUltraFrom, thinkingUltraMid, thinkingUltraTo, thinkingUltraInk: Color
    let brandPaper, brandMonoFg, brandMochyGround, brandMochyFg: Color
    let brandKimiGround, brandXiaomiGround, brandOpenRouterGround, brandOpenRouterFg: Color
    let brandAiHubMixGround, brandAiHubMixFg: Color
    let brandClaudeFg, brandDeepseekFg, brandQwenFg, brandZhipuGround, brandZhipuFg, brandSiliconFlowFg: Color

    static let light = MochySchemeConstants.make(isDark: false)
    static let dark = MochySchemeConstants.make(isDark: true)

    private static func make(isDark: Bool) -> MochySchemeConstants {
        let brandPaper = OKLCHColor(l: isDark ? 0.31 : 1.0, c: 0, h: 0).swiftUIColor
        return MochySchemeConstants(
            lampOk: OKLCHColor(l: 0.70, c: 0.269, h: 150).displayP3Color,
            lampRun: OKLCHColor(l: 0.64, c: 0.215, h: 256).displayP3Color,
            lampRunGlow: OKLCHColor(l: 0.64, c: 0.215, h: 256, alpha: isDark ? 0.60 : 0.35).displayP3Color,
            lampWarn: OKLCHColor(l: 0.78, c: 0.194, h: 70).displayP3Color,
            lampErr: OKLCHColor(l: 0.62, c: 0.285, h: 27).displayP3Color,
            ok: (isDark ? OKLCHColor(l: 0.72, c: 0.12, h: 155) : OKLCHColor(l: 0.54, c: 0.135, h: 155)).swiftUIColor,
            okInk: (isDark ? OKLCHColor(l: 0.775, c: 0.142, h: 152) : OKLCHColor(l: 0.495, c: 0.115, h: 156)).swiftUIColor,
            okHover: (isDark ? OKLCHColor(l: 0.78, c: 0.11, h: 155) : OKLCHColor(l: 0.485, c: 0.13, h: 155)).swiftUIColor,
            okSoft: (isDark ? OKLCHColor(l: 0.73, c: 0.145, h: 152, alpha: 0.15) : OKLCHColor(l: 0.62, c: 0.13, h: 155, alpha: 0.11)).swiftUIColor,
            onOk: (isDark ? OKLCHColor(l: 0.20, c: 0.03, h: 155) : OKLCHColor(l: 0.995, c: 0, h: 0)).swiftUIColor,
            run: (isDark ? OKLCHColor(l: 0.73, c: 0.135, h: 256) : OKLCHColor(l: 0.55, c: 0.175, h: 258)).swiftUIColor,
            runInk: (isDark ? OKLCHColor(l: 0.775, c: 0.132, h: 256) : OKLCHColor(l: 0.495, c: 0.165, h: 258)).swiftUIColor,
            runSoft: (isDark ? OKLCHColor(l: 0.73, c: 0.135, h: 256, alpha: 0.16) : OKLCHColor(l: 0.58, c: 0.175, h: 258, alpha: 0.10)).swiftUIColor,
            warn: (isDark ? OKLCHColor(l: 0.78, c: 0.13, h: 75) : OKLCHColor(l: 0.70, c: 0.14, h: 70)).swiftUIColor,
            warnInk: (isDark ? OKLCHColor(l: 0.825, c: 0.135, h: 74) : OKLCHColor(l: 0.50, c: 0.13, h: 62)).swiftUIColor,
            warnSoft: (isDark ? OKLCHColor(l: 0.79, c: 0.14, h: 74, alpha: 0.15) : OKLCHColor(l: 0.72, c: 0.145, h: 70, alpha: 0.13)).swiftUIColor,
            onWarn: OKLCHColor(l: 0.23, c: 0, h: 0).swiftUIColor,
            danger: (isDark ? OKLCHColor(l: 0.68, c: 0.17, h: 25) : OKLCHColor(l: 0.56, c: 0.19, h: 25)).swiftUIColor,
            dangerInk: (isDark ? OKLCHColor(l: 0.75, c: 0.155, h: 24) : OKLCHColor(l: 0.515, c: 0.185, h: 24)).swiftUIColor,
            dangerHover: (isDark ? OKLCHColor(l: 0.74, c: 0.15, h: 25) : OKLCHColor(l: 0.50, c: 0.19, h: 25)).swiftUIColor,
            dangerSoft: (isDark ? OKLCHColor(l: 0.68, c: 0.175, h: 24, alpha: 0.15) : OKLCHColor(l: 0.56, c: 0.195, h: 24, alpha: 0.10)).swiftUIColor,
            onDanger: (isDark ? OKLCHColor(l: 0.20, c: 0.03, h: 25) : OKLCHColor(l: 0.99, c: 0, h: 25)).swiftUIColor,
            switchThumbOff: OKLCHColor(l: isDark ? 0.92 : 1.0, c: 0, h: 0).swiftUIColor,
            terminal: OKLCHColor(l: 0.129, c: 0.042, h: 264.695).swiftUIColor,
            codeKeyword: (isDark ? OKLCHColor(l: 0.75, c: 0.15, h: 25) : OKLCHColor(l: 0.485, c: 0.16, h: 25)).swiftUIColor,
            codeEntity: (isDark ? OKLCHColor(l: 0.78, c: 0.14, h: 300) : OKLCHColor(l: 0.485, c: 0.16, h: 300)).swiftUIColor,
            codeConstant: (isDark ? OKLCHColor(l: 0.78, c: 0.13, h: 255) : OKLCHColor(l: 0.47, c: 0.15, h: 255)).swiftUIColor,
            codeString: (isDark ? OKLCHColor(l: 0.82, c: 0.09, h: 240) : OKLCHColor(l: 0.42, c: 0.11, h: 250)).swiftUIColor,
            codeBuiltin: (isDark ? OKLCHColor(l: 0.78, c: 0.13, h: 55) : OKLCHColor(l: 0.48, c: 0.125, h: 50)).swiftUIColor,
            codeComment: (isDark ? OKLCHColor(l: 0.66, c: 0.015, h: 260) : OKLCHColor(l: 0.465, c: 0.012, h: 260)).swiftUIColor,
            codeTag: (isDark ? OKLCHColor(l: 0.78, c: 0.14, h: 145) : OKLCHColor(l: 0.455, c: 0.14, h: 145)).swiftUIColor,
            codeBullet: (isDark ? OKLCHColor(l: 0.80, c: 0.11, h: 85) : OKLCHColor(l: 0.47, c: 0.095, h: 85)).swiftUIColor,
            codeAdditionBg: (isDark ? OKLCHColor(l: 0.30, c: 0.07, h: 145, alpha: 0.45) : OKLCHColor(l: 0.95, c: 0.045, h: 145)).swiftUIColor,
            codeDeletionBg: (isDark ? OKLCHColor(l: 0.30, c: 0.08, h: 20, alpha: 0.45) : OKLCHColor(l: 0.95, c: 0.035, h: 20)).swiftUIColor,
            thinking: OKLCHColor(l: 0.595, c: 0.2031, h: 261.3).swiftUIColor,
            thinkingInk: (isDark ? OKLCHColor(l: 0.72, c: 0.155, h: 261.3) : OKLCHColor(l: 0.51, c: 0.19, h: 261.3)).swiftUIColor,
            thinkingUltraFrom: OKLCHColor(l: 0.417, c: 0.1874, h: 268.5).swiftUIColor,
            thinkingUltraMid: (isDark ? OKLCHColor(l: 0.665, c: 0.1945, h: 294) : OKLCHColor(l: 0.60, c: 0.21, h: 294)).swiftUIColor,
            thinkingUltraTo: (isDark ? OKLCHColor(l: 0.584, c: 0.1867, h: 287) : OKLCHColor(l: 0.56, c: 0.19, h: 287)).swiftUIColor,
            thinkingUltraInk: (isDark ? OKLCHColor(l: 0.74, c: 0.15, h: 294) : OKLCHColor(l: 0.50, c: 0.205, h: 294)).swiftUIColor,
            brandPaper: brandPaper,
            brandMonoFg: (isDark ? OKLCHColor(l: 0.968, c: 0.0027, h: 286.4) : OKLCHColor(l: 0.196, c: 0.002, h: 286.2)).swiftUIColor,
            brandMochyGround: isDark ? brandPaper : OKLCHColor(l: 0.1785, c: 0.0041, h: 285.98).swiftUIColor,
            brandMochyFg: OKLCHColor(l: 1, c: 0, h: 0).swiftUIColor,
            brandKimiGround: isDark ? brandPaper : OKLCHColor(l: 0, c: 0, h: 0).swiftUIColor,
            brandXiaomiGround: OKLCHColor(l: 0.6996, c: 0.202, h: 44.44).swiftUIColor,
            brandOpenRouterGround: isDark ? brandPaper : OKLCHColor(l: 0.128, c: 0.0125, h: 218.21).swiftUIColor,
            brandOpenRouterFg: OKLCHColor(l: 0.9281, c: 0.2299, h: 123.98).swiftUIColor,
            brandAiHubMixGround: OKLCHColor(l: 0.5775, c: 0.2255, h: 259.16).swiftUIColor,
            brandAiHubMixFg: OKLCHColor(l: 1, c: 0, h: 0).swiftUIColor,
            brandClaudeFg: (isDark ? OKLCHColor(l: 0.73, c: 0.126, h: 38.76) : OKLCHColor(l: 0.6724, c: 0.1308, h: 38.76)).swiftUIColor,
            brandDeepseekFg: (isDark ? OKLCHColor(l: 0.72, c: 0.143, h: 269.6) : OKLCHColor(l: 0.5915, c: 0.2202, h: 269.6)).swiftUIColor,
            brandQwenFg: (isDark ? OKLCHColor(l: 0.72, c: 0.142, h: 264.64) : OKLCHColor(l: 0.4794, c: 0.2946, h: 264.64)).swiftUIColor,
            brandZhipuGround: isDark ? brandPaper : OKLCHColor(l: 0.2931, c: 0, h: 0).swiftUIColor,
            brandZhipuFg: OKLCHColor(l: 1, c: 0, h: 0).swiftUIColor,
            brandSiliconFlowFg: (isDark ? OKLCHColor(l: 0.72, c: 0.153, h: 288.18) : OKLCHColor(l: 0.5194, c: 0.2684, h: 288.18)).swiftUIColor
        )
    }
}

public extension MochyTokens {
    private var fixed: MochySchemeConstants { isDark ? .dark : .light }

    // Emissive status lamps (Display-P3 wide gamut)
    var lampOk: Color { fixed.lampOk }
    var lampRun: Color { fixed.lampRun }
    var lampRunGlow: Color { fixed.lampRunGlow }
    var lampWarn: Color { fixed.lampWarn }
    var lampErr: Color { fixed.lampErr }

    // Status paints
    var ok: Color { fixed.ok }
    var okInk: Color { fixed.okInk }
    var okHover: Color { fixed.okHover }
    var okSoft: Color { fixed.okSoft }
    var onOk: Color { fixed.onOk }
    var run: Color { fixed.run }
    var runInk: Color { fixed.runInk }
    var runSoft: Color { fixed.runSoft }
    var warn: Color { fixed.warn }
    var warnInk: Color { fixed.warnInk }
    var warnSoft: Color { fixed.warnSoft }
    var onWarn: Color { fixed.onWarn }
    var danger: Color { fixed.danger }
    var dangerInk: Color { fixed.dangerInk }
    var dangerHover: Color { fixed.dangerHover }
    var dangerSoft: Color { fixed.dangerSoft }
    var onDanger: Color { fixed.onDanger }

    // Control & terminal constants
    var switchThumbOff: Color { fixed.switchThumbOff }
    var terminal: Color { fixed.terminal }

    // Code syntax highlighting & diff bands (design-tokens.css / code-highlight.css)
    var codeKeyword: Color { fixed.codeKeyword }
    var codeEntity: Color { fixed.codeEntity }
    var codeConstant: Color { fixed.codeConstant }
    var codeString: Color { fixed.codeString }
    var codeBuiltin: Color { fixed.codeBuiltin }
    var codeComment: Color { fixed.codeComment }
    var codeTag: Color { fixed.codeTag }
    var codeBullet: Color { fixed.codeBullet }
    var codeAdditionBg: Color { fixed.codeAdditionBg }
    var codeDeletionBg: Color { fixed.codeDeletionBg }

    // Thinking slider
    var thinking: Color { fixed.thinking }
    var thinkingInk: Color { fixed.thinkingInk }
    var thinkingUltraFrom: Color { fixed.thinkingUltraFrom }
    var thinkingUltraMid: Color { fixed.thinkingUltraMid }
    var thinkingUltraTo: Color { fixed.thinkingUltraTo }
    var thinkingUltraInk: Color { fixed.thinkingUltraInk }

    // Brand mark tokens (brand-tokens.css)
    var brandPaper: Color { fixed.brandPaper }
    var brandMonoFg: Color { fixed.brandMonoFg }
    var brandMochyGround: Color { fixed.brandMochyGround }
    var brandMochyFg: Color { fixed.brandMochyFg }
    var brandKimiGround: Color { fixed.brandKimiGround }
    var brandXiaomiGround: Color { fixed.brandXiaomiGround }
    var brandOpenRouterGround: Color { fixed.brandOpenRouterGround }
    var brandOpenRouterFg: Color { fixed.brandOpenRouterFg }
    var brandAiHubMixGround: Color { fixed.brandAiHubMixGround }
    var brandAiHubMixFg: Color { fixed.brandAiHubMixFg }
    var brandClaudeFg: Color { fixed.brandClaudeFg }
    var brandDeepseekFg: Color { fixed.brandDeepseekFg }
    var brandQwenFg: Color { fixed.brandQwenFg }
    var brandZhipuGround: Color { fixed.brandZhipuGround }
    var brandZhipuFg: Color { fixed.brandZhipuFg }
    var brandSiliconFlowFg: Color { fixed.brandSiliconFlowFg }
}
