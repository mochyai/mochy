import Foundation
import MochyCore
import Observation
import PhotosUI

/// Container-owned coordinator bridging `ChatImagesView` / `ImageLightboxView` with `ComposerBarView`
/// for quoted reference images, owner-scoped uploads, retained pile fold states, and per-model image
/// generation params. Reset on scope change and sign-out.
@Observable
@MainActor
final class ComposerMediaCoordinator {
    static let draftBranchKey = "__draft__"
    static let editBranchKeyPrefix = "__edit__:"

    weak var chatStore: ChatSessionStore?
    private weak var sessionStore: AppSessionStore?

    var quotedItems: [ComposerQuotedItem] = []
    var reservedSlots: [ReservedAttachmentSlot] = []
    private(set) var ownerByItemId: [UUID: ComposerUploadOwner] = [:]
    var seededEditBranchKeys: Set<String> = []
    var focusTrigger: Int = 0
    var imageParamsByModelId: [String: ChatImageParams] = [:]
    var retainedFoldStates: [String: Bool] = [:]
    private(set) var uploadScopeEpoch: UInt64 = 0
    var trayOrderByBranchKey: [String: [UUID]] = [:]
    var uploadErrorMessageByBranchKey: [String: String] = [:]

    init(sessionStore: AppSessionStore, chatSessionStore: ChatSessionStore) {
        self.sessionStore = sessionStore
        self.chatStore = chatSessionStore
    }

    var currentAccountKey: String? {
        guard case .ready(let server, let user, _) = sessionStore?.state else {
            return nil
        }
        return "\(server.id.uuidString):\(user.sub)"
    }

    static func normalizedBranchKey(_ branchId: String?) -> String {
        let trimmed = branchId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return trimmed.isEmpty ? draftBranchKey : trimmed
    }

    static func storeOwnerKey(for owner: ComposerUploadOwner) -> String {
        owner.branchKey == draftBranchKey ? ChatSessionStore.draftKeyNew : owner.branchKey
    }

    func currentOwner(forBranchId branchId: String? = nil) -> ComposerUploadOwner {
        let effectiveBranch = branchId ?? chatStore?.activeBranchId
        return ComposerUploadOwner(
            accountKey: currentAccountKey,
            branchKey: Self.normalizedBranchKey(effectiveBranch)
        )
    }

    func owner(for itemId: UUID) -> ComposerUploadOwner? {
        ownerByItemId[itemId]
    }

    func assignOwner(_ owner: ComposerUploadOwner, for itemId: UUID) {
        ownerByItemId[itemId] = owner
    }

    func clearOwner(for itemId: UUID) {
        ownerByItemId.removeValue(forKey: itemId)
    }

    func captureUploadScope(branchId: String? = nil) -> ComposerUploadScope {
        let owner = currentOwner(forBranchId: branchId)
        return ComposerUploadScope(
            accountKey: owner.accountKey,
            branchKey: owner.branchKey,
            epoch: uploadScopeEpoch
        )
    }

    func isUploadScopeCurrent(_ scope: ComposerUploadScope, currentBranchId: String? = nil) -> Bool {
        let owner = currentOwner(forBranchId: currentBranchId)
        return uploadScopeEpoch == scope.epoch
            && owner.accountKey == scope.accountKey
            && owner.branchKey == scope.branchKey
    }

    func invalidateUploadScope() {
        uploadScopeEpoch &+= 1
    }

    func trayOrder(forBranchId branchId: String?) -> [UUID] {
        trayOrderByBranchKey[Self.normalizedBranchKey(branchId)] ?? []
    }

    func setTrayOrder(_ order: [UUID], forBranchId branchId: String?) {
        let key = Self.normalizedBranchKey(branchId)
        if order.isEmpty {
            trayOrderByBranchKey.removeValue(forKey: key)
        } else {
            trayOrderByBranchKey[key] = order
        }
    }

    func appendToTrayOrder(_ id: UUID, forBranchId branchId: String?) {
        let key = Self.normalizedBranchKey(branchId)
        var order = trayOrderByBranchKey[key] ?? []
        if !order.contains(id) {
            order.append(id)
            trayOrderByBranchKey[key] = order
        }
    }

