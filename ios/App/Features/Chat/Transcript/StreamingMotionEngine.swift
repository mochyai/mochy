import Foundation
import Observation
import SwiftUI

// MARK: - 800ms Stall Pill (`StallPill.vue`)

/// Waiting dots pill that appears below the last assistant row after 800ms of visible stream stillness,
/// and folds back up into the row above when non-independent output resumes.
struct StallPillView: View {
    let visible: Bool
    var handedOff: Bool = false

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var pillShape: UnevenRoundedRectangle {
        UnevenRoundedRectangle(
            topLeadingRadius: 4,
            bottomLeadingRadius: 12,
            bottomTrailingRadius: 12,
            topTrailingRadius: 12,
            style: .continuous
        )
    }

    var body: some View {
        if visible {
            StreamWaitingDotsView()
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
                .background(tokens.bubbleAssistant, in: pillShape)
                .mochyElevation(.bubble)
                .padding(.top, 8)
                .transition(pillTransition)
                .accessibilityIdentifier("chat.stallPill")
        }
    }

    private var pillTransition: AnyTransition {
        if reduceMotion || handedOff {
            return .identity
        }
        return .asymmetric(
            insertion: .scale(scale: 0.85, anchor: .topLeading).combined(with: .opacity),
            removal: .scale(scale: 0.6, anchor: .topLeading)
                .combined(with: .offset(y: -4))
                .combined(with: .opacity)
        )
    }
}

// MARK: - Per-Session Retained UI State

/// Preserves manual user expand/collapse choices across `LazyVStack` cell recycling within a session.
@Observable
@MainActor
final class TranscriptRetainedState {
    var expandedToolIds: Set<String> = []
    var userToggledToolIds: Set<String> = []
    var expandedInnerFoldIds: Set<String> = []
    var expandedThinkingIds: [String: Bool] = [:]
    var expandedCompactionIds: Set<String> = []
    var expandedNoticeIds: Set<String> = []
    var expandedSupersededIds: Set<String> = []
    var expandedTodoChapterIds: [String: Bool] = [:]
    var inlineSelectableMessageId: String?

    func reset() {
        expandedToolIds.removeAll()
        userToggledToolIds.removeAll()
        expandedInnerFoldIds.removeAll()
        expandedThinkingIds.removeAll()
        expandedCompactionIds.removeAll()
        expandedNoticeIds.removeAll()
        expandedSupersededIds.removeAll()
        expandedTodoChapterIds.removeAll()
        inlineSelectableMessageId = nil
    }

    func toggleTool(_ id: String) {
        userToggledToolIds.insert(id)
        if expandedToolIds.contains(id) {
            expandedToolIds.remove(id)
            // Reset inner folds belonging to this outer tool when collapsed.
            expandedInnerFoldIds = expandedInnerFoldIds.filter { !$0.hasPrefix("\(id):") }
        } else {
            expandedToolIds.insert(id)
        }
    }

    func toggleInnerFold(_ key: String) {
        if expandedInnerFoldIds.contains(key) {
            expandedInnerFoldIds.remove(key)
        } else {
            expandedInnerFoldIds.insert(key)
        }
    }
}
