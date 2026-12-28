import MochyCore
import PhotosUI
import SwiftUI
import UIKit
import UniformTypeIdentifiers

/// Native bottom composer dock matching `ChatInput.vue` integrated `.workspace-raised` (`T-32`–`T-40`):
/// - `DockStatusRowView` (32pt `ContextFootnote` + `RunActivity`) floating above the card.
/// - Edit-message fork banner (`编辑消息 · 发送后将从此分叉` + cancel `X`) when editing.
/// - `ComposerImageTrayView` supporting isolated edit-mode attachments as well as normal draft uploads.
/// - Growing `14pt/22pt` `1–8` line input that **KEEPS KEYBOARD OPEN ON SEND**.
/// - Active-tab gated `⌘Return` / `⌘.` shortcuts and `784pt` usable content width inside outer gutters.
struct ComposerBarView: View {
    @Bindable var coordinator: ChatViewCoordinator
    let editingMessage: ChatMessageItem?
    @Binding var editText: String
    let isCompacting: Bool
    let hasRunningBackgroundTasks: Bool
    let retryHint: String?
    let scrollDismissToken: Int
    let isTabletopSplit: Bool
    let onCancelEdit: (() -> Void)?
    let onSubmitEdit: (ChatMessageItem, String, [MessageAttachment]) async -> Bool
    let onTapContextUsage: (() -> Void)?
    let onOpenSettings: ((String) -> Void)?

