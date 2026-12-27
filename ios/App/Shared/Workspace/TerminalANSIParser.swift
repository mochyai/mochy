import Foundation
import SwiftUI

/// Styled terminal scrollback line produced by `TerminalANSIParser`.
struct TerminalStyledLine: Identifiable, Equatable, Sendable {
    let id: Int
    var text: AttributedString
}

/// Pure-Swift incremental ANSI / VT100 terminal output parser with bounded scrollback.
/// Safely strips dangerous OSC sequences (OSC 0/2/8/52), renders 16/256/truecolor SGR styles,
/// and handles carriage return (`\r`), backspace (`\u{08}`), tab (`\t`), and split UTF-8 chunks.
struct TerminalANSIParser: Sendable {
    private enum ParseState: Sendable {
        case ground
        case escape
        case csi(String)
        case osc(escaped: Bool)
        case charset
    }

    static let maxScrollbackLines = 2000

    private var pendingUTF8 = Data()
    private var state: ParseState = .ground
    private var currentStyle = TerminalSpanStyle.default
    private var nextLineId: Int = 1

    private var completedLines: [TerminalStyledLine] = []
    private var currentCells: [TerminalStyledCell] = []
    private var cursorCol: Int = 0
    private var currentLineId: Int = 0
    private(set) var totalEvictedLines: Int = 0

    init() {}

    mutating func reset() {
        pendingUTF8.removeAll(keepingCapacity: false)
        state = .ground
        currentStyle = .default
        completedLines.removeAll(keepingCapacity: false)
        currentCells.removeAll(keepingCapacity: false)
        cursorCol = 0
        totalEvictedLines = 0
        currentLineId = nextLineId
        nextLineId &+= 1
    }

    mutating func append(data: Data) {
        guard !data.isEmpty else { return }
        var combined = pendingUTF8
        combined.append(data)
        pendingUTF8.removeAll(keepingCapacity: true)

        let (decodable, remainder) = Self.splitValidUTF8(combined)
        pendingUTF8 = remainder
        guard !decodable.isEmpty else { return }
        append(string: String(decoding: decodable, as: UTF8.self))
    }

    mutating func append(string: String) {
        // Iterate Unicode scalars rather than Swift `Character` grapheme clusters so `\r\n`
        // is processed as carriage return followed by newline instead of being merged and dropped.
        for scalar in string.unicodeScalars {
            processScalar(scalar)
        }
    }

    mutating func appendSystemNotice(_ message: String) {
        if !currentCells.isEmpty { commitCurrentLine() }
        let savedStyle = currentStyle
        currentStyle = TerminalSpanStyle(foreground: Color.white.opacity(0.55), dim: true)
        append(string: message)
        commitCurrentLine()
        currentStyle = savedStyle
    }

    func snapshotLines() -> [TerminalStyledLine] {
        var result = completedLines
        if !currentCells.isEmpty || result.isEmpty {
            result.append(
                TerminalStyledLine(
                    id: currentLineId,
                    text: TerminalANSIColors.buildAttributedLine(currentCells)
                )
            )
        }
        return result
    }

    // MARK: - State Machine

    private mutating func processScalar(_ scalar: UnicodeScalar) {
        switch state {
        case .ground:
            switch scalar {
            case "\u{1B}": state = .escape
            case "\n": commitCurrentLine()
            case "\r": cursorCol = 0
            case "\u{08}", "\u{7F}":
                if cursorCol > 0 { cursorCol -= 1 }
            case "\t":
                let spaces = 8 - (cursorCol % 8)
                for _ in 0..<spaces { writeCell(" ") }
            case "\u{07}":
                break
            default:
                if scalar.value < 0x20 { break }
                if Self.isCombiningScalar(scalar) {
                    appendCombiningScalar(scalar)
                } else {
                    writeCell(Character(scalar))
                }
            }

        case .escape:
            switch scalar {
            case "[": state = .csi("")
            case "]": state = .osc(escaped: false)
            case "(", ")", "*", "+": state = .charset
            case "c":
                totalEvictedLines += completedLines.count
                completedLines.removeAll(keepingCapacity: true)
                currentCells.removeAll(keepingCapacity: true)
                cursorCol = 0
                currentStyle = .default
                state = .ground
            default: state = .ground
            }

        case .charset:
            state = .ground

        case .osc(let escaped):
            if scalar == "\u{07}" || (escaped && scalar == "\\") {
                state = .ground
            } else {
                state = .osc(escaped: scalar == "\u{1B}")
            }

        case .csi(var params):
            if scalar.value >= 0x40 && scalar.value <= 0x7E {
                handleCSI(params: params, command: scalar)
                state = .ground
            } else {
                if params.unicodeScalars.count < 64 { params.unicodeScalars.append(scalar) }
                state = .csi(params)
            }
        }
    }

    private static func isCombiningScalar(_ scalar: UnicodeScalar) -> Bool {
        let props = scalar.properties
        return props.isGraphemeExtend
            || props.generalCategory == .nonspacingMark
            || props.generalCategory == .enclosingMark
    }

    private mutating func appendCombiningScalar(_ scalar: UnicodeScalar) {
        guard cursorCol > 0 else { return }
        let prevIndex = cursorCol - 1
        guard prevIndex < currentCells.count else { return }
        var combined = String(currentCells[prevIndex].char)
        combined.unicodeScalars.append(scalar)
        if combined.count == 1, let merged = combined.first {
            currentCells[prevIndex].char = merged
        }
    }

