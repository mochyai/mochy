import AppIntents

/// Exposes Mochy's primary App Intents to the iPhone Action Button, Shortcuts app, and Siri.
struct MochyShortcutsProvider: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(
            intent: AskMochyIntent(),
            phrases: [
                "用 \(.applicationName) 提问",
                "问 \(.applicationName)",
            ],
            shortTitle: "向 Mochy 提问",
            systemImageName: "sparkles"
        )
        AppShortcut(
            intent: NewMochyChatIntent(),
            phrases: [
                "在 \(.applicationName) 新建对话",
            ],
            shortTitle: "新建对话",
            systemImageName: "square.and.pencil"
        )
        AppShortcut(
            intent: OpenMochyConversationIntent(),
            phrases: [
                "打开 \(.applicationName) 会话",
            ],
            shortTitle: "打开会话",
            systemImageName: "bubble.left.and.bubble.right"
        )
    }
}
