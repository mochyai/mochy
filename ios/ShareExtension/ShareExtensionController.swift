import Foundation
import MochyCore
import Observation

@Observable
@MainActor
final class ShareExtensionController {
    private let inboundStore = InboundShareStore.makeDefault()

    var noteText: String = ""
    private(set) var images: [ExtractedShareImage] = []
    private(set) var files: [ExtractedShareFile] = []
    private(set) var recentConversations: [SharedConversationSummary] = []
    private(set) var serverName: String?
    private(set) var boundAccountKey: String?
    var selectedBranchId: String?
    private(set) var isExtracting: Bool = false
    private(set) var isSubmitting: Bool = false
    var errorMessage: String?
    private(set) var accentPreset: MochyAccentPresetID
    private(set) var lightStyle: MochyLightStyle
    private(set) var showShadow: Bool

    init() {
        let theme = PreferencesStore.loadSharedThemeSnapshot()
        self.accentPreset = theme.preset
        self.lightStyle = theme.lightStyle
        self.showShadow = theme.showShadow
        applyRecentSnapshot(inboundStore.recentSnapshot)
    }

    var canSubmit: Bool {
        guard !isExtracting, !isSubmitting else { return false }
        return !noteText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            || !images.isEmpty
            || !files.isEmpty
    }

    func load(extensionItems: [NSExtensionItem]) async {
        inboundStore.reloadRecentSnapshot()
        applyRecentSnapshot(inboundStore.recentSnapshot)
        let theme = PreferencesStore.loadSharedThemeSnapshot()
        accentPreset = theme.preset
        lightStyle = theme.lightStyle
        showShadow = theme.showShadow

        isExtracting = true
        defer { isExtracting = false }

        let payload = await ShareAttachmentExtractor.extract(from: extensionItems)
        images = payload.images
        files = payload.files

        var noteParts = payload.texts
        for url in payload.urls where !noteParts.contains(where: { $0.contains(url) }) {
            noteParts.append(url)
        }
        noteText = noteParts.joined(separator: "\n")

        if !payload.warnings.isEmpty {
            errorMessage = payload.warnings.joined(separator: "\n")
        }
    }

    func removeImage(id: UUID) {
        images.removeAll { $0.id == id }
    }

    func removeFile(id: UUID) {
        files.removeAll { $0.id == id }
    }

    func prepareHandoffURL(autoSend: Bool) -> URL? {
        guard canSubmit else { return nil }
        isSubmitting = true
        errorMessage = nil

        let batchID = UUID().uuidString
        let trimmedText = noteText.trimmingCharacters(in: .whitespacesAndNewlines)

        var staged: [SharedStagedAttachment] = []
        do {
            for image in images {
                let attachment = try inboundStore.stageAttachment(
                    batchID: batchID,
                    data: image.data,
                    filename: image.filename,
                    mimeType: image.mimeType,
                    kind: .image
                )
                staged.append(attachment)
            }

            for file in files {
                let attachment = try inboundStore.stageAttachment(
                    batchID: batchID,
                    data: file.data,
                    filename: file.filename,
                    mimeType: file.mimeType,
                    kind: .file
                )
                staged.append(attachment)
            }

            let normalizedAccountKey = boundAccountKey?.trimmingCharacters(in: .whitespacesAndNewlines)
            let resolvedAccountKey = (normalizedAccountKey?.isEmpty == false) ? normalizedAccountKey : nil
            let effectiveAutoSend = autoSend && (resolvedAccountKey != nil)

            let item = SharedInboundItem(
                id: batchID,
                source: .shareExtension,
                text: trimmedText,
                targetBranchId: selectedBranchId,
                autoSend: effectiveAutoSend,
                attachments: staged,
                createdAt: Date(),
                boundAccountKey: resolvedAccountKey
            )
            try inboundStore.enqueue(item)

            var components = URLComponents()
            components.scheme = "mochy"
            components.host = "share"
            components.path = "/consume"
            components.queryItems = [URLQueryItem(name: "id", value: batchID)]
            guard let url = components.url else {
                _ = inboundStore.consume(id: batchID) // Remove unopenable queue item before cleaning up its files.
                inboundStore.cleanupBatch(batchID: batchID)
                isSubmitting = false
                errorMessage = "无法生成应用跳转链接"
                return nil
            }
            return url
        } catch {
            inboundStore.cleanupBatch(batchID: batchID)
            isSubmitting = false
            errorMessage = "保存分享内容失败：\(error.localizedDescription)"
            return nil
        }
    }

    private func applyRecentSnapshot(_ snapshot: SharedRecentConversationsSnapshot?) {
        let trimmedName = snapshot?.serverName.trimmingCharacters(in: .whitespacesAndNewlines)
        serverName = (trimmedName?.isEmpty == false) ? trimmedName : nil
        let trimmedAccount = snapshot?.accountKey?.trimmingCharacters(in: .whitespacesAndNewlines)
        boundAccountKey = (trimmedAccount?.isEmpty == false) ? trimmedAccount : nil
        recentConversations = snapshot?.conversations ?? []
        if let selectedBranchId,
           !recentConversations.contains(where: { $0.branchId == selectedBranchId })
        {
            self.selectedBranchId = nil
        }
    }
}