    private mutating func writeCell(_ ch: Character) {
        while currentCells.count < cursorCol {
            currentCells.append(TerminalStyledCell(char: " ", style: .default))
        }
        let cell = TerminalStyledCell(char: ch, style: currentStyle)
        if cursorCol < currentCells.count {
            currentCells[cursorCol] = cell
        } else {
            currentCells.append(cell)
        }
        cursorCol += 1
    }

    private mutating func commitCurrentLine() {
        completedLines.append(
            TerminalStyledLine(
                id: currentLineId,
                text: TerminalANSIColors.buildAttributedLine(currentCells)
            )
        )
        if completedLines.count > Self.maxScrollbackLines {
            let overflow = completedLines.count - Self.maxScrollbackLines
            completedLines.removeFirst(overflow)
            totalEvictedLines += overflow
        }
        currentCells.removeAll(keepingCapacity: true)
        cursorCol = 0
        currentLineId = nextLineId
        nextLineId &+= 1
    }

    private mutating func handleCSI(params: String, command: UnicodeScalar) {
        switch command {
        case "m":
            applySGR(params)
        case "K":
            let mode = Int(params) ?? 0
            if mode == 0, cursorCol < currentCells.count {
                currentCells.removeSubrange(cursorCol..<currentCells.count)
            } else if mode == 1 {
                for i in 0..<min(cursorCol + 1, currentCells.count) {
                    currentCells[i] = TerminalStyledCell(char: " ", style: .default)
                }
            } else if mode == 2 {
                currentCells.removeAll(keepingCapacity: true)
                cursorCol = 0
            }
        case "J":
            let mode = Int(params) ?? 0
            if mode == 2 || mode == 3 {
                totalEvictedLines += completedLines.count
                completedLines.removeAll(keepingCapacity: true)
                currentCells.removeAll(keepingCapacity: true)
                cursorCol = 0
            }
        case "C":
            cursorCol += max(1, Int(params) ?? 1)
        case "D":
            cursorCol = max(0, cursorCol - max(1, Int(params) ?? 1))
        case "G":
            cursorCol = max(1, Int(params) ?? 1) - 1
        case "P":
            let n = max(1, Int(params) ?? 1)
            if cursorCol < currentCells.count {
                currentCells.removeSubrange(cursorCol..<min(currentCells.count, cursorCol + n))
            }
        default:
            break
        }
    }

    private mutating func applySGR(_ raw: String) {
        let codes: [Int] = raw.isEmpty
            ? [0]
            : raw.split(separator: ";", omittingEmptySubsequences: false).map { Int($0) ?? 0 }

        var idx = 0
        while idx < codes.count {
            let code = codes[idx]
            switch code {
            case 0: currentStyle = .default
            case 1: currentStyle.bold = true
            case 2: currentStyle.dim = true
            case 3: currentStyle.italic = true
            case 4: currentStyle.underline = true
            case 7: currentStyle.inverse = true
            case 22:
                currentStyle.bold = false
                currentStyle.dim = false
            case 23: currentStyle.italic = false
            case 24: currentStyle.underline = false
            case 27: currentStyle.inverse = false
            case 30...37: currentStyle.foreground = TerminalANSIColors.ansi16Color(code - 30, bright: false)
            case 39: currentStyle.foreground = nil
            case 40...47: currentStyle.background = TerminalANSIColors.ansi16Color(code - 40, bright: false)
            case 49: currentStyle.background = nil
            case 90...97: currentStyle.foreground = TerminalANSIColors.ansi16Color(code - 90, bright: true)
            case 100...107: currentStyle.background = TerminalANSIColors.ansi16Color(code - 100, bright: true)
            case 38, 48:
                let isFg = code == 38
                if idx + 1 < codes.count {
                    let mode = codes[idx + 1]
                    if mode == 5, idx + 2 < codes.count {
                        let color = TerminalANSIColors.ansi256Color(codes[idx + 2])
                        if isFg { currentStyle.foreground = color } else { currentStyle.background = color }
                        idx += 2
                    } else if mode == 2, idx + 4 < codes.count {
                        let color = Color(
                            red: Double(min(max(codes[idx + 2], 0), 255)) / 255.0,
                            green: Double(min(max(codes[idx + 3], 0), 255)) / 255.0,
                            blue: Double(min(max(codes[idx + 4], 0), 255)) / 255.0
                        )
                        if isFg { currentStyle.foreground = color } else { currentStyle.background = color }
                        idx += 4
                    }
                }
            default:
                break
            }
            idx += 1
        }
    }

    private static func splitValidUTF8(_ data: Data) -> (Data, Data) {
        let count = data.count
        guard count > 0 else { return (Data(), Data()) }
        for back in 1...min(count, 4) {
            let byte = data[data.index(data.endIndex, offsetBy: -back)]
            if (byte & 0xC0) == 0x80 { continue }
            let expectedLen: Int
            if (byte & 0x80) == 0x00 { expectedLen = 1 }
            else if (byte & 0xE0) == 0xC0 { expectedLen = 2 }
            else if (byte & 0xF0) == 0xE0 { expectedLen = 3 }
            else if (byte & 0xF8) == 0xF0 { expectedLen = 4 }
            else { return (data, Data()) }
            if back < expectedLen {
                let splitPoint = count - back
                return (data.prefix(splitPoint), data.suffix(back))
            }
            return (data, Data())
        }
        return (data, Data())
    }
}
