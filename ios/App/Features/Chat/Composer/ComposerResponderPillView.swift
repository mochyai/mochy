import MochyCore
import SwiftUI

/// Sunk groove pill with a draggable and tappable `.mochyGlassThumb()` for switching
/// Agent/Chat mode and opening `ComposerResponderMenu` (`T-35`, `ComposerResponder.vue`).
struct ComposerResponderPillView: View {
    @Binding var showingResponderSheet: Bool
    var isModified: Bool = false
    var maxThumbWidth: CGFloat = 150

    @Environment(ResponderStore.self) private var responder
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    private struct DragState: Equatable {
        var isDragging = false
        var offset: CGFloat = 0
    }

    @GestureState private var dragState = DragState()
    @State private var suppressNextTap = false
    @State private var burstMode: ResponderMode?
    @State private var burstPhase: CGFloat = 0
    @State private var burstTask: Task<Void, Never>?

    private static let grooveCoordinateSpace = "composerResponderGroove"
    private let slideDistance: CGFloat = 22
    private let switchThreshold: CGFloat = 14

    private var dragOffset: CGFloat { dragState.offset }
    private var isDragging: Bool { dragState.isDragging }

    private var isVeiled: Bool { responder.isLoading || responder.loadFailed }
    private var restingOffset: CGFloat { responder.mode == .chat ? slideDistance : 0 }
    private var dragProgress: CGFloat { min(1, abs(dragOffset) / slideDistance) }
    private var dragPeekMode: ResponderMode { responder.mode == .agent ? .chat : .agent }

    private var displayLabelText: String {
        if responder.selectedModel == nil {
            return responder.models.isEmpty ? "--" : "选择模型"
        }
        return responder.displayTitle
    }

    private var avatarEntries: [AvatarEntry] {
        guard let model = responder.selectedModel else { return [] }
        let modelRef = model.key.isEmpty ? model.id : model.key
        return AvatarEntry.single(
            mode: responder.mode.rawValue,
            modelId: modelRef,
            displayName: model.name
        )
    }

    var body: some View {
        grooveContent
            .opacity(isVeiled ? 0.65 : 1.0)
            .allowsHitTesting(!isVeiled)
            .accessibilityHidden(isVeiled)
            .overlay {
                if responder.isLoading {
                    loadingVeil.transition(.opacity)
                } else if responder.loadFailed {
                    failedVeil.transition(.opacity)
                }
            }
            .animation(reduceMotion ? nil : MochyMotion.fade, value: responder.isLoading)
            .animation(reduceMotion ? nil : MochyMotion.fade, value: responder.loadFailed)
            .onDisappear { burstTask?.cancel() }
    }

    private var grooveContent: some View {
        let exposedTarget: ResponderMode = responder.mode == .chat ? .agent : .chat
        return thumbView
            .offset(x: restingOffset + dragOffset)
            .animation(isDragging || reduceMotion ? nil : MochyMotion.layout, value: restingOffset)
            .animation(isDragging || reduceMotion ? nil : MochyMotion.layout, value: dragOffset)
            .animation(reduceMotion ? nil : MochyMotion.layout, value: displayLabelText)
            .animation(reduceMotion ? nil : MochyMotion.layout, value: isModified)
            .padding(EdgeInsets(top: 2, leading: 2, bottom: 2, trailing: 2 + slideDistance))
            .background { trackIconsRow }
            .mochySunkTrack()
            .overlay(alignment: exposedTarget == .agent ? .leading : .trailing) {
                trackModeHitButton(target: exposedTarget)
            }
            .coordinateSpace(name: Self.grooveCoordinateSpace)
    }

    private var trackIconsRow: some View {
        HStack(spacing: 0) {
            AgentSymbolView(size: 14, state: .rest)
                .foregroundStyle(tokens.ink3)
                .frame(minWidth: slideDistance, minHeight: 28)
                .opacity(responder.mode == .chat ? 1 : 0)
            Spacer(minLength: 0)
            MochyConversationIcon(size: 13)
                .foregroundStyle(tokens.ink3)
                .frame(minWidth: slideDistance, minHeight: 28)
                .opacity(responder.mode == .agent ? 1 : 0)
        }
        .padding(.horizontal, 2)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }

