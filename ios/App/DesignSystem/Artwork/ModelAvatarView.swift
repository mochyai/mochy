import MochyCore
import SwiftUI

/// One responder represented inside `ModelAvatarView`.
public struct AvatarEntry: Equatable, Hashable, Sendable {
    public enum Kind: String, Equatable, Hashable, Sendable {
        case agent
        case model
    }

    public let kind: Kind
    public let modelId: String?
    public let displayName: String?

    public init(kind: Kind, modelId: String? = nil, displayName: String? = nil) {
        self.kind = kind
        self.modelId = modelId
        self.displayName = displayName
    }

    /// Resolves up to 4 latest distinct responders matching `responderAvatars` in `responders.ts`.
    public static func from(responders: [ResponderBrief], models: [ModelEntry]) -> [AvatarEntry] {
        var modelByRef: [String: ModelEntry] = [:]
        for entry in models {
            modelByRef[entry.id] = entry
            if !entry.key.isEmpty { modelByRef[entry.key] = entry }
            if !entry.name.isEmpty { modelByRef[entry.name] = entry }
        }

        var seen = Set<String>()
        var collected: [AvatarEntry] = []

        for responder in responders.reversed() {
            if collected.count >= 4 { break }
            let rawModel = responder.model.trimmingCharacters(in: .whitespacesAndNewlines)
            let catalog = rawModel.isEmpty ? nil : modelByRef[rawModel]
            let resolvedModel = catalog?.key.isEmpty == false ? catalog?.key : (rawModel.isEmpty ? nil : rawModel)
            let displayName = catalog?.name ?? resolvedModel

            if responder.mode == ResponderMode.agent.rawValue {
                let agentKey = responder.agentId.flatMap { $0.isEmpty ? nil : $0 } ?? "mode:agent:\(resolvedModel ?? "")"
                let dedupeKey = "agent:\(agentKey)"
                guard seen.insert(dedupeKey).inserted else { continue }
                collected.append(AvatarEntry(kind: .agent, modelId: resolvedModel, displayName: displayName))
            } else if let resolvedModel {
                let dedupeKey = "model:\(resolvedModel)"
                guard seen.insert(dedupeKey).inserted else { continue }
                collected.append(AvatarEntry(kind: .model, modelId: resolvedModel, displayName: displayName))
            }
        }

        return collected.reversed()
    }

    /// Builds a single-entry list for one responder or falls back to `[]` when unset.
    public static func single(mode: String?, modelId: String?, displayName: String? = nil) -> [AvatarEntry] {
        let trimmedModel = modelId?.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanModel = (trimmedModel?.isEmpty == false) ? trimmedModel : nil
        let trimmedName = displayName?.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanName = (trimmedName?.isEmpty == false) ? trimmedName : nil

        if mode == ResponderMode.agent.rawValue {
            return [AvatarEntry(kind: .agent, modelId: cleanModel, displayName: cleanName ?? cleanModel)]
        }
        if let id = cleanModel ?? cleanName {
            return [AvatarEntry(kind: .model, modelId: cleanModel ?? id, displayName: cleanName ?? id)]
        }
        return []
    }
}

/// Standard avatar sizes matching `ModelAvatar.vue` plus a hero presentation size.
public enum AvatarSize: Sendable, Equatable, Hashable {
    case list
    case title
    case compact
    case message
    case hero

    public var points: CGFloat {
        switch self {
        case .list: 32
        case .title: 28
        case .compact: 24
        case .message: 20
        case .hero: 48
        }
    }

    fileprivate var bubbleSize: CGFloat {
        switch self {
        case .list, .title: 16
        case .compact, .message: 14
        case .hero: 24
        }
    }

    fileprivate var bareSymbolSize: CGFloat {
        switch self {
        case .list, .title: 17
        case .compact: 18
        case .message: 15
        case .hero: 26
        }
    }

    fileprivate var markDiameter: CGFloat {
        switch self {
        case .list: 15
        case .title: 14
        case .compact: 13
        case .message: 11
        case .hero: 20
        }
    }

    fileprivate var markSymbolSize: CGFloat {
        switch self {
        case .list: 12
        case .title: 11
        case .compact: 10
        case .message: 8
        case .hero: 15
        }
    }

