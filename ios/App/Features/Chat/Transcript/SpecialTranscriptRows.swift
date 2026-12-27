import MochyCore
import os
import SwiftUI

// MARK: - Superseded Output Fold (`T-06`)

/// Collapsible toggle for interrupted/superseded assistant outputs (`已中断的输出` / `收起`)
/// plus optional cross-session `来自会话 <id>` link.
struct SupersededFoldView: View {
    let isExpanded: Bool
    var fromSessionId: String? = nil
    let onToggle: () -> Void
    var onOpenSourceSession: ((String) -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        HStack(spacing: 8) {
            Button {
                if reduceMotion {
                    onToggle()
                } else {
                    withAnimation(MochyMotion.layout) {
                        onToggle()
                    }
                }
            } label: {
                HStack(spacing: 4) {
                    MochyHugeicon(isExpanded ? .chevronUp : .chevronDown, size: 12)
                    Text(isExpanded ? "收起" : "已中断的输出")
                        .font(MochyFont.caption)
                }
                .foregroundStyle(tokens.ink3)
                .padding(.vertical, 2)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            Spacer(minLength: 0)

            if isExpanded, let fromSessionId, !fromSessionId.isEmpty, let onOpenSourceSession {
                Button {
                    onOpenSourceSession(fromSessionId)
                } label: {
                    Text("来自会话 \(fromSessionId)")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.accentInk)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.leading, 4)
        .padding(.bottom, 4)
        .accessibilityIdentifier("chat.supersededFold")
    }
}

// MARK: - System Notice Classifier & Pill (`systemNotice.ts` / `SystemNoticePill.vue`, `T-07`)

enum SystemNoticeClassifier {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "SystemNoticeClassifier")

    private static let singleTagRegex = compileRegex(#"^<([a-zA-Z][\w-]*)\b[^>]*>[\s\S]*</\1>\s*$"#)
    private static let statusAttrRegex = compileRegex(#"^<system-reminder\b[^>]*\bstatus="([a-z_]+)""#)

    private static func compileRegex(_ pattern: String) -> NSRegularExpression? {
        do {
            return try NSRegularExpression(pattern: pattern)
        } catch {
            logger.error("Invalid system notice regex pattern: \(error.localizedDescription)")
            return nil
        }
    }

    static func label(for message: ChatMessageItem) -> String? {
        let content = message.content.trimmingCharacters(in: .whitespacesAndNewlines)
        if content.hasPrefix("<todo_reminder>") { return "已提醒 Agent 更新待办" }
        if content.hasPrefix("根据用户云空间记忆文件") { return "已载入记忆" }
        if content.hasPrefix("<subagent-context>") || content.hasPrefix("<delegation>") {
            return "已附上委派说明"
        }
        if content.hasPrefix("<background_task_input>") {
            return "后台命令可能在等待输入"
        }
        if content.hasPrefix("<monitor") {
            return "Monitor 已触发"
        }
        if content.hasPrefix("<background_task") {
            return "后台任务通知"
        }
        if content.hasPrefix("<system-reminder") {
            if let match = statusAttrRegex?.firstMatch(in: content, range: NSRange(content.startIndex..., in: content)),
               let range = Range(match.range(at: 1), in: content) {
                let status = String(content[range])
                switch status {
                case "completed": return "后台任务已完成"
                case "failed": return "后台任务失败"
                case "cancelled": return "后台任务已取消"
                case "timed_out": return "后台任务已超时"
                default: return "后台任务通知"
                }
            }
            return "后台任务通知"
        }
        if let singleTagRegex,
           singleTagRegex.firstMatch(in: content, range: NSRange(content.startIndex..., in: content)) != nil {
            return "系统提示"
        }
        if message.isNotice || message.role == .system {
            return content.isEmpty ? "系统提示" : content
        }
        return nil
    }
}

/// Centered `--fill-1` pill + `Code2` icon expanding raw model context text (`SystemNoticePill.vue`).
struct SystemNoticePillView: View {
    let label: String
    let rawText: String
    let isExpanded: Bool
    let onToggle: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var hasRawBody: Bool {
        !rawText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && rawText != label
    }

    var body: some View {
        VStack(alignment: .center, spacing: 8) {
            HStack {
                Spacer(minLength: 0)
                Button {
                    guard hasRawBody else { return }
                    if reduceMotion {
                        onToggle()
                    } else {
                        withAnimation(MochyMotion.layout) {
                            onToggle()
                        }
                    }
                } label: {
                    HStack(spacing: 4) {
                        Text(label)
                            .font(MochyFont.caption)
                            .lineLimit(1)
                            .truncationMode(.tail)

                        if hasRawBody {
                            MochyHugeicon(.code2, size: 11)
                                .foregroundStyle(isExpanded ? tokens.ink2 : tokens.ink3)
                        }
                    }
                    .foregroundStyle(isExpanded ? tokens.ink2 : tokens.ink3)
                    .padding(.top, 2)
                    .padding(.bottom, 2)
                    .padding(.leading, 10)
                    .padding(.trailing, hasRawBody ? 8 : 10)
                    .background(isExpanded ? tokens.fill2 : tokens.fill1, in: Capsule())
                }
                .buttonStyle(.plain)
                .disabled(!hasRawBody)
                Spacer(minLength: 0)
            }

            if hasRawBody && isExpanded {
                ScrollView {
                    Text(rawText)
                        .font(MochyFont.codeSmall)
                        .lineSpacing(4)
                        .foregroundStyle(tokens.ink2)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .frame(maxWidth: 640, maxHeight: 320)
                .padding(12)
                .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                .transition(reduceMotion ? .identity : .opacity)
            }
        }
        .padding(.bottom, 8)
        .accessibilityIdentifier("chat.systemNoticePill")
    }
}

/// Unrecognized hidden plain-text context fold (56pt collapsed height with bottom fade mask).
struct HiddenContextFoldView: View {
    let text: String
    let isExpanded: Bool
    let onToggle: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(text)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink3)
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, maxHeight: isExpanded ? .infinity : 56, alignment: .topLeading)
                .clipped()
                .mask {
                    if isExpanded {
                        Color.black
                    } else {
                        LinearGradient(
                            colors: [.black, .black, .clear],
                            startPoint: .top,
                            endPoint: .bottom
                        )
                    }
                }

            Button {
                if reduceMotion {
                    onToggle()
                } else {
                    withAnimation(MochyMotion.layout) {
                        onToggle()
                    }
                }
            } label: {
                HStack(spacing: 4) {
                    MochyHugeicon(isExpanded ? .chevronUp : .chevronDown, size: 12)
                    Text(isExpanded ? "收起" : "system context")
                        .font(MochyFont.caption)
                }
                .foregroundStyle(tokens.ink3)
            }
            .buttonStyle(.plain)
        }
        .padding(.trailing, 20)
        .padding(.bottom, 4)
    }
}

