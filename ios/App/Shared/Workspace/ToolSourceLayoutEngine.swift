import Foundation
import MochyCore

/// Faithful Swift port of `web/src/components/tool-source/sourceLayout.ts`:
/// lays out a tool call's raw arguments or result without altering a single character,
/// expanding canonical multi-line JSON strings into decoded sub-blocks and marking
/// invisible/control/trailing whitespace characters without contaminating clipboard copies.
enum ToolSourceLayoutEngine {
    enum ToolSourceTokenKind: Sendable, Equatable {
        case key, string, number, literal, punct, space, text
    }

    enum ToolSourceMark: Sendable, Equatable {
        case tab, trail, ctrl, hidden
    }

    struct ToolSourceRun: Sendable, Equatable {
        var text: String
        var kind: ToolSourceTokenKind
        var mark: ToolSourceMark?
        var label: String?
    }

    struct ToolSourceLine: Sendable, Equatable {
        var no: String
        var own: String?
        var runs: [ToolSourceRun]
    }

    struct ToolSourceStringBlock: Sendable, Equatable {
        var lines: [ToolSourceLine]
        var open: Bool
    }

    enum ToolSourceRowItem: Sendable, Equatable {
        case run(ToolSourceRun)
        case block(ToolSourceStringBlock)
    }

    struct ToolSourceRow: Sendable, Equatable {
        var depth: Int
        var items: [ToolSourceRowItem]
    }

    enum ToolSourceJsonStyle: Sendable, Equatable {
        case compact
        case spaced
    }

    enum ToolSourceLayout: Sendable, Equatable {
        case json(style: ToolSourceJsonStyle?, partial: Bool, rows: [ToolSourceRow])
        case read(lines: [ToolSourceLine])
        case text(lines: [ToolSourceLine])

        var formatBadge: String {
            switch self {
            case .json(let style, _, _): style == .spaced ? "JSON · 空格" : "JSON"
            case .read: "Read"
            case .text: "文本"
            }
        }
    }

    enum ToolSourcePart: Sendable { case args, result }

    static func layout(_ text: String, tool: String, part: ToolSourcePart, streaming: Bool = false) -> ToolSourceLayout {
        if let json = layoutJson(text, streaming: part == .args && streaming) {
            return json
        }
        if part == .result && tool.lowercased().contains("read"), let read = layoutRead(text) {
            return read
        }
        return layoutText(text)
    }

    // MARK: - Character Marking

    static func lineRuns(_ text: String, kind: ToolSourceTokenKind) -> [ToolSourceRun] {
        var trailingSpaces = 0
        var endIdx = text.endIndex
        while endIdx > text.startIndex {
            let prev = text.index(before: endIdx)
            if text[prev] == " " {
                trailingSpaces += 1
                endIdx = prev
            } else {
                break
            }
        }
        var runs = markRuns(String(text[..<endIdx]), kind: kind)
        for _ in 0..<trailingSpaces {
            runs.append(ToolSourceRun(text: " ", kind: kind, mark: .trail, label: "·"))
        }
        return runs
    }

    private static func markRuns(_ text: String, kind: ToolSourceTokenKind) -> [ToolSourceRun] {
        var out: [ToolSourceRun] = []
        var buffer = ""

        func flushBuffer() {
            if !buffer.isEmpty {
                out.append(ToolSourceRun(text: buffer, kind: kind, mark: nil, label: nil))
                buffer.removeAll(keepingCapacity: true)
            }
        }

        for scalar in text.unicodeScalars {
            let v = scalar.value
            if v == 0x09 {
                flushBuffer()
                out.append(ToolSourceRun(text: "\t", kind: kind, mark: .tab, label: "→"))
            } else if (v <= 0x08) || (v >= 0x0B && v <= 0x1F) || (v >= 0x7F && v <= 0x9F) {
                flushBuffer()
                let label: String = (v < 0x20 ? UnicodeScalar(0x2400 + v).map(String.init) : nil)
                    ?? (v == 0x7F ? "\u{2421}" : String(format: "U+%04X", v))
                out.append(ToolSourceRun(text: String(scalar), kind: kind, mark: .ctrl, label: label))
            } else if isHiddenScalar(scalar) {
                flushBuffer()
                out.append(ToolSourceRun(text: String(scalar), kind: kind, mark: .hidden, label: String(format: "‹U+%04X›", v)))
            } else {
                buffer.unicodeScalars.append(scalar)
            }
        }
        flushBuffer()
        return out
    }

