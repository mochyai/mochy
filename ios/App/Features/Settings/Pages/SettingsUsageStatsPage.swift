import MochyCore
import SwiftUI

/// Section 9 — 用量统计 (`SET-09`, admin-only):
/// Dimension switcher (`用户` / `模型`), horizontal-scroll 7-column ruled table
/// with `ModelAvatarView` marks, user subtotals, `合计` footer, and cost note.
struct SettingsUsageStatsPage: View {
    enum Dimension: String, Hashable, Sendable {
        case user
        case model
    }

    @Environment(SettingsAdminStore.self) private var store
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var dimension: Dimension = .user

    private static let nameWidth: CGFloat = 196
    private static let callsWidth: CGFloat = 64
    private static let tokenWidth: CGFloat = 86
    private static let costWidth: CGFloat = 78
    private static let failWidth: CGFloat = 56

    var body: some View {
        SettingsSubPageShell("用量统计") {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    dimensionBar

                    if store.isLoadingUsage && store.usageCells.isEmpty {
                        HStack {
                            Spacer()
                            ProgressView()
                                .tint(tokens.ink3)
                            Spacer()
                        }
                        .padding(.vertical, 40)
                    } else if let error = store.errorMessage, store.usageCells.isEmpty {
                        Text(error.isEmpty ? "加载用量数据失败" : error)
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.dangerInk)
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 32)
                    } else if store.usageRollup.byUser.isEmpty {
                        Text("暂无用量数据")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink3)
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 32)
                    } else {
                        ruledTable
                    }

                    Text("成本由后端按 token 粗略估算（固定单价表，仅供量级参考，非账单）。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                        .padding(.horizontal, 4)
                }
                .frame(maxWidth: 672, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.top, 8)
                .padding(.bottom, 40)
                .frame(maxWidth: .infinity)
            }
            .refreshable {
                await store.loadUsageSummary()
            }
        }
        .task {
            await store.loadUsageSummary()
        }
    }

    private var dimensionBar: some View {
        HStack {
            Text("按维度")
                .font(MochyFont.body)
                .foregroundStyle(tokens.ink)

            Spacer(minLength: 12)

            PillToggleView(
                selection: Binding(
                    get: { dimension },
                    set: {
                        dimension = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: Dimension.user, label: "用户"),
                    PillToggleOption(value: Dimension.model, label: "模型"),
                ]
            )
            .frame(width: 144)
        }
        .padding(.horizontal, 4)
    }

    private var ruledTable: some View {
        ScrollView(.horizontal, showsIndicators: true) {
            VStack(alignment: .leading, spacing: 0) {
                headerRow
                Rectangle().fill(tokens.line).frame(height: 0.5)

                if dimension == .model {
                    ForEach(Array(store.usageRollup.byModel.enumerated()), id: \.element.id) { idx, row in
                        modelDataRow(
                            modelKey: row.key,
                            calls: row.calls,
                            prompt: row.promptTokens,
                            completion: row.completionTokens,
                            total: row.totalTokens,
                            cost: row.costUsd,
                            failures: row.failures,
                            indented: false
                        )
                        if idx < store.usageRollup.byModel.count - 1 {
                            Rectangle().fill(tokens.edge).frame(height: 0.5)
                        }
                    }
                } else {
                    ForEach(store.usageRollup.byUser) { group in
                        userSubtotalRow(group)
                        Rectangle().fill(tokens.edge).frame(height: 0.5)

                        ForEach(group.models, id: \.model) { cell in
                            modelDataRow(
                                modelKey: cell.model,
                                calls: cell.calls,
                                prompt: cell.promptTokens,
                                completion: cell.completionTokens,
                                total: cell.totalTokens,
                                cost: cell.costUsd,
                                failures: cell.failures,
                                indented: true
                            )
                            Rectangle().fill(tokens.edge).frame(height: 0.5)
                        }
                    }
                }

                Rectangle().fill(tokens.edge).frame(height: 0.5)
                totalsFooterRow
            }
        }
    }

    private var headerRow: some View {
        HStack(spacing: 0) {
            Text(dimension == .user ? "用户 / 模型" : "模型")
                .frame(width: Self.nameWidth, alignment: .leading)
                .padding(.horizontal, 10)
            Text("调用").frame(width: Self.callsWidth, alignment: .trailing).padding(.horizontal, 6)
            Text("输入").frame(width: Self.tokenWidth, alignment: .trailing).padding(.horizontal, 6)
            Text("输出").frame(width: Self.tokenWidth, alignment: .trailing).padding(.horizontal, 6)
            Text("总 token").frame(width: Self.tokenWidth, alignment: .trailing).padding(.horizontal, 6)
            Text("约成本").frame(width: Self.costWidth, alignment: .trailing).padding(.horizontal, 6)
            Text("失败").frame(width: Self.failWidth, alignment: .trailing).padding(.horizontal, 6)
        }
        .font(MochyFont.caption)
        .foregroundStyle(tokens.ink3)
        .frame(height: 34)
    }

    private func userSubtotalRow(_ group: UsageUserGroup) -> some View {
        HStack(spacing: 0) {
            Text(group.label.isEmpty ? "—" : group.label)
                .font(MochyFont.bodyMedium)
                .foregroundStyle(tokens.ink)
                .lineLimit(1)
                .frame(width: Self.nameWidth, alignment: .leading)
                .padding(.horizontal, 10)

            numericCells(
                calls: group.calls,
                prompt: group.promptTokens,
                completion: group.completionTokens,
                total: group.totalTokens,
                cost: group.costUsd,
                failures: group.failures,
                emphasized: true
            )
        }
        .frame(height: 36)
        .background(tokens.fill1)
        .mochyPromotedQuietInk()
    }

    private func modelDataRow(
        modelKey: String,
        calls: Int,
        prompt: Int64,
        completion: Int64,
        total: Int64,
        cost: Double,
        failures: Int,
        indented: Bool
    ) -> some View {
        HStack(spacing: 0) {
            HStack(spacing: 8) {
                ModelAvatarView(
                    entries: [AvatarEntry(kind: .model, modelId: modelKey, displayName: modelKey)],
                    size: .message
                )
                Text(modelKey.isEmpty ? "—" : modelKey)
                    .font(MochyFont.codeSmall)
                    .foregroundStyle(indented ? tokens.ink2 : tokens.ink)
                    .lineLimit(1)
            }
            .frame(width: Self.nameWidth, alignment: .leading)
            .padding(.leading, indented ? 26 : 10)
            .padding(.trailing, 8)

            numericCells(
                calls: calls,
                prompt: prompt,
                completion: completion,
                total: total,
                cost: cost,
                failures: failures,
                emphasized: false
            )
        }
        .frame(height: 36)
    }

    private var totalsFooterRow: some View {
        let t = store.usageRollup.totals
        return HStack(spacing: 0) {
            Text("合计")
                .font(MochyFont.captionMedium)
                .foregroundStyle(tokens.ink)
                .frame(width: Self.nameWidth, alignment: .leading)
                .padding(.horizontal, 10)

            numericCells(
                calls: t.calls,
                prompt: t.promptTokens,
                completion: t.completionTokens,
                total: t.totalTokens,
                cost: t.costUsd,
                failures: t.failures,
                emphasized: true
            )
        }
        .frame(height: 36)
        .background(tokens.fill1)
        .mochyPromotedQuietInk()
    }

    @ViewBuilder
    private func numericCells(
        calls: Int,
        prompt: Int64,
        completion: Int64,
        total: Int64,
        cost: Double,
        failures: Int,
        emphasized: Bool
    ) -> some View {
        let primaryFont = (emphasized ? MochyFont.captionMedium : MochyFont.caption).monospacedDigit()
        let secondaryFont = MochyFont.caption.monospacedDigit()

        Text(Self.formatInt(Int64(calls)))
            .font(primaryFont)
            .foregroundStyle(emphasized ? tokens.ink : tokens.ink2)
            .frame(width: Self.callsWidth, alignment: .trailing)
            .padding(.horizontal, 6)

        Text(Self.formatInt(prompt))
            .font(secondaryFont)
            .foregroundStyle(tokens.ink2)
            .frame(width: Self.tokenWidth, alignment: .trailing)
            .padding(.horizontal, 6)

        Text(Self.formatInt(completion))
            .font(secondaryFont)
            .foregroundStyle(tokens.ink2)
            .frame(width: Self.tokenWidth, alignment: .trailing)
            .padding(.horizontal, 6)

        Text(Self.formatInt(total))
            .font(primaryFont)
            .foregroundStyle(tokens.ink)
            .frame(width: Self.tokenWidth, alignment: .trailing)
            .padding(.horizontal, 6)

        Text(String(format: "$%.3f", cost))
            .font(primaryFont)
            .foregroundStyle(emphasized ? tokens.ink : tokens.ink2)
            .frame(width: Self.costWidth, alignment: .trailing)
            .padding(.horizontal, 6)

        Text(Self.formatInt(Int64(failures)))
            .font(secondaryFont)
            .foregroundStyle(failures > 0 ? tokens.dangerInk : tokens.ink3)
            .frame(width: Self.failWidth, alignment: .trailing)
            .padding(.horizontal, 6)
    }

    private static func formatInt(_ value: Int64) -> String {
        value.formatted(.number.grouping(.automatic))
    }
}
