import Foundation

/// Errors thrown by the App Group inbound share queue when validating identifiers or paths.
public enum SharedInboundError: LocalizedError, Equatable, Sendable {
    case invalidIdentifier(String)
    case invalidAttachmentPath(String)

    public var errorDescription: String? {
        switch self {
        case .invalidIdentifier(let id):
            return "Invalid inbound share identifier: \(id)"
        case .invalidAttachmentPath(let path):
            return "Invalid staged attachment path: \(path)"
        }
    }
}

/// Lightweight conversation metadata exported to the App Group container for Share Extension
/// and App Intents target selection.
public struct SharedConversationSummary: Codable, Sendable, Equatable, Identifiable {
    public let branchId: String
    public let title: String
    public let updatedAt: Date

    public var id: String { branchId }

    public init(branchId: String, title: String, updatedAt: Date) {
        self.branchId = branchId
        self.title = title
        self.updatedAt = updatedAt
    }
}

/// Snapshot of the active server and its recent conversations cached in the App Group container.
public struct SharedRecentConversationsSnapshot: Codable, Sendable, Equatable {
    public let serverName: String
    public let serverOrigin: String
    public let accountKey: String?
    public let conversations: [SharedConversationSummary]
    public let updatedAt: Date

    public init(
        serverName: String,
        serverOrigin: String,
        accountKey: String? = nil,
        conversations: [SharedConversationSummary],
        updatedAt: Date
    ) {
        self.serverName = serverName
        self.serverOrigin = serverOrigin
        self.accountKey = accountKey
        self.conversations = conversations
        self.updatedAt = updatedAt
    }
}

/// Metadata for a file or image staged inside the App Group inbound queue directory.
public struct SharedStagedAttachment: Codable, Sendable, Equatable, Identifiable {
    public enum Kind: String, Codable, Sendable {
        case image
        case file
    }

    public let id: String
    public let kind: Kind
    public let relativePath: String
    public let filename: String
    public let mimeType: String
    public let byteSize: Int

    public init(
        id: String,
        kind: Kind,
        relativePath: String,
        filename: String,
        mimeType: String,
        byteSize: Int
    ) {
        self.id = id
        self.kind = kind
        self.relativePath = relativePath
        self.filename = filename
        self.mimeType = mimeType
        self.byteSize = byteSize
    }
}

/// Inbound payload queued by the Share Extension or an App Intent for the main app to consume.
public struct SharedInboundItem: Codable, Sendable, Equatable, Identifiable {
    public enum Source: String, Codable, Sendable {
        case shareExtension
        case appIntent
    }

    public let id: String
    public let source: Source
    public var text: String
    public let targetBranchId: String?
    public var autoSend: Bool
    public var attachments: [SharedStagedAttachment]
    public let createdAt: Date
    public var boundAccountKey: String?
    public var admitKey: String?
    public var uploadedAttachments: [MessageAttachment]?
    public var resolvedSelection: RunOverrides?

    /// True when the item was enqueued without an authenticated account binding (e.g. while signed out).
    public var isUnbound: Bool {
        boundAccountKey?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true
    }

    /// True when an unbound item carries user data, attachments, a target branch, or auto-send
    /// intent and therefore MUST require explicit confirmation on the active account before
    /// claiming, uploading, or staging.
    public var requiresExplicitAccountConfirmation: Bool {
        guard isUnbound else { return false }
        let hasText = !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        let hasTarget = !(targetBranchId?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
        return !attachments.isEmpty || autoSend || hasText || hasTarget
    }

    /// Returns a rewritten copy holding only overflow attachments that exceeded the composer limit.
    public func rewrittenForOverflow(
        remainingAttachments: [SharedStagedAttachment],
        boundAccountKey: String
    ) -> SharedInboundItem {
        var copy = self
        copy.text = ""
        copy.autoSend = false
        copy.attachments = remainingAttachments
        copy.boundAccountKey = boundAccountKey
        copy.uploadedAttachments = nil
        copy.resolvedSelection = nil
        return copy
    }

    public init(
        id: String = UUID().uuidString,
        source: Source,
        text: String,
        targetBranchId: String? = nil,
        autoSend: Bool = false,
        attachments: [SharedStagedAttachment] = [],
        createdAt: Date = Date(),
        boundAccountKey: String? = nil,
        admitKey: String? = nil,
        uploadedAttachments: [MessageAttachment]? = nil,
        resolvedSelection: RunOverrides? = nil
    ) {
        self.id = id
        self.source = source
        self.text = text
        self.targetBranchId = targetBranchId
        self.autoSend = autoSend
        self.attachments = attachments
        self.createdAt = createdAt
        self.boundAccountKey = boundAccountKey
        self.admitKey = admitKey
        self.uploadedAttachments = uploadedAttachments
        self.resolvedSelection = resolvedSelection
    }
}

/// Result of selecting and preparing the next eligible pending inbound item on disk.
public enum SharedInboundPrepareOutcome: Sendable {
    case ready(SharedInboundItem)
    case failedItem(id: String, error: any Error)
    case empty

    public var item: SharedInboundItem? {
        if case .ready(let item) = self { return item }
        return nil
    }
}

/// Returns `true` when an inbound auto-send payload carries file attachments while the active
/// run selection is restricted to pure chat mode (`chat == true` or `builtin:chat`).
public func requiresAgentModeForInboundAutoSend(
    selection: RunOverrides,
    hasFileAttachments: Bool
) -> Bool {
    hasFileAttachments && (selection.chat == true || selection.presetID == "builtin:chat")
}

/// Notification names posted when inbound share items are enqueued.
public enum SharedInboundNotification {
    public static let enqueuedName = Notification.Name("ai.mochy.ios.inboundShareEnqueued")
}
