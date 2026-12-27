import SwiftUI

/// Block-level AST produced by `MarkdownBlockParser`.
enum MarkdownBlock: Sendable {
    case heading(level: Int, text: String)
    case paragraph(String)
    case code(language: String, content: String)
    case blockquote([String])
    case list([MarkdownListItem])
    case table(headers: [String], alignments: [HorizontalAlignment], rows: [[String]])
    case thematicBreak
    case attachmentImage(alt: String, ref: String)
}

struct MarkdownListItem: Sendable {
    let indent: Int
    let marker: Marker
    let text: String

    enum Marker: Sendable {
        case bullet
        case ordered(String)
        case task(checked: Bool)
    }
}

enum MarkdownBlockParser {
    private static let attachmentImageRegex: NSRegularExpression? = {
        do {
            return try NSRegularExpression(pattern: #"^!\[([^\]]*)\]\((attachment:/[^)\s]+)\)$"#)
        } catch {
            assertionFailure("Invalid attachment image regex: \(error)")
            return nil
        }
    }()

    static func parse(_ input: String) -> [MarkdownBlock] {
        let lines = input.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
        var blocks: [MarkdownBlock] = []
        var index = 0

        while index < lines.count {
            let line = lines[index]
            let trimmed = line.trimmingCharacters(in: .whitespaces)

            if trimmed.isEmpty {
                index += 1
                continue
            }

            if let fence = parseFenceOpen(trimmed) {
                let (code, nextIdx) = consumeCodeFence(lines: lines, start: index + 1, fenceChar: fence.char, fenceCount: fence.count)
                blocks.append(.code(language: fence.language, content: code))
                index = nextIdx
                continue
            }

            if let img = parseAttachmentImage(trimmed) {
                blocks.append(.attachmentImage(alt: img.alt, ref: img.ref))
                index += 1
                continue
            }

            if isThematicBreak(trimmed) {
                blocks.append(.thematicBreak)
                index += 1
                continue
            }

            if let heading = parseHeading(trimmed) {
                blocks.append(.heading(level: heading.level, text: heading.text))
                index += 1
                continue
            }

            if trimmed.hasPrefix(">") {
                var quoteLines: [String] = []
                while index < lines.count {
                    let t = lines[index].trimmingCharacters(in: .whitespaces)
                    guard t.hasPrefix(">") else { break }
                    var content = String(t.dropFirst())
                    if content.hasPrefix(" ") { content.removeFirst() }
                    quoteLines.append(content)
                    index += 1
                }
                blocks.append(.blockquote(quoteLines))
                continue
            }

            if index + 1 < lines.count,
               let table = parseTable(lines: lines, start: index) {
                blocks.append(.table(headers: table.headers, alignments: table.alignments, rows: table.rows))
                index = table.nextIndex
                continue
            }

            if parseListItem(line) != nil {
                var items: [MarkdownListItem] = []
                while index < lines.count {
                    if let item = parseListItem(lines[index]) {
                        items.append(item)
                        index += 1
                    } else if lines[index].trimmingCharacters(in: .whitespaces).isEmpty {
                        if index + 1 < lines.count, parseListItem(lines[index + 1]) != nil {
                            index += 1
                            continue
                        }
                        break
                    } else {
                        break
                    }
                }
                blocks.append(.list(items))
                continue
            }

            var paraLines: [String] = []
            while index < lines.count {
                let current = lines[index]
                let currentTrimmed = current.trimmingCharacters(in: .whitespaces)
                if currentTrimmed.isEmpty
                    || parseFenceOpen(currentTrimmed) != nil
                    || parseAttachmentImage(currentTrimmed) != nil
                    || isThematicBreak(currentTrimmed)
                    || parseHeading(currentTrimmed) != nil
                    || currentTrimmed.hasPrefix(">")
                    || parseListItem(current) != nil
                    || (index + 1 < lines.count && isTableStart(lines: lines, at: index)) {
                    break
                }
                paraLines.append(current)
                index += 1
            }
            if !paraLines.isEmpty {
                blocks.append(.paragraph(paraLines.joined(separator: "\n")))
            }
        }

        return blocks
    }

    // MARK: - Block Matchers

    private static func parseAttachmentImage(_ trimmed: String) -> (alt: String, ref: String)? {
        guard let regex = attachmentImageRegex,
              let match = regex.firstMatch(in: trimmed, range: NSRange(trimmed.startIndex..., in: trimmed)),
              let altRange = Range(match.range(at: 1), in: trimmed),
              let refRange = Range(match.range(at: 2), in: trimmed) else {
            return nil
        }
        return (String(trimmed[altRange]), String(trimmed[refRange]))
    }

    private static func parseFenceOpen(_ trimmed: String) -> (char: Character, count: Int, language: String)? {
        guard let first = trimmed.first, first == "`" || first == "~" else { return nil }
        let count = trimmed.prefix(while: { $0 == first }).count
        guard count >= 3 else { return nil }
        let rest = String(trimmed.dropFirst(count)).trimmingCharacters(in: .whitespaces)
        if first == "`", rest.contains("`") { return nil }
        let lang = rest.split(whereSeparator: \.isWhitespace).first.map(String.init) ?? ""
        return (first, count, lang)
    }

    private static func consumeCodeFence(
        lines: [String],
        start: Int,
        fenceChar: Character,
        fenceCount: Int
    ) -> (String, Int) {
        var codeLines: [String] = []
        var idx = start
        while idx < lines.count {
            let t = lines[idx].trimmingCharacters(in: .whitespaces)
            if t.first == fenceChar,
               t.prefix(while: { $0 == fenceChar }).count >= fenceCount,
               t.drop(while: { $0 == fenceChar }).trimmingCharacters(in: .whitespaces).isEmpty {
                return (codeLines.joined(separator: "\n"), idx + 1)
            }
            codeLines.append(lines[idx])
            idx += 1
        }
        return (codeLines.joined(separator: "\n"), idx)
    }

    private static func isThematicBreak(_ trimmed: String) -> Bool {
        let stripped = trimmed.filter { !$0.isWhitespace }
        guard stripped.count >= 3, let first = stripped.first, "-*_".contains(first) else { return false }
        return stripped.allSatisfy { $0 == first }
    }

    private static func parseHeading(_ trimmed: String) -> (level: Int, text: String)? {
        let hashes = trimmed.prefix(while: { $0 == "#" }).count
        guard (1...6).contains(hashes) else { return nil }
        let remainder = trimmed.dropFirst(hashes)
        guard remainder.first == " " || remainder.first == "\t" else { return nil }
        let text = remainder.trimmingCharacters(in: .whitespaces)
        return text.isEmpty ? nil : (hashes, text)
    }

    private static func parseListItem(_ line: String) -> MarkdownListItem? {
        let leadingSpaces = line.prefix(while: { $0 == " " || $0 == "\t" }).reduce(0) { acc, ch in
            acc + (ch == "\t" ? 2 : 1)
        }
        let indent = min(leadingSpaces / 2, 3)
        let trimmed = line.trimmingCharacters(in: .whitespaces)

        if trimmed.hasPrefix("- ") || trimmed.hasPrefix("* ") || trimmed.hasPrefix("+ ") {
            let body = String(trimmed.dropFirst(2))
            if body.hasPrefix("[x] ") || body.hasPrefix("[X] ") {
                return MarkdownListItem(indent: indent, marker: .task(checked: true), text: String(body.dropFirst(4)))
            }
            if body.hasPrefix("[ ] ") {
                return MarkdownListItem(indent: indent, marker: .task(checked: false), text: String(body.dropFirst(4)))
            }
            return MarkdownListItem(indent: indent, marker: .bullet, text: body)
        }

        let digits = trimmed.prefix(while: \.isNumber)
        if !digits.isEmpty, digits.count <= 4 {
            let afterDigits = trimmed.dropFirst(digits.count)
            if afterDigits.hasPrefix(". ") || afterDigits.hasPrefix(") ") {
                let body = String(afterDigits.dropFirst(2))
                return MarkdownListItem(indent: indent, marker: .ordered("\(digits)."), text: body)
            }
        }
        return nil
    }

    private static func isTableStart(lines: [String], at index: Int) -> Bool {
        parseTable(lines: lines, start: index) != nil
    }

    private static func parseTable(
        lines: [String],
        start: Int
    ) -> (headers: [String], alignments: [HorizontalAlignment], rows: [[String]], nextIndex: Int)? {
        guard start + 1 < lines.count else { return nil }
        let headerLine = lines[start].trimmingCharacters(in: .whitespaces)
        let separatorLine = lines[start + 1].trimmingCharacters(in: .whitespaces)
        guard headerLine.contains("|"), separatorLine.contains("|") else { return nil }

        let headers = splitTableRow(headerLine)
        let separators = splitTableRow(separatorLine)
        guard !headers.isEmpty, separators.count == headers.count else { return nil }

        var alignments: [HorizontalAlignment] = []
        for cell in separators {
            let c = cell.trimmingCharacters(in: .whitespaces)
            let stripped = c.trimmingCharacters(in: CharacterSet(charactersIn: ":"))
            guard stripped.count >= 3, stripped.allSatisfy({ $0 == "-" }) else { return nil }
            let left = c.hasPrefix(":")
            let right = c.hasSuffix(":")
            if left && right {
                alignments.append(.center)
            } else if right {
                alignments.append(.trailing)
            } else {
                alignments.append(.leading)
            }
        }

        var rows: [[String]] = []
        var idx = start + 2
        while idx < lines.count {
            let raw = lines[idx].trimmingCharacters(in: .whitespaces)
            guard !raw.isEmpty, raw.contains("|") else { break }
            var cells = splitTableRow(raw)
            while cells.count < headers.count { cells.append("") }
            if cells.count > headers.count { cells = Array(cells.prefix(headers.count)) }
            rows.append(cells)
            idx += 1
        }
        return (headers, alignments, rows, idx)
    }

    private static func splitTableRow(_ line: String) -> [String] {
        var working = line
        if working.hasPrefix("|") { working.removeFirst() }
        if working.hasSuffix("|") { working.removeLast() }
        return working.split(separator: "|", omittingEmptySubsequences: false)
            .map { $0.trimmingCharacters(in: .whitespaces) }
    }
}
