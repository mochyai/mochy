import AppIntents
import Foundation
import MochyCore

/// Opens Mochy and submits or drafts a prompt in a new or existing conversation.
struct AskMochyIntent: AppIntent {
    static let title: LocalizedStringResource = "向 Mochy 提问"
    static let description = IntentDescription(
        "打开 Mochy 并在新建或指定会话中直接提问，支持绑定到 iPhone 操作按钮和系统快捷指令。"
    )
    static let openAppWhenRun: Bool = true

    @Parameter(title: "问题或指令", requestValueDialog: "想让 Mochy 做什么？")
    var prompt: String

    @Parameter(title: "目标会话")
    var conversation: ConversationAppEntity?

    @Parameter(title: "立即发送", default: true)
    var sendImmediately: Bool

    @MainActor
    func perform() async throws -> some IntentResult {
        let store = InboundShareStore.makeDefault()
        let rawKey = store.recentSnapshot?.accountKey?.trimmingCharacters(in: .whitespacesAndNewlines)
        let boundAccountKey = (rawKey?.isEmpty == false) ? rawKey : nil
        let effectiveAutoSend = sendImmediately && (boundAccountKey != nil)
        let trimmed = prompt.trimmingCharacters(in: .whitespacesAndNewlines)
        let item = SharedInboundItem(
            id: UUID().uuidString,
            source: .appIntent,
            text: trimmed,
            targetBranchId: conversation?.id,
            autoSend: effectiveAutoSend,
            attachments: [],
            createdAt: Date(),
            boundAccountKey: boundAccountKey
        )
        try store.enqueue(item)
        return .result()
    }
}

/// Opens Mochy directly into a fresh unsent draft, ideal for binding to the iPhone Action Button.
struct NewMochyChatIntent: AppIntent {
    static let title: LocalizedStringResource = "新建 Mochy 对话"
    static let description = IntentDescription(
        "一键打开 Mochy 新建空白对话，适合直接绑定 iPhone 操作按钮。"
    )
    static let openAppWhenRun: Bool = true

    @MainActor
    func perform() async throws -> some IntentResult {
        let store = InboundShareStore.makeDefault()
        let rawKey = store.recentSnapshot?.accountKey?.trimmingCharacters(in: .whitespacesAndNewlines)
        let boundAccountKey = (rawKey?.isEmpty == false) ? rawKey : nil
        let item = SharedInboundItem(
            id: UUID().uuidString,
            source: .appIntent,
            text: "",
            targetBranchId: nil,
            autoSend: false,
            attachments: [],
            createdAt: Date(),
            boundAccountKey: boundAccountKey
        )
        try store.enqueue(item)
        return .result()
    }
}

/// Opens a specific recent Mochy conversation branch directly from Shortcuts or Spotlight.
struct OpenMochyConversationIntent: AppIntent {
    static let title: LocalizedStringResource = "打开 Mochy 会话"
    static let description = IntentDescription("直接打开指定的 Mochy 会话分支。")
    static let openAppWhenRun: Bool = true

    @Parameter(title: "会话")
    var conversation: ConversationAppEntity

    @MainActor
    func perform() async throws -> some IntentResult {
        let store = InboundShareStore.makeDefault()
        let rawKey = store.recentSnapshot?.accountKey?.trimmingCharacters(in: .whitespacesAndNewlines)
        let boundAccountKey = (rawKey?.isEmpty == false) ? rawKey : nil
        let item = SharedInboundItem(
            id: UUID().uuidString,
            source: .appIntent,
            text: "",
            targetBranchId: conversation.id,
            autoSend: false,
            attachments: [],
            createdAt: Date(),
            boundAccountKey: boundAccountKey
        )
        try store.enqueue(item)
        return .result()
    }
}
