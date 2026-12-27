import MochyCore
import SwiftUI

/// Borderless inline trouble chrome directly below (or above) an assistant reply (`RunTrouble.vue`, `ChannelPicker.vue`, `T-25`):
/// - `12pt tokens.ink3` status line (pulsing when retrying) with countdown and disclosure chevron.
/// - Collapsible `tokens.dangerInk` error detail / attempt list (`TroubleAttempts`).
/// - `24pt`-height capsule action pills (`tokens.ink`/`tokens.canvas` primary, `tokens.fill1`/`tokens.ink` secondary).
/// - Inline `指定渠道` popover (`ChannelPickerPopoverView`) calling `onPickChannel(to, from)` / `switchChannelNow(to:from:)`.
/// - Keeps original `init(trouble:isActionable:onRetry:onSwitchChannel:)` 100% backwards-compatible.
struct RunTroubleView: View {
    let trouble: RunTroubleState
    let isActionable: Bool
    var animateStagger: Bool = false
    var onLoadChannels: (() async -> [RouteHop])? = nil
    var onPickChannel: ((String, String?) -> Void)? = nil
    var onOpenChannelSettings: (() -> Void)? = nil
    let onRetry: () -> Void
    let onSwitchChannel: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var isExpanded = true
    @State private var pulseDim = false
    @State private var showingChannelPicker = false
    @State private var loadedHops: [RouteHop]?
    @State private var isLoadingHops = false
    @State private var staggerStage = 3

    private var isRetrying: Bool { trouble.kind == .retrying }
    private var isStoppedOrError: Bool { trouble.kind == .error || trouble.kind == .stopped }
    private var hasDetail: Bool { !trouble.detail.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
    private var detailLines: [String] {
        trouble.detail
            .split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 4) {
                Text(trouble.title)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
                    .opacity(isRetrying && !reduceMotion && pulseDim ? 0.45 : 1.0)
                    .fixedSize(horizontal: false, vertical: true)

                if isRetrying, let delayMs = trouble.delayMs, delayMs > 0 {
                    let secs = max(1, Int((Double(delayMs) / 1000.0).rounded(.up)))
                    Text("· \(secs)s")
                        .font(MochyFont.caption)
                        .monospacedDigit()
                        .foregroundStyle(tokens.ink3)
                }

                if hasDetail {
                    Button {
                        if reduceMotion {
                            isExpanded.toggle()
                        } else {
                            withAnimation(MochyMotion.layout) {
                                isExpanded.toggle()
                            }
                        }
                    } label: {
                        MochyHugeicon(.chevronRight, size: 12)
                            .foregroundStyle(tokens.ink3)
                            .rotationEffect(.degrees(isExpanded ? 90 : 0))
                            .frame(width: 20, height: 20)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(isExpanded ? "收起报错" : "展开报错")
                }

                Spacer(minLength: 0)
            }
            .opacity(staggerStage >= 1 ? 1.0 : 0.0)
            .offset(y: staggerStage >= 1 ? 0 : -6)

            if hasDetail {
                VStack(alignment: .leading, spacing: 3) {
                    if isExpanded {
                        ForEach(Array(detailLines.enumerated()), id: \.offset) { _, line in
                            Text(line)
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.dangerInk)
                                .textSelection(.enabled)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    } else if (isRetrying || isStoppedOrError), let latest = detailLines.last {
                        Text(latest)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.dangerInk)
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }
                }
                .opacity(staggerStage >= 2 ? 1.0 : 0.0)
                .offset(y: staggerStage >= 2 ? 0 : -6)
            }

            if isActionable {
                actionPillsRow
                    .padding(.top, 4)
                    .opacity(staggerStage >= 3 ? 1.0 : 0.0)
                    .offset(y: staggerStage >= 3 ? 0 : -6)
            }
        }
        .padding(.leading, 4)
        .padding(.top, 2)
        .onAppear {
            isExpanded = isRetrying || isStoppedOrError
            startPulseIfNeeded()
            runStaggerIfNeeded()
        }
        .onChange(of: trouble.kind) { _, _ in
            isExpanded = isRetrying || isStoppedOrError
            startPulseIfNeeded()
        }
        .accessibilityIdentifier("chat.runTrouble")
    }

    private var actionPillsRow: some View {
        let canSwitch = trouble.switchable && !(trouble.providerId ?? "").isEmpty
        return HStack(spacing: 6) {
            if canSwitch, let providerId = trouble.providerId {
                let primarySwitch = isStoppedOrError
                Button {
                    onSwitchChannel(providerId)
                } label: {
                    Text(isRetrying ? "立即切换至下一渠道" : "切换至下一渠道")
                        .font(MochyFont.caption)
                        .foregroundStyle(primarySwitch ? tokens.canvas : tokens.ink)
                        .padding(.horizontal, 10)
                        .frame(height: 24)
                        .background(primarySwitch ? tokens.ink : tokens.fill1, in: Capsule())
                }
                .buttonStyle(.plain)
            }

            if !isRetrying {
                let primaryRetry = !canSwitch
                Button(action: onRetry) {
                    Text(canSwitch ? "重试当前渠道" : "继续")
                        .font(MochyFont.caption)
                        .foregroundStyle(primaryRetry ? tokens.canvas : tokens.ink)
                        .padding(.horizontal, 10)
                        .frame(height: 24)
                        .background(primaryRetry ? tokens.ink : tokens.fill1, in: Capsule())
                }
                .buttonStyle(.plain)
            }

            if (canSwitch || isRetrying) && (onLoadChannels != nil || onPickChannel != nil) {
                channelPickerButton
            } else if !canSwitch && isStoppedOrError, let onOpenChannelSettings {
                Button(action: onOpenChannelSettings) {
                    Text("渠道设置")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink)
                        .padding(.horizontal, 10)
                        .frame(height: 24)
                        .background(tokens.fill1, in: Capsule())
                }
                .buttonStyle(.plain)
            }
        }
    }

    private var channelPickerButton: some View {
        Button {
            showingChannelPicker.toggle()
            if showingChannelPicker {
                loadChannelHops()
            }
        } label: {
            HStack(spacing: 2) {
                Text("指定渠道")
                    .font(MochyFont.caption)
                MochyHugeicon(.chevronDown, size: 12)
            }
            .foregroundStyle(tokens.ink3)
            .padding(.horizontal, 8)
            .frame(height: 24)
            .background(showingChannelPicker ? tokens.fill1 : .clear, in: Capsule())
        }
        .buttonStyle(.plain)
        .popover(isPresented: $showingChannelPicker, arrowEdge: .bottom) {
            ChannelPickerPopoverView(
                hops: loadedHops,
                isLoading: isLoadingHops,
                currentChannelName: trouble.channel,
                currentProviderId: trouble.providerId,
                failedChannelNames: trouble.channel.map { [$0] } ?? []
            ) { chosenId in
                showingChannelPicker = false
                if let onPickChannel {
                    onPickChannel(chosenId, trouble.providerId)
                } else {
                    onSwitchChannel(chosenId)
                }
            }
            .presentationCompactAdaptation(.popover)
        }
    }

    private func loadChannelHops() {
        guard let onLoadChannels else {
            loadedHops = []
            return
        }
        isLoadingHops = true
        Task { @MainActor in
            loadedHops = await onLoadChannels()
            isLoadingHops = false
        }
    }

    private func startPulseIfNeeded() {
        guard isRetrying, !reduceMotion else {
            pulseDim = false
            return
        }
        pulseDim = false
        withAnimation(.easeInOut(duration: 0.9).repeatForever(autoreverses: true)) {
            pulseDim = true
        }
    }

    private func runStaggerIfNeeded() {
        guard animateStagger, !reduceMotion else {
            staggerStage = 3
            return
        }
        staggerStage = 0
        Task { @MainActor in
            withAnimation(MochyMotion.layout) { staggerStage = 1 }
            do {
                try await Task.sleep(for: .milliseconds(50))
                withAnimation(MochyMotion.layout) { staggerStage = 2 }
                try await Task.sleep(for: .milliseconds(50))
                withAnimation(MochyMotion.layout) { staggerStage = 3 }
            } catch {
                return
            }
        }
    }
}

