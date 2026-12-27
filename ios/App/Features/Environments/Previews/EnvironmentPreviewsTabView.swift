import MochyCore
import SwiftUI
import UIKit

/// Port previews tab matching `web/src/components/environments/EnvironmentPreviewsTab.vue`.
/// Mints one-time `open-ticket` URLs and launches them natively in `SFSafariViewController` (`IOS-NATIVE-R1/R2`).
struct EnvironmentPreviewsTabView: View {
    let env: ContainerDetail
    let previewAvailable: Bool
    let nowMs: Double

    @Environment(EnvironmentsStore.self) private var store
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var showForm: Bool = false
    @State private var portInput: String = ""
    @State private var pathInput: String = "/"
    @State private var titleInput: String = ""
    @State private var formError: String = ""
    @State private var actionError: String = ""
    @State private var submitting: Bool = false
    @State private var openingPreviewId: String?
    @State private var revokingPreviewId: String?
    @State private var copiedId: String?
    @State private var copyResetTask: Task<Void, Never>?
    @State private var safariPreviewURL: IdentifiableURL?

    @FocusState private var focusedField: FormField?

    private enum FormField {
        case port, path, title
    }

    private var envKey: String { env.targetId }
    private var previews: [PreviewGrant] { store.activePreviews(for: envKey) }
    private var isLoading: Bool { store.previewsLoading[envKey] ?? false }
    private var storeError: String { store.previewErrors[envKey] ?? "" }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                HStack {
                    Spacer(minLength: 0)
                    Button {
                        tactile.modeToggle()
                        if reduceMotion {
                            showForm.toggle()
                        } else {
                            withAnimation(MochyMotion.layout) { showForm.toggle() }
                        }
                    } label: {
                        HStack(spacing: 6) {
                            MochyHugeicon(.plus, size: 15)
                            Text("暴露端口")
                        }
                    }
                    .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                    .disabled(!previewAvailable)
                }

                if showForm && previewAvailable {
                    createPreviewForm
                        .transition(.opacity)
                }

