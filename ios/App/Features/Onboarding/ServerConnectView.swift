import AuthenticationServices
import MochyCore
import os
import SwiftUI
import UIKit

/// Native onboarding & multi-server connect screen.
/// Probes `GET /api/capabilities`, explains `"local"` desktop mode clearly, and runs
/// unified OAuth2 Authorization Code + PKCE S256 via `ASWebAuthenticationSession`.
struct ServerConnectView: View {
    let isPresentedAsSheet: Bool

    @Environment(AppSessionStore.self) private var sessionStore
    @Environment(AppDeviceController.self) private var deviceController
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.layoutDirection) private var layoutDirection
    @Environment(\.dismiss) private var dismiss

    @State private var serverInput = ""
    @State private var serverNameInput = ""
    @State private var probedOrigin: URL?
    @State private var probedCapabilities: DeploymentCapabilities?
    @State private var isProbing = false
    @State private var isAuthenticating = false
    @State private var errorMessage: String?
    @State private var isLocalModeBlocked = false
    @State private var webAuthSession: ASWebAuthenticationSession?

    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "ServerConnectView")

    private let authAnchor = WebAuthPresentationAnchor()

    /// Optional official server origin injected at build time via `MochyDefaultServerURL` Info.plist key.
    /// Empty by default in open-source builds so no official domain is hardcoded in the repository.
    private var buildConfiguredOfficialOrigin: URL? {
        guard let raw = Bundle.main.object(forInfoDictionaryKey: "MochyDefaultServerURL") as? String else {
            return nil
        }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        do {
            return try sessionStore.normalizeOrigin(trimmed)
        } catch {
            Self.logger.warning("Ignoring invalid MochyDefaultServerURL: \(error.localizedDescription)")
            return nil
        }
    }

    var body: some View {
        NavigationStack {
            ZStack {
                MochyWindowCanvas()
                    .ignoresSafeArea()

                bottomRightWatermark

                VStack(spacing: 0) {
                    if isPresentedAsSheet {
                        MochyPageHeader("") {
                            Button("取消") {
                                dismiss()
                            }
                            .buttonStyle(MochyButtonStyle(.ghost, size: .sm))
                        }
                    }

                    GeometryReader { proxy in
                        let frame = proxy.frame(in: .global)
                        let tabletop = tabletopLayout(in: proxy)
                        let availableHeight = max(tabletop.availableHeight, 0)
                        let isShortHeight = availableHeight < 540
                        let useCenteredRegular = adaptiveMetrics.isRegularShell
                            && !isShortHeight
                            && !tabletop.hasHorizontalFold
                            && availableHeight >= 720
                        let topPad: CGFloat = isPresentedAsSheet
                            ? (isShortHeight ? 8 : 16)
                            : (isShortHeight ? 14 : (useCenteredRegular ? 32 : 44))
                        let bottomPad: CGFloat = isShortHeight ? 18 : 40
                        let sectionSpacing: CGFloat = isShortHeight ? 14 : 24
                        let maxCardWidth: CGFloat = adaptiveMetrics.isRegularShell ? 480 : 460
                        let horizontalBasePad: Double = isShortHeight ? 16 : 20
                        let horizontalClear = adaptiveMetrics.resolveVerticalHingeAvoidanceInsets(
                            paneStartInWindow: Double(frame.minX),
                            paneEndInWindow: Double(frame.maxX),
                            includeDivision: true,
                            isRTL: layoutDirection == .rightToLeft,
                            basePad: horizontalBasePad
                        )

                        VStack(spacing: 0) {
                            if tabletop.topOffset > 0 {
                                Color.clear
                                    .frame(height: tabletop.topOffset)
                                    .accessibilityHidden(true)
                            }

                            ScrollView {
                                VStack(spacing: sectionSpacing) {
                                    heroSection(isCompactHeight: isShortHeight)

                                    ServerConnectCard(
                                        officialOrigin: buildConfiguredOfficialOrigin,
                                        serverInput: $serverInput,
                                        serverNameInput: $serverNameInput,
                                        probedOrigin: probedOrigin,
                                        probedCapabilities: probedCapabilities,
                                        isProbing: isProbing,
                                        isAuthenticating: isAuthenticating,
                                        isLocalModeBlocked: isLocalModeBlocked,
                                        errorMessage: errorMessage,
                                        isCompactHeight: isShortHeight,
                                        onConnectOfficial: { origin in
                                            Task { await connectOfficialServer(origin: origin) }
                                        },
                                        onProbe: {
                                            Task { await probeCurrentInput() }
                                        },
                                        onSignIn: { origin in
                                            Task { await signIn(origin: origin) }
                                        }
                                    )

                                    if !sessionStore.servers.isEmpty {
                                        savedServersGroup
                                    }
                                }
                                .frame(maxWidth: maxCardWidth)
                                .padding(.top, topPad)
                                .padding(.bottom, bottomPad)
                                .frame(
                                    maxWidth: .infinity,
                                    minHeight: useCenteredRegular ? availableHeight : nil,
                                    alignment: useCenteredRegular ? .center : .top
                                )
                                .padding(.leading, CGFloat(horizontalClear.start))
                                .padding(.trailing, CGFloat(horizontalClear.end))
                            }
                            .scrollDismissesKeyboard(.interactively)
                            .frame(
                                maxWidth: .infinity,
                                maxHeight: tabletop.hasHorizontalFold ? availableHeight : .infinity,
                                alignment: .top
                            )

                            if tabletop.hasHorizontalFold && tabletop.topOffset == 0 {
                                Spacer(minLength: 0)
                            }
                        }
                        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
                    }
                }
            }
            .toolbar(.hidden, for: .navigationBar)
            .onAppear {
                if serverInput.isEmpty, case .signedOut(let profile, let reason) = sessionStore.state {
                    serverInput = profile.origin.absoluteString
                    serverNameInput = profile.name
                    if let reason, !reason.isEmpty {
                        errorMessage = reason
                    }
                }
            }
        }
    }

    private func tabletopLayout(in proxy: GeometryProxy) -> (
        topOffset: CGFloat,
        availableHeight: CGFloat,
        hasHorizontalFold: Bool
    ) {
        let frame = proxy.frame(in: .global)
        let paneLeft = frame.width > 0 ? Double(frame.minX) : 0
        let paneTop = frame.height > 0 ? Double(frame.minY) : 0
        let totalHeight = proxy.size.height
        guard let fold = adaptiveMetrics.resolveHorizontalFoldBand(
            paneLeftInWindow: paneLeft,
            paneRightInWindow: paneLeft + Double(proxy.size.width),
            paneTopInWindow: paneTop,
            paneBottomInWindow: paneTop + Double(totalHeight)
        ) else {
            return (0, totalHeight, false)
        }
        let upperHeight = CGFloat(fold.y)
        let lowerHeight = max(0, totalHeight - CGFloat(fold.maxY))
        if upperHeight >= lowerHeight {
            return (0, upperHeight, true)
        }
        return (CGFloat(fold.maxY), lowerHeight, true)
    }

    private var bottomRightWatermark: some View {
        VStack {
            Spacer()
            HStack {
                Spacer()
                AgentSymbolView(size: 220, state: .rest, strokeScale: 0.45)
                    .foregroundStyle(tokens.watermark)
                    .rotationEffect(.degrees(-12))
                    .offset(x: 36, y: 28)
            }
        }
        .ignoresSafeArea()
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }

    private func heroSection(isCompactHeight: Bool) -> some View {
        VStack(spacing: isCompactHeight ? 8 : 12) {
            BrandMarkView(vendor: .mochy, isTile: true)
                .frame(width: isCompactHeight ? 44 : 56, height: isCompactHeight ? 44 : 56)
                .clipShape(RoundedRectangle(cornerRadius: isCompactHeight ? 11 : 14, style: .continuous))
                .mochyElevation(.card)

            VStack(spacing: 4) {
                Text(isPresentedAsSheet ? "添加服务器" : "连接 Mochy")
                    .font(isCompactHeight ? MochyFont.pageTitle : MochyFont.displayXL)
                    .foregroundStyle(tokens.ink)

                Text("离开电脑，也能掌控 Agent")
                    .font(isCompactHeight ? MochyFont.caption : MochyFont.body)
                    .foregroundStyle(tokens.ink2)
            }
        }
        .frame(maxWidth: .infinity)
        .multilineTextAlignment(.center)
    }

    private var savedServersGroup: some View {
        MochySettingsGroup(title: "已保存的服务器") {
            ForEach(sessionStore.servers) { server in
                let isActive = sessionStore.activeServer?.id == server.id
                Button {
                    tactile.branchSwitchTick()
                    Task {
                        await sessionStore.switchServer(id: server.id)
                        await deviceController.syncAfterAuthChange()
                        if isPresentedAsSheet { dismiss() }
                    }
                } label: {
                    HStack(spacing: 12) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(server.name)
                                .font(MochyFont.body)
                                .foregroundStyle(tokens.ink)
                                .lineLimit(1)

                            Text(server.origin.absoluteString)
                                .font(MochyFont.caption)
                                .foregroundStyle(isActive ? tokens.ink2 : tokens.ink3)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }

                        Spacer(minLength: 8)

                        if isActive {
                            MochyHugeicon(.check, size: 14, strokeWidth: 1.8)
                                .foregroundStyle(tokens.accent)
                        }
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .frame(minHeight: 56, alignment: .leading)
                }
                .buttonStyle(MochyFlatRowButtonStyle(isSelected: isActive))
            }
        }
    }

    private func connectOfficialServer(origin: URL) async {
        errorMessage = nil
        isLocalModeBlocked = false
        isProbing = true
        do {
            let caps = try await sessionStore.probeServer(origin)
            probedOrigin = origin
            probedCapabilities = caps
            isProbing = false
            await signIn(origin: origin)
        } catch let error as ServerConnectError where error == .localModeUnsupported {
            isProbing = false
            isLocalModeBlocked = true
            tactile.runEnded(succeeded: false)
        } catch {
            isProbing = false
            errorMessage = error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }

    private func probeCurrentInput() async {
        errorMessage = nil
        isLocalModeBlocked = false
        probedCapabilities = nil
        probedOrigin = nil
        isProbing = true
        defer { isProbing = false }

        do {
            let origin = try sessionStore.normalizeOrigin(serverInput)
            let caps = try await sessionStore.probeServer(origin)
            probedOrigin = origin
            probedCapabilities = caps
            tactile.modeToggle()
        } catch let error as ServerConnectError where error == .localModeUnsupported {
            isLocalModeBlocked = true
            tactile.runEnded(succeeded: false)
        } catch {
            errorMessage = error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }

    private func signIn(origin: URL) async {
        errorMessage = nil
        isAuthenticating = true
        defer { isAuthenticating = false }

        do {
            let pkceSession = try sessionStore.beginPKCELogin(for: origin)
            let callbackURL = try await runWebAuthSession(url: pkceSession.authorizeURL)
            let customName = serverNameInput.trimmingCharacters(in: .whitespacesAndNewlines)
            try await sessionStore.completePKCELogin(
                session: pkceSession,
                callbackURL: callbackURL,
                serverName: customName.isEmpty ? nil : customName
            )
            await deviceController.syncAfterAuthChange()
            tactile.runEnded(succeeded: true)
            if isPresentedAsSheet {
                dismiss()
            }
        } catch let authErr as ASWebAuthenticationSessionError where authErr.code == .canceledLogin {
            // User cancelled authentication sheet; stay quiet.
        } catch {
            errorMessage = error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }

    private func runWebAuthSession(url: URL) async throws -> URL {
        defer { webAuthSession = nil }
        return try await withCheckedThrowingContinuation { continuation in
            let session = ASWebAuthenticationSession(
                url: url,
                callbackURLScheme: "mochy"
            ) { callbackURL, error in
                if let error {
                    continuation.resume(throwing: error)
                } else if let callbackURL {
                    continuation.resume(returning: callbackURL)
                } else {
                    continuation.resume(throwing: ServerConnectError.authFailed("未收到登录回调"))
                }
            }
            session.presentationContextProvider = authAnchor
            session.prefersEphemeralWebBrowserSession = false
            webAuthSession = session
            if !session.start() {
                webAuthSession = nil
                continuation.resume(throwing: ServerConnectError.authFailed("无法打开系统登录页"))
            }
        }
    }
}

@MainActor
private final class WebAuthPresentationAnchor: NSObject, ASWebAuthenticationPresentationContextProviding {
    func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        if let scene = scenes.first(where: { $0.activationState == .foregroundActive }) ?? scenes.first {
            return scene.windows.first(where: \.isKeyWindow)
                ?? scene.windows.first
                ?? ASPresentationAnchor(windowScene: scene)
        }
        preconditionFailure("No UIWindowScene available for ASWebAuthenticationSession")
    }
}
