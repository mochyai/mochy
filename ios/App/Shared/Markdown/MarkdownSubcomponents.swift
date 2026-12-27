import SwiftUI

// MARK: - Shared Inline Markdown Styler (Semibold 600 + Bold Code + Safe Preview Links)

enum MarkdownInlineStyler {
    static func attributedString(
        from raw: String,
        baseSize: CGFloat,
        textStyle: Font.TextStyle,
        isCompactCode: Bool,
        tokens: MochyTokens,
        disableLinks: Bool = false
    ) -> AttributedString {
        do {
            var attributed = try AttributedString(
                markdown: raw,
                options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace)
            )
            let intentRuns = attributed.runs.compactMap { run -> (Range<AttributedString.Index>, InlinePresentationIntent)? in
                guard let intent = run.inlinePresentationIntent else { return nil }
                return (run.range, intent)
            }
            for (range, intent) in intentRuns {
                if intent.contains(.code) {
                    var updatedIntent = intent
                    let isBold = intent.contains(.stronglyEmphasized)
                    var codeFont = isCompactCode
                        ? (isBold ? MochyFont.codeSmallSemibold : MochyFont.codeSmall)
                        : (isBold ? MochyFont.codeSemibold : MochyFont.code)
                    if isBold {
                        updatedIntent.remove(.stronglyEmphasized)
                    }
                    if intent.contains(.emphasized) {
                        codeFont = codeFont.italic()
                        updatedIntent.remove(.emphasized)
                    }
                    attributed[range].font = codeFont
                    attributed[range].backgroundColor = tokens.fill1
                    attributed[range].inlinePresentationIntent = updatedIntent.isEmpty ? nil : updatedIntent
                } else if intent.contains(.stronglyEmphasized) {
                    var semiboldFont = MochyFont.custom(size: baseSize, weight: .semibold, relativeTo: textStyle)
                    var updatedIntent = intent
                    updatedIntent.remove(.stronglyEmphasized)
                    if intent.contains(.emphasized) {
                        semiboldFont = semiboldFont.italic()
                        updatedIntent.remove(.emphasized)
                    }
                    attributed[range].font = semiboldFont
                    attributed[range].inlinePresentationIntent = updatedIntent.isEmpty ? nil : updatedIntent
                }
            }
            if disableLinks {
                let linkRanges = attributed.runs.compactMap { run -> Range<AttributedString.Index>? in
                    run.link != nil ? run.range : nil
                }
                for range in linkRanges {
                    attributed[range].link = nil
                    attributed[range].foregroundColor = tokens.ink3
                    attributed[range].underlineStyle = nil
                }
            }
            return attributed
        } catch {
            return AttributedString(raw)
        }
    }
}

// MARK: - Compact Document Preview Code Block (prose-sm, no header/copy/line numbers)

struct CompactDocumentCodeBlockView: View {
    let code: String

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            Text(code.isEmpty ? " " : code)
                .font(MochyFont.codeSmall)
                .foregroundStyle(tokens.ink)
                .lineSpacing(3)
                .textSelection(.enabled)
                .padding(12)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }
}

// MARK: - Recessed Code Well (`.tool-code-well`, line numbers + syntax tokens)

struct CodeBlockWellView: View {
    let language: String
    let code: String
    let showLineNumbers: Bool
    let onCopy: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var copiedRecently = false

    var body: some View {
        let lines = code.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)

        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(language.isEmpty ? "代码" : language)
                    .font(MochyFont.metaMono)
                    .foregroundStyle(tokens.ink3)

                Spacer(minLength: 8)

                Button {
                    onCopy(code)
                    copiedRecently = true
                    Task { @MainActor in
                        do { try await Task.sleep(for: .seconds(1.5)) } catch { return }
                        copiedRecently = false
                    }
                } label: {
                    HStack(spacing: 4) {
                        MochyHugeicon(copiedRecently ? .check : .copy, size: 12)
                        Text(copiedRecently ? "已复制" : "复制")
                            .font(MochyFont.metaMedium)
                    }
                    .foregroundStyle(copiedRecently ? tokens.okInk : tokens.ink2)
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 7)

            Rectangle()
                .fill(tokens.line)
                .frame(height: 0.5)

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(alignment: .top, spacing: 10) {
                    if showLineNumbers && lines.count > 1 {
                        VStack(alignment: .trailing, spacing: 2) {
                            ForEach(1...lines.count, id: \.self) { num in
                                Text("\(num)")
                                    .font(MochyFont.codeSmall)
                                    .monospacedDigit()
                                    .foregroundStyle(tokens.ink3)
                            }
                        }
                        .accessibilityHidden(true)
                    }

                    VStack(alignment: .leading, spacing: 2) {
                        ForEach(Array(lines.enumerated()), id: \.offset) { _, line in
                            Text(highlightedLine(line))
                                .font(MochyFont.codeSmall)
                        }
                    }
                    .textSelection(.enabled)
                }
                .padding(12)
            }
        }
        .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }

    private func highlightedLine(_ line: String) -> AttributedString {
        var attr = AttributedString(line.isEmpty ? " " : line)
        attr.foregroundColor = tokens.ink
        let trimmed = line.trimmingCharacters(in: .whitespaces)
        if trimmed.hasPrefix("//") || trimmed.hasPrefix("#") || trimmed.hasPrefix("--") {
            attr.foregroundColor = tokens.codeComment
            return attr
        }
        for kw in ["func ", "let ", "var ", "struct ", "class ", "enum ", "return ", "if ", "else ", "for ", "while ", "import ", "def ", "const ", "async ", "await ", "type "] {
            var searchStart = attr.startIndex
            while searchStart < attr.endIndex,
                  let range = attr[searchStart...].range(of: kw) {
                attr[range].foregroundColor = tokens.codeKeyword
                searchStart = range.upperBound
            }
        }
        return attr
    }
}