    fileprivate var markOffset: CGSize {
        switch self {
        case .list, .hero: CGSize(width: 3, height: 3)
        case .title, .compact, .message: CGSize(width: 3, height: 2)
        }
    }

    fileprivate var haloScale: CGFloat {
        self == .compact ? (19.0 / 24.0) : (26.0 / 32.0)
    }

    fileprivate var haloRingWidth: CGFloat {
        self == .compact ? 1.5 : 2.0
    }
}

/// Model / Agent / 2x2 pinwheel group avatar with optional orbiting blue running halo.
/// Matches `ModelAvatar.vue`, `AgentAvatar.vue`, and `ConversationSidebarItem.vue`.
public struct ModelAvatarView: View {
    public let entries: [AvatarEntry]
    public let size: AvatarSize
    public let agentState: AgentVisualState
    public let showRunningHalo: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    public init(
        entries: [AvatarEntry],
        size: AvatarSize = .list,
        agentState: AgentVisualState = .rest,
        showRunningHalo: Bool = false
    ) {
        self.entries = entries
        self.size = size
        self.agentState = agentState
        self.showRunningHalo = showRunningHalo
    }

    public var body: some View {
        let box = size.points
        let scale = showRunningHalo ? size.haloScale : 1.0

        ZStack {
            if showRunningHalo {
                runningHaloView
                    .frame(width: box, height: box)
            }

            avatarContent(counterBadgeScale: showRunningHalo ? (1.0 / scale) : 1.0)
                .scaleEffect(scale)
                .animation(reduceMotion ? nil : MochyMotion.layout, value: showRunningHalo)
        }
        .frame(width: box, height: box)
    }

    @ViewBuilder
    private func avatarContent(counterBadgeScale: CGFloat) -> some View {
        let box = size.points
        if entries.isEmpty {
            Circle()
                .fill(tokens.accentFill1)
                .overlay {
                    MochyConversationIcon(size: size.bubbleSize)
                        .foregroundStyle(tokens.accent)
                }
                .frame(width: box, height: box)
        } else if entries.count == 1, let entry = entries.first {
            singleAvatar(entry: entry, counterBadgeScale: counterBadgeScale)
        } else {
            pinwheelGrid(cells: Array(entries.prefix(4)))
        }
    }

    private func singleAvatar(entry: AvatarEntry, counterBadgeScale: CGFloat) -> some View {
        let box = size.points
        let vendor = resolvedVendor(for: entry)
        let isBareAgent = entry.kind == .agent && vendor == nil && (entry.modelId ?? "").isEmpty

        return ZStack(alignment: .bottomTrailing) {
            if let vendor {
                BrandMarkView(vendor: vendor)
                    .frame(width: box, height: box)
                    .clipShape(Circle())
            } else if isBareAgent {
                Circle()
                    .fill(tokens.accentFill1)
                    .overlay {
                        AgentSymbolView(size: size.bareSymbolSize, state: agentState)
                            .foregroundStyle(tokens.accent.opacity(0.8))
                    }
                    .frame(width: box, height: box)
            } else {
                initialCircle(text: initialCharacter(for: entry), diameter: box)
            }

            if entry.kind == .agent && !isBareAgent {
                agentCornerBadge(
                    diameter: size.markDiameter,
                    symbolSize: size.markSymbolSize,
                    state: agentState
                )
                .scaleEffect(counterBadgeScale)
                .offset(x: size.markOffset.width, y: size.markOffset.height)
            }
        }
        .frame(width: box, height: box)
    }

    private func pinwheelGrid(cells: [AvatarEntry]) -> some View {
        let box = size.points
        let cellSize = box * 5.0 / 8.0
        let shift = box * 3.0 / 16.0
        let yShift: CGFloat = cells.count == 2 ? 0 : shift
        let showCellMark = size == .list || size == .hero

        // Clockwise z-index layering matching ModelAvatar.vue
        let layout: [(dx: CGFloat, dy: CGFloat, z: Double)] = [
            (-shift, -yShift, 1),
            (shift, -yShift, 2),
            (-shift, yShift, 4),
            (shift, yShift, 3),
        ]

        return ZStack {
            RoundedRectangle(cornerRadius: cellSize * 0.5, style: .continuous)
                .fill(tokens.fill1)

            ForEach(Array(cells.enumerated()), id: \.offset) { idx, entry in
                let pos = layout[idx]
                pinwheelCell(entry: entry, diameter: cellSize, showAgentMark: showCellMark)
                    .offset(x: pos.dx, y: pos.dy)
                    .zIndex(pos.z)
            }
        }
        .frame(width: box, height: box)
        .clipShape(RoundedRectangle(cornerRadius: cellSize * 0.5, style: .continuous))
    }

