import MochyCore
import SwiftUI

/// Scrollable Settings root section list shared between compact navigation,
/// regular split master column, and narrow-regular overlay drawer.
struct SettingsSectionListView: View {
    let visibleSections: [SettingsSection]
    let selectedSection: SettingsSection
    let isSplitMaster: Bool
    let onSelectSection: (SettingsSection) -> Void

    @Environment(AppSessionStore.self) private var sessionStore
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: isSplitMaster ? 4 : 6) {
                ForEach(visibleSections) { section in
                    if section == .account {
                        accountRow
                    } else {
                        sectionRow(section)
                    }
                }

                SettingsVersionFooterView()
                    .padding(.top, 20)
            }
            .frame(maxWidth: isSplitMaster ? .infinity : 672, alignment: .leading)
            .padding(.horizontal, isSplitMaster ? 8 : 12)
            .padding(.top, 4)
            .padding(.bottom, 40)
            .frame(maxWidth: .infinity)
        }
        .safeAreaPadding(.bottom, isSplitMaster ? regularBottomSafeInset : 0)
    }

    private var accountRow: some View {
        let isSelected = isSplitMaster && selectedSection == .account

        return Button {
            onSelectSection(.account)
        } label: {
            HStack(spacing: 12) {
                if case .ready(_, let user, _) = sessionStore.state {
                    let displayName = user.name.isEmpty ? user.sub : user.name
                    let initial = String((user.name.isEmpty ? user.email : user.name).prefix(1)).uppercased()
                    let avatarURL = settingsAdminStore.userAvatarURL(
                        sub: user.sub,
                        version: settingsAdminStore.avatarVersion
                    )

                    AuthenticatedAvatarView(
                        session: sessionStore,
                        avatarURL: avatarURL,
                        initials: initial,
                        diameter: 36
                    )

                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 6) {
                            Text(displayName)
                                .font(MochyFont.body)
                                .foregroundStyle(tokens.ink)
                                .lineLimit(1)
                            if user.isAdmin {
                                MochyBadgeView("管理员", tone: .accent)
                            }
                        }

                        Text(user.email.isEmpty ? "账户" : user.email)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                            .lineLimit(1)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                } else {
                    MochyHugeicon(.user, size: 18)
                        .foregroundStyle(tokens.ink3)
                        .frame(width: 24, height: 24)
                    Text("账户")
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }

                if !isSplitMaster {
                    MochyHugeicon(.chevronRight, size: 16)
                        .foregroundStyle(tokens.ink3)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .frame(minHeight: 44, alignment: .leading)
        }
        .buttonStyle(MochyFlatRowButtonStyle(isSelected: isSelected, cornerRadius: 10))
        .hoverEffect(.highlight)
        .accessibilityAddTraits(isSelected ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier("settings.row.account")
    }

    private func sectionRow(_ section: SettingsSection) -> some View {
        let isSelected = isSplitMaster && selectedSection == section
        let warningNote: String? = (section == .channels && settingsAdminStore.hasExhaustedOfficialChannel)
            ? "余额用尽"
            : nil

        return Button {
            onSelectSection(section)
        } label: {
            HStack(spacing: 12) {
                sectionIcon(for: section, isSelected: isSelected)
                    .frame(width: 24, height: 24)

                Text(section.title)
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink)
                    .frame(maxWidth: .infinity, alignment: .leading)

                if let warningNote {
                    Text(warningNote)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.warnInk)
                }

                if !isSplitMaster {
                    MochyHugeicon(.chevronRight, size: 16)
                        .foregroundStyle(tokens.ink3)
                }
            }
            .padding(.horizontal, 12)
            .frame(minHeight: 44, alignment: .leading)
        }
        .buttonStyle(MochyFlatRowButtonStyle(isSelected: isSelected, cornerRadius: 10))
        .hoverEffect(.highlight)
        .accessibilityAddTraits(isSelected ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier("settings.row.\(section.rawValue)")
    }

    @ViewBuilder
    private func sectionIcon(for section: SettingsSection, isSelected: Bool) -> some View {
        let color = isSelected ? tokens.accentInk : tokens.ink3
        switch section {
        case .account:
            MochyHugeicon(.user, size: 18).foregroundStyle(color)
        case .features:
            MochyHugeicon(.slidersHorizontal, size: 18).foregroundStyle(color)
        case .display:
            MochyHugeicon(.palette, size: 18).foregroundStyle(color)
        case .channels:
            MochyHugeicon(.server, size: 18).foregroundStyle(color)
        case .models:
            MochyHugeicon(.boxes, size: 18).foregroundStyle(color)
        case .agents:
            AgentSymbolView(size: 18, state: .rest).foregroundStyle(color)
        case .search:
            MochyHugeicon(.globe, size: 18).foregroundStyle(color)
        case .devices:
            MochyHugeicon(.laptop, size: 18).foregroundStyle(color)
        case .usage:
            MochyHugeicon(.barChart3, size: 18).foregroundStyle(color)
        }
    }
}
