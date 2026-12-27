import MochyCore
import SwiftUI

private struct MochySettingsHideBackButtonKey: EnvironmentKey {
    static let defaultValue: Bool = false
}

private struct MochySettingsShowMasterToggleKey: EnvironmentKey {
    static let defaultValue: Bool = false
}

extension EnvironmentValues {
    var mochySettingsHideBackButton: Bool {
        get { self[MochySettingsHideBackButtonKey.self] }
        set { self[MochySettingsHideBackButtonKey.self] = newValue }
    }

    var mochySettingsShowMasterToggle: Bool {
        get { self[MochySettingsShowMasterToggleKey.self] }
        set { self[MochySettingsShowMasterToggleKey.self] = newValue }
    }
}

/// Shared pushed sub-page chrome matching Web's `PageHeader` (52pt bar, 44pt back chip)
/// with native interactive edge-swipe back disabled whenever the active editor route is dirty.
struct SettingsSubPageShell<Trailing: View, Content: View>: View {
    let title: String
    let isDirty: Bool
    let onBack: (() -> Void)?
    private let trailing: Trailing
    private let content: Content

    @Environment(AppNavigationRouter.self) private var router
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.mochySettingsHideBackButton) private var hideBackButton
    @Environment(\.mochySettingsShowMasterToggle) private var showMasterToggle
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.dismiss) private var dismiss

    init(
        _ title: String,
        isDirty: Bool = false,
        onBack: (() -> Void)? = nil,
        @ViewBuilder trailing: () -> Trailing,
        @ViewBuilder content: () -> Content
    ) {
        self.title = title
        self.isDirty = isDirty
        self.onBack = onBack
        self.trailing = trailing()
        self.content = content()
    }

    init(
        _ title: String,
        isDirty: Bool = false,
        onBack: (() -> Void)? = nil,
        @ViewBuilder content: () -> Content
    ) where Trailing == EmptyView {
        self.title = title
        self.isDirty = isDirty
        self.onBack = onBack
        self.trailing = EmptyView()
        self.content = content()
    }

    private var isCurrentRouteDirty: Bool {
        if isDirty { return true }
        guard let topRoute = router.settingsPath.last else { return false }
        return router.settingsDrafts.isDirty(for: topRoute)
    }

    var body: some View {
        ZStack {
            if !adaptiveMetrics.isRegularShell {
                MochyWindowCanvas()
                    .ignoresSafeArea()
            }

            VStack(spacing: 0) {
                HStack(spacing: 4) {
                    if showMasterToggle {
                        RegularCollapsedGlassNavCapsuleView {
                            router.toggleRegularMaster(for: .settings, reduceMotion: reduceMotion)
                        }
                        .padding(.trailing, 6)
                    }

                    if !hideBackButton {
                        Button {
                            if let onBack {
                                onBack()
                            } else {
                                dismiss()
                            }
                        } label: {
                            MochyHugeicon(.chevronLeft, size: 20)
                                .foregroundStyle(tokens.ink2)
                                .frame(width: 44, height: 44)
                                .contentShape(Circle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("返回")
                    }

                    Text(title)
                        .font(MochyFont.pageTitle)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)
                        .padding(.leading, (hideBackButton && !showMasterToggle) ? 4 : 0)

                    Spacer(minLength: 8)

                    trailing
                }
                .frame(maxWidth: 672, minHeight: 52, alignment: .leading)
                .padding(.horizontal, 12)
                .frame(maxWidth: .infinity)

                content
            }
            .safeAreaPadding(.bottom, regularBottomSafeInset)
        }
        .toolbar(.hidden, for: .navigationBar)
        .toolbar(.hidden, for: .tabBar)
        .background(InteractivePopGestureEnabler(isEnabled: !hideBackButton && !isCurrentRouteDirty))
    }
}

@MainActor
enum SettingsEditorActions {
    /// Queues a route-scoped discard confirmation that clears ONLY `route`
    /// (preserving parent Settings drafts) and pops `route` if still on top.
    static func requestDiscardAndPop(route: SettingsRoute, router: AppNavigationRouter) {
        router.requestDiscardSettingsRoute(route) { [weak router] in
            guard let router else { return }
            if router.settingsPath.last == route {
                router.settingsPath.removeLast()
            }
        }
    }
}
