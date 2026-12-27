import SwiftUI

/// Style state and ANSI 16/256 color lookup tables for `TerminalANSIParser`.
struct TerminalSpanStyle: Equatable, Sendable {
    var foreground: Color?
    var background: Color?
    var bold: Bool = false
    var dim: Bool = false
    var italic: Bool = false
    var underline: Bool = false
    var inverse: Bool = false

    static let `default` = TerminalSpanStyle()
}

struct TerminalStyledCell: Equatable, Sendable {
    var char: Character
    var style: TerminalSpanStyle
}

enum TerminalANSIColors {
    static let defaultForeground = Color(red: 0.898, green: 0.906, blue: 0.922) // #e5e7eb

    static func buildAttributedLine(_ cells: [TerminalStyledCell]) -> AttributedString {
        guard !cells.isEmpty else { return AttributedString(" ") }
        var output = AttributedString()
        var runStart = 0

        while runStart < cells.count {
            let style = cells[runStart].style
            var runEnd = runStart + 1
            while runEnd < cells.count && cells[runEnd].style == style {
                runEnd += 1
            }
            let rawText = String(cells[runStart..<runEnd].map(\.char))
            var segment = AttributedString(rawText)

            let baseFg = style.foreground ?? defaultForeground
            let fgColor = style.inverse ? Color(red: 0.06, green: 0.07, blue: 0.09) : baseFg
            segment.foregroundColor = style.dim ? fgColor.opacity(0.6) : fgColor

            if style.inverse {
                segment.backgroundColor = baseFg
            } else if let bg = style.background {
                segment.backgroundColor = bg
            }
            if style.underline {
                segment.underlineStyle = .single
            }
            if style.bold || style.italic {
                segment.inlinePresentationIntent = style.bold && style.italic
                    ? [.stronglyEmphasized, .emphasized]
                    : (style.bold ? .stronglyEmphasized : .emphasized)
            }
            output.append(segment)
            runStart = runEnd
        }
        return output
    }

    static func ansi16Color(_ index: Int, bright: Bool) -> Color {
        if bright {
            switch index {
            case 0: return Color(red: 0.45, green: 0.50, blue: 0.58)
            case 1: return Color(red: 0.98, green: 0.45, blue: 0.45)
            case 2: return Color(red: 0.48, green: 0.89, blue: 0.62)
            case 3: return Color(red: 0.99, green: 0.86, blue: 0.44)
            case 4: return Color(red: 0.58, green: 0.77, blue: 0.99)
            case 5: return Color(red: 0.85, green: 0.62, blue: 0.99)
            case 6: return Color(red: 0.42, green: 0.91, blue: 0.95)
            default: return Color(red: 0.97, green: 0.98, blue: 0.99)
            }
        }
        switch index {
        case 0: return Color(red: 0.20, green: 0.24, blue: 0.30)
        case 1: return Color(red: 0.94, green: 0.35, blue: 0.35)
        case 2: return Color(red: 0.32, green: 0.80, blue: 0.52)
        case 3: return Color(red: 0.95, green: 0.76, blue: 0.30)
        case 4: return Color(red: 0.40, green: 0.66, blue: 0.98)
        case 5: return Color(red: 0.76, green: 0.50, blue: 0.96)
        case 6: return Color(red: 0.25, green: 0.82, blue: 0.88)
        default: return defaultForeground
        }
    }

    static func ansi256Color(_ idx: Int) -> Color {
        let clamped = min(max(idx, 0), 255)
        if clamped < 8 { return ansi16Color(clamped, bright: false) }
        if clamped < 16 { return ansi16Color(clamped - 8, bright: true) }
        if clamped < 232 {
            let n = clamped - 16
            let r = (n / 36) % 6
            let g = (n / 6) % 6
            let b = n % 6
            let levels: [Double] = [0, 95, 135, 175, 215, 255]
            return Color(red: levels[r] / 255.0, green: levels[g] / 255.0, blue: levels[b] / 255.0)
        }
        let gray = Double(8 + (clamped - 232) * 10) / 255.0
        return Color(red: gray, green: gray, blue: gray)
    }
}
