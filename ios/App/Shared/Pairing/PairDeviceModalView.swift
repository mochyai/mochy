import MochyCore
import SwiftUI
import UIKit

/// 3-step computer pairing modal matching `web/src/components/environments/PairDeviceModal.vue`.
struct PairDeviceModalView: View {
    let initialToken: String
    let onClose: () -> Void
    let onPaired: (MachineInfo) -> Void

    @Environment(EnvironmentsStore.self) private var store
    @Environment(AppSessionStore.self) private var sessionStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private enum Step: Equatable {
        case code
        case preview
        case waiting
    }

    @State private var step: Step = .code
    @State private var code: String = ""
    @State private var pairName: String = ""
    @State private var downloadURL: String = ""
    @State private var downloadError: String = ""
    @State private var windowsInstall: Bool = false
    @State private var commandCopied: Bool = false

    @State private var preview: PairPreview?
    @State private var pairViaLink: Bool = false
    @State private var pairBusy: Bool = false
    @State private var pairError: String = ""

    @State private var pollTask: Task<Void, Never>?
    @State private var copyResetTask: Task<Void, Never>?
    @State private var openGeneration: Int = 0

    @FocusState private var codeFocused: Bool
    @FocusState private var nameFocused: Bool

    private var serverOriginString: String {
        sessionStore.activeServer?.origin.absoluteString
            .trimmingCharacters(in: CharacterSet(charactersIn: "/")) ?? ""
    }

    private var installCommand: String {
        let dl = downloadURL
        let server = serverOriginString
        if windowsInstall {
            return "& ([scriptblock]::Create((irm \(dl)/install.ps1))) -Server \(server) -DownloadUrl \(dl)"
        }
        return "curl -fsSL \(dl)/install.sh | sh -s -- --server \(server) --download-url \(dl)"
    }