    func removeFromTrayOrder(_ id: UUID, forBranchId branchId: String?) {
        let key = Self.normalizedBranchKey(branchId)
        guard var order = trayOrderByBranchKey[key] else { return }
        order.removeAll(where: { $0 == id })
        if order.isEmpty {
            trayOrderByBranchKey.removeValue(forKey: key)
        } else {
            trayOrderByBranchKey[key] = order
        }
    }

    func clearTrayOrder(forBranchId branchId: String?) {
        trayOrderByBranchKey.removeValue(forKey: Self.normalizedBranchKey(branchId))
    }

    func uploadErrorMessage(forBranchId branchId: String?) -> String? {
        uploadErrorMessageByBranchKey[Self.normalizedBranchKey(branchId)]
    }

    func setUploadErrorMessage(_ message: String?, forBranchId branchId: String?) {
        let key = Self.normalizedBranchKey(branchId)
        if let message, !message.isEmpty {
            uploadErrorMessageByBranchKey[key] = message
        } else {
            uploadErrorMessageByBranchKey.removeValue(forKey: key)
        }
    }

    func clearUploadErrorMessage(forBranchId branchId: String?) {
        uploadErrorMessageByBranchKey.removeValue(forKey: Self.normalizedBranchKey(branchId))
    }

    func enqueueQuote(
        _ item: ChatMediaItem,
        previewData: Data? = nil,
        existingCount: Int = 0,
        branchId: String? = nil
    ) -> QuoteInsertResult {
        if item.deleted {
            return QuoteInsertResult(ok: false, notice: "附件已删除，无法引用")
        }
        guard let ref = item.quotableAttachmentRef else {
            return QuoteInsertResult(ok: false, notice: "这张图片没有保存在对话里，无法引用")
        }
        let targetBranch = branchId ?? chatStore?.activeBranchId
        let owner = currentOwner(forBranchId: targetBranch)
        let ownedCount = chatStore != nil
            ? pendingCount(forBranchId: targetBranch)
            : (existingCount + quotedItems(forBranchId: targetBranch).count)
        if ownedCount >= ChatSessionStore.maxAttachments {
            return QuoteInsertResult(ok: false, notice: "最多只能添加 \(ChatSessionStore.maxAttachments) 张图片")
        }
        if quotedItems(forBranchId: targetBranch).contains(where: { $0.quotedRef == ref }) {
            focusTrigger &+= 1
            return QuoteInsertResult(ok: true, notice: nil)
        }
        let quoted = ComposerQuotedItem(
            quotedRef: ref,
            previewURL: item.url,
            previewData: previewData ?? item.localData,
            mimeType: item.mimeType,
            filename: item.filename ?? "引用的图片"
        )
        ownerByItemId[quoted.id] = owner
        quotedItems.append(quoted)
        appendToTrayOrder(quoted.id, forBranchId: targetBranch)
        focusTrigger &+= 1
        return QuoteInsertResult(ok: true, notice: nil)
    }

    func removeQuoted(id: UUID) {
        quotedItems.removeAll(where: { $0.id == id })
        ownerByItemId.removeValue(forKey: id)
    }

    func clearQuoted() {
        for item in quotedItems {
            ownerByItemId.removeValue(forKey: item.id)
        }
        quotedItems.removeAll()
    }

    func params(for modelId: String?) -> ChatImageParams {
        guard let modelId else { return ChatImageParams() }
        return imageParamsByModelId[modelId] ?? ChatImageParams()
    }

    func setParams(_ params: ChatImageParams, for modelId: String?) {
        guard let modelId else { return }
        imageParamsByModelId[modelId] = params
    }

    func resetForScopeChange() {
        uploadScopeEpoch &+= 1
        quotedItems.removeAll()
        reservedSlots.removeAll()
        ownerByItemId.removeAll()
        imageParamsByModelId.removeAll()
        retainedFoldStates.removeAll()
        trayOrderByBranchKey.removeAll()
        uploadErrorMessageByBranchKey.removeAll()
        seededEditBranchKeys.removeAll()
        focusTrigger = 0
    }
}
