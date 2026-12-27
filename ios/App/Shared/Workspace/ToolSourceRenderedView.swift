import SwiftUI

/// Visual reference legend explaining how `ToolSourcePaneView` maps formatted cues back to exact raw characters.
/// Matches `web/src/components/tool-source/ToolSourceLegend.vue` (`T-31`).
struct ToolSourceLegendView: View {
    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            legendRow(sample: "1 / 空", text: "左侧数字为真实行号，无数字为软换行续行")
            legendRow(sample: "Read / –", text: "Read 编号行原文为编号 + 制表符 + 正文；– 为无编号行")
            legendRow(sample: "文本", text: "JSON 多行字符串解码值，原文为其 JSON.stringify", rail: true)
            legendRow(sample: "JSON / · 空格", text: "紧凑单行或冒号逗号后各一空格；复制始终取精确原文")
            legendRow(sample: "→ / ·", text: "制表符与真实行尾空格（原字符均保留）")
            legendRow(sample: "␍ / ‹U+200B›", text: "控制字符与零宽、方向或特殊空白字符", warnPill: true)
            legendRow(sample: "\u{FFFD}", text: "服务端替换掉的无效字节（原字节不可恢复）")
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tokens.fill1)
        .overlay(alignment: .bottom) {
            Rectangle().fill(tokens.line).frame(height: 0.5)
        }
    }

    private func legendRow(
        sample: String,
        text: String,
        rail: Bool = false,
        warnPill: Bool = false
    ) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 12) {
            Text(sample)
                .font(warnPill ? MochyFont.labelSm : MochyFont.metaMono)
                .monospacedDigit()
                .foregroundStyle(warnPill ? tokens.warnInk : tokens.ink2)
                .padding(.horizontal, rail ? 8 : 5)
                .padding(.vertical, 2)
                .background(
                    warnPill ? tokens.warnSoft : tokens.surfaceSubtle,
                    in: RoundedRectangle(cornerRadius: 4, style: .continuous)
                )
                .overlay(alignment: .leading) {
                    if rail {
                        Rectangle().fill(tokens.lineStrong).frame(width: 2)
                    }
                }
                .overlay {
                    if !warnPill {
                        RoundedRectangle(cornerRadius: 4, style: .continuous)
                            .strokeBorder(tokens.line, lineWidth: 0.5)
                    }
                }
                .clipShape(RoundedRectangle(cornerRadius: 4, style: .continuous))
                .frame(width: 96, alignment: .leading)

            Text(text)
                .font(MochyFont.meta)
                .foregroundStyle(tokens.ink2)
                .fixedSize(horizontal: false, vertical: true)
        }
    }
}

/// Renders a `ToolSourceLayoutEngine.ToolSourceLayout` faithfully inside a `.tool-code-well`.
struct ToolSourceLayoutView: View {
    let layout: ToolSourceLayoutEngine.ToolSourceLayout

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        switch layout {
        case .json(_, _, let rows):
            VStack(alignment: .leading, spacing: 2) {
                ForEach(Array(rows.enumerated()), id: \.offset) { _, row in
                    jsonRowView(row)
                }
            }
            .padding(12)

        case .read(let lines), .text(let lines):
            let gutterWidth = max(2, lines.map(\.no.count).max() ?? 2)
            VStack(alignment: .leading, spacing: 2) {
                ForEach(Array(lines.enumerated()), id: \.offset) { _, line in
                    lineView(line, gutterChars: gutterWidth)
                }
            }
            .padding(12)
        }
    }

    private func jsonRowView(_ row: ToolSourceLayoutEngine.ToolSourceRow) -> some View {
        let indent = CGFloat(row.depth) * 14
        let hasBlock = row.items.contains {
            if case .block = $0 { return true }
            return false
        }

        return Group {
            if !hasBlock {
                renderRuns(row.items.compactMap {
                    if case .run(let r) = $0 { return r }
                    return nil
                })
                .padding(.leading, indent)
            } else {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(Array(row.items.enumerated()), id: \.offset) { _, item in
                        switch item {
                        case .run(let r):
                            renderRuns([r])
                                .padding(.leading, indent)
                        case .block(let block):
                            decodedStringBlock(block)
                                .padding(.leading, indent + 6)
                        }
                    }
                }
            }
        }
    }

    private func decodedStringBlock(_ block: ToolSourceLayoutEngine.ToolSourceStringBlock) -> some View {
        let gutterWidth = max(2, block.lines.map(\.no.count).max() ?? 2)
        return VStack(alignment: .leading, spacing: 2) {
            ForEach(Array(block.lines.enumerated()), id: \.offset) { _, line in
                lineView(line, gutterChars: gutterWidth)
            }
        }
        .padding(.vertical, 6)
        .padding(.horizontal, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tokens.surfaceSubtle, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
        .overlay(alignment: .leading) {
            Rectangle().fill(tokens.lineStrong).frame(width: 2)
        }
        .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
    }

    private func lineView(_ line: ToolSourceLayoutEngine.ToolSourceLine, gutterChars: Int) -> some View {
        HStack(alignment: .top, spacing: 10) {
            Text(line.no)
                .font(MochyFont.metaMono)
                .monospacedDigit()
                .foregroundStyle(tokens.ink3)
                .frame(minWidth: CGFloat(gutterChars) * 7.5, alignment: .trailing)
                .accessibilityHidden(true)

            renderRuns(line.runs)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private func renderRuns(_ runs: [ToolSourceLayoutEngine.ToolSourceRun]) -> some View {
        var attr = AttributedString()
        for run in runs {
            if let mark = run.mark {
                let display = run.label ?? run.text
                var piece = AttributedString(display)
                piece.font = MochyFont.codeSmall
                switch mark {
                case .tab, .trail:
                    piece.foregroundColor = tokens.ink3
                case .ctrl, .hidden:
                    piece.foregroundColor = tokens.warnInk
                    piece.backgroundColor = tokens.warnSoft
                }
                attr.append(piece)
            } else {
                var piece = AttributedString(run.text)
                piece.font = MochyFont.codeSmall
                piece.foregroundColor = color(for: run.kind)
                attr.append(piece)
            }
        }
        if attr.characters.isEmpty {
            attr = AttributedString(" ")
            attr.font = MochyFont.codeSmall
        }
        return Text(attr)
            .textSelection(.enabled)
            .fixedSize(horizontal: false, vertical: true)
    }

    private func color(for kind: ToolSourceLayoutEngine.ToolSourceTokenKind) -> Color {
        switch kind {
        case .key: tokens.codeEntity
        case .string: tokens.codeString
        case .number: tokens.codeConstant
        case .literal: tokens.codeKeyword
        case .punct: tokens.ink3
        case .space, .text: tokens.ink
        }
    }
}
