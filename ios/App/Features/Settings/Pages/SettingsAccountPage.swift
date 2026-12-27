import MochyCore
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// Section 1 — 账户 (`SET-01` + `SET-IOS-01`).
/// Avatar upload (`PhotosPicker` -> `POST /api/user/avatar`), profile info, sign-out,
/// and iOS multi-server switcher (`SettingsServersSection`).
struct SettingsAccountPage: View {
    @Environment(AppSessionStore.self) private var sessionStore
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(AppNavigationRouter.self) private var router
    @Environment(AppDeviceController.self) private var deviceController
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var showAvatarPicker = false
    @State private var selectedPhoto: PhotosPickerItem?
    @State private var uploadError: String?
    @State private var clearErrorTask: Task<Void, Never>?
    @State private var showSignOutConfirm = false
    @State private var isSigningOut = false
    @State private var isServerBusy = false

    private static let maxAvatarBytes = 5 * 1024 * 1024

    var body: some View {
        SettingsSubPageShell("账户") {
            ZStack {
                ScrollView {
                    VStack(spacing: 28) {
                        profileSection

                        SettingsServersSection(
                            servers: sessionStore.servers,
                            activeServerID: sessionStore.activeServer?.id,
                            isBusy: isServerBusy,
                            onSwitch: { id in
                                tactile.branchSwitchTick()
                                Task {
                                    isServerBusy = true
                                    defer { isServerBusy = false }
                                    await sessionStore.switchServer(id: id)
                                    await deviceController.syncAfterAuthChange()
                                }
                            },
                            onRemove: { id in
                                tactile.swipeThresholdSnap()
                                Task {
                                    isServerBusy = true
                                    defer { isServerBusy = false }
                                    await sessionStore.removeServer(id: id)
                                    await deviceController.syncAfterAuthChange()
                                }
                            },
                            onAdd: {
                                tactile.modeToggle()
                                router.showingAddServerSheet = true
                            }
                        )
                    }
                    .frame(maxWidth: 672, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, 12)
                    .padding(.bottom, 40)
                    .frame(maxWidth: .infinity)
                }

                if showSignOutConfirm {
                    MochyConfirmDialog(
                        title: "退出登录？",
                        message: "退出后将清除本机保存的当前服务器令牌，可随时重新登录。",
                        confirmLabel: "退出登录",
                        isDestructive: true,
                        isBusy: isSigningOut,
                        onCancel: { showSignOutConfirm = false },
                        onConfirm: {
                            Task {
                                isSigningOut = true
                                defer {
                                    isSigningOut = false
                                    showSignOutConfirm = false
                                }
                                await deviceController.signOut()
                            }
                        }
                    )
                }
            }
        }
        .onChange(of: selectedPhoto) { _, item in
            guard let item else { return }
            selectedPhoto = nil
            Task { await handleSelectedAvatar(item) }
        }
        .onDisappear {
            clearErrorTask?.cancel()
        }
    }