    @Environment(ChatSessionStore.self) var chat
    @Environment(ResponderStore.self) var responder
    @Environment(EnvironmentsStore.self) var environmentsStore
    @Environment(SettingsAdminStore.self) var settingsAdminStore
    @Environment(ComposerMediaCoordinator.self) var mediaCoordinator
    @Environment(TactileEngine.self) var tactile
    @Environment(AmbientSoundEngine.self) var sound
    @Environment(AppNavigationRouter.self) var router: AppNavigationRouter?
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.mochyIsCoveredByOverlayMaster) var isCoveredByOverlayMaster
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @FocusState var isFieldFocused: Bool

    @State private var pickerItems: [PhotosPickerItem] = []
    @State private var showingPhotosPicker = false
    @State private var showingCameraPicker = false
    @State private var showingDocumentPicker = false
    @State var showingResponderPopover = false
    @State private var composerWidth: CGFloat = 390
    @State var isSubmittingSend = false
    @State var activeSendToken: UUID?
    @State var isPastingImage = false
    @State var hasClipboardImage = false
    @State var userBlurredDuringSend = false
    @State var pendingPickerScope: ComposerUploadScope?

    init(
        coordinator: ChatViewCoordinator,
        editingMessage: ChatMessageItem? = nil,
        editText: Binding<String> = .constant(""),
        isCompacting: Bool = false,
        hasRunningBackgroundTasks: Bool = false,
        retryHint: String? = nil,
        scrollDismissToken: Int = 0,
        isTabletopSplit: Bool = false,
        onCancelEdit: (() -> Void)? = nil,
        onSubmitEdit: @escaping (ChatMessageItem, String, [MessageAttachment]) async -> Bool,
        onTapContextUsage: (() -> Void)? = nil,
        onOpenSettings: ((String) -> Void)? = nil
    ) {
        self.coordinator = coordinator
        self.editingMessage = editingMessage
        self._editText = editText
        self.isCompacting = isCompacting
        self.hasRunningBackgroundTasks = hasRunningBackgroundTasks
        self.retryHint = retryHint
        self.scrollDismissToken = scrollDismissToken
        self.isTabletopSplit = isTabletopSplit
        self.onCancelEdit = onCancelEdit
        self.onSubmitEdit = onSubmitEdit
        self.onTapContextUsage = onTapContextUsage
        self.onOpenSettings = onOpenSettings
    }

    var isEditing: Bool { editingMessage != nil }
    var isPureImageModel: Bool { responder.selectedModel?.isPureImage == true }
    var allowAnyFile: Bool { responder.mode == .agent }
    var currentAccountKey: String? { mediaCoordinator.currentAccountKey }
    var activeMediaBranchId: String? { isEditing ? coordinator.editBranchKey : chat.activeBranchId }
    var hasValidMediaTarget: Bool { !isEditing || coordinator.editBranchKey != nil }
    private var isChatTabActive: Bool { router == nil || router?.effectiveActiveTab == .chat }

    var isDraftSubmissionInFlight: Bool {
        if isEditing {
            let originBranch = coordinator.editingOriginBranchId ?? chat.activeBranchId
            let editLocked = coordinator.editBranchKey.map { chat.isSubmittingFork(forBranchId: $0) } ?? false
            return isSubmittingSend || editLocked || chat.isSubmittingFork(forBranchId: originBranch)
        }
        return isSubmittingSend
            || chat.isSubmittingCurrentDraft(forBranchId: chat.activeBranchId)
            || (chat.activeBranchId == nil && chat.isStreaming)
    }

    private var activeImageCapabilities: ImageCapabilities? {
        ImageCapabilitiesResolver.resolve(
            for: responder.selectedModel,
            adminModels: settingsAdminStore.models
        )
    }

    private var currentImageParamsBinding: Binding<ChatImageParams> {
        Binding(
            get: { mediaCoordinator.params(for: responder.selectedModel?.id) },
            set: { mediaCoordinator.setParams($0, for: responder.selectedModel?.id) }
        )
    }

    private var textBinding: Binding<String> {
        if isEditing { return $editText }
        return Binding(
            get: { chat.draftText },
            set: { newValue in
                let hadDraft = !chat.draftText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                chat.draftText = newValue
                let hasDraft = !newValue.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                if !hadDraft && hasDraft {
                    Task { await responder.queryDraftRoute(forBranch: chat.activeBranchId) }
                } else if !hasDraft {
                    responder.clearDraftRouteHint()
                }
            }
        )
    }

    private var activeText: String { isEditing ? editText : chat.draftText }
    private var hasText: Bool { !activeText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }

    private var isResponderModified: Bool {
        guard responder.mode == .agent, let preset = responder.selectedPreset else { return false }
        let presetRef = preset.spec.modelKey ?? preset.spec.model
        let sameModel = responder.selectedModel.map {
            $0.id == presetRef || $0.key == presetRef || $0.name == presetRef
        } ?? true
        return !sameModel || responder.thinkingLevel != preset.spec.thinking
    }

    private var inputPlaceholder: String {
        if isEditing { return "编辑消息内容" }
        if isPureImageModel { return "描述你想生成的图片" }
        return "输入消息"
    }

    private var isTabletopCompact: Bool { isTabletopSplit || adaptiveMetrics.isTabletopLandscapePose }

    private var canSubmitShortcut: Bool {
        guard !isCoveredByOverlayMaster, !isDraftSubmissionInFlight,
              !hasUploadingAttachments, !hasFailedAttachments else { return false }
        if isEditing { return hasText || !readyAttachments.isEmpty }
        return isPureImageModel ? hasText : (hasText || !readyAttachments.isEmpty)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: isTabletopCompact ? 2 : 4) {
            DockStatusRowView(
                chat: chat,
                responder: responder,
                isCompacting: isCompacting,
                hasRunningBackgroundTasks: hasRunningBackgroundTasks,
                retryHint: retryHint,
                onTapContextUsage: onTapContextUsage
            )

            integratedComposerCard
                .padding(.bottom, isTabletopCompact ? 2 : 6)
        }
        .frame(maxWidth: adaptiveMetrics.chatReadingMaxWidth)
        .padding(.horizontal, 12)
        .background {
            GeometryReader { geo in
                Color.clear
                    .onAppear { composerWidth = geo.size.width }
                    .onChange(of: geo.size.width) { _, w in if w > 0 { composerWidth = w } }
            }
        }
        .background { keyboardShortcutButtons }
        .frame(maxWidth: .infinity)
        .onAppear {
            hasClipboardImage = ClipboardImageReader.hasImage
            if isCoveredByOverlayMaster { isFieldFocused = false }
        }
        .onChange(of: isCoveredByOverlayMaster) { _, covered in
            if covered {
                isFieldFocused = false
                userBlurredDuringSend = true
            }
        }
        .onChange(of: isFieldFocused) { _, _ in hasClipboardImage = ClipboardImageReader.hasImage }
        .onChange(of: chat.activeBranchId) { oldBranch, newBranch in
            handleActiveBranchChange(from: oldBranch, to: newBranch)
        }
        .onChange(of: chat.newDraftEpoch) { _, _ in
            isSubmittingSend = false
            activeSendToken = nil
            if chat.activeBranchId == nil {
                coordinator.sessionPanel.resetDraftEnvironment()
            }
        }
        .onChange(of: currentAccountKey) { oldKey, newKey in
            handleAccountKeyChange(from: oldKey, to: newKey)
        }
        .onChange(of: [showingResponderPopover, showingPhotosPicker, showingCameraPicker, showingDocumentPicker]) { old, new in
            if zip(old, new).contains(where: { !$0 && $1 }) { userBlurredDuringSend = true }
        }
        .onChange(of: scrollDismissToken) { _, _ in userBlurredDuringSend = true }
        .onReceive(NotificationCenter.default.publisher(for: UIPasteboard.changedNotification)) { _ in
            hasClipboardImage = ClipboardImageReader.hasImage
        }
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.willEnterForegroundNotification)) { _ in
            hasClipboardImage = ClipboardImageReader.hasImage
        }
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.willResignActiveNotification)) { _ in
            userBlurredDuringSend = true
        }
        .onChange(of: editingMessage?.id) { _, newId in
            pendingPickerScope = nil
            userBlurredDuringSend = true
            if newId != nil && !isCoveredByOverlayMaster { isFieldFocused = true }
        }
        .onChange(of: mediaCoordinator.focusTrigger) { _, _ in
            if !isCoveredByOverlayMaster { isFieldFocused = true }
        }
        .modifier(
            ComposerAttachmentPickersModifier(
                showingPhotosPicker: $showingPhotosPicker,
                showingCameraPicker: $showingCameraPicker,
                showingDocumentPicker: $showingDocumentPicker,
                pickerItems: $pickerItems,
                remainingSlots: remainingSlots,
                allowAnyFile: allowAnyFile,
                onPickedPhotos: { handlePickedPhotos($0) },
                onPickedCamera: { data, filename, mime in
                    handlePickedCamera(data: data, filename: filename, mime: mime)
                },
                onPickedDocuments: { files, readError in
                    handlePickedDocuments(files, readError: readError)
                },
                onDocumentReadError: { setActiveUploadError($0) }
            )
        )
    }

    private var keyboardShortcutButtons: some View {
        Group {
            if isChatTabActive && !isCoveredByOverlayMaster && canSubmitShortcut {
                Button("发送消息") {
                    guard isChatTabActive, !isCoveredByOverlayMaster, isFieldFocused,
                          !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                    if isEditing { submitEditedMessage() } else { sendCurrentDraft() }
                }
                .keyboardShortcut(.return, modifiers: .command)
            }
            if isChatTabActive && !isCoveredByOverlayMaster && chat.isStreaming && !chat.isStopping {
                Button("停止生成") {
                    guard isChatTabActive, !isCoveredByOverlayMaster,
                          !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                    tactile.modeToggle()
                    Task { await chat.stopRun() }
                }
                .keyboardShortcut(".", modifiers: .command)
            }
        }
        .frame(width: 0, height: 0).opacity(0).accessibilityHidden(true).allowsHitTesting(false)
    }

    // MARK: - Integrated .workspace-raised Card (NO blur per spec §0.1)

    private var integratedComposerCard: some View {
        VStack(alignment: .leading, spacing: isTabletopCompact ? 4 : 8) {
            if !isTabletopSplit {
                ComposerAuxContentView(
                    editingMessage: editingMessage,
                    editBranchKey: coordinator.editBranchKey,
                    activeBranchId: chat.activeBranchId,
                    spacing: isTabletopCompact ? 4 : 8,
                    onCancelEdit: onCancelEdit
                )
            }

            TextField(inputPlaceholder, text: textBinding, axis: .vertical)
                .font(MochyFont.body)
                .lineSpacing(isTabletopCompact ? 2 : 4)
                .foregroundStyle(tokens.ink)
                .lineLimit(isTabletopCompact ? 1...2 : 1...8)
                .focused($isFieldFocused)
                .padding(.vertical, isTabletopCompact ? 0 : 2)
                .accessibilityIdentifier("composer.textField")

            toolbarAndActionRow
        }
        .modifier(ComposerRaisedCardModifier(isFocused: isFieldFocused, isCompact: isTabletopCompact))
        .animation(reduceMotion ? nil : MochyMotion.layout, value: orderedEntries.count)
    }

    // MARK: - Toolbar Row

    private var toolbarAndActionRow: some View {
        HStack(alignment: .center, spacing: 6) {
            if !isEditing {
                ComposerResponderPillView(
                    showingResponderSheet: $showingResponderPopover,
                    isModified: isResponderModified,
                    maxThumbWidth: composerWidth <= 480 ? 150 : 220
                )
                .layoutPriority(1)
                .popover(isPresented: $showingResponderPopover, attachmentAnchor: .rect(.bounds), arrowEdge: .bottom) {
                    ResponderSheetView(
                        isModified: isResponderModified,
                        onDismiss: { showingResponderPopover = false },
                        onOpenSettings: onOpenSettings
                    )
                    .presentationCompactAdaptation(.popover)
                }

                if let caps = activeImageCapabilities, ChatImageParams.hasOptions(for: caps) {
                    ImageParamsControlView(
                        capabilities: caps,
                        modelName: responder.selectedModel?.name,
                        params: currentImageParamsBinding,
                        availableWidth: composerWidth
                    )
                } else if responder.supportsThinking {
                    ThinkingControlButton()
                }
            }

            ComposerAttachmentMenuButton(
                canAttach: remainingSlots > 0 && !chat.isStreaming,
                allowAnyFile: allowAnyFile,
                onPickCamera: {
                    if CameraPickerView.isCameraAvailable {
                        beginPickerSession()
                        showingCameraPicker = true
                    } else {
                        setActiveUploadError("当前设备不支持相机")
                    }
                },
                onPickPhotos: {
                    beginPickerSession()
                    showingPhotosPicker = true
                },
                onPickFiles: {
                    beginPickerSession()
                    showingDocumentPicker = true
                }
            )
            if hasClipboardImage && remainingSlots > 0 && !chat.isStreaming {
                ComposerPasteImageChipView(onPaste: pasteClipboardImage)
            }
            Spacer(minLength: 4)

            ComposerActionButtonView(
                isEditing: isEditing,
                isStreaming: chat.isStreaming,
                isStopping: chat.isStopping,
                canContinue: chat.canContinue,
                isPureImageModel: isPureImageModel,
                hasText: hasText,
                hasReadyAttachments: !readyAttachments.isEmpty,
                isUploadingAny: hasUploadingAttachments,
                hasAttachmentErrors: hasFailedAttachments,
                isSubmitting: isDraftSubmissionInFlight,
                onSend: sendCurrentDraft,
                onSubmitEdit: submitEditedMessage,
                onStop: {
                    tactile.modeToggle()
                    Task { await chat.stopRun() }
                },
                onContinue: {
                    tactile.sendLanding()
                    sound.playSendPop()
                    Task { await chat.continueRun(selection: responder.buildSelectionOverrides()) }
                }
            )
        }
    }
}
