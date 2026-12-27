import MochyCore
import os
import SwiftUI

/// Live interactive WebSocket terminal matching `web/src/components/environments/EnvironmentTerminalTab.vue`
/// with native iOS keyboard accessory bar (`IOS-NATIVE-R2`: Esc, Tab, Ctrl+C, Ctrl+D, arrows, Paste).
struct EnvironmentTerminalTabView: View {
    static let logger = Logger(subsystem: "ai.mochy.ios", category: "EnvironmentTerminalTabView")
    let env: ContainerDetail
    let busy: Bool
    let onWake: () -> Void
    let onOpenConversation: (String) -> Void

    @Environment(EnvironmentsStore.self) var environmentsStore
    @Environment(AppSessionStore.self) var sessionStore
    @Environment(AppNavigationRouter.self) var router
    @Environment(TerminalSessionRegistry.self) var terminalRegistry
    @Environment(TactileEngine.self) var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) var adaptiveMetrics
    @Environment(\.mochyIsCoveredByOverlayMaster) var isCoveredByOverlayMaster

    enum PendingScrollRestore: Equatable {
        case bottom
        case offset(CGFloat)
    }

    @State var terminalSession: TerminalSessionController?
    @State var sendError: String?
    @State var isSendingCommand = false
    @State var isPinnedToBottom = true
    @State var isUserScrolling = false
    @State var scrollPosition = ScrollPosition()
    @State var pendingScrollRestore: PendingScrollRestore?
    @State var lastScrollMetrics: TerminalScrollMetrics?
    @State var restoredScrollKey: String?
    @State var currentScrollOffsetY: CGFloat = 0
    @State var accountedEvictedLines: Int = 0
    @State var fontSize: CGFloat = 13
    @State var pinchBaseFontSize: CGFloat = 13
    @State var reconnectToken: Int = 0
    @State var lastHandledReconnectToken: Int = 0
    @State var resizeDebounceTask: Task<Void, Never>?
    @State var lastSentGrid: (cols: Int, rows: Int) = (80, 24)
    @State var terminalEscapeId = UUID()

    @FocusState var inputFocused: Bool

    var renderedLines: [TerminalStyledLine] {
        terminalRegistry.renderedLines(for: env.id)
    }

    private var activeEvictedLines: Int {
        guard let session = terminalSession else { return 0 }
        return terminalRegistry.totalEvictedLines(for: env.id, generation: session.generation)
    }

    private var promptPath: String { EnvironmentDisplay.envRootPath(env) }
    private var sourceBranchId: String { env.sourceBranchId ?? env.treeId ?? "" }
    private var connectionState: TerminalConnectionState { terminalSession?.state ?? .connecting }
    private var isTerminalReady: Bool { connectionState == .ready }
    private var commandInputBinding: Binding<String> {
        let currentEnvId = env.id
        return Binding(
            get: { terminalRegistry.commandDraft(for: currentEnvId) },
            set: { terminalRegistry.setCommandDraft($0, for: currentEnvId) }
        )
    }

    private var lampKind: StatusLampView.Kind {
        switch connectionState {
        case .idle, .connecting: .warn
        case .ready: .ok
        case .exited: .idle
        case .disconnected, .error: .error
        }
    }

    private var statusMeta: String {
        switch connectionState {
        case .idle, .connecting: "UTF-8 · connecting"
        case .ready: "UTF-8 · connected"
        case .exited(let code): "UTF-8 · exit \(code)"
        case .disconnected: "UTF-8 · disconnected"
        case .error: "UTF-8 · error"
        }
    }

    private var errorText: String? {
        if let sendError, !sendError.isEmpty { return sendError }
        if case .error(let msg) = connectionState, !msg.isEmpty { return msg }
        if case .disconnected = connectionState {
            return terminalSession?.lastError ?? "连接已断开，点击重连启动新终端"
        }
        return nil
    }

    var body: some View {
        Group {
            if !env.isRunning {
                if env.isEphemeralSandbox && !sourceBranchId.isEmpty {
                    EnvironmentSleepingStateView(
                        title: "\(env.displayName)当前已休眠",
                        subtitle: nil,
                        actionLabel: "回到所属对话",
                        actionIcon: .messageSquare,
                        actionVariant: .quiet,
                        isBusy: false,
                        onAction: { onOpenConversation(sourceBranchId) }
                    )
                } else {
                    EnvironmentSleepingStateView(
                        title: "\(env.displayName)当前已休眠",
                        subtitle: env.isEphemeralSandbox ? nil : "唤醒后即可连接交互终端。",
                        actionLabel: "立即唤醒并连接终端",
                        actionIcon: .play,
                        actionVariant: .primary,
                        isBusy: busy,
                        onAction: onWake
                    )
                }
            } else {
                runningTerminalWell
            }
        }
        .onAppear {
            if isCoveredByOverlayMaster {
                inputFocused = false
            }
            prepareScrollRestoreFromRegistry()
            registerTerminalEscapeHandler()
        }
        .task(id: "\(env.id):\(env.state):\(reconnectToken)") {
            await connectAndStream()
        }
        .onChange(of: env.id) { oldId, _ in
            persistScrollState(for: oldId)
            terminalSession = nil
            inputFocused = false
            sendError = nil
            restoredScrollKey = nil
            lastScrollMetrics = nil
            pendingScrollRestore = nil
            isPinnedToBottom = true
            currentScrollOffsetY = 0
            accountedEvictedLines = 0
            prepareScrollRestoreFromRegistry()
            registerTerminalEscapeHandler()
        }
        .onChange(of: adaptiveMetrics.prefersOverlayMasterWhenExpanded) { _, _ in
            registerTerminalEscapeHandler()
        }
        .onChange(of: isCoveredByOverlayMaster) { _, covered in
            if covered {
                inputFocused = false
            }
            registerTerminalEscapeHandler()
        }
        .onChange(of: inputFocused) { _, focused in
            if focused && isCoveredByOverlayMaster {
                inputFocused = false
            }
            registerTerminalEscapeHandler()
        }
        .onDisappear {
            persistScrollState()
            restoredScrollKey = nil
            resizeDebounceTask?.cancel()
            resizeDebounceTask = nil
            router.unregisterEscapeHandler(id: terminalEscapeId)
        }
        .onChange(of: connectionState) { _, nextState in
            handleConnectionStateChange(nextState)
            registerTerminalEscapeHandler()
        }
        .onChange(of: activeEvictedLines) { _, latestEvicted in
            handleEvictedLinesChange(latestEvicted)
        }
    }

    private var runningTerminalWell: some View {
        VStack(spacing: 0) {
            TerminalTopBarView(
                lampKind: lampKind,
                promptPath: promptPath,
                onReconnect: {
                    tactile.modeToggle()
                    sendError = nil
                    reconnectToken &+= 1
                }
            )

            if let errorText {
                HStack(spacing: 8) {
                    Text(errorText)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                        .frame(maxWidth: .infinity, alignment: .leading)

                    Button("重试") {
                        tactile.modeToggle()
                        retryOrReconnect()
                    }
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.dangerInk)
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(tokens.dangerSoft)
            }

            terminalCanvas

            TerminalAccessoryStripView(
                isReady: isTerminalReady,
                onSendSequence: sendRawBytes
            )

            TerminalPromptInputBarView(
                commandInput: commandInputBinding,
                isReady: isTerminalReady,
                isSending: isSendingCommand,
                statusMeta: statusMeta,
                inputFocused: $inputFocused,
                onSubmit: submitCommandLine
            )
        }
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(
                    tokens.terminal
                        .shadow(.inner(color: .black.opacity(0.28), radius: 2, x: 0, y: 1))
                )
        )
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .padding(.top, 4)
        .padding(.horizontal, 12)
        .padding(.bottom, 12)
        .toolbar {
            ToolbarItemGroup(placement: .keyboard) {
                if inputFocused {
                    TerminalKeyboardAccessoryBar(
                        isReady: isTerminalReady,
                        onSendSequence: sendRawBytes,
                        onDismissKeyboard: { inputFocused = false }
                    )
                }
            }
        }
    }

    private var terminalCanvas: some View {
        GeometryReader { geo in
            ZStack {
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 2) {
                        ForEach(renderedLines) { line in
                            Text(line.text)
                                .font(MochyFont.mono(size: fontSize, weight: .regular))
                                .lineSpacing(fontSize * 0.22)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .id(line.id)
                        }
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 10)
                    .textSelection(.enabled)
                }
                .scrollPosition($scrollPosition)
                .scrollDismissesKeyboard(.interactively)
                .onScrollPhaseChange { _, newPhase in
                    isUserScrolling = newPhase == .tracking || newPhase == .interacting || newPhase == .decelerating
                    if isUserScrolling {
                        pendingScrollRestore = nil
                    }
                    if newPhase == .idle { persistScrollState() }
                }
                .onScrollGeometryChange(for: TerminalScrollMetrics.self) { geo in
                    TerminalScrollMetrics(
                        visibleMinY: geo.visibleRect.minY,
                        visibleMaxY: geo.visibleRect.maxY,
                        contentHeight: geo.contentSize.height,
                        containerHeight: geo.containerSize.height
                    )
                } action: { _, metrics in
                    handleScrollGeometryChange(metrics)
                }
                .onAppear {
                    prepareScrollRestoreFromRegistry()
                    if pendingScrollRestore == .bottom && !renderedLines.isEmpty {
                        scrollPosition.scrollTo(edge: .bottom)
                    }
                }
                .onChange(of: renderedLines.last?.id) { _, _ in
                    guard isPinnedToBottom else { return }
                    scrollPosition.scrollTo(edge: .bottom)
                }
                .onChange(of: renderedLines.last?.text) { _, _ in
                    guard isPinnedToBottom else { return }
                    scrollPosition.scrollTo(edge: .bottom)
                }
                .contentShape(Rectangle())
                .onTapGesture {
                    guard !isCoveredByOverlayMaster else { return }
                    inputFocused = true
                }
                .gesture(
                    MagnificationGesture()
                        .onChanged { scale in
                            fontSize = min(max(pinchBaseFontSize * scale, 10), 18)
                        }
                        .onEnded { _ in
                            pinchBaseFontSize = fontSize
                            scheduleResize(for: geo.size)
                        }
                )

                if connectionState == .connecting && renderedLines.isEmpty {
                    HStack(spacing: 8) {
                        ProgressView()
                            .controlSize(.small)
                            .tint(Color.white.opacity(0.65))
                        Text("连接终端…")
                            .font(MochyFont.caption)
                            .foregroundStyle(Color.white.opacity(0.55))
                    }
                }
            }
            .onAppear { scheduleResize(for: geo.size) }
            .onChange(of: geo.size) { _, newSize in scheduleResize(for: newSize) }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}