    @ViewBuilder
    private var profileSection: some View {
        if capabilitiesStore.identity == "local" {
            VStack(spacing: 10) {
                Circle()
                    .fill(tokens.fill1)
                    .frame(width: 64, height: 64)
                    .overlay {
                        MochyHugeicon(.user, size: 28)
                            .foregroundStyle(tokens.ink3)
                    }

                Text("本地用户")
                    .font(MochyFont.bodyMedium)
                    .foregroundStyle(tokens.ink)

                Text("多用户认证未启用")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
            }
            .frame(maxWidth: .infinity)
            .padding(.top, 16)
        } else if case .ready(let server, let user, let isProvisional) = sessionStore.state {
            let displayName = user.name.isEmpty ? user.sub : user.name
            let initial = String((user.name.isEmpty ? user.email : user.name).prefix(1)).uppercased()
            let avatarURL = settingsAdminStore.userAvatarURL(
                sub: user.sub,
                version: settingsAdminStore.avatarVersion
            )

            VStack(spacing: 12) {
                Button {
                    tactile.modeToggle()
                    showAvatarPicker = true
                } label: {
                    ZStack(alignment: .bottomTrailing) {
                        AuthenticatedAvatarView(
                            session: sessionStore,
                            avatarURL: avatarURL,
                            initials: initial,
                            diameter: 64
                        )

                        if settingsAdminStore.isUploadingAvatar {
                            Circle()
                                .fill(Color.black.opacity(0.45))
                                .frame(width: 64, height: 64)
                                .overlay {
                                    ProgressView()
                                        .tint(.white)
                                }
                        } else {
                            Circle()
                                .fill(tokens.raisedSolid)
                                .frame(width: 24, height: 24)
                                .overlay {
                                    MochyHugeicon(.camera, size: 13)
                                        .foregroundStyle(tokens.ink)
                                }
                                .overlay {
                                    Circle().strokeBorder(tokens.line, lineWidth: 0.5)
                                }
                                .mochyElevation(.contact)
                        }
                    }
                    .frame(width: 64, height: 64)
                }
                .buttonStyle(.plain)
                .disabled(settingsAdminStore.isUploadingAvatar)
                .accessibilityLabel("更换头像")
                .photosPicker(
                    isPresented: $showAvatarPicker,
                    selection: $selectedPhoto,
                    matching: .images,
                    photoLibrary: .shared()
                )

                if let uploadError {
                    Text(uploadError)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                }

                HStack(spacing: 6) {
                    Text(displayName)
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.ink)

                    if user.isAdmin {
                        MochyBadgeView("管理员", tone: .accent)
                    }
                }

                if !user.email.isEmpty {
                    Text(user.email)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                }

                if isProvisional {
                    Text("\(server.origin.host ?? server.name) · 离线缓存身份")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.warnInk)
                }

                Button {
                    tactile.modeToggle()
                    showSignOutConfirm = true
                } label: {
                    HStack(spacing: 8) {
                        if isSigningOut {
                            ProgressView()
                                .controlSize(.small)
                                .tint(tokens.dangerInk)
                        } else {
                            MochyHugeicon(.logOut, size: 14)
                        }
                        Text("退出登录")
                    }
                }
                .buttonStyle(MochyButtonStyle(.danger, size: .lg, fullWidth: true))
                .frame(maxWidth: 320)
                .padding(.top, 8)
                .disabled(isSigningOut)
                .accessibilityIdentifier("settings.signOutButton")

                Text("退出后将清除本机保存的当前服务器令牌，可随时重新登录。")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: 320)
            }
            .frame(maxWidth: .infinity)
            .padding(.top, 16)
        } else {
            VStack(spacing: 12) {
                Text("未登录")
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink2)

                Button("登录") {
                    tactile.modeToggle()
                    router.showingAddServerSheet = true
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .md))
            }
            .frame(maxWidth: .infinity)
            .padding(.vertical, 24)
        }
    }

    private func handleSelectedAvatar(_ item: PhotosPickerItem) async {
        uploadError = nil
        do {
            guard let rawData = try await item.loadTransferable(type: Data.self) else {
                showTemporaryError("上传失败，请重试")
                return
            }

            let resolved = resolveMimeAndData(rawData: rawData, contentTypes: item.supportedContentTypes)
            guard let (uploadData, filename, mimeType) = resolved else {
                showTemporaryError("仅支持 PNG、JPEG、GIF、WebP 格式")
                return
            }
            guard uploadData.count <= Self.maxAvatarBytes else {
                showTemporaryError("文件大小不能超过 5MB")
                return
            }

            try await settingsAdminStore.uploadAvatar(
                data: uploadData,
                filename: filename,
                mimeType: mimeType
            )
            tactile.runEnded(succeeded: true)
        } catch {
            showTemporaryError("上传失败，请重试")
            tactile.runEnded(succeeded: false)
        }
    }

    private func resolveMimeAndData(
        rawData: Data,
        contentTypes: [UTType]
    ) -> (Data, String, String)? {
        if contentTypes.contains(.png) { return (rawData, "avatar.png", "image/png") }
        if contentTypes.contains(.jpeg) { return (rawData, "avatar.jpg", "image/jpeg") }
        if contentTypes.contains(.gif) { return (rawData, "avatar.gif", "image/gif") }
        if contentTypes.contains(.webP) { return (rawData, "avatar.webp", "image/webp") }
        // Convert HEIC or other system image formats cleanly to JPEG before uploading.
        if let uiImage = UIImage(data: rawData), let jpeg = uiImage.jpegData(compressionQuality: 0.9) {
            return (jpeg, "avatar.jpg", "image/jpeg")
        }
        return nil
    }

    private func showTemporaryError(_ message: String) {
        uploadError = message
        clearErrorTask?.cancel()
        clearErrorTask = Task {
            do { try await Task.sleep(for: .seconds(4)) } catch { return }
            uploadError = nil
        }
    }
}