    private func trackModeHitButton(target: ResponderMode) -> some View {
        let needsCompatNote = target == .agent && responder.selectedModel?.supportsTools == false
        let label = target == .agent
            ? (needsCompatNote ? "切换为 Agent（将自动切回兼容模型）" : "切换为 Agent")
            : "切换为 Chat"

        return Button {
            toggleMode(to: target)
        } label: {
            Color.clear
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(target == .agent ? .leading : .trailing, -(44 - slideDistance - 2))
        .allowsHitTesting(!isDragging && !isVeiled)
        .accessibilityLabel(label)
        .accessibilityIdentifier("composer.modeToggle")
    }

    private var thumbView: some View {
        Button {
            if suppressNextTap {
                suppressNextTap = false
                return
            }
            tactile.modeToggle()
            showingResponderSheet.toggle()
        } label: {
            MaxWidthHugLayout(maxWidth: maxThumbWidth) {
                HStack(spacing: 6) {
                    if !avatarEntries.isEmpty {
                        ModelAvatarView(entries: avatarEntries, size: .message)
                    } else {
                        emptyAvatarSlot
                    }

                    Text(displayLabelText)
                        .font(MochyFont.captionMedium)
                        .tracking(0.3)
                        .foregroundStyle(responder.selectedModel == nil ? tokens.ink2 : tokens.inkSoft)
                        .lineLimit(1)
                        .truncationMode(.tail)

                    if responder.mode == .agent && isModified {
                        Circle()
                            .fill(tokens.accent)
                            .frame(width: 5, height: 5)
                            .accessibilityLabel("有未保存修改")
                    }

                    MochyHugeicon(.chevronUp, size: 14)
                        .foregroundStyle(tokens.ink3)
                        .rotationEffect(.degrees(showingResponderSheet ? 0 : 180))
                        .animation(reduceMotion ? nil : MochyMotion.fade, value: showingResponderSheet)
                }
                .padding(.leading, 4)
                .padding(.trailing, 6)
                .padding(.vertical, 2)
                .frame(minHeight: 28)
            }
            .mochyGlassThumb(isPressed: isDragging)
            .overlay {
                if dragProgress > 0.02 {
                    modePeekOverlay
                } else if let burstMode {
                    ResponderModeBurstOverlayView(target: burstMode, phase: burstPhase)
                }
            }
            .clipShape(Capsule())
            .frame(minWidth: 44, minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(responder.mode == .agent ? "Agent" : "Chat")：\(displayLabelText)，选择回答者")
        .accessibilityIdentifier("composer.responderButton")
        .simultaneousGesture(slideGesture)
        .padding(.vertical, -8)
    }

    private var emptyAvatarSlot: some View {
        Circle()
            .fill(tokens.fill1)
            .frame(width: 20, height: 20)
            .overlay {
                Group {
                    if responder.mode == .agent {
                        AgentSymbolView(size: 14, state: .rest)
                    } else {
                        MochyConversationIcon(size: 13)
                    }
                }
                .foregroundStyle(tokens.ink3)
            }
    }

    private var modePeekOverlay: some View {
        Capsule()
            .fill(reduceTransparency ? tokens.raisedSolid : tokens.raisedSolid.opacity(0.48))
            .overlay {
                Group {
                    if dragPeekMode == .agent {
                        AgentSymbolView(size: 15, state: .rest)
                    } else {
                        MochyConversationIcon(size: 14)
                    }
                }
                .foregroundStyle(tokens.ink2)
                .scaleEffect(0.75 + 0.25 * dragProgress)
            }
            .opacity(Double(dragProgress))
            .allowsHitTesting(false)
    }

    private var slideGesture: some Gesture {
        DragGesture(minimumDistance: 6, coordinateSpace: .named(Self.grooveCoordinateSpace))
            .updating($dragState) { value, state, _ in
                let dx = value.translation.width
                let dy = value.translation.height
                if !state.isDragging && abs(dy) > abs(dx) { return }
                state.isDragging = true
                if responder.mode == .agent {
                    state.offset = min(slideDistance, max(0, dx))
                } else {
                    state.offset = max(-slideDistance, min(0, dx))
                }
            }
            .onEnded { value in
                let dx = value.translation.width
                let dy = value.translation.height
                guard abs(dx) >= abs(dy) else { return }
                let clamped: CGFloat = responder.mode == .agent
                    ? min(slideDistance, max(0, dx))
                    : max(-slideDistance, min(0, dx))
                let shouldSwitch = abs(clamped) > switchThreshold
                let targetMode: ResponderMode = clamped > 0 ? .chat : .agent
                suppressNextTap = true
                if shouldSwitch && targetMode != responder.mode {
                    toggleMode(to: targetMode)
                }
                Task { @MainActor in
                    do {
                        try await Task.sleep(for: .milliseconds(160))
                    } catch {
                        suppressNextTap = false
                        return
                    }
                    suppressNextTap = false
                }
            }
    }

    private func toggleMode(to target: ResponderMode) {
        guard responder.mode != target else { return }
        tactile.modeToggle()
        if reduceMotion {
            responder.setMode(target)
        } else {
            withAnimation(MochyMotion.layout) { responder.setMode(target) }
        }
        playModeBurst(to: target)
    }

    private func playModeBurst(to target: ResponderMode) {
        burstTask?.cancel()
        burstMode = target
        burstPhase = 0
        let durationMs: Double = reduceMotion ? 160 : 400
        burstTask = Task { @MainActor in
            let start = Date()
            while !Task.isCancelled {
                let elapsed = Date().timeIntervalSince(start) * 1000.0
                if elapsed >= durationMs {
                    burstMode = nil
                    burstPhase = 0
                    break
                }
                burstPhase = CGFloat(elapsed / durationMs)
                do {
                    try await Task.sleep(for: .milliseconds(16))
                } catch {
                    break
                }
            }
        }
    }

    // MARK: - Veils (solid/tinted fill, no backdrop blur inside non-blurred composer card)

    private var loadingVeil: some View {
        Capsule()
            .fill(tokens.raisedSolid.opacity(reduceTransparency ? 1.0 : 0.88))
            .overlay {
                ProgressView().controlSize(.mini).tint(tokens.ink2)
            }
            .accessibilityLabel("正在加载配置")
    }

    private var failedVeil: some View {
        Button {
            tactile.modeToggle()
            Task { await responder.load() }
        } label: {
            Capsule()
                .fill(tokens.raisedSolid.opacity(reduceTransparency ? 1.0 : 0.88))
                .overlay { Capsule().fill(tokens.dangerSoft) }
                .overlay {
                    MochyHugeicon(.rotateCcw, size: 14)
                        .foregroundStyle(tokens.dangerInk)
                }
        }
        .buttonStyle(.plain)
        .accessibilityLabel("重试加载配置")
        .accessibilityIdentifier("composer.responderButton")
    }
}
