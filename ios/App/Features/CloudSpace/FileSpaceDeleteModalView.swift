import MochyCore
import SwiftUI

/// Delete confirmation dialog showing `/delete-impact` conversation reference counts,
/// sibling content copies, and HTTP 409 `delete_impact_changed` drift warnings (CS-04).
struct DeleteImpactModalCard: View {
    let target: CloudFile
    let isDeleting: Bool
    let impact: DeleteImpact?
    let impactLoading: Bool
    let impactError: String?
    let impactDrifted: Bool
    let onClose: () -> Void
    let onConfirm: () -> Void

    @Environment(\.mochyTokens) private var tokens

    private var deleteDescription: String {
        if let impact, impact.totalRefs > 0 {
            if target.isDir {
                return "该目录内有 \(impact.affectedFiles) 个文件被历史会话引用（共 \(impact.totalRefs) 处引用），删除后这些对话将无法再查看，仍要删除？"
            }
            return "有 \(impact.sessionCount) 个会话引用了此文件，删除后这些对话将无法再查看，仍要删除？"
        }
        return target.isDir ? "将删除该文件夹及其中的全部内容，无法恢复。" : "删除后无法恢复。"
    }

    private var confirmTitle: String {
        (impact?.totalRefs ?? 0) > 0 ? "仍要删除" : "删除"
    }

    var body: some View {
        MochyWorkspacePlate(cornerRadius: 20) {
            VStack(alignment: .leading, spacing: 16) {
                Text("\(target.isDir ? "删除文件夹" : "删除文件")「\(target.name)」？")
                    .font(MochyFont.heading)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(2)

                if impactLoading {
                    HStack(spacing: 8) {
                        ProgressView()
                            .controlSize(.small)
                            .tint(tokens.ink3)
                        Text("正在检查会话引用…")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink3)
                    }
                } else {
                    VStack(alignment: .leading, spacing: 8) {
                        Text(deleteDescription)
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink2)
                            .lineSpacing(4)

                        if let impact, !target.isDir, impact.totalRefs > impact.sessionCount {
                            Text("共 \(impact.totalRefs) 处引用。")
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink3)
                        }

                        if let impact, impact.siblingCopies > 0 {
                            Text("另有 \(impact.siblingCopies) 份副本使用相同内容，删除此项不会影响其他副本。")
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink2)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(
                                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                                        .fill(tokens.fill1)
                                )
                        }

                        if impactDrifted {
                            Text("引用状态已更新，请核对上方提示后重新确认删除。")
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.warnInk)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(
                                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                                        .fill(tokens.warnSoft)
                                )
                        }

                        if let impactError, !impactError.isEmpty {
                            Text(impactError)
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.dangerInk)
                        }
                    }
                }

                VStack(spacing: 8) {
                    Button(action: onConfirm) {
                        HStack(spacing: 6) {
                            if isDeleting {
                                ProgressView()
                                    .controlSize(.small)
                                    .tint(tokens.onDanger)
                            }
                            Text(confirmTitle)
                        }
                    }
                    .buttonStyle(MochyButtonStyle(.dangerSolid, size: .md, fullWidth: true))
                    .disabled(isDeleting || impactLoading)

                    Button("取消", action: onClose)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .md, fullWidth: true))
                        .disabled(isDeleting)
                }
            }
            .padding(.horizontal, 20)
            .padding(.top, 16)
            .padding(.bottom, 20)
        }
    }
}