// MARK: - Single-Owner Border Markdown Table (design-system.md §1)

struct MarkdownTableView: View {
    let headers: [String]
    let alignments: [HorizontalAlignment]
    let rows: [[String]]
    var showZebra: Bool = true
    var disableLinks: Bool = false

    @Environment(\.mochyTokens) private var tokens
    @State private var contentWidth: CGFloat = 0
    @State private var viewportWidth: CGFloat = 0

    private let tableShape = RoundedRectangle(cornerRadius: 6, style: .continuous)

    private var isHorizontallyOverflowing: Bool {
        contentWidth > viewportWidth + 1 && viewportWidth > 0
    }

    var body: some View {
        ScrollView(.horizontal) {
            Grid(horizontalSpacing: 0, verticalSpacing: 0) {
                GridRow {
                    ForEach(Array(headers.enumerated()), id: \.offset) { col, text in
                        tableCell(
                            text: text,
                            isHeader: true,
                            isZebra: false,
                            isLastCol: col == headers.count - 1,
                            isLastRow: rows.isEmpty,
                            alignment: alignments.indices.contains(col) ? alignments[col] : .leading
                        )
                    }
                }

                ForEach(Array(rows.enumerated()), id: \.offset) { rowIdx, row in
                    let isZebra = showZebra && (rowIdx % 2 == 1)
                    let isLast = rowIdx == rows.count - 1
                    GridRow {
                        ForEach(Array(row.enumerated()), id: \.offset) { col, text in
                            tableCell(
                                text: text,
                                isHeader: false,
                                isZebra: isZebra,
                                isLastCol: col == row.count - 1,
                                isLastRow: isLast,
                                alignment: alignments.indices.contains(col) ? alignments[col] : .leading
                            )
                        }
                    }
                }
            }
            .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { newWidth in
                if newWidth > 0 { contentWidth = newWidth }
            }
        }
        .scrollIndicators(isHorizontallyOverflowing ? .visible : .automatic, axes: .horizontal)
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
        .frame(maxWidth: contentWidth > 0 ? contentWidth : nil, alignment: .leading)
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { newWidth in
            if newWidth > 0 { viewportWidth = newWidth }
        }
        .overlay(alignment: .trailing) {
            if isHorizontallyOverflowing {
                LinearGradient(
                    colors: [.clear, tokens.fill2.opacity(0.75)],
                    startPoint: .leading,
                    endPoint: .trailing
                )
                .frame(width: 14)
                .allowsHitTesting(false)
            }
        }
        .clipShape(tableShape)
        .overlay {
            tableShape
                .strokeBorder(tokens.line, lineWidth: 0.5)
                .allowsHitTesting(false)
        }
    }

    private func tableCell(
        text: String,
        isHeader: Bool,
        isZebra: Bool,
        isLastCol: Bool,
        isLastRow: Bool,
        alignment: HorizontalAlignment
    ) -> some View {
        let cellFill: Color = isHeader ? tokens.fill1 : (isZebra ? tokens.fill1.opacity(0.6) : .clear)
        let frameAlignment: Alignment = switch alignment {
        case .center: .center
        case .trailing: .trailing
        default: .leading
        }

        return Text(
            MarkdownInlineStyler.attributedString(
                from: text,
                baseSize: 12,
                textStyle: .footnote,
                isCompactCode: true,
                tokens: tokens,
                disableLinks: disableLinks
            )
        )
            .font(isHeader ? MochyFont.captionMedium : MochyFont.caption)
            .foregroundStyle(tokens.ink)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(minWidth: 64, maxWidth: .infinity, alignment: frameAlignment)
            .background(cellFill)
            .overlay(alignment: .trailing) {
                if !isLastCol {
                    Rectangle().fill(tokens.line).frame(width: 0.5)
                }
            }
            .overlay(alignment: .top) {
                if isZebra && !isHeader {
                    Rectangle().fill(tokens.line).frame(height: 0.5)
                }
            }
            .overlay(alignment: .bottom) {
                if !isLastRow && (isHeader || isZebra) {
                    Rectangle().fill(tokens.line).frame(height: 0.5)
                }
            }
    }
}
