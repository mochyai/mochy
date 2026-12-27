import MochyCore
import SwiftUI

/// Floating 44pt iOS 26 Liquid Glass Header Islands matching `ChatCard.vue`, `AgentChatCard.vue`,
/// `SubagentParentLink.vue`, `SessionCapsule.vue`, and `ChatHeaderNotice.vue`.
struct ChatHeaderIslandsView: View {
    let hasConversation: Bool
    let title: String
    let avatars: [AvatarEntry]
    let isStreaming: Bool
    var paneWidth: CGFloat = 390
    let isWideViewport: Bool

    // Subagent parent link (HDR-03)
    let parentBranchLabel: String?
    let onOpenParentBranch: (() -> Void)?

    // Conversation Map toggle (HDR-02 / MAP-01)
    let showMapButton: Bool
    let isMapOpen: Bool
    let isMapLoading: Bool
    let onToggleMap: () -> Void

    // Session Capsule (CAP-01)
    let isSessionPanelOpen: Bool
    let isEnvLocked: Bool
    let envFocusName: String
    let mountedComputer: SessionMountedBadge?
    let runningResourceCount: Int
    let onToggleSessionPanel: () -> Void

    // Share preview exit button (HDR-02 / PNL-11)
    let isSharePreviewOpen: Bool
    let onExitSharePreview: () -> Void

    // 3-tier semantic notice (HDR-04)
    let activeNotice: ChatHeaderNoticeItem?
    let onTapNotice: (() -> Void)?

    let onBack: () -> Void
    var showMasterToggle: Bool = false
    var onToggleSidebar: (() -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(spacing: 8) {
            GlassEffectContainer(spacing: 8) {
                HStack(spacing: 8) {
                    if adaptiveMetrics.isRegularShell && showMasterToggle {
                        RegularCollapsedGlassNavCapsuleView(
                            onToggleMaster: onToggleSidebar ?? onBack
                        )
                        .layoutPriority(1)
                    }

                    if hasConversation {
                        conversationTitleIsland
                            .frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)
                            .layoutPriority(0)
                    } else {
                        if !adaptiveMetrics.isRegularShell {
                            standaloneBackIsland
                        }
                        Spacer(minLength: 0)
                    }

                    rightActionIslands
                        .fixedSize(horizontal: true, vertical: false)
                        .layoutPriority(1)
                }
            }
            .padding(.horizontal, 12)

            if let activeNotice {
                ChatHeaderNoticeView(notice: activeNotice, onTap: onTapNotice)
                    .padding(.horizontal, 16)
                    .transition(
                        reduceMotion
                            ? .opacity
                            : .opacity.combined(with: .offset(y: -4))
                    )
            }
        }
        .padding(.top, 8)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: activeNotice)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: isMapOpen)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: isSharePreviewOpen)
    }

    // MARK: - Left Island (HDR-01)

    private var conversationTitleIsland: some View {
        HStack(spacing: 0) {
            if !adaptiveMetrics.isRegularShell {
                leadingNavButton
                    .fixedSize()
            }

            HStack(spacing: 8) {
                ModelAvatarView(
                    entries: avatars,
                    size: .title,
                    agentState: isStreaming ? .working : .rest,
                    showRunningHalo: isStreaming
                )
                .fixedSize()

                Text(title.isEmpty ? "新对话" : title)
                    .font(MochyFont.bodyMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .frame(minWidth: 0, alignment: .leading)
                    .offset(y: -0.5)
                    .mask(trailingTextFadeMask)
            }
            .padding(.leading, adaptiveMetrics.isRegularShell ? 12 : 0)
            .padding(.trailing, 16)
        }
        .frame(height: 44)
        .clipShape(Capsule())
        .mochyGlassSurface(.island, in: Capsule(), interactive: true)
        .mochyCapsuleSpecularRim(style: .island)
    }

    private var standaloneBackIsland: some View {
        leadingNavButton
            .mochyGlassSurface(.island, in: Circle(), interactive: true)
            .mochyCapsuleSpecularRim(style: .island)
    }

    private var leadingNavButton: some View {
        Button(action: onBack) {
            MochyHugeicon(.chevronLeft, size: 18, strokeWidth: 1.8)
                .foregroundStyle(tokens.ink2)
                .frame(width: 44, height: 44)
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .hoverEffect(.highlight)
        .accessibilityLabel("返回对话列表")
        .accessibilityIdentifier("chat.backButton")
    }

    // MARK: - Right Action Islands (HDR-02, HDR-03, CAP-01)

    private var rightActionIslands: some View {
        HStack(spacing: 8) {
            if let parentLabel = parentBranchLabel, let onOpenParentBranch {
                SubagentParentLinkView(
                    label: parentLabel,
                    isWideViewport: isWideViewport,
                    onTap: onOpenParentBranch
                )
            }

            if showMapButton && !isSharePreviewOpen {
                mapToggleIsland
            }

            if isSharePreviewOpen {
                exitShareIsland
            } else {
                SessionCapsuleView(
                    isOpen: isSessionPanelOpen,
                    isLocked: isEnvLocked,
                    focusName: envFocusName,
                    mounted: mountedComputer,
                    runningCount: runningResourceCount,
                    paneWidth: paneWidth,
                    onTap: onToggleSessionPanel
                )
            }
        }
    }

    private var mapToggleIsland: some View {
        let showText = isMapOpen && isWideViewport
        return Button(action: onToggleMap) {
            Group {
                if showText {
                    HStack(spacing: 8) {
                        mapToggleIcon
                        Text("返回对话")
                            .font(MochyFont.captionMedium)
                            .lineLimit(1)
                    }
                    .padding(.horizontal, 14)
                    .frame(minWidth: 44, minHeight: 44, maxHeight: 44)
                    .contentShape(Capsule())
                } else {
                    mapToggleIcon
                        .frame(width: 44, height: 44)
                        .contentShape(Circle())
                }
            }
            .foregroundStyle(isMapOpen ? tokens.accentInk : tokens.ink2)
            .opacity(isMapLoading ? 0.45 : 1.0)
        }
        .buttonStyle(.plain)
        .hoverEffect(.highlight)
        .disabled(isMapLoading)
        .modifier(IslandShapeModifier(isCircle: !showText, isActive: isMapOpen))
        .accessibilityLabel(isMapOpen ? "返回对话" : "会话地图")
        .accessibilityIdentifier("chat.mapToggleButton")
    }

    @ViewBuilder
    private var mapToggleIcon: some View {
        if isMapLoading {
            MochyRunningSpinnerArcView(size: 16)
        } else {
            MochyHugeicon(.mapPinned, size: isWideViewport && isMapOpen ? 16 : 20)
        }
    }

    private var exitShareIsland: some View {
        Button(action: onExitSharePreview) {
            MochyHugeicon(.share2, size: 20)
                .foregroundStyle(tokens.accentInk)
                .frame(width: 44, height: 44)
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .hoverEffect(.highlight)
        .modifier(IslandShapeModifier(isCircle: true, isActive: true))
        .accessibilityLabel("退出截图分享")
        .accessibilityIdentifier("chat.exitShareButton")
    }

    private var trailingTextFadeMask: some View {
        LinearGradient(
            stops: [
                .init(color: .black, location: 0.0),
                .init(color: .black, location: 0.88),
                .init(color: .clear, location: 1.0),
            ],
            startPoint: .leading,
            endPoint: .trailing
        )
    }
}