                if !actionError.isEmpty || !storeError.isEmpty {
                    Text(!actionError.isEmpty ? actionError : storeError)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .fill(tokens.dangerSoft)
                        )
                }

                if isLoading && previews.isEmpty {
                    HStack {
                        Spacer()
                        ProgressView()
                            .tint(tokens.ink3)
                        Spacer()
                    }
                    .padding(.vertical, 48)
                } else if previews.isEmpty {
                    emptyStateView
                } else {
                    LazyVStack(spacing: 8) {
                        ForEach(previews) { grant in
                            EnvironmentPreviewCardView(
                                grant: grant,
                                nowMs: nowMs,
                                isOpening: openingPreviewId == grant.id,
                                isCopied: copiedId == grant.id,
                                isRevoking: revokingPreviewId == grant.id,
                                onOpen: { openPreview(grant) },
                                onCopy: { copyPreviewURL(grant) },
                                onRevoke: { revokePreview(grant) }
                            )
                        }
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.top, 8)
            .padding(.bottom, 32)
        }
        .scrollDismissesKeyboard(.interactively)
        .refreshable {
            await store.loadPreviews(environmentKey: envKey, isMachine: env.isUserMachine)
        }
        .task(id: envKey) {
            await store.loadPreviews(environmentKey: envKey, isMachine: env.isUserMachine)
        }
        .sheet(item: $safariPreviewURL) { item in
            SafariPreviewSheetView(url: item.url)
                .ignoresSafeArea()
        }
        .onDisappear {
            copyResetTask?.cancel()
            copyResetTask = nil
        }
    }

    private var createPreviewForm: some View {
        VStack(alignment: .leading, spacing: 12) {
            MochySurfaceInputWell(isFocused: focusedField == .port) {
                TextField("端口号", text: $portInput)
                    .font(MochyFont.code)
                    .keyboardType(.numberPad)
                    .focused($focusedField, equals: .port)
            }

            MochySurfaceInputWell(isFocused: focusedField == .path) {
                TextField("/", text: $pathInput)
                    .font(MochyFont.code)
                    .autocorrectionDisabled(true)
                    .textInputAutocapitalization(.never)
                    .focused($focusedField, equals: .path)
            }

            MochySurfaceInputWell(isFocused: focusedField == .title) {
                TextField("标题（可选）", text: $titleInput)
                    .focused($focusedField, equals: .title)
                    .submitLabel(.done)
                    .onSubmit { submitCreate() }
            }

            HStack(spacing: 8) {
                if !formError.isEmpty {
                    Text(formError)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                        .frame(maxWidth: .infinity, alignment: .leading)
                } else {
                    Spacer(minLength: 0)
                }

                Button("取消") {
                    formError = ""
                    focusedField = nil
                    if reduceMotion {
                        showForm = false
                    } else {
                        withAnimation(MochyMotion.layout) { showForm = false }
                    }
                }
                .buttonStyle(MochyButtonStyle(.ghost, size: .sm))
                .disabled(submitting)

                Button {
                    submitCreate()
                } label: {
                    HStack(spacing: 5) {
                        if submitting {
                            ProgressView()
                                .controlSize(.small)
                                .tint(tokens.primaryButtonFg)
                        }
                        Text("创建")
                    }
                }
                .buttonStyle(MochyButtonStyle(.primary, size: .sm))
                .disabled(submitting)
            }
        }
        .padding(16)
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(tokens.fill1)
        )
    }

    private var emptyStateView: some View {
        VStack(spacing: 10) {
            MochyHugeicon(.globe, size: 20)
                .foregroundStyle(tokens.ink3)
                .frame(width: 40, height: 40)
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(tokens.fill1)
                )

            Text(previewAvailable ? "暂无预览入口" : "当前部署未启用预览代理")
                .font(MochyFont.bodyMedium)
                .foregroundStyle(tokens.ink)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 48)
    }

    // MARK: - Actions

    private func submitCreate() {
        formError = ""
        actionError = ""
        let trimmedPort = portInput.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let port = Int(trimmedPort), (1...65535).contains(port) else {
            formError = "请输入有效端口（1–65535）"
            return
        }
        let trimmedPath = pathInput.trimmingCharacters(in: .whitespacesAndNewlines)
        let initialPath = trimmedPath.isEmpty ? "/" : trimmedPath
        guard initialPath.hasPrefix("/") else {
            formError = "路径需以 / 开头"
            return
        }
        let trimmedTitle = titleInput.trimmingCharacters(in: .whitespacesAndNewlines)
        let req = CreatePreviewRequest(
            targetKind: env.isUserMachine ? "local_host" : "sandbox",
            port: port,
            initialPath: initialPath,
            title: trimmedTitle.isEmpty ? nil : trimmedTitle
        )
        focusedField = nil
        submitting = true

        Task {
            defer { submitting = false }
            do {
                try await store.createPreview(environmentKey: envKey, request: req)
                portInput = ""
                pathInput = "/"
                titleInput = ""
                tactile.runEnded(succeeded: true)
                if reduceMotion {
                    showForm = false
                } else {
                    withAnimation(MochyMotion.layout) { showForm = false }
                }
            } catch {
                actionError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }

    private func openPreview(_ grant: PreviewGrant) {
        actionError = ""
        openingPreviewId = grant.id
        tactile.branchSwitchTick()
        Task {
            defer { openingPreviewId = nil }
            do {
                let ticket = try await store.mintOpenTicket(previewId: grant.id, environmentKey: envKey)
                guard let url = URL(string: ticket.url) else {
                    actionError = "无效的预览链接"
                    return
                }
                safariPreviewURL = IdentifiableURL(url: url)
            } catch {
                actionError = error.localizedDescription
            }
        }
    }

    private func copyPreviewURL(_ grant: PreviewGrant) {
        actionError = ""
        Task {
            do {
                let ticket = try await store.mintOpenTicket(previewId: grant.id, environmentKey: envKey)
                UIPasteboard.general.string = ticket.url
                tactile.branchSwitchTick()
                copiedId = grant.id
                copyResetTask?.cancel()
                copyResetTask = Task {
                    do { try await Task.sleep(nanoseconds: 2_000_000_000) } catch { return }
                    if copiedId == grant.id { copiedId = nil }
                }
            } catch {
                actionError = error.localizedDescription
            }
        }
    }

    private func revokePreview(_ grant: PreviewGrant) {
        actionError = ""
        revokingPreviewId = grant.id
        tactile.swipeThresholdSnap()
        Task {
            defer { revokingPreviewId = nil }
            do {
                try await store.revokePreview(previewId: grant.id, environmentKey: envKey)
            } catch {
                actionError = error.localizedDescription
            }
        }
    }
}