    private static func isHiddenScalar(_ scalar: UnicodeScalar) -> Bool {
        let v = scalar.value
        if v == 0x20 { return false }
        if v == 0x2028 || v == 0x2029 || v == 0x00A0 || v == 0xFEFF { return true }
        if (0x200B...0x200F).contains(v) || (0x202A...0x202E).contains(v) || (0x2060...0x206F).contains(v) {
            return true
        }
        return scalar.properties.isDefaultIgnorableCodePoint
            || (scalar.properties.generalCategory == .spaceSeparator && v != 0x20)
    }

    // MARK: - JSON Layout

    private static func layoutJson(_ text: String, streaming: Bool) -> ToolSourceLayout? {
        let (tokens, status) = ToolSourceJsonLexer.lex(text)
        if status == .invalid || (status == .prefix && !streaming) { return nil }
        guard let first = tokens.first, first.kind != .space else { return nil }
        if status == .complete, tokens.last?.kind == .space { return nil }

        guard let style = detectStyle(tokens) else { return nil }
        var rows = buildRows(tokens)

        if status == .prefix, tokens.last?.kind == .space,
           var lastRow = rows.popLast(),
           case .run(var lastRun) = lastRow.items.last,
           lastRun.kind == .space {
            lastRun.mark = .trail
            lastRun.label = "·"
            lastRow.items[lastRow.items.count - 1] = .run(lastRun)
            rows.append(lastRow)
        }

        let resolvedStyle: ToolSourceJsonStyle? = style ?? (status == .complete ? .compact : nil)
        return .json(style: resolvedStyle, partial: status == .prefix, rows: rows)
    }

    private static func detectStyle(_ tokens: [ToolSourceJsonLexer.ToolJsonToken]) -> ToolSourceJsonStyle?? {
        var style: ToolSourceJsonStyle?
        for i in tokens.indices {
            let tok = tokens[i]
            if tok.kind == .space {
                guard tok.text == " ", i > 0,
                      tokens[i - 1].kind == .colon || tokens[i - 1].kind == .comma else {
                    return nil
                }
                continue
            }
            if tok.kind != .colon && tok.kind != .comma { continue }
            guard i + 1 < tokens.count else { continue }
            let nextStyle: ToolSourceJsonStyle = tokens[i + 1].kind == .space ? .spaced : .compact
            if let existing = style, existing != nextStyle { return nil }
            style = nextStyle
        }
        return .some(style)
    }

