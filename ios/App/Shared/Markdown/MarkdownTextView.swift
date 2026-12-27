import MochyCore
import SafariServices
import SwiftUI

/// Rich Mochy Markdown renderer matching `web/docs/design-system.md` §1/§2 & `md-editor.css` (`T-11`, `T-12`, `T-13`):
/// - Holds incomplete streaming trailing markers (`MarkdownTrailingMarkerHolder`).
/// - Supports `isThinkingStyle` downgraded scale (12pt body, 14pt H1–H3, no zebra shading or line numbers)
///   and `isDocumentPreviewStyle` compact preview scale (`FilePreviewBody.vue` `prose-sm`).
/// - Delegates recessed code wells and single-owner border tables to `MarkdownSubcomponents.swift`.
struct MarkdownTextView: View {
    let text: String
    var isStreaming: Bool = false
    var isThinkingStyle: Bool = false
    var isDocumentPreviewStyle: Bool = false
    var allowTextSelection: Bool = false
    var cursorPhase: StreamCursorView.Phase? = nil
    let onCopyCode: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(PreferencesStore.self) private var preferencesStore: PreferencesStore?
    @State private var inAppSafariURL: URL?

    private var bodyFont: Font { isThinkingStyle ? MochyFont.caption : MochyFont.body }
    private var bodyBaseSize: CGFloat { isThinkingStyle ? 12 : 14 }
    private var bodyTextStyle: Font.TextStyle { isThinkingStyle ? .footnote : .body }
    private var bodyColor: Color { isThinkingStyle ? tokens.ink3 : tokens.ink }
    private var bodyLineSpacing: CGFloat { isThinkingStyle ? 3 : 4 }
    private var blockSpacing: CGFloat {
        if isThinkingStyle { return 6 }
        return isDocumentPreviewStyle ? 7 : 10
    }

    private var effectiveCursorPhase: StreamCursorView.Phase? {
        if let cursorPhase { return cursorPhase }
        return isStreaming ? .idle : nil
    }

    var body: some View {
        let held = MarkdownTrailingMarkerHolder.hold(text, live: isStreaming)
        let blocks = MarkdownBlockParser.parse(held)

        VStack(alignment: .leading, spacing: blockSpacing) {
            ForEach(Array(blocks.enumerated()), id: \.offset) { idx, block in
                let isLast = idx == blocks.count - 1
                let showCaret = isLast && effectiveCursorPhase != nil && allowsTrailingCaret(block)
                blockView(block, showTrailingCaret: showCaret)
            }

            if blocks.isEmpty, let phase = effectiveCursorPhase {
                StreamCursorView(phase: phase, muted: isThinkingStyle)
            }
        }
        .environment(\.openURL, OpenURLAction { url in
            if isDocumentPreviewStyle {
                return .discarded
            }
            let scheme = url.scheme?.lowercased()
            guard scheme == "http" || scheme == "https" else {
                return .systemAction
            }
            let openExternal = preferencesStore?.openLinksInNewTab ?? true
            if openExternal {
                return .systemAction
            }
            inAppSafariURL = url
            return .handled
        })
        .sheet(isPresented: Binding(
            get: { inAppSafariURL != nil },
            set: { if !$0 { inAppSafariURL = nil } }
        )) {
            if let url = inAppSafariURL {
                InAppSafariView(url: url)
                    .ignoresSafeArea()
            }
        }
    }

    private func allowsTrailingCaret(_ block: MarkdownBlock) -> Bool {
        switch block {
        case .code, .table, .thematicBreak, .attachmentImage: false
        default: true
        }
    }

