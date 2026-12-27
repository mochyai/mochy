import MochyCore
import SwiftUI

/// Interactive thinking levels ladder editor (2–10 levels, fixed `off`, rename/reorder/reset)
/// matching `ThinkingLadderField.vue`.
struct ThinkingLadderEditorView: View {
    @Binding var levels: [String]
    let isCustom: Bool
    let hasOfficialDefault: Bool
    let onResetDefault: () -> Void
    let onFeedback: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var selectedIndex = 0
    @State private var editingName = ""

    private var hasOff: Bool { levels.first == "off" }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Text("思考档位")
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink)

                MochyBadgeView(isCustom ? "自定义" : "默认配置", tone: isCustom ? .accent : .neutral)

                Spacer(minLength: 4)

                if isCustom && hasOfficialDefault {
                    Button("恢复默认") {
                        onResetDefault()
                        selectedIndex = 0
                        onFeedback()
                    }
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.accentInk)
                    .buttonStyle(.plain)
                }

                if !hasOff && levels.count < 10 {
                    Button("添加 off") {
                        levels.insert("off", at: 0)
                        selectedIndex = 0
                        onFeedback()
                    }
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.accentInk)
                    .buttonStyle(.plain)
                }

                if levels.count < 10 {
                    Button("+ 一档") {
                        let nextName = uniqueNewLevelName()
                        levels.append(nextName)
                        selectedIndex = levels.count - 1
                        editingName = nextName
                        onFeedback()
                    }
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.accentInk)
                    .buttonStyle(.plain)
                }
            }

            if levels.isEmpty {
                HStack {
                    Text("暂无可选档位，聊天中不显示思考选项。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                    Spacer(minLength: 8)
                    Button("自定义档位") {
                        levels = ["low", "medium", "high"]
                        selectedIndex = 0
                        editingName = "low"
                        onFeedback()
                    }
                    .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                }
            } else {
                ladderCard
            }
        }
        .onAppear { syncSelectedName() }
        .onChange(of: selectedIndex) { _, _ in syncSelectedName() }
    }

    private var ladderCard: some View {
        let safeIdx = min(max(selectedIndex, 0), max(0, levels.count - 1))
        let current = levels.indices.contains(safeIdx) ? levels[safeIdx] : ""
        let isFixedOff = current == "off" && safeIdx == 0
        let validationProblem = Self.levelProblem(current, all: levels, at: safeIdx)

        return VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 8) {
                Text("\(safeIdx + 1)")
                    .font(MochyFont.metaMono)
                    .foregroundStyle(tokens.onAccent)
                    .frame(width: 22, height: 22)
                    .background(Circle().fill(tokens.accent))

                if isFixedOff {
                    Text("off")
                        .font(MochyFont.code)
                        .foregroundStyle(tokens.ink)
                } else {
                    MochySurfaceInputWell(isFocused: false, isInvalid: validationProblem != nil) {
                        TextField("档位名", text: $editingName)
                            .font(MochyFont.codeSmall)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .onChange(of: editingName) { _, newVal in
                                guard levels.indices.contains(safeIdx) else { return }
                                levels[safeIdx] = newVal.trimmingCharacters(in: .whitespacesAndNewlines)
                            }
                    }
                    .frame(maxWidth: 140)
                }

                Spacer(minLength: 4)

                if !isFixedOff {
                    Button { moveSelected(by: -1) } label: {
                        MochyHugeicon(.chevronLeft, size: 15)
                            .foregroundStyle(canMoveLeft(safeIdx) ? tokens.ink2 : tokens.ink3.opacity(0.35))
                            .frame(width: 30, height: 30)
                    }
                    .buttonStyle(.plain)
                    .disabled(!canMoveLeft(safeIdx))

                    Button { moveSelected(by: 1) } label: {
                        MochyHugeicon(.chevronRight, size: 15)
                            .foregroundStyle(safeIdx < levels.count - 1 ? tokens.ink2 : tokens.ink3.opacity(0.35))
                            .frame(width: 30, height: 30)
                    }
                    .buttonStyle(.plain)
                    .disabled(safeIdx >= levels.count - 1)
                }

                Button {
                    guard levels.count > 2 else { return }
                    levels.remove(at: safeIdx)
                    selectedIndex = min(safeIdx, levels.count - 1)
                    syncSelectedName()
                    onFeedback()
                } label: {
                    MochyHugeicon(.trash2, size: 14)
                        .foregroundStyle(levels.count > 2 ? tokens.dangerInk : tokens.ink3.opacity(0.35))
                        .frame(width: 30, height: 30)
                }
                .buttonStyle(.plain)
                .disabled(levels.count <= 2)
            }

            Text(
                validationProblem
                    ?? (isFixedOff ? "固定于最左侧 · 按模型家族的方式关闭思考" : "第 \(safeIdx + 1) 档 · 作为思考强度原样发送")
            )
            .font(MochyFont.caption)
            .foregroundStyle(validationProblem != nil ? tokens.dangerInk : tokens.ink2)

            HStack(spacing: 0) {
                ForEach(Array(levels.enumerated()), id: \.offset) { idx, level in
                    let isSel = idx == safeIdx
                    let isOff = level == "off" && idx == 0
                    let invalid = Self.levelProblem(level, all: levels, at: idx) != nil

                    Button {
                        selectedIndex = idx
                        onFeedback()
                    } label: {
                        VStack(spacing: 6) {
                            ZStack {
                                if isOff {
                                    Circle()
                                        .strokeBorder(isSel ? tokens.accent : tokens.ink3, lineWidth: 2)
                                        .frame(width: isSel ? 18 : 14, height: isSel ? 18 : 14)
                                } else {
                                    Circle()
                                        .fill(tokens.raisedSolid)
                                        .frame(width: isSel ? 18 : 14, height: isSel ? 18 : 14)
                                        .overlay {
                                            if invalid {
                                                Circle().strokeBorder(tokens.danger, lineWidth: 2)
                                            } else if isSel {
                                                Circle().strokeBorder(tokens.accent, lineWidth: 2.5)
                                            }
                                        }
                                        .mochyElevation(.contact)
                                }
                            }
                            .frame(height: 28)

                            Text(level.isEmpty ? "?" : level)
                                .font(MochyFont.metaMono)
                                .foregroundStyle(invalid ? tokens.dangerInk : (isSel ? tokens.ink : tokens.ink3))
                                .lineLimit(1)
                        }
                        .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 6)
            .mochySunkTrack(cornerRadius: 14)
        }
        .padding(12)
        .background(RoundedRectangle(cornerRadius: 12, style: .continuous).fill(tokens.fill1))
    }

    private func canMoveLeft(_ idx: Int) -> Bool {
        idx > (hasOff ? 1 : 0)
    }

    private func moveSelected(by delta: Int) {
        let safeIdx = min(max(selectedIndex, 0), levels.count - 1)
        let target = safeIdx + delta
        let minIdx = hasOff ? 1 : 0
        guard target >= minIdx, target < levels.count else { return }
        levels.swapAt(safeIdx, target)
        selectedIndex = target
        onFeedback()
    }

    private func syncSelectedName() {
        let safeIdx = min(max(selectedIndex, 0), max(0, levels.count - 1))
        editingName = levels.indices.contains(safeIdx) ? levels[safeIdx] : ""
    }

    private func uniqueNewLevelName() -> String {
        for c in ["minimal", "low", "medium", "high", "xhigh", "max"] where !levels.contains(c) { return c }
        var n = levels.count + 1
        while levels.contains("level-\(n)") { n += 1 }
        return "level-\(n)"
    }

    static func levelProblem(_ raw: String, all: [String], at index: Int) -> String? {
        if raw.isEmpty { return "档位名不能为空" }
        if raw == "auto" { return "不能使用保留词 auto" }
        let validChars = raw.allSatisfy { ch in
            (ch >= "a" && ch <= "z") || (ch >= "0" && ch <= "9") || ch == "-" || ch == "_"
        }
        if !validChars { return "仅允许小写字母、数字、- 和 _" }
        if all.enumerated().contains(where: { $0.offset != index && $0.element == raw }) {
            return "档位名不能重复"
        }
        return nil
    }
}
