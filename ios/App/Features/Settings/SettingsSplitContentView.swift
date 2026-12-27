import MochyCore
import SwiftUI

/// Destination router for `SettingsView` shared between compact single-column push navigation
/// and the regular two-column master-detail workspace plate.
struct SettingsDestinationView: View {
    let route: SettingsRoute
    @Binding var path: [SettingsRoute]

    var body: some View {
        switch route {
        case .section(.account):
            SettingsAccountPage()

        case .section(.features):
            SettingsFeaturesPage {
                path.append(.featuresRouting)
            }

        case .featuresRouting:
            SettingsRoutingPage()

        case .section(.display):
            SettingsDisplayPage()

        case .section(.channels):
            SettingsChannelsPage(
                onAddChannel: { path.append(.channelPresets) },
                onSelectChannel: { id in path.append(.channelDetail(channelId: id)) },
                onSelectOfficialChannel: { id in path.append(.channelOfficialDetail(channelId: id)) }
            )

        case .channelPresets:
            SettingsChannelPresetsPage { presetId in
                path.append(.channelNew(presetId: presetId))
            }

        case .channelNew(let presetId):
            SettingsChannelNewPage(presetId: presetId) { _ in
                guard path.last == .channelNew(presetId: presetId) else { return }
                if path.count >= 2, path[path.count - 2] == .channelPresets {
                    path.removeLast(2)
                } else {
                    path.removeLast()
                }
            }

        case .channelDetail(let channelId):
            SettingsChannelDetailPage(
                channelId: channelId,
                isOfficial: false,
                onManageModels: { id in path.append(.channelModels(channelId: id)) },
                onDeleted: { popIfTop(.channelDetail(channelId: channelId)) }
            )

        case .channelOfficialDetail(let channelId):
            SettingsChannelDetailPage(
                channelId: channelId,
                isOfficial: true,
                onManageModels: { _ in },
                onDeleted: { popIfTop(.channelOfficialDetail(channelId: channelId)) }
            )

        case .channelModels(let channelId):
            SettingsChannelModelsPage(channelId: channelId)

        case .section(.models):
            SettingsModelsPage(
                onAddModel: { path.append(.modelNew) },
                onSelectModel: { id in path.append(.modelDetail(modelId: id)) }
            )

        case .modelNew:
            SettingsModelDetailPage(
                modelId: nil,
                onSavedNew: { _ in popIfTop(.modelNew) },
                onDeleted: { popIfTop(.modelNew) }
            )

        case .modelDetail(let modelId):
            SettingsModelDetailPage(
                modelId: modelId,
                onSavedNew: { _ in },
                onDeleted: { popIfTop(.modelDetail(modelId: modelId)) }
            )

        case .section(.agents):
            SettingsAgentsPage(
                onAddAgent: { path.append(.agentNew) },
                onSelectAgent: { id in path.append(.agentDetail(agentId: id)) }
            )

        case .agentNew:
            SettingsAgentDetailPage(
                agentId: nil,
                onSavedNew: { _ in popIfTop(.agentNew) },
                onDeleted: { popIfTop(.agentNew) }
            )

        case .agentDetail(let agentId):
            SettingsAgentDetailPage(
                agentId: agentId,
                onSavedNew: { _ in },
                onDeleted: { popIfTop(.agentDetail(agentId: agentId)) }
            )

        case .section(.search):
            SettingsWebSearchPage()

        case .section(.devices):
            DevicesView()

        case .section(.usage):
            SettingsUsageStatsPage()
        }
    }

    private func popIfTop(_ expected: SettingsRoute) {
        guard path.last == expected else { return }
        path.removeLast()
    }
}
