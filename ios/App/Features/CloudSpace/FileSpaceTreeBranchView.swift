import MochyCore
import SwiftUI

/// Recursively expandable folder branch for the Cloud Space master tree (CS-01).
struct FileSpaceTreeBranchView: View {
    let folder: CloudFile
    let depth: Int
    let activePath: String
    let expandedPaths: Set<String>
    let childrenByPath: [String: [CloudFile]]
    let showHidden: Bool
    let conversations: [ConversationSummary]
    let slipNamespace: Namespace.ID
    let onSelect: (String) -> Void
    let onToggle: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var folderPath: String {
        CloudSpacePathRules.normalize(folder.path)
    }

    private var isActive: Bool {
        activePath == folderPath
    }

    private var isHidden: Bool {
        CloudSpacePathRules.isHiddenPath(folderPath)
    }

    private var isExpanded: Bool {
        expandedPaths.contains(folderPath)
    }

    private var childFolders: [CloudFile] {
        guard let raw = childrenByPath[folderPath] else { return [] }
        let filtered = raw.filter { item in
            guard item.isDir else { return false }
            if !showHidden && CloudSpacePathRules.isHiddenSegment(item.name) {
                return false
            }
            return true
        }
        return CloudSpacePathRules.sortEntries(filtered, isRoot: false)
    }

    private var hasKnownChildren: Bool {
        guard childrenByPath[folderPath] != nil else { return true }
        return !childFolders.isEmpty
    }

    private var displayName: String {
        CloudSpaceFormatters.resolveSessionTitle(for: folder, conversations: conversations)
            ?? folder.name
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 2) {
                if hasKnownChildren {
                    Button {
                        onToggle(folderPath)
                    } label: {
                        MochyHugeicon(.chevronDown, size: 13)
                            .foregroundStyle(tokens.ink3)
                            .rotationEffect(.degrees(isExpanded ? 0 : -90))
                            .animation(reduceMotion ? nil : MochyMotion.layout, value: isExpanded)
                            .frame(width: 44, height: 44)
                            .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                    }
                    .buttonStyle(TreeChevronButtonStyle())
                    .accessibilityLabel(isExpanded ? "收起子目录" : "展开子目录")
                } else {
                    Color.clear
                        .frame(width: 44, height: 44)
                        .accessibilityHidden(true)
                }

                Button {
                    onSelect(folderPath)
                } label: {
                    HStack(spacing: 8) {
                        MochyHugeicon(
                            CloudSpaceFormatters.folderIcon(for: folder.name),
                            size: depth > 0 ? 15 : 17
                        )
                        .foregroundStyle(tokens.ink3)

                        Text(displayName)
                            .font(labelFont)
                            .foregroundStyle(isHidden && !isActive ? tokens.ink2 : tokens.ink)
                            .lineLimit(1)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .padding(.horizontal, 10)
                    .frame(minHeight: 44, alignment: .leading)
                    .background {
                        if isActive {
                            if CloudSpacePathRules.agentSpaceKind(folderPath) == nil {
                                RoundedRectangle(cornerRadius: 6, style: .continuous)
                                    .fill(tokens.fill2)
                                    .mochyElevation(.elev0)
                                    .matchedGeometryEffect(
                                        id: "cloud-tree-slip",
                                        in: slipNamespace,
                                        isSource: true
                                    )
                            } else {
                                RoundedRectangle(cornerRadius: 6, style: .continuous)
                                    .fill(tokens.fill2)
                                    .mochyElevation(.elev0)
                            }
                        }
                    }
                    .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(TreeRowPressStyle(isActive: isActive))
                .accessibilityAddTraits(isActive ? [.isButton, .isSelected] : .isButton)
            }

            if hasKnownChildren && isExpanded && !childFolders.isEmpty {
                HStack(alignment: .top, spacing: 0) {
                    MochyGradientHairline(axis: .vertical, inset: 4)
                        .padding(.leading, 16)
                        .padding(.trailing, 10)

                    VStack(alignment: .leading, spacing: 2) {
                        ForEach(childFolders) { child in
                            FileSpaceTreeBranchView(
                                folder: child,
                                depth: depth + 1,
                                activePath: activePath,
                                expandedPaths: expandedPaths,
                                childrenByPath: childrenByPath,
                                showHidden: showHidden,
                                conversations: conversations,
                                slipNamespace: slipNamespace,
                                onSelect: onSelect,
                                onToggle: onToggle
                            )
                        }
                    }
                }
                .padding(.vertical, 2)
                .transition(reduceMotion ? .opacity : .opacity.combined(with: .move(edge: .top)))
            }
        }
    }

    private var labelFont: Font {
        if isHidden { return MochyFont.codeSmall }
        return depth > 0 ? MochyFont.caption : MochyFont.body
    }
}

private struct TreeChevronButtonStyle: ButtonStyle {
    @Environment(\.mochyTokens) private var tokens

    func makeBody(configuration: Configuration) -> some View {
        let shape = RoundedRectangle(cornerRadius: 6, style: .continuous)
        configuration.label
            .background(shape.fill(configuration.isPressed ? tokens.fill1 : .clear))
            .animation(MochyMotion.fade, value: configuration.isPressed)
    }
}

struct TreeRowPressStyle: ButtonStyle {
    let isActive: Bool
    @Environment(\.mochyTokens) private var tokens

    func makeBody(configuration: Configuration) -> some View {
        let shape = RoundedRectangle(cornerRadius: 6, style: .continuous)
        configuration.label
            .background(
                shape.fill(configuration.isPressed && !isActive ? tokens.fill1 : .clear)
            )
            .animation(MochyMotion.fade, value: configuration.isPressed)
    }
}