    private static func buildRows(_ tokens: [ToolSourceJsonLexer.ToolJsonToken]) -> [ToolSourceRow] {
        var rows: [ToolSourceRow] = []
        var row = ToolSourceRow(depth: 0, items: [])
        var prevSig: ToolSourceJsonLexer.ToolJsonToken.ToolJsonTokenKind?

        func startRow(_ depth: Int) {
            if !row.items.isEmpty { rows.append(row) }
            row = ToolSourceRow(depth: depth, items: [])
        }

        func nextSig(from idx: Int) -> ToolSourceJsonLexer.ToolJsonToken.ToolJsonTokenKind? {
            var j = idx
            while j < tokens.count {
                if tokens[j].kind != .space { return tokens[j].kind }
                j += 1
            }
            return nil
        }

        var i = 0
        while i < tokens.count {
            let tok = tokens[i]
            switch tok.kind {
            case .open:
                row.items.append(.run(ToolSourceRun(text: tok.text, kind: .punct)))
                if nextSig(from: i + 1) != .close { startRow(row.depth + 1) }
                prevSig = .open
            case .close:
                if prevSig != .open { startRow(max(0, row.depth - 1)) }
                row.items.append(.run(ToolSourceRun(text: tok.text, kind: .punct)))
                prevSig = .close
            case .comma:
                row.items.append(.run(ToolSourceRun(text: tok.text, kind: .punct)))
                if i + 1 < tokens.count && tokens[i + 1].kind == .space {
                    row.items.append(.run(ToolSourceRun(text: tokens[i + 1].text, kind: .space)))
                    i += 1
                }
                startRow(row.depth)
                prevSig = .comma
            case .colon:
                row.items.append(.run(ToolSourceRun(text: tok.text, kind: .punct)))
                prevSig = .colon
            case .space:
                row.items.append(.run(ToolSourceRun(text: tok.text, kind: .space)))
            case .string:
                if let block = decodeMultilineBlock(tok) {
                    row.items.append(.block(block))
                } else {
                    for r in markRuns(tok.text, kind: .string) { row.items.append(.run(r)) }
                }
                prevSig = .string
            case .key:
                for r in markRuns(tok.text, kind: .key) { row.items.append(.run(r)) }
                prevSig = .key
            case .number:
                row.items.append(.run(ToolSourceRun(text: tok.text, kind: .number)))
                prevSig = .number
            case .literal:
                row.items.append(.run(ToolSourceRun(text: tok.text, kind: .literal)))
                prevSig = .literal
            }
            i += 1
        }
        if !row.items.isEmpty { rows.append(row) }
        return rows
    }

    private static func decodeMultilineBlock(_ tok: ToolSourceJsonLexer.ToolJsonToken) -> ToolSourceStringBlock? {
        guard tok.text.contains("\\n") else { return nil }
        let jsonStr = tok.open ? (tok.text + "\"") : tok.text
        guard let decoded = ToolSourceDecoding.unescapeJSONString(jsonStr),
              decoded.contains("\n") else {
            return nil
        }
        let rawLines = decoded.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
        let lines = rawLines.enumerated().map { idx, line in
            ToolSourceLine(no: "\(idx + 1)", own: nil, runs: lineRuns(line, kind: .string))
        }
        return ToolSourceStringBlock(lines: lines, open: tok.open)
    }

    // MARK: - Read & Plain Text

    private static func layoutRead(_ text: String) -> ToolSourceLayout? {
        let raw = text.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
        var first = -1, last = -1, lastNo = -1
        for (i, line) in raw.enumerated() {
            guard let tabIdx = line.firstIndex(of: "\t") else { continue }
            let prefix = String(line[..<tabIdx])
            guard !prefix.isEmpty, prefix.count <= 15, prefix.allSatisfy(\.isNumber),
                  let num = Int(prefix) else { continue }
            if first < 0 { first = i }
            else if i != last + 1 || num != lastNo + 1 { return nil }
            last = i; lastNo = num
        }
        guard first >= 0 else { return nil }
        let lines = raw.enumerated().map { i, line -> ToolSourceLine in
            if i >= first && i <= last, let tabIdx = line.firstIndex(of: "\t") {
                let digits = String(line[..<tabIdx])
                let rest = String(line[line.index(after: tabIdx)...])
                return ToolSourceLine(no: digits, own: digits + "\t", runs: lineRuns(rest, kind: .text))
            }
            return ToolSourceLine(no: "–", own: nil, runs: lineRuns(line, kind: .text))
        }
        return .read(lines: lines)
    }

    private static func layoutText(_ text: String) -> ToolSourceLayout {
        let raw = text.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
        let lines = raw.enumerated().map { idx, line in
            ToolSourceLine(no: "\(idx + 1)", own: nil, runs: lineRuns(line, kind: .text))
        }
        return .text(lines: lines)
    }
}
