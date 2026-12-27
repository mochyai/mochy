import Foundation

extension AdaptiveLayoutMetrics {

    /// Resolves the dominant horizontal fold/occlusion band intersecting a pane's window-space rect,
    /// returning it in pane-local coordinates with consistent occlusion-before-division semantics.
    public func resolveHorizontalFoldBand(
        paneLeftInWindow: Double = 0,
        paneRightInWindow: Double? = nil,
        paneTopInWindow: Double = 0,
        paneBottomInWindow: Double? = nil
    ) -> AdaptiveRect? {
        let resolvedRight = paneRightInWindow ?? width
        let resolvedBottom = paneBottomInWindow ?? height
        guard paneLeftInWindow.isFinite, resolvedRight.isFinite,
              paneTopInWindow.isFinite, resolvedBottom.isFinite else {
            return nil
        }
        let paneLeft = min(paneLeftInWindow, resolvedRight)
        let paneRight = max(paneLeftInWindow, resolvedRight)
        let paneTop = min(paneTopInWindow, resolvedBottom)
        let paneBottom = max(paneTopInWindow, resolvedBottom)
        let paneWidth = paneRight - paneLeft
        let paneHeight = paneBottom - paneTop
        guard paneWidth > 0, paneHeight > 0 else { return nil }

        func pickBand(from raw: [AdaptiveRect], requireThickness: Bool) -> AdaptiveRect? {
            raw.compactMap { rect -> AdaptiveRect? in
                guard rect.x.isFinite, rect.y.isFinite, rect.width.isFinite, rect.height.isFinite,
                      rect.width >= 0, rect.height >= 0 else { return nil }
                let localLeft = max(0, min(paneWidth, rect.x - paneLeft))
                let localRight = max(0, min(paneWidth, rect.maxX - paneLeft))
                let localTop = max(0, min(paneHeight, rect.y - paneTop))
                let localBottom = max(0, min(paneHeight, rect.maxY - paneTop))
                let localWidth = max(0, localRight - localLeft)
                let localHeight = max(0, localBottom - localTop)
                guard localWidth > localHeight,
                      localWidth >= paneWidth * 0.5,
                      localTop > 0,
                      localBottom < paneHeight else { return nil }
                if requireThickness && localHeight <= 0 { return nil }
                return AdaptiveRect(x: localLeft, y: localTop, width: localWidth, height: localHeight)
            }.max { lhs, rhs in
                if lhs.width != rhs.width { return lhs.width < rhs.width }
                return lhs.height < rhs.height
            }
        }

        return pickBand(from: occlusionRegions, requireThickness: true)
            ?? pickBand(from: divisionRegions, requireThickness: false)
    }

    /// Physical `[left, right]` bounds of the Regular detail pane inside `[0, width]`.
    public func detailPanePhysicalBounds(masterDocked: Bool) -> AdaptiveHorizontalSpan {
        if !isRegularShell {
            let left = isRTL ? trailingSafeInset : leadingSafeInset
            let right = max(left, width - (isRTL ? leadingSafeInset : trailingSafeInset))
            return AdaptiveHorizontalSpan(left: left, right: right)
        }
        let masterContribution = masterDocked ? (masterColumnWidth + shellSeam + hingeExtraSeam) : 0
        let leadingChrome = leadingSafeInset + shellEdge + masterContribution
        let trailingEdge = trailingSafeInset + shellEdge
        if !isRTL {
            let left = min(width, max(0, leadingChrome))
            let right = max(left, width - trailingEdge)
            return AdaptiveHorizontalSpan(left: left, right: right)
        } else {
            let left = min(width, max(0, trailingEdge))
            let right = max(left, width - leadingChrome)
            return AdaptiveHorizontalSpan(left: left, right: right)
        }
    }

