import MochyCore
import SwiftUI

struct NewFolderModalCard: View {
    @Binding var folderName: String
    let isBusy: Bool
    let errorMessage: String?
    let onClose: () -> Void
    let onConfirm: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @FocusState private var isFocused: Bool

    private var trimmedName: String { folderName.trimmingCharacters(in: .whitespacesAndNewlines) }

    var body: some View {
        MochyWorkspacePlate(cornerRadius: 20) {
            VStack(alignment: .leading, spacing: 16) {
                Text("新建文件夹").font(MochyFont.heading).foregroundStyle(tokens.ink)

                VStack(alignment: .leading, spacing: 8) {
                    MochySurfaceInputWell(isFocused: isFocused, isInvalid: errorMessage != nil) {
                        TextField("输入文件夹名称", text: $folderName)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .submitLabel(.done)
                            .focused($isFocused)
                            .disabled(isBusy)
                            .onSubmit { submit() }
                    }
                    if let errorMessage, !errorMessage.isEmpty {
                        Text(errorMessage).font(MochyFont.caption).foregroundStyle(tokens.dangerInk)
                    }
                }

                VStack(spacing: 8) {
                    Button(action: submit) {
                        HStack(spacing: 6) {
                            if isBusy { ProgressView().controlSize(.small).tint(tokens.primaryButtonFg) }
                            Text(isBusy ? "创建中…" : "创建")
                        }
                    }
                    .buttonStyle(MochyButtonStyle(.primary, size: .md, fullWidth: true))
                    .disabled(trimmedName.isEmpty || isBusy)

                    Button("取消", action: onClose)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .md, fullWidth: true))
                        .disabled(isBusy)
                }
            }
            .padding(.horizontal, 20).padding(.top, 16).padding(.bottom, 20)
        }
        .onAppear { isFocused = true }
    }

    private func submit() {
        guard !trimmedName.isEmpty, !isBusy else { return }
        onConfirm(trimmedName)
    }
}

struct MoveRenameModalCard: View {
    private static let quickDirs = ["Documents", "Pictures", "Projects", "Downloads"]

    let target: CloudFile
    let mode: FileSpaceMoveMode
    @Binding var inputValue: String
    let isBusy: Bool
    let errorMessage: String?
    let onClose: () -> Void
    let onConfirm: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @FocusState private var isFocused: Bool

    private var resolvedDestPath: String {
        let trimmed = CloudSpacePathRules.normalize(inputValue.trimmingCharacters(in: .whitespacesAndNewlines))
        guard !trimmed.isEmpty else { return "" }
        if mode == .rename {
            if trimmed.contains("/") { return "" }
            let parent = CloudSpaceFormatters.parentDirectory(of: target.path)
            return parent.isEmpty ? trimmed : "\(parent)/\(trimmed)"
        }
        return trimmed
    }

    private var canSubmit: Bool {
        guard !isBusy else { return false }
        let dest = resolvedDestPath
        return !dest.isEmpty && dest != CloudSpacePathRules.normalize(target.path)
    }

    var body: some View {
        MochyWorkspacePlate(cornerRadius: 20) {
            VStack(alignment: .leading, spacing: 16) {
                Text("\(mode == .rename ? "重命名" : "移动到")「\(target.name)」")
                    .font(MochyFont.heading).foregroundStyle(tokens.ink).lineLimit(2)

                VStack(alignment: .leading, spacing: 8) {
                    MochySurfaceInputWell(isFocused: isFocused, isInvalid: errorMessage != nil) {
                        TextField(
                            mode == .rename ? "输入新名称" : "输入目标路径，如 Documents/report.md",
                            text: $inputValue
                        )
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .submitLabel(.done)
                        .focused($isFocused)
                        .disabled(isBusy)
                        .onSubmit { submit() }
                    }

                    if mode == .move {
                        MochyFlowLayout(spacing: 6) {
                            ForEach(Self.quickDirs, id: \.self) { dir in
                                Button {
                                    inputValue = "\(dir)/\(target.name)"
                                    isFocused = true
                                } label: {
                                    Text("\(dir)/")
                                        .font(MochyFont.meta).foregroundStyle(tokens.ink2)
                                        .padding(.horizontal, 8).padding(.vertical, 4)
                                        .background(RoundedRectangle(cornerRadius: 6, style: .continuous).fill(tokens.fill1))
                                }
                                .buttonStyle(.plain)
                                .disabled(isBusy)
                            }
                        }
                    }

                    if let errorMessage, !errorMessage.isEmpty {
                        Text(errorMessage).font(MochyFont.caption).foregroundStyle(tokens.dangerInk)
                    }
                }

                VStack(spacing: 8) {
                    Button(action: submit) {
                        HStack(spacing: 6) {
                            if isBusy { ProgressView().controlSize(.small).tint(tokens.primaryButtonFg) }
                            Text(mode == .rename ? "保存" : "移动")
                        }
                    }
                    .buttonStyle(MochyButtonStyle(.primary, size: .md, fullWidth: true))
                    .disabled(!canSubmit)

                    Button("取消", action: onClose)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .md, fullWidth: true))
                        .disabled(isBusy)
                }
            }
            .padding(.horizontal, 20).padding(.top, 16).padding(.bottom, 20)
        }
        .onAppear { isFocused = true }
    }

    private func submit() {
        guard canSubmit else { return }
        onConfirm(resolvedDestPath)
    }
}