    @ViewBuilder
    private func blockView(_ block: MarkdownBlock, showTrailingCaret: Bool) -> some View {
        switch block {
        case .heading(let level, let content):
            let spec = headingSpec(for: level)
            inlineText(
                content,
                font: spec.font,
                baseSize: spec.size,
                textStyle: spec.textStyle,
                color: bodyColor,
                trailingCaret: showTrailingCaret
            )
            .padding(.top, level <= 2 ? 4 : 2)

        case .paragraph(let content):
            inlineText(
                content,
                font: bodyFont,
                baseSize: bodyBaseSize,
                textStyle: bodyTextStyle,
                color: bodyColor,
                lineSpacing: bodyLineSpacing,
                trailingCaret: showTrailingCaret
            )

        case .thematicBreak:
            Rectangle()
                .fill(tokens.line)
                .frame(height: 1)
                .padding(.vertical, 4)

        case .blockquote(let lines):
            VStack(alignment: .leading, spacing: 4) {
                inlineText(
                    lines.joined(separator: "\n"),
                    font: bodyFont,
                    baseSize: bodyBaseSize,
                    textStyle: bodyTextStyle,
                    color: isThinkingStyle ? tokens.ink3 : tokens.ink2,
                    lineSpacing: bodyLineSpacing,
                    trailingCaret: showTrailingCaret
                )
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(tokens.fill1)
            .padding(.leading, 5)
            .overlay(alignment: .leading) {
                Rectangle()
                    .fill(tokens.lineStrong)
                    .frame(width: 5)
            }
            .clipShape(RoundedRectangle(cornerRadius: 4, style: .continuous))

        case .list(let items):
            VStack(alignment: .leading, spacing: 4) {
                ForEach(Array(items.enumerated()), id: \.offset) { itemIdx, item in
                    listRow(item, showCaret: showTrailingCaret && itemIdx == items.count - 1)
                }
            }

        case .table(let headers, let alignments, let rows):
            MarkdownTableView(
                headers: headers,
                alignments: alignments,
                rows: rows,
                showZebra: !isThinkingStyle,
                disableLinks: isDocumentPreviewStyle
            )

        case .code(let language, let code):
            if isDocumentPreviewStyle {
                CompactDocumentCodeBlockView(code: code)
            } else {
                CodeBlockWellView(
                    language: language,
                    code: code,
                    showLineNumbers: !isThinkingStyle,
                    onCopy: onCopyCode
                )
            }

        case .attachmentImage(let alt, let ref):
            HStack(spacing: 6) {
                MochyHugeicon(.image, size: 14)
                Text(alt.isEmpty ? ref : alt)
                    .font(MochyFont.caption)
                    .lineLimit(1)
            }
            .foregroundStyle(tokens.ink2)
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        }
    }

    @ViewBuilder
    private func listRow(_ item: MarkdownListItem, showCaret: Bool) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            listMarkerView(item.marker, indent: item.indent)
            inlineText(
                item.text,
                font: bodyFont,
                baseSize: bodyBaseSize,
                textStyle: bodyTextStyle,
                color: bodyColor,
                lineSpacing: bodyLineSpacing,
                trailingCaret: showCaret
            )
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.leading, CGFloat(item.indent) * 16)
    }

    @ViewBuilder
    private func listMarkerView(_ marker: MarkdownListItem.Marker, indent: Int) -> some View {
        switch marker {
        case .bullet:
            let symbol = indent == 0 ? "•" : (indent == 1 ? "◦" : "▪")
            Text(symbol)
                .font(bodyFont)
                .foregroundStyle(tokens.ink2)
                .frame(width: 12, alignment: .center)
        case .ordered(let num):
            Text(num)
                .font(bodyFont)
                .monospacedDigit()
                .foregroundStyle(tokens.ink2)
                .frame(minWidth: 18, alignment: .trailing)
        case .task(let checked):
            ZStack {
                RoundedRectangle(cornerRadius: 2.5, style: .continuous)
                    .strokeBorder(checked ? tokens.accent : tokens.ink2.opacity(0.5), lineWidth: 1.5)
                    .background(
                        RoundedRectangle(cornerRadius: 2.5, style: .continuous)
                            .fill(checked ? tokens.accent : .clear)
                    )
                    .frame(width: 14, height: 14)

                if checked {
                    MochyHugeicon(.check, size: 10, strokeWidth: 2.2)
                        .foregroundStyle(tokens.onAccent)
                }
            }
            .offset(y: 1)
        }
    }

    private func headingSpec(for level: Int) -> (font: Font, size: CGFloat, textStyle: Font.TextStyle) {
        if isThinkingStyle {
            if level <= 3 {
                return (MochyFont.custom(size: 14, weight: .semibold, relativeTo: .body), 14, .body)
            }
            return (MochyFont.custom(size: 12, weight: .semibold, relativeTo: .footnote), 12, .footnote)
        }
        if isDocumentPreviewStyle {
            switch level {
            case 1: return (MochyFont.custom(size: 18, weight: .semibold, relativeTo: .title3), 18, .title3)
            case 2: return (MochyFont.custom(size: 16, weight: .semibold, relativeTo: .headline), 16, .headline)
            case 3: return (MochyFont.custom(size: 14, weight: .semibold, relativeTo: .body), 14, .body)
            default: return (MochyFont.custom(size: 13, weight: .semibold, relativeTo: .footnote), 13, .footnote)
            }
        }
        switch level {
        case 1: return (MochyFont.display2XL, 24, .title)
        case 2: return (MochyFont.displayXL, 20, .title2)
        case 3: return (MochyFont.custom(size: 16, weight: .semibold, relativeTo: .headline), 16, .headline)
        default: return (MochyFont.custom(size: 14, weight: .semibold, relativeTo: .body), 14, .body)
        }
    }

    @ViewBuilder
    private func inlineText(
        _ raw: String,
        font: Font,
        baseSize: CGFloat,
        textStyle: Font.TextStyle,
        color: Color,
        lineSpacing: CGFloat = 2,
        trailingCaret: Bool = false
    ) -> some View {
        let styled = Text(
            MarkdownInlineStyler.attributedString(
                from: raw,
                baseSize: baseSize,
                textStyle: textStyle,
                isCompactCode: isThinkingStyle,
                tokens: tokens,
                disableLinks: isDocumentPreviewStyle
            )
        )

        let rendered = styled
            .font(font)
            .foregroundStyle(color)
            .tint(tokens.accentInk)
            .lineSpacing(lineSpacing)
            .fixedSize(horizontal: false, vertical: true)

        if trailingCaret, let phase = effectiveCursorPhase {
            HStack(alignment: .bottom, spacing: 2) {
                selectableWrap(rendered)
                StreamCursorView(phase: phase, muted: isThinkingStyle)
                    .padding(.bottom, 2)
            }
        } else {
            selectableWrap(rendered)
        }
    }

    @ViewBuilder
    private func selectableWrap<V: View>(_ content: V) -> some View {
        if allowTextSelection || isThinkingStyle {
            content.textSelection(.enabled)
        } else {
            content
        }
    }
}

private struct InAppSafariView: UIViewControllerRepresentable {
    let url: URL

    func makeUIViewController(context: Context) -> SFSafariViewController {
        SFSafariViewController(url: url)
    }

    func updateUIViewController(_ uiViewController: SFSafariViewController, context: Context) {}
}