    /// Subtracts all intersecting vertical blocking bands from `[paneLeft, paneRight]` and returns
    /// the widest contiguous unobstructed sub-span (preferring the right/trailing span on exact
    /// width ties). Returns `nil` when no band intersects (unobstructed) or the span is empty.
    private func resolveWidestContiguousSubSpan(
        paneLeft: Double, paneRight: Double, includeDivision: Bool, includeZeroWidthDivision: Bool
    ) -> (hasIntersectingBand: Bool, widestSpan: AdaptiveHorizontalSpan?) {
        var bands: [(left: Double, right: Double)] = verticalOcclusionRects.compactMap { rect in
            rect.maxX > paneLeft && rect.x < paneRight ? (max(paneLeft, rect.x), min(paneRight, rect.maxX)) : nil
        }
        if includeDivision {
            for rect in verticalPositiveDivisionRects where rect.maxX > paneLeft && rect.x < paneRight {
                bands.append((max(paneLeft, rect.x), min(paneRight, rect.maxX)))
            }
            if includeZeroWidthDivision {
                for rect in verticalDivisionRects where rect.width == 0 && rect.x > paneLeft && rect.x < paneRight {
                    bands.append((rect.x, rect.x))
                }
            }
        }
        guard !bands.isEmpty else { return (false, AdaptiveHorizontalSpan(left: paneLeft, right: paneRight)) }
        bands.sort { $0.left != $1.left ? $0.left < $1.left : $0.right < $1.right }
        var spans: [AdaptiveHorizontalSpan] = []
        var cursor = paneLeft
        for band in bands {
            if band.left > cursor { spans.append(AdaptiveHorizontalSpan(left: cursor, right: band.left)) }
            cursor = max(cursor, band.right)
        }
        if cursor < paneRight { spans.append(AdaptiveHorizontalSpan(left: cursor, right: paneRight)) }
        let best = spans.max { $0.width != $1.width ? $0.width < $1.width : $0.left < $1.left }
        return (true, best)
    }

    /// Logical start/end insets inside physical window span `[paneStartInWindow, paneEndInWindow]`
    /// to steer content onto the widest contiguous unobstructed sub-span after subtracting all
    /// intersecting vertical `.occlusion` and (when `includeDivision` is true) vertical `.division`
    /// bands (positive-width, plus zero-width crease when `includeZeroWidthDivision` is true),
    /// RTL-aware.
    public func resolveVerticalHingeAvoidanceInsets(
        paneStartInWindow: Double,
        paneEndInWindow: Double,
        includeDivision: Bool = true,
        includeZeroWidthDivision: Bool = false,
        isRTL: Bool? = nil,
        basePad: Double = 0
    ) -> AdaptiveHorizontalClearInset {
        let pad = (basePad.isFinite && basePad > 0) ? basePad : 0
        let baseline = AdaptiveHorizontalClearInset(start: pad, end: pad)
        guard paneStartInWindow.isFinite, paneEndInWindow.isFinite else {
            return baseline
        }
        let paneLeft = min(paneStartInWindow, paneEndInWindow)
        let paneRight = max(paneStartInWindow, paneEndInWindow)
        guard paneRight > paneLeft else { return baseline }

        let resolution = resolveWidestContiguousSubSpan(
            paneLeft: paneLeft,
            paneRight: paneRight,
            includeDivision: includeDivision,
            includeZeroWidthDivision: includeZeroWidthDivision
        )
        guard resolution.hasIntersectingBand, let best = resolution.widestSpan else {
            return baseline
        }

        let physicalLeftInset = max(0, best.left - paneLeft) + pad
        let physicalRightInset = max(0, paneRight - best.right) + pad
        let resolvedRTL = isRTL ?? self.isRTL
        return resolvedRTL
            ? AdaptiveHorizontalClearInset(start: physicalRightInset, end: physicalLeftInset)
            : AdaptiveHorizontalClearInset(start: physicalLeftInset, end: physicalRightInset)
    }

