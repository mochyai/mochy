import SwiftUI

/// Mounted physical computer summary shown inside `SessionCapsuleView`.
struct SessionMountedBadge: Equatable, Sendable {
    let id: String
    let name: String
    let online: Bool
}

/// Header entry point into `SessionPanel` faithfully implementing all 4 states of `SessionCapsule.vue`:
/// 1. Idle: 44×44pt circle with 20pt `PanelRight`
/// 2. Mounted: 44pt capsule with 16pt `Laptop` + 6pt `StatusLampView` (`.ok` / `.idle`)
/// 3. Locked: 44pt accent-tinted capsule (`tokens.accentInk` + `tokens.islandActive`) with 15pt `Lock` + `focusName`
/// 4. Running: optional `1×14pt` divider + 6pt `.running` lamp + tabular running count
struct SessionCapsuleView: View {
    let isOpen: Bool
    let isLocked: Bool
    let focusName: String
    let mounted: SessionMountedBadge?
    let runningCount: Int
    var paneWidth: CGFloat = 390
    let onTap: () -> Void

    @Environment(\.mochyTokens) private var tokens

    private var isUltraNarrow: Bool {
        paneWidth > 0 && paneWidth < 360
    }

    private var maxLockedLabelWidth: CGFloat {
        paneWidth >= 600 ? 156 : min(116, max(72, paneWidth * 0.28))
    }

    private var showLockedLabel: Bool {
        isLocked && !isUltraNarrow && !focusName.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var isIdleCircle: Bool {
        !isLocked && mounted == nil && runningCount == 0
    }

    private var isIconOnlyLockedCircle: Bool {
        isLocked && !showLockedLabel && runningCount == 0
    }

    private var isCircleShape: Bool {
        isIdleCircle || isIconOnlyLockedCircle
    }

    private var isAccentActive: Bool {
        isLocked || isOpen
    }

    private var foregroundColor: Color {
        isAccentActive ? tokens.accentInk : tokens.ink2
    }

    private var accessibilityText: String {
        var parts = ["会话面板"]
        if isLocked {
            parts.append("已锁定环境 · \(focusName)")
        } else if let mounted {
            parts.append("已挂载 \(mounted.name)\(mounted.online ? "" : "（离线）")")
        }
        if runningCount > 0 {
            parts.append("\(runningCount) 个运行中")
        }
        return parts.joined(separator: "，")
    }

    var body: some View {
        Button(action: onTap) {
            if isIdleCircle {
                MochyHugeicon(.panelRight, size: 20)
                    .foregroundStyle(foregroundColor)
                    .frame(width: 44, height: 44)
                    .contentShape(Circle())
            } else if isIconOnlyLockedCircle {
                MochyHugeicon(.lock, size: 17)
                    .foregroundStyle(foregroundColor)
                    .frame(width: 44, height: 44)
                    .contentShape(Circle())
            } else {
                HStack(spacing: 6) {
                    if isLocked {
                        MochyHugeicon(.lock, size: 15)
                        if showLockedLabel {
                            Text(focusName)
                                .font(MochyFont.captionMedium)
                                .lineLimit(1)
                                .truncationMode(.tail)
                                .frame(maxWidth: maxLockedLabelWidth, alignment: .leading)
                        }
                    } else if let mounted {
                        MochyHugeicon(.laptop, size: 16)
                        StatusLampView(kind: mounted.online ? .ok : .idle, size: 6)
                    }

                    if (isLocked || mounted != nil) && runningCount > 0 {
                        Rectangle()
                            .fill(tokens.line)
                            .frame(width: 1, height: 14)
                            .accessibilityHidden(true)
                    }

                    if runningCount > 0 {
                        HStack(spacing: 5) {
                            StatusLampView(kind: .running, size: 6)
                            Text("\(runningCount)")
                                .font(MochyFont.captionMedium.monospacedDigit())
                        }
                    }
                }
                .foregroundStyle(foregroundColor)
                .padding(.horizontal, 14)
                .frame(minWidth: 44, minHeight: 44, maxHeight: 44)
                .contentShape(Capsule())
            }
        }
        .buttonStyle(.plain)
        .modifier(IslandShapeModifier(isCircle: isCircleShape, isActive: isAccentActive))
        .accessibilityLabel(accessibilityText)
        .accessibilityAddTraits(isOpen ? .isSelected : [])
        .accessibilityIdentifier("chat.sessionCapsule")
    }
}
