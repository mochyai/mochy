import MochyCore
import SwiftUI
import UIKit

/// Version & backend hash footer (`SET-IOS-04`) with tap-to-copy diagnostic summary.
struct SettingsVersionFooterView: View {
    @Environment(AppSessionStore.self) private var sessionStore
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var backendHash = ""
    @State private var isLoadingBackendHash = false
    @State private var copiedVersion = false

    var body: some View {
        let shortVersion = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "0.1.0"
        let buildNumber = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? "1"
        let activeHost = sessionStore.activeServer?.origin.host
            ?? sessionStore.activeServer?.name
        let hashLabel = backendHash.isEmpty ? "--" : backendHash
        let summary = [
            "v\(shortVersion) (\(buildNumber))",
            hashLabel,
            activeHost,
        ].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")

        VStack(spacing: 12) {
            Rectangle()
                .fill(tokens.edge)
                .frame(height: 0.5)

            Button {
                UIPasteboard.general.string = summary
                tactile.branchSwitchTick()
                copiedVersion = true
                Task {
                    do { try await Task.sleep(for: .seconds(1.5)) } catch { return }
                    copiedVersion = false
                }
            } label: {
                HStack(spacing: 6) {
                    if copiedVersion {
                        MochyHugeicon(.check, size: 11).foregroundStyle(tokens.okInk)
                        Text("已复制版本信息")
                            .foregroundStyle(tokens.okInk)
                    } else {
                        Text("v\(shortVersion) (\(buildNumber))")
                        Text("·")
                        if isLoadingBackendHash {
                            ProgressView().controlSize(.mini).tint(tokens.ink3)
                        } else {
                            Text(hashLabel)
                        }
                        if let activeHost, !activeHost.isEmpty {
                            Text("·")
                            Text(activeHost)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                    }
                }
                .font(MochyFont.metaMono)
                .foregroundStyle(tokens.ink3)
                .frame(maxWidth: .infinity)
                .padding(.vertical, 6)
            }
            .buttonStyle(.plain)
            .accessibilityLabel("复制版本与服务器信息")
        }
        .task {
            await fetchBackendVersionHash()
        }
    }

    private func fetchBackendVersionHash() async {
        guard sessionStore.activeServer != nil else {
            backendHash = "--"
            return
        }
        isLoadingBackendHash = true
        defer { isLoadingBackendHash = false }
        let version = await capabilitiesStore.fetchServerVersion()
        if let raw = version?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty {
            backendHash = raw == "dev" ? "dev" : String(raw.prefix(7))
        } else {
            backendHash = "--"
        }
    }
}