    /// Logical start/end avoidance insets for the Regular detail pane from its physical coordinates
    /// (single-hinge snapped detail naturally starts past hinge 1 and yields zero insets, while any
    /// second hinge intersecting the detail span is still avoided).
    public func detailPaneAvoidanceInsets(
        masterDocked: Bool,
        isRTL: Bool? = nil
    ) -> AdaptiveHorizontalClearInset {
        let span = detailPanePhysicalBounds(masterDocked: masterDocked)
        return resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: span.left,
            paneEndInWindow: span.right,
            includeDivision: true,
            isRTL: isRTL,
            basePad: 0
        )
    }

    /// Widest contiguous uninterrupted detail plate width after subtracting chrome and all
    /// intersecting vertical occlusion and positive-width division bands.
    public func postHingeDetailWidth(masterDocked: Bool) -> Double {
        let span = detailPanePhysicalBounds(masterDocked: masterDocked)
        guard span.left.isFinite, span.right.isFinite, span.right > span.left else { return 0 }
        let resolution = resolveWidestContiguousSubSpan(
            paneLeft: span.left,
            paneRight: span.right,
            includeDivision: true,
            includeZeroWidthDivision: false
        )
        return resolution.widestSpan?.width ?? 0
    }

    /// Computes the logical start offset and clamped width for the overlay master drawer inside
    /// `containerSpan`, shifting past any start-edge vertical occlusion or positive-width
    /// `.division` band and clamping to the unobstructed clear span (RTL-aware).
    public func overlayMasterPlacement(
        containerSpan: AdaptiveHorizontalSpan? = nil,
        isRTL: Bool? = nil,
        basePad: Double = 0
    ) -> (leadingOffset: Double, width: Double) {
        let span = containerSpan ?? detailPanePhysicalBounds(masterDocked: false)
        let spanLeft = min(span.left, span.right)
        let spanRight = max(span.left, span.right)
        guard spanLeft.isFinite, spanRight.isFinite, spanRight > spanLeft else {
            return (0, 0)
        }
        let pad = (basePad.isFinite && basePad > 0) ? basePad : 0
        let resolvedRTL = isRTL ?? self.isRTL
        let bands = verticalOcclusionRects + verticalPositiveDivisionRects
        if !resolvedRTL {
            var clearLeft = spanLeft
            for band in bands.sorted(by: { $0.x < $1.x }) where band.x <= clearLeft && band.maxX > clearLeft {
                clearLeft = max(clearLeft, min(spanRight, band.maxX + pad))
            }
            var maxAllowed = max(0, spanRight - clearLeft)
            for band in bands where band.x > clearLeft && band.x < spanRight {
                maxAllowed = min(maxAllowed, max(0, band.x - clearLeft - pad))
            }
            return (max(0, clearLeft - spanLeft), max(0, min(masterColumnWidth, maxAllowed)))
        } else {
            var clearRight = spanRight
            for band in bands.sorted(by: { $0.maxX > $1.maxX }) where band.maxX >= clearRight && band.x < clearRight {
                clearRight = min(clearRight, max(spanLeft, band.x - pad))
            }
            var maxAllowed = max(0, clearRight - spanLeft)
            for band in bands where band.maxX < clearRight && band.maxX > spanLeft {
                maxAllowed = min(maxAllowed, max(0, clearRight - band.maxX - pad))
            }
            return (max(0, spanRight - clearRight), max(0, min(masterColumnWidth, maxAllowed)))
        }
    }

    /// Clamps the overlay master drawer width inside the unobstructed logical start-side region.
    public func overlayMasterWidth(
        containerSpan: AdaptiveHorizontalSpan? = nil,
        isRTL: Bool? = nil
    ) -> Double {
        overlayMasterPlacement(containerSpan: containerSpan, isRTL: isRTL).width
    }

    public func supportsDockedInspector(detailWidth: Double) -> Bool {
        tier == .regularExpanded && detailWidth.isFinite && detailWidth >= 760
    }

    public func supportsDockedInspector(masterDocked: Bool) -> Bool {
        supportsDockedInspector(detailWidth: postHingeDetailWidth(masterDocked: masterDocked))
    }

    public func dockedInspectorWidth(detailPlateWidth: Double) -> Double {
        guard detailPlateWidth.isFinite else { return 360 }
        return min(440, max(360, floor(detailPlateWidth * 0.42)))
    }
}

/// Pure calculator converting window traits and fold geometry into layout metrics.
public enum AdaptiveLayoutCalculator {
    private static let regularShellEdge: Double = 8
    private static let shellSeam: Double = 12
    private static let minSnappedMasterWidth: Double = 220
    private static let maxSnappedMasterWidth: Double = 380
    private static let minDetailWidthWithHingeSnap: Double = 320