    @ViewBuilder
    private func pinwheelCell(entry: AvatarEntry, diameter: CGFloat, showAgentMark: Bool) -> some View {
        let vendor = resolvedVendor(for: entry)
        let isBareAgent = entry.kind == .agent && vendor == nil && (entry.modelId ?? "").isEmpty

        ZStack(alignment: .bottomTrailing) {
            if let vendor {
                BrandMarkView(vendor: vendor)
                    .frame(width: diameter, height: diameter)
                    .clipShape(Circle())
            } else if isBareAgent {
                Circle()
                    .fill(tokens.fill1)
                    .overlay {
                        AgentSymbolView(size: max(10, diameter * 0.55), state: .rest)
                            .foregroundStyle(tokens.accent.opacity(0.75))
                    }
                    .frame(width: diameter, height: diameter)
            } else {
                initialCircle(text: initialCharacter(for: entry), diameter: diameter)
            }

            if showAgentMark && entry.kind == .agent && !isBareAgent {
                let badgeSize = max(9, diameter * 0.48)
                agentCornerBadge(diameter: badgeSize, symbolSize: badgeSize * 0.72, state: .rest)
                    .offset(x: 1.5, y: 1.5)
            }
        }
        .frame(width: diameter, height: diameter)
    }

    private func initialCircle(text: String, diameter: CGFloat) -> some View {
        Circle()
            .fill(tokens.fill2)
            .overlay {
                Text(text)
                    .font(.system(size: diameter * 0.5, weight: .semibold))
                    .foregroundStyle(tokens.ink2)
            }
            .frame(width: diameter, height: diameter)
    }

    private func agentCornerBadge(diameter: CGFloat, symbolSize: CGFloat, state: AgentVisualState) -> some View {
        Circle()
            .fill(tokens.plateSolid)
            .overlay {
                AgentSymbolView(size: symbolSize, state: state)
                    .foregroundStyle(tokens.accent.opacity(0.85))
            }
            .frame(width: diameter, height: diameter)
    }

    @ViewBuilder
    private var runningHaloView: some View {
        if reduceMotion {
            haloRing(angle: .zero)
        } else {
            TimelineView(.animation) { timeline in
                let turns = timeline.date.timeIntervalSinceReferenceDate / 0.85
                let degrees = turns.truncatingRemainder(dividingBy: 1.0) * 360.0
                haloRing(angle: .degrees(degrees))
            }
        }
    }

    private func haloRing(angle: Angle) -> some View {
        let color = tokens.lampRun
        let gradient = AngularGradient(
            gradient: Gradient(stops: [
                .init(color: color.opacity(0.20), location: 0.00),
                .init(color: color.opacity(0.28), location: 0.17),
                .init(color: color.opacity(0.55), location: 0.33),
                .init(color: color.opacity(0.85), location: 0.50),
                .init(color: color, location: 0.64),
                .init(color: color.opacity(0.65), location: 0.78),
                .init(color: color.opacity(0.28), location: 0.92),
                .init(color: color.opacity(0.20), location: 1.00),
            ]),
            center: .center,
            angle: angle
        )
        return Circle()
            .strokeBorder(gradient, lineWidth: size.haloRingWidth)
            .shadow(color: tokens.lampRunGlow, radius: 3)
            .accessibilityLabel("运行中")
    }

    private func resolvedVendor(for entry: AvatarEntry) -> ModelVendor? {
        if let modelId = entry.modelId, let vendor = ModelIconResolver.vendor(for: modelId) {
            return vendor
        }
        if let name = entry.displayName, let vendor = ModelIconResolver.vendor(for: name) {
            return vendor
        }
        return nil
    }

    private func initialCharacter(for entry: AvatarEntry) -> String {
        let raw = entry.displayName ?? entry.modelId ?? ""
        let segment = raw.split(separator: "/").last.map(String.init) ?? raw
        for scalar in segment.unicodeScalars {
            if CharacterSet.alphanumerics.contains(scalar) {
                return String(scalar).uppercased()
            }
        }
        return ""
    }
}