    var body: some View {
        ZStack {
            MochyWindowCanvas()
                .ignoresSafeArea()

            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    headerRow

                    switch step {
                    case .code:
                        PairDeviceCodeStepView(
                            code: $code,
                            windowsInstall: $windowsInstall,
                            downloadURL: downloadURL,
                            downloadError: downloadError,
                            installCommand: installCommand,
                            commandCopied: commandCopied,
                            pairBusy: pairBusy,
                            hasError: !pairError.isEmpty,
                            codeFocused: $codeFocused,
                            onCopyCommand: copyInstallCommand,
                            onSubmitCode: submitPairCode
                        )
                    case .preview:
                        if let preview {
                            PairDevicePreviewStepView(
                                info: preview,
                                pairViaLink: pairViaLink,
                                showNoSandboxNotice: !store.sandboxAvailable && store.pairedMachines.isEmpty,
                                pairName: $pairName,
                                pairBusy: pairBusy,
                                nameFocused: $nameFocused,
                                onBack: backToCodeStep,
                                onConfirm: submitConfirm
                            )
                        }
                    case .waiting:
                        waitingStepView
                    }

                    if !pairError.isEmpty {
                        Text(pairError)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.dangerInk)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
                .padding(adaptiveMetrics.isRegularShell ? 24 : 20)
                .frame(maxWidth: 460, alignment: .leading)
                .frame(maxWidth: .infinity)
            }
            .scrollDismissesKeyboard(.interactively)
        }
        .frame(idealWidth: adaptiveMetrics.isRegularShell ? 480 : nil)
        .task { await initializeFlow() }
        .onDisappear { cancelAllWork() }
    }

    private var headerRow: some View {
        HStack(spacing: 8) {
            Text("添加设备")
                .font(MochyFont.heading)
                .foregroundStyle(tokens.ink)

            Spacer(minLength: 8)

            Button(action: handleClose) {
                MochyHugeicon(.x, size: 16)
                    .foregroundStyle(tokens.ink2)
                    .frame(width: 44, height: 44)
                    .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
            }
            .buttonStyle(.plain)
            .accessibilityLabel("关闭添加设备")
        }
    }

    private var waitingStepView: some View {
        HStack(alignment: .top, spacing: 12) {
            ProgressView()
                .tint(tokens.accentInk)
                .padding(.top, 2)

            VStack(alignment: .leading, spacing: 4) {
                Text(pairViaLink ? "正在连接…" : "请在电脑终端输入 y 确认配对")
                    .font(MochyFont.bodyMedium)
                    .foregroundStyle(tokens.ink)

                Text(pairViaLink ? "连接后设备会自动出现在列表中。" : "确认后设备会自动出现在列表中。")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
            }
        }
        .padding(.vertical, 8)
    }

    // MARK: - Flow & Polling

    private func initializeFlow() async {
        openGeneration &+= 1
        let gen = openGeneration
        pairError = ""
        downloadError = ""

        async let urlFetch: Void = loadDownloadURL(generation: gen)
        if !initialToken.isEmpty {
            pairViaLink = true
            pairBusy = true
            do {
                let fetched = try await store.fetchPairPreview(token: initialToken)
                guard gen == openGeneration else { return }
                preview = fetched
                transitionStep(to: .preview)
            } catch {
                guard gen == openGeneration else { return }
                pairError = error.localizedDescription
            }
            pairBusy = false
        }
        await urlFetch
    }

    private func loadDownloadURL(generation gen: Int) async {
        guard downloadURL.isEmpty else { return }
        do {
            let url = try await store.fetchInstallDownloadURL()
            guard gen == openGeneration else { return }
            downloadURL = url
        } catch {
            guard gen == openGeneration else { return }
            downloadError = "读取安装命令失败，请重试"
        }
    }

    private func backToCodeStep() {
        tactile.modeToggle()
        pairError = ""
        preview = nil
        pairViaLink = false
        transitionStep(to: .code)
    }

    private func submitPairCode() {
        let trimmed = code.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, !pairBusy else { return }
        let normalized = normalizePairCode(trimmed)
        let gen = openGeneration
        pairBusy = true
        pairError = ""
        codeFocused = false

        Task {
            do {
                let fetched = try await store.fetchPairPreview(code: normalized)
                guard gen == openGeneration else { return }
                preview = fetched
                pairViaLink = false
                pairBusy = false
                tactile.modeToggle()
                transitionStep(to: .preview)
            } catch {
                guard gen == openGeneration else { return }
                pairBusy = false
                pairError = error.localizedDescription
            }
        }
    }

    private func submitConfirm() {
        guard !pairBusy else { return }
        let gen = openGeneration
        pairBusy = true
        pairError = ""
        nameFocused = false

        Task {
            if store.pairedMachines.isEmpty && store.hostMachine == nil {
                await store.loadMachinesAndDefault()
            }
            guard gen == openGeneration else { return }
            let knownIds = Set(store.pairedMachines.map(\.id))
            let trimmedName = pairName.trimmingCharacters(in: .whitespacesAndNewlines)
            do {
                if pairViaLink {
                    try await store.confirmPair(token: initialToken, name: trimmedName)
                } else {
                    let activeCode: String = if let previewCode = preview?.code, !previewCode.isEmpty {
                        previewCode
                    } else {
                        normalizePairCode(code)
                    }
                    try await store.confirmPair(code: activeCode, name: trimmedName)
                }
                guard gen == openGeneration else { return }
                pairBusy = false
                tactile.modeToggle()
                transitionStep(to: .waiting)
                startPolling(knownIds: knownIds, generation: gen)
            } catch {
                guard gen == openGeneration else { return }
                pairBusy = false
                pairError = error.localizedDescription
            }
        }
    }

    private func startPolling(knownIds: Set<String>, generation gen: Int) {
        pollTask?.cancel()
        pollTask = Task {
            for _ in 0..<60 {
                do { try await Task.sleep(nanoseconds: 3_000_000_000) } catch { return }
                guard gen == openGeneration else { return }
                await store.loadMachinesAndDefault()
                guard !Task.isCancelled, gen == openGeneration else { return }
                if let added = store.pairedMachines.first(where: { !knownIds.contains($0.id) }) {
                    await store.loadEnvironments()
                    tactile.runEnded(succeeded: true)
                    onPaired(added)
                    handleClose()
                    return
                }
            }
            guard !Task.isCancelled, gen == openGeneration else { return }
            handleClose()
        }
    }

    private func copyInstallCommand() {
        UIPasteboard.general.string = installCommand
        tactile.branchSwitchTick()
        commandCopied = true
        copyResetTask?.cancel()
        copyResetTask = Task {
            do { try await Task.sleep(nanoseconds: 2_000_000_000) } catch { return }
            commandCopied = false
        }
    }

    private func transitionStep(to next: Step) {
        if reduceMotion {
            step = next
        } else {
            withAnimation(MochyMotion.layout) { step = next }
        }
    }

    private func cancelAllWork() {
        openGeneration &+= 1
        pollTask?.cancel()
        pollTask = nil
        copyResetTask?.cancel()
        copyResetTask = nil
    }

    private func handleClose() {
        cancelAllWork()
        onClose()
    }
}