// MARK: - Inline Channel Picker Popover (`ChannelPicker.vue`, 224pt width)

private struct ChannelPickerPopoverView: View {
    let hops: [RouteHop]?
    let isLoading: Bool
    let currentChannelName: String?
    let currentProviderId: String?
    let failedChannelNames: [String]
    let onPick: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            if isLoading || hops == nil {
                Text("正在读取渠道…")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
            } else if let hops, hops.isEmpty {
                Text("这个模型没有可选的渠道")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
            } else if let hops {
                ForEach(hops, id: \.channel) { hop in
                    let current = isCurrent(hop)
                    let pickable = hop.available && !current
                    let note = noteLabel(for: hop, isCurrent: current)

                    Button {
                        guard pickable else { return }
                        onPick(hop.channel)
                    } label: {
                        HStack(spacing: 8) {
                            Text(hop.name)
                                .font(MochyFont.captionMedium)
                                .foregroundStyle(pickable ? tokens.ink : tokens.ink2)
                                .lineLimit(1)

                            Spacer(minLength: 4)

                            if !note.isEmpty {
                                Text(note)
                                    .font(MochyFont.labelSm)
                                    .foregroundStyle(note == "刚失败" ? tokens.dangerInk : tokens.ink2)
                                    .fixedSize()
                            }
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 7)
                        .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .disabled(!pickable)
                }
            }
        }
        .padding(4)
        .frame(width: 224)
        .background(reduceTransparency ? tokens.raisedSolid : tokens.popoverGlass)
    }

    private func isCurrent(_ hop: RouteHop) -> Bool {
        if let pid = currentProviderId, !pid.isEmpty {
            return hop.channel == pid || hop.key == pid
        }
        return hop.name == currentChannelName
    }

    private func noteLabel(for hop: RouteHop, isCurrent: Bool) -> String {
        if isCurrent { return "当前" }
        if !hop.available { return hop.reason ?? "不可用" }
        if failedChannelNames.contains(hop.name) { return "刚失败" }
        return ""
    }
}
