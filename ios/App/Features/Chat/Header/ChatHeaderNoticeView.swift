import SwiftUI

/// Four semantic notice categories matching `ChatNotice.vue` & `ChatHeaderNotice.vue`.
enum ChatNoticeKind: Equatable, Sendable {
    case error
    case connection
    case success
    case warning

    var icon: MochyIconName {
        switch self {
        case .error, .warning: .alertCircle
        case .connection: .wifiOff
        case .success: .check
        }
    }
}

/// Active header notice payload after 3-tier priority resolution.
struct ChatHeaderNoticeItem: Equatable, Sendable {
    let id: String
    let kind: ChatNoticeKind
    let message: String
    let isRetryable: Bool

    init(
        id: String = UUID().uuidString,
        kind: ChatNoticeKind,
        message: String,
        isRetryable: Bool = false
    ) {
        self.id = id
        self.kind = kind
        self.message = message
        self.isRetryable = isRetryable
    }
}

/// Pure 3-tier priority resolver matching `useChatHeaderBanner.ts`:
/// 1. Transient feedback (copy / mode switch / compact rejection)
/// 2. Connection / stop-held-up alert
/// 3. Persistent status (map error > lock unavailable > cache rebuild), hidden in share mode.
enum ChatHeaderNoticeResolver {
    static func resolve(
        transient: ChatHeaderNoticeItem?,
        isOffline: Bool,
        stopHeldUp: Bool,
        showSharePreview: Bool,
        mapError: String?,
        lockUnavailable: Bool,
        cacheRebuildNotice: String?
    ) -> ChatHeaderNoticeItem? {
        if let transient {
            return transient
        }
        if stopHeldUp {
            return ChatHeaderNoticeItem(
                id: "connection-stop-held-up",
                kind: .connection,
                message: "正在等待服务恢复并确认停止…"
            )
        }
        if isOffline {
            return ChatHeaderNoticeItem(
                id: "connection-offline",
                kind: .connection,
                message: "网络已断开，请检查网络连接"
            )
        }
        guard !showSharePreview else { return nil }
        if let mapError, !mapError.isEmpty {
            return ChatHeaderNoticeItem(
                id: "persistent-map-error",
                kind: .error,
                message: mapError,
                isRetryable: true
            )
        }
        if lockUnavailable {
            return ChatHeaderNoticeItem(
                id: "persistent-lock-unavailable",
                kind: .warning,
                message: "默认锁定环境需要沙箱部署"
            )
        }
        if let cacheRebuildNotice, !cacheRebuildNotice.isEmpty {
            return ChatHeaderNoticeItem(
                id: "persistent-cache-rebuild",
                kind: .warning,
                message: cacheRebuildNotice
            )
        }
        return nil
    }
}

/// Floating semantic glass capsule positioned 8pt below the 44pt header islands.
struct ChatHeaderNoticeView: View {
    let notice: ChatHeaderNoticeItem
    var onTap: (() -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        Group {
            if let onTap, notice.isRetryable {
                Button(action: onTap) {
                    pillBody
                }
                .buttonStyle(.plain)
            } else {
                pillBody
                    .allowsHitTesting(false)
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("chat.headerNotice")
    }

    private var pillBody: some View {
        HStack(spacing: 8) {
            MochyHugeicon(notice.kind.icon, size: 16)
            Text(notice.message)
                .font(MochyFont.captionMedium)
                .lineLimit(1)
        }
        .foregroundStyle(foregroundColor)
        .padding(.horizontal, 16)
        .padding(.vertical, 6)
        .background {
            if reduceTransparency {
                Capsule()
                    .fill(tokens.raisedSolid)
                    .overlay(Capsule().fill(softTintColor))
            } else {
                Capsule()
                    .fill(tokens.noticeGlass)
                    .overlay(Capsule().fill(softTintColor))
                    .glassEffect(.regular, in: .capsule)
            }
        }
        .mochyCapsuleSpecularRim(style: .notice)
        .mochyElevation(.notice)
    }

    private var foregroundColor: Color {
        switch notice.kind {
        case .error, .connection: tokens.dangerInk
        case .success: tokens.okInk
        case .warning: tokens.warnInk
        }
    }

    private var softTintColor: Color {
        switch notice.kind {
        case .error, .connection: tokens.dangerSoft
        case .success: tokens.okSoft
        case .warning: tokens.warnSoft
        }
    }
}