// MARK: - Transparent Inline Branch Pager (`AssistantBranchPager.vue`, `T-14`)

/// Borderless, transparent inline `< 1/2 >` sibling branch pager rendered ONLY on the final row
/// of an assistant turn (or beneath a forked user bubble). No outer filled capsule.
struct AssistantBranchPagerView: View {
    let siblings: BranchSiblingInfo
    var isUserSide: Bool = false
    var disabled: Bool = false
    let onSwitchBranch: (String) -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let options = siblings.options
        let index = max(0, min(options.count - 1, siblings.current - 1))
        let canPrev = !disabled && index > 0
        let canNext = !disabled && index + 1 < options.count

        if siblings.total > 1 && !options.isEmpty {
            HStack(spacing: isUserSide ? 4 : 2) {
                pagerArrow(icon: .chevronLeft, enabled: canPrev, label: "上一分支") {
                    onSwitchBranch(options[index - 1].branchId)
                }

                Text("\(index + 1)/\(siblings.total)")
                    .font(MochyFont.caption)
                    .monospacedDigit()
                    .foregroundStyle(tokens.ink2)

                pagerArrow(icon: .chevronRight, enabled: canNext, label: "下一分支") {
                    onSwitchBranch(options[index + 1].branchId)
                }
            }
            .padding(.top, 4)
            .padding(.leading, isUserSide ? 0 : 4)
            .padding(.trailing, isUserSide ? 4 : 0)
            .gesture(
                DragGesture(minimumDistance: 24)
                    .onEnded { value in
                        if value.translation.width < -24, canNext {
                            onSwitchBranch(options[index + 1].branchId)
                        } else if value.translation.width > 24, canPrev {
                            onSwitchBranch(options[index - 1].branchId)
                        }
                    }
            )
            .accessibilityIdentifier("chat.branchPager")
        }
    }

    private func pagerArrow(
        icon: MochyIconName,
        enabled: Bool,
        label: String,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            MochyHugeicon(icon, size: 12)
                .foregroundStyle(tokens.ink2)
                .frame(width: 24, height: 24)
                .background(
                    Circle().fill(Color.clear)
                )
                .frame(width: 32, height: 32)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!enabled)
        .opacity(enabled ? 1.0 : 0.35)
        .accessibilityLabel(label)
    }
}
