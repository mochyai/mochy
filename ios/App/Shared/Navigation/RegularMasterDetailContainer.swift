import MochyCore
import SwiftUI

/// Reusable Regular-shell master-detail split, `<700pt` overlay drawer, and optional trailing
/// docked inspector container shared by Chat, File Space, Environments, and Settings.
///
/// Keeps `detail` at a single structural identity across `<700pt` overlay and `>=700pt`
/// split transitions so active scroll positions, editors, and inspectors survive resizing.
/// Applies vertical hinge seam expansion, detail-plate vertical occlusion avoidance padding,
/// RTL-aware overlay master clamping, and unified docked-inspector width & divider geometry.
struct RegularMasterDetailContainer<Master: View, Detail: View, Inspector: View>: View {
    let isMasterCollapsed: Bool
    let overlayDismissLabel: String
    let isInspectorOpen: Bool
    let onCollapseMaster: () -> Void
    @ViewBuilder let master: (_ isOverlay: Bool) -> Master
    @ViewBuilder let detail: (_ showMasterToggle: Bool) -> Detail
    @ViewBuilder let trailingInspector: () -> Inspector

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset
    @Environment(\.layoutDirection) private var layoutDirection
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @State private var measuredDetailSpan: AdaptiveHorizontalSpan?

    init(
        isMasterCollapsed: Bool,
        overlayDismissLabel: String,
        isInspectorOpen: Bool = false,
        onCollapseMaster: @escaping () -> Void,
        @ViewBuilder master: @escaping (_ isOverlay: Bool) -> Master,
        @ViewBuilder detail: @escaping (_ showMasterToggle: Bool) -> Detail,
        @ViewBuilder trailingInspector: @escaping () -> Inspector
    ) {
        self.isMasterCollapsed = isMasterCollapsed
        self.overlayDismissLabel = overlayDismissLabel
        self.isInspectorOpen = isInspectorOpen
        self.onCollapseMaster = onCollapseMaster
        self.master = master
        self.detail = detail
        self.trailingInspector = trailingInspector
    }

    var body: some View {
        let isOverlay = adaptiveMetrics.prefersOverlayMasterWhenExpanded
        let showSplitMaster = !isOverlay && !isMasterCollapsed
        let showOverlayMaster = isOverlay && !isMasterCollapsed
        let isRTL = layoutDirection == .rightToLeft
        let edge = CGFloat(adaptiveMetrics.shellEdge)
        let splitSeam = CGFloat(adaptiveMetrics.shellSeam + adaptiveMetrics.hingeExtraSeam)
        let activeDetailSpan = measuredDetailSpan
            ?? adaptiveMetrics.detailPanePhysicalBounds(masterDocked: showSplitMaster)
        let avoidance = adaptiveMetrics.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: activeDetailSpan.left,
            paneEndInWindow: activeDetailSpan.right,
            includeDivision: true,
            isRTL: isRTL
        )
        let detailPlateWidth = adaptiveMetrics.postHingeDetailWidth(masterDocked: showSplitMaster)
        let supportsDockedInspector = adaptiveMetrics.supportsDockedInspector(masterDocked: showSplitMaster)
        let showDockedInspector = supportsDockedInspector && isInspectorOpen
        let dockedInspectorWidth = CGFloat(
            adaptiveMetrics.dockedInspectorWidth(detailPlateWidth: detailPlateWidth)
        )
        let overlayPlacement = adaptiveMetrics.overlayMasterPlacement(
            containerSpan: activeDetailSpan,
            isRTL: isRTL
        )

        ZStack(alignment: .leading) {
            HStack(spacing: 0) {
                if showSplitMaster {
                    VStack(spacing: 0) {
                        RegularMasterGlassNavBarView(onCollapseMaster: onCollapseMaster)
                        master(false)
                    }
                    .padding(.top, edge)
                    .frame(width: CGFloat(adaptiveMetrics.masterColumnWidth))
                    .transition(.move(edge: .leading).combined(with: .opacity))

                    Color.clear
                        .frame(width: splitSeam)
                        .accessibilityHidden(true)
                }

                MochyWorkspacePlate(cornerRadius: 20) {
                    HStack(spacing: 0) {
                        detail(!showSplitMaster)
                            .frame(maxWidth: .infinity, maxHeight: .infinity)

                        if showDockedInspector {
                            let inspectorShape = RoundedRectangle(cornerRadius: 12, style: .continuous)
                            trailingInspector()
                                .safeAreaPadding(.bottom, regularBottomSafeInset)
                                .frame(width: dockedInspectorWidth)
                                .frame(maxHeight: .infinity)
                                .background {
                                    inspectorShape.fill(
                                        reduceTransparency ? tokens.raisedSolid : tokens.inspectorSheet
                                    )
                                }
                                .clipShape(inspectorShape)
                                .mochyElevation(.elev0)
                                .padding(EdgeInsets(top: 8, leading: 4, bottom: 8, trailing: 8))
                                .transition(.opacity)
                        }
                    }
                    .environment(\.mochySupportsDockedInspector, supportsDockedInspector)
                    .environment(\.mochyIsCoveredByOverlayMaster, showOverlayMaster)
                    .animation(reduceMotion ? nil : MochyMotion.layout, value: showDockedInspector)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .padding(.leading, CGFloat(avoidance.start))
                .padding(.trailing, CGFloat(avoidance.end))
                .onGeometryChange(for: CGRect.self) { proxy in
                    proxy.frame(in: .global)
                } action: { frame in
                    guard frame.width > 0 else { return }
                    let next = AdaptiveHorizontalSpan(
                        left: Double(frame.minX),
                        right: Double(frame.maxX)
                    )
                    if measuredDetailSpan != next {
                        measuredDetailSpan = next
                    }
                }
                .padding(.top, edge)
                .padding(.trailing, edge)
                .padding(.bottom, edge)
            }
            .padding(.leading, edge)

            if showOverlayMaster {
                Color.black
                    .opacity(tokens.isDark ? 0.36 : 0.16)
                    .ignoresSafeArea()
                    .contentShape(Rectangle())
                    .onTapGesture {
                        onCollapseMaster()
                    }
                    .transition(.opacity)
                    .accessibilityLabel(overlayDismissLabel)
                    .accessibilityAddTraits(.isButton)

                MochyWorkspacePlate(cornerRadius: 20) {
                    VStack(spacing: 0) {
                        RegularMasterGlassNavBarView(onCollapseMaster: onCollapseMaster)
                        master(true)
                    }
                }
                .frame(width: CGFloat(overlayPlacement.width))
                .padding(.leading, edge + CGFloat(overlayPlacement.leadingOffset))
                .padding(.top, edge)
                .padding(.bottom, edge)
                .transition(.move(edge: .leading).combined(with: .opacity))
            }
        }
    }
}

extension RegularMasterDetailContainer where Inspector == EmptyView {
    init(
        isMasterCollapsed: Bool,
        overlayDismissLabel: String,
        onCollapseMaster: @escaping () -> Void,
        @ViewBuilder master: @escaping (_ isOverlay: Bool) -> Master,
        @ViewBuilder detail: @escaping (_ showMasterToggle: Bool) -> Detail
    ) {
        self.init(
            isMasterCollapsed: isMasterCollapsed,
            overlayDismissLabel: overlayDismissLabel,
            isInspectorOpen: false,
            onCollapseMaster: onCollapseMaster,
            master: master,
            detail: detail,
            trailingInspector: { EmptyView() }
        )
    }
}
