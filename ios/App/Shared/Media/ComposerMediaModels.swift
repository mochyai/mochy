import Foundation
import MochyCore

/// Quoted reference or edit-seeded attachment entry held by `ComposerMediaCoordinator`.
struct ComposerQuotedItem: Identifiable, Equatable, Hashable, Sendable {
    let id: UUID
    let quotedRef: String
    let previewURL: String?
    let previewData: Data?
    let mimeType: String
    let filename: String
    /// Original attachment preserved when seeded into an edit session (`__edit__:<token>`)
    /// or restored from a recalled queued turn.
    let seededAttachment: MessageAttachment?

    init(
        id: UUID = UUID(),
        quotedRef: String,
        previewURL: String? = nil,
        previewData: Data? = nil,
        mimeType: String = "image/jpeg",
        filename: String = "引用的图片",
        seededAttachment: MessageAttachment? = nil
    ) {
        self.id = id
        self.quotedRef = quotedRef
        self.previewURL = previewURL
        self.previewData = previewData
        self.mimeType = mimeType
        self.filename = filename
        self.seededAttachment = seededAttachment
    }

    var isImage: Bool {
        seededAttachment.map { $0.kind != "file" } ?? true
    }

    var isQuotedReference: Bool {
        seededAttachment.map { $0.quotedRef != nil } ?? true
    }

    var byteSize: Int64? {
        seededAttachment?.size ?? previewData.map { Int64($0.count) }
    }

    func toMessageAttachment() -> MessageAttachment {
        if let seededAttachment { return seededAttachment }
        return MessageAttachment(
            id: id.uuidString,
            kind: "image",
            mimeType: mimeType,
            filename: filename,
            url: previewURL,
            quotedRef: quotedRef
        )
    }
}

struct QuoteInsertResult: Equatable, Sendable {
    let ok: Bool
    let notice: String?

    init(ok: Bool, notice: String? = nil) {
        self.ok = ok
        self.notice = notice
    }
}

/// Ownership tag binding every pending attachment, quoted image, and pre-transferable photo load
/// to a concrete `(accountKey, branchKey)` pair so attachments never cross conversation boundaries.
struct ComposerUploadOwner: Equatable, Hashable, Sendable {
    let accountKey: String?
    let branchKey: String

    init(accountKey: String?, branchKey: String) {
        self.accountKey = accountKey
        self.branchKey = branchKey
    }
}

/// Placeholder reservation held while an iCloud/Photos `loadTransferable` call is in flight
/// so slot counts stay accurate and draft adoption transfers ownership cleanly.
struct ReservedAttachmentSlot: Identifiable, Equatable, Sendable {
    let id: UUID
    var owner: ComposerUploadOwner
    let filename: String

    init(id: UUID = UUID(), owner: ComposerUploadOwner, filename: String = "照片") {
        self.id = id
        self.owner = owner
        self.filename = filename
    }
}

/// Lightweight document payload handed from the document picker into `ComposerMediaCoordinator`.
struct ComposerDocumentPayload: Sendable {
    let data: Data
    let filename: String
    let mimeType: String
    let utTypeIdentifier: String?

    init(data: Data, filename: String, mimeType: String, utTypeIdentifier: String? = nil) {
        self.data = data
        self.filename = filename
        self.mimeType = mimeType
        self.utTypeIdentifier = utTypeIdentifier
    }
}

/// Shared image format validation used by composer attachment uploads.
enum ComposerMediaAttachmentValidator {
    static let allowedImageMIMEs: Set<String> = [
        "image/png",
        "image/jpeg",
        "image/jpg",
        "image/webp",
        "image/gif",
        "image/heic",
        "image/heif",
    ]

    static let allowedImageExtensions: Set<String> = [
        "png", "jpg", "jpeg", "webp", "gif", "heic", "heif",
    ]

    static func isSupportedChatImage(mimeType: String?, filename: String) -> Bool {
        if let mime = mimeType?.split(separator: ";").first?.trimmingCharacters(in: .whitespaces).lowercased(),
           !mime.isEmpty {
            return allowedImageMIMEs.contains(mime)
        }
        let ext = (filename as NSString).pathExtension.lowercased()
        return allowedImageExtensions.contains(ext)
    }

    static let unsupportedImageMessage = "只支持 PNG、JPEG、WebP、GIF 图片"
}

/// Owner-filtered attachment entry returned by `ComposerMediaCoordinator.orderedAttachments(forBranchId:)`
/// and rendered directly by `ComposerImageTrayView`.
enum ComposerAttachmentSlotKind: Equatable {
    case imageUpload(PendingUploadItem)
    case fileUpload(PendingFileUploadItem)
    case quoted(ComposerQuotedItem)
    case loadingPhoto(ReservedAttachmentSlot)
}

struct ComposerOrderedAttachment: Identifiable, Equatable {
    let id: UUID
    let kind: ComposerAttachmentSlotKind

    init(id: UUID, kind: ComposerAttachmentSlotKind) {
        self.id = id
        self.kind = kind
    }

    var isUploading: Bool {
        switch kind {
        case .imageUpload(let item):
            if case .uploading = item.status { return true }
            return false
        case .fileUpload(let item):
            if case .uploading = item.status { return true }
            return false
        case .loadingPhoto:
            return true
        case .quoted:
            return false
        }
    }

    var isFailed: Bool {
        switch kind {
        case .imageUpload(let item):
            if case .failed = item.status { return true }
            return false
        case .fileUpload(let item):
            if case .failed = item.status { return true }
            return false
        case .quoted, .loadingPhoto:
            return false
        }
    }
}

/// Stable `(accountKey, branchKey, epoch)` token owned by `ComposerMediaCoordinator` so in-flight
/// image/file uploads survive Compact<->Regular layout recreation and only invalidate on real
/// account switches, branch switches, or explicit cancellation.
struct ComposerUploadScope: Equatable, Hashable, Sendable {
    let accountKey: String?
    let branchKey: String
    let epoch: UInt64

    init(accountKey: String?, branchKey: String, epoch: UInt64) {
        self.accountKey = accountKey
        self.branchKey = branchKey
        self.epoch = epoch
    }
}