    public static func resolve(_ input: AdaptiveLayoutInput) -> AdaptiveLayoutMetrics {
        let safeWidth = sanitize(input.width)
        let safeHeight = sanitize(input.height)
        let leadingSafe = min(safeWidth, sanitize(input.leadingSafeInset))
        let trailingSafe = min(max(0, safeWidth - leadingSafe), sanitize(input.trailingSafeInset))
        let effectiveWidth = max(0, safeWidth - leadingSafe - trailingSafe)

        let tier: AdaptiveViewportTier
        if !input.isRegularHorizontalSizeClass || safeWidth < 560 || safeHeight < 480 {
            tier = .compact
        } else if safeWidth < 1024 {
            tier = .regularMedium
        } else {
            tier = .regularExpanded
        }
        let isRegular = tier != .compact

        let baseMasterWidth: Double
        if effectiveWidth < 760 {
            baseMasterWidth = 256
        } else if effectiveWidth < 1100 {
            baseMasterWidth = 284
        } else {
            baseMasterWidth = 308
        }

        let verticalOcclusions = verticalRegions(from: input.occlusionRegions, width: safeWidth, height: safeHeight, requireThickness: true)
        let verticalDivisions = verticalRegions(from: input.divisionRegions, width: safeWidth, height: safeHeight, requireThickness: false)
        let verticalPhysicalBands = verticalOcclusions + verticalDivisions.filter { $0.width > 0 }

        let snapped = isRegular
            ? findSnappedVerticalHinge(
                occlusions: verticalOcclusions,
                divisions: verticalDivisions,
                physicalBands: verticalPhysicalBands,
                width: safeWidth,
                leadingSafe: leadingSafe,
                trailingSafe: trailingSafe,
                isRTL: input.isRTL
            )
            : nil

        let unsnappedMasterIntersectsBand: Bool
        if isRegular, snapped == nil, !verticalPhysicalBands.isEmpty {
            let leadingChrome = leadingSafe + regularShellEdge
            let masterLeft = input.isRTL ? (safeWidth - leadingChrome - baseMasterWidth) : leadingChrome
            let masterRight = masterLeft + baseMasterWidth
            unsnappedMasterIntersectsBand = verticalPhysicalBands.contains { band in
                band.x < masterRight && band.maxX > masterLeft
            }
        } else {
            unsnappedMasterIntersectsBand = false
        }

        let prefersOverlay = isRegular && snapped == nil && (effectiveWidth < 700 || unsnappedMasterIntersectsBand)

        return AdaptiveLayoutMetrics(
            tier: tier,
            width: safeWidth,
            height: safeHeight,
            hinge: input.hinge,
            divisionRegions: input.divisionRegions,
            occlusionRegions: input.occlusionRegions,
            isRTL: input.isRTL,
            leadingSafeInset: leadingSafe,
            trailingSafeInset: trailingSafe,
            verticalOcclusionRects: verticalOcclusions,
            verticalDivisionRects: verticalDivisions,
            isMasterHingeSnapped: snapped != nil,
            masterColumnWidth: snapped?.masterWidth ?? baseMasterWidth,
            hingeExtraSeam: snapped?.extraSeam ?? 0,
            prefersOverlayMasterWhenExpanded: prefersOverlay
        )
    }

    private struct SnappedHinge {
        let masterWidth: Double
        let extraSeam: Double
    }

    private static func verticalRegions(
        from raw: [AdaptiveRect],
        width: Double,
        height: Double,
        requireThickness: Bool
    ) -> [AdaptiveRect] {
        guard width > 0, height > 0 else { return [] }
        return raw.compactMap { rect -> AdaptiveRect? in
            guard rect.x.isFinite, rect.y.isFinite, rect.width.isFinite, rect.height.isFinite,
                  rect.width >= 0, rect.height >= 0 else { return nil }
            let left = max(0, min(width, rect.x))
            let right = max(0, min(width, rect.maxX))
            let top = max(0, min(height, rect.y))
            let bottom = max(0, min(height, rect.maxY))
            let clamped = AdaptiveRect(x: left, y: top, width: max(0, right - left), height: max(0, bottom - top))
            guard clamped.height > clamped.width,
                  clamped.height >= height * 0.5,
                  clamped.x > 0,
                  clamped.maxX < width else { return nil }
            if requireThickness && clamped.width <= 0 { return nil }
            return clamped
        }.sorted { lhs, rhs in
            if lhs.x != rhs.x { return lhs.x < rhs.x }
            return lhs.width > rhs.width
        }
    }

    private static func findSnappedVerticalHinge(
        occlusions: [AdaptiveRect],
        divisions: [AdaptiveRect],
        physicalBands: [AdaptiveRect],
        width: Double,
        leadingSafe: Double,
        trailingSafe: Double,
        isRTL: Bool
    ) -> SnappedHinge? {
        let leadingChrome = leadingSafe + regularShellEdge
        let usableWidth = max(0, width - leadingSafe - trailingSafe)
        let candidates = occlusions + divisions
        for rect in candidates {
            let snappedMaster = isRTL
                ? (width - leadingChrome) - rect.maxX
                : rect.x - leadingChrome
            guard snappedMaster >= minSnappedMasterWidth,
                  snappedMaster <= maxSnappedMasterWidth else { continue }
            let masterLeft = isRTL ? (width - leadingChrome - snappedMaster) : leadingChrome
            let masterRight = masterLeft + snappedMaster
            guard !physicalBands.contains(where: { $0.x < masterRight && $0.maxX > masterLeft }) else { continue }
            let extraSeam = rect.width
            let remainingDetail = usableWidth
                - regularShellEdge * 2
                - snappedMaster
                - shellSeam
                - extraSeam
            if remainingDetail >= minDetailWidthWithHingeSnap {
                return SnappedHinge(masterWidth: snappedMaster, extraSeam: extraSeam)
            }
        }
        return nil
    }

    private static func sanitize(_ value: Double) -> Double {
        (value.isFinite && value > 0) ? value : 0
    }
}
