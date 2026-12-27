import XCTest
@testable import MochyCore

final class AdaptiveLayoutCalculatorTests: XCTestCase {
    func testCompactDefaultMatchesStandardPhoneViewport() {
        let metrics = AdaptiveLayoutMetrics.compactDefault
        XCTAssertEqual(metrics.tier, .compact)
        XCTAssertEqual(metrics.width, 390)
        XCTAssertEqual(metrics.height, 844)
        XCTAssertFalse(metrics.isRegularShell)
        XCTAssertFalse(metrics.isUltraNarrowCompact)
        XCTAssertFalse(metrics.isShortLandscapeCompact)
        XCTAssertFalse(metrics.isPartiallyFolded)
        XCTAssertFalse(metrics.isTabletopLandscapePose)
        XCTAssertEqual(metrics.shellEdge, 12)
        XCTAssertEqual(metrics.shellSeam, 12)
        XCTAssertEqual(metrics.masterColumnWidth, 256)
        XCTAssertFalse(metrics.prefersOverlayMasterWhenExpanded)
        XCTAssertEqual(metrics.chatReadingMaxWidth, 784)
        XCTAssertEqual(metrics.nearBottomScrollThreshold, 400)
        XCTAssertFalse(metrics.supportsDockedInspector(detailWidth: 760))
        XCTAssertFalse(metrics.supportsDockedInspector(detailWidth: 1000))
    }

    func testDuoOuterViewportsStayCompactWhenBelowThresholdOrCompactClass() {
        let outerPortrait = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 466, height: 678)
        )
        XCTAssertEqual(outerPortrait.tier, .compact)
        XCTAssertFalse(outerPortrait.isRegularShell)
        XCTAssertEqual(outerPortrait.shellEdge, 12)
        XCTAssertEqual(outerPortrait.nearBottomScrollThreshold, 400)

        let outerPortraitRegularClass = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 466, height: 678)
        )
        XCTAssertEqual(outerPortraitRegularClass.tier, .compact)
        XCTAssertFalse(outerPortraitRegularClass.prefersOverlayMasterWhenExpanded)

        let outerLandscapeCompactClass = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 678, height: 466)
        )
        XCTAssertEqual(outerLandscapeCompactClass.tier, .compact)
        XCTAssertFalse(outerLandscapeCompactClass.isRegularShell)
    }

    func testDuoInnerPortraitAndLandscapeResolveRegularMedium() {
        let innerPortrait = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 669,
                height: 951,
                hinge: .fullyOpen
            )
        )
        XCTAssertEqual(innerPortrait.tier, .regularMedium)
        XCTAssertTrue(innerPortrait.isRegularShell)
        XCTAssertFalse(innerPortrait.isPartiallyFolded)
        XCTAssertFalse(innerPortrait.isTabletopLandscapePose)
        XCTAssertEqual(innerPortrait.shellEdge, 8)
        XCTAssertEqual(innerPortrait.masterColumnWidth, 256)
        XCTAssertTrue(innerPortrait.prefersOverlayMasterWhenExpanded)
        XCTAssertEqual(innerPortrait.nearBottomScrollThreshold, 220)
        XCTAssertFalse(innerPortrait.supportsDockedInspector(detailWidth: 613))
        XCTAssertFalse(innerPortrait.supportsDockedInspector(detailWidth: 760))

        let innerLandscape = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 951,
                height: 669,
                hinge: .fullyOpen
            )
        )
        XCTAssertEqual(innerLandscape.tier, .regularMedium)
        XCTAssertEqual(innerLandscape.masterColumnWidth, 284)
        XCTAssertFalse(innerLandscape.prefersOverlayMasterWhenExpanded)
        // Regular Medium always presents inspectors as overlays rather than docking side-by-side.
        XCTAssertFalse(innerLandscape.supportsDockedInspector(detailWidth: 760))
        XCTAssertFalse(innerLandscape.supportsDockedInspector(detailWidth: 875))
    }

    func testDuoTabletopPosesRequireHorizontalDivisionRegion() {
        let horizontalDivision = AdaptiveRect(x: 0, y: 460, width: 669, height: 31)
        let portraitWithHorizontalFold = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 669,
                height: 951,
                hinge: .partiallyOpen(angleRadians: 1.9),
                divisionRegions: [horizontalDivision]
            )
        )
        XCTAssertTrue(portraitWithHorizontalFold.isPartiallyFolded)
        XCTAssertTrue(portraitWithHorizontalFold.isTabletopLandscapePose)
        XCTAssertEqual(portraitWithHorizontalFold.divisionRegions, [horizontalDivision])

        let zeroThicknessHorizontalFold = AdaptiveRect(x: 0, y: 475, width: 669, height: 0)
        let zeroHeightFoldMetrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 669,
                height: 951,
                hinge: .partiallyOpen(angleRadians: 1.8),
                divisionRegions: [zeroThicknessHorizontalFold]
            )
        )
        XCTAssertTrue(zeroHeightFoldMetrics.isTabletopLandscapePose)

        let wideAspectWithoutDivision = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 951,
                height: 669,
                hinge: .partiallyOpen(angleRadians: 2.0)
            )
        )
        XCTAssertTrue(wideAspectWithoutDivision.isPartiallyFolded)
        XCTAssertFalse(wideAspectWithoutDivision.isTabletopLandscapePose)

        let verticalDivisionPortrait = AdaptiveRect(x: 320, y: 0, width: 29, height: 951)
        let bookPose = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 669,
                height: 951,
                hinge: .partiallyOpen(angleRadians: 2.1),
                divisionRegions: [verticalDivisionPortrait]
            )
        )
        XCTAssertTrue(bookPose.isPartiallyFolded)
        XCTAssertFalse(bookPose.isTabletopLandscapePose)

        let fullyOpenHorizontalDivision = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 951,
                height: 669,
                hinge: .fullyOpen,
                divisionRegions: [horizontalDivision]
            )
        )
        XCTAssertFalse(fullyOpenHorizontalDivision.isPartiallyFolded)
        XCTAssertFalse(fullyOpenHorizontalDivision.isTabletopLandscapePose)
    }

    func testUltraNarrowAndShortLandscapeCompactFlags() {
        let ultraNarrow = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 359, height: 800)
        )
        XCTAssertEqual(ultraNarrow.tier, .compact)
        XCTAssertTrue(ultraNarrow.isUltraNarrowCompact)
        XCTAssertFalse(ultraNarrow.isShortLandscapeCompact)

        let at360 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 360, height: 800)
        )
        XCTAssertFalse(at360.isUltraNarrowCompact)

        let shortLandscapeRegularClass = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 844, height: 390)
        )
        XCTAssertEqual(shortLandscapeRegularClass.tier, .compact)
        XCTAssertFalse(shortLandscapeRegularClass.isRegularShell)
        XCTAssertTrue(shortLandscapeRegularClass.isShortLandscapeCompact)
        XCTAssertFalse(shortLandscapeRegularClass.prefersOverlayMasterWhenExpanded)

        let heightAt479 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 700, height: 479)
        )
        XCTAssertEqual(heightAt479.tier, .compact)
        XCTAssertTrue(heightAt479.isShortLandscapeCompact)

        let heightAt480 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 700, height: 480)
        )
        XCTAssertEqual(heightAt480.tier, .regularMedium)
        XCTAssertFalse(heightAt480.isShortLandscapeCompact)
    }

    func testIPadMiniSlideOverAndSplitViewBreakpoints() {
        let slideOver = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 320, height: 854)
        )
        XCTAssertEqual(slideOver.tier, .compact)
        XCTAssertFalse(slideOver.isRegularShell)

        let narrowSplitCompact = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 507, height: 1194)
        )
        XCTAssertEqual(narrowSplitCompact.tier, .compact)

        let mediumSplitOverlay = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 639, height: 1194)
        )
        XCTAssertEqual(mediumSplitOverlay.tier, .regularMedium)
        XCTAssertEqual(mediumSplitOverlay.masterColumnWidth, 256)
        XCTAssertTrue(mediumSplitOverlay.prefersOverlayMasterWhenExpanded)

        let splitBoundaryAt700 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 700, height: 1024)
        )
        XCTAssertEqual(splitBoundaryAt700.tier, .regularMedium)
        XCTAssertFalse(splitBoundaryAt700.prefersOverlayMasterWhenExpanded)

        let miniPortrait = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 744, height: 1133)
        )
        XCTAssertEqual(miniPortrait.tier, .regularMedium)
        XCTAssertEqual(miniPortrait.masterColumnWidth, 256)
        XCTAssertFalse(miniPortrait.prefersOverlayMasterWhenExpanded)
        XCTAssertFalse(miniPortrait.supportsDockedInspector(detailWidth: 688))
        XCTAssertFalse(miniPortrait.supportsDockedInspector(detailWidth: 760))
    }

    func testIPadPro11And13PortraitAndLandscape() {
        let pro11Portrait = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 834, height: 1194)
        )
        XCTAssertEqual(pro11Portrait.tier, .regularMedium)
        XCTAssertEqual(pro11Portrait.masterColumnWidth, 284)
        XCTAssertFalse(pro11Portrait.prefersOverlayMasterWhenExpanded)
        XCTAssertFalse(pro11Portrait.supportsDockedInspector(detailWidth: 778))
        XCTAssertFalse(pro11Portrait.supportsDockedInspector(detailWidth: 482))

        let pro11Landscape = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1194, height: 834)
        )
        XCTAssertEqual(pro11Landscape.tier, .regularExpanded)
        XCTAssertEqual(pro11Landscape.masterColumnWidth, 308)
        XCTAssertFalse(pro11Landscape.prefersOverlayMasterWhenExpanded)
        // Detail plate width without master: 1194 - 48 - 8 = 1138 >= 760; with master: 818 >= 760.
        XCTAssertTrue(pro11Landscape.supportsDockedInspector(detailWidth: 1138))
        XCTAssertTrue(pro11Landscape.supportsDockedInspector(detailWidth: 818))

        let pro13Portrait = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1032, height: 1376)
        )
        XCTAssertEqual(pro13Portrait.tier, .regularExpanded)
        XCTAssertEqual(pro13Portrait.masterColumnWidth, 284)
        // Detail plate width without master: 1032 - 48 - 8 = 976 >= 760; with master: 680 < 760.
        XCTAssertTrue(pro13Portrait.supportsDockedInspector(detailWidth: 976))
        XCTAssertFalse(pro13Portrait.supportsDockedInspector(detailWidth: 680))

        let pro13Landscape = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1376, height: 1032)
        )
        XCTAssertEqual(pro13Landscape.tier, .regularExpanded)
        XCTAssertEqual(pro13Landscape.masterColumnWidth, 308)
        // Detail plate width without master: 1376 - 48 - 8 = 1320 >= 760; with master: 1000 >= 760.
        XCTAssertTrue(pro13Landscape.supportsDockedInspector(detailWidth: 1320))
        XCTAssertTrue(pro13Landscape.supportsDockedInspector(detailWidth: 1000))
    }

    func testExactTierAndMasterWidthThresholds() {
        let below360 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 359, height: 800)
        )
        XCTAssertTrue(below360.isUltraNarrowCompact)

        let at360 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 360, height: 800)
        )
        XCTAssertFalse(at360.isUltraNarrowCompact)

        let below480 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1100, height: 479)
        )
        XCTAssertEqual(below480.tier, .compact)
        XCTAssertTrue(below480.isShortLandscapeCompact)

        let at480 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1100, height: 480)
        )
        XCTAssertEqual(at480.tier, .regularExpanded)
        XCTAssertFalse(at480.isShortLandscapeCompact)

        let below560 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 559, height: 800)
        )
        XCTAssertEqual(below560.tier, .compact)

        let at560 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 560, height: 800)
        )
        XCTAssertEqual(at560.tier, .regularMedium)
        XCTAssertEqual(at560.masterColumnWidth, 256)
        XCTAssertTrue(at560.prefersOverlayMasterWhenExpanded)

        let below700 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 699, height: 900)
        )
        XCTAssertTrue(below700.prefersOverlayMasterWhenExpanded)

        let at700 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 700, height: 900)
        )
        XCTAssertFalse(at700.prefersOverlayMasterWhenExpanded)

        let below760 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 759, height: 1000)
        )
        XCTAssertEqual(below760.masterColumnWidth, 256)

        let at760 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 760, height: 1000)
        )
        XCTAssertEqual(at760.masterColumnWidth, 284)

        let below1024 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1023, height: 768)
        )
        XCTAssertEqual(below1024.tier, .regularMedium)
        XCTAssertEqual(below1024.masterColumnWidth, 284)

        let at1024 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1024, height: 768)
        )
        XCTAssertEqual(at1024.tier, .regularExpanded)
        XCTAssertEqual(at1024.masterColumnWidth, 284)

        let below1100 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1099, height: 768)
        )
        XCTAssertEqual(below1100.masterColumnWidth, 284)

        let at1100 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1100, height: 768)
        )
        XCTAssertEqual(at1100.masterColumnWidth, 308)

        let occlusion = AdaptiveRect(x: 10, y: 10, width: 40, height: 40)
        for badPair in [(Double.nan, -12.0), (Double.infinity, 800.0), (-Double.infinity, 900.0), (0.0, 0.0), (-500.0, 900.0)] {
            let sanitized = AdaptiveLayoutCalculator.resolve(
                AdaptiveLayoutInput(
                    isRegularHorizontalSizeClass: true,
                    width: badPair.0,
                    height: badPair.1,
                    hinge: .closed,
                    occlusionRegions: [occlusion]
                )
            )
            XCTAssertEqual(sanitized.width, 0)
            XCTAssertEqual(sanitized.tier, .compact)
            XCTAssertFalse(sanitized.isRegularShell)
            XCTAssertFalse(sanitized.supportsDockedInspector(detailWidth: 760))
            XCTAssertFalse(sanitized.supportsDockedInspector(detailWidth: 900))
            XCTAssertEqual(sanitized.hinge, .closed)
            XCTAssertEqual(sanitized.occlusionRegions, [occlusion])
        }
    }

    func testDockedInspectorWidthClampsAndFloors() {
        let metrics = AdaptiveLayoutMetrics.compactDefault
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: 760), 360)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: 857), 360)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: 900), 378)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: 956), 401)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: 1000), 420)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: 1048), 440)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: 1300), 440)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: 0), 360)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: -100), 360)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: .nan), 360)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: .infinity), 360)
        XCTAssertEqual(metrics.dockedInspectorWidth(detailPlateWidth: -.infinity), 360)
    }

    func testSupportsDockedInspectorExactThreshold() {
        // Regular Medium cannot dock even when measured detail width exceeds 760pt.
        let mediumMax = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1023, height: 1000)
        )
        XCTAssertEqual(mediumMax.tier, .regularMedium)
        XCTAssertFalse(mediumMax.supportsDockedInspector(detailWidth: 760))
        XCTAssertFalse(mediumMax.supportsDockedInspector(detailWidth: 960))

        // Compact cannot dock even with wide detail width.
        let compactWide = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 900, height: 600)
        )
        XCTAssertEqual(compactWide.tier, .compact)
        XCTAssertFalse(compactWide.supportsDockedInspector(detailWidth: 760))
        XCTAssertFalse(compactWide.supportsDockedInspector(detailWidth: 850))

        // Regular Expanded enforces the exact 759 / 760 measured detail plate threshold.
        let expandedMin = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1024, height: 900)
        )
        XCTAssertEqual(expandedMin.tier, .regularExpanded)
        XCTAssertFalse(expandedMin.supportsDockedInspector(detailWidth: 759))
        XCTAssertFalse(expandedMin.supportsDockedInspector(detailWidth: 759.99))
        XCTAssertTrue(expandedMin.supportsDockedInspector(detailWidth: 760))
        XCTAssertTrue(expandedMin.supportsDockedInspector(detailWidth: 968))
        XCTAssertFalse(expandedMin.supportsDockedInspector(detailWidth: 0))
        XCTAssertFalse(expandedMin.supportsDockedInspector(detailWidth: -10))
        XCTAssertFalse(expandedMin.supportsDockedInspector(detailWidth: .nan))
        XCTAssertFalse(expandedMin.supportsDockedInspector(detailWidth: .infinity))
        XCTAssertFalse(expandedMin.supportsDockedInspector(detailWidth: -.infinity))
    }

    func testSafeInsetsAdjustEffectiveMasterWidthAndOverlayThreshold() {
        // Window width 720 with 48pt leading safe inset -> effectiveWidth = 672 (< 700),
        // triggering overlay master mode even though raw width >= 700.
        let landscapeNotch = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 720,
                height: 600,
                leadingSafeInset: 48,
                trailingSafeInset: 0
            )
        )
        XCTAssertEqual(landscapeNotch.tier, .regularMedium)
        XCTAssertEqual(landscapeNotch.leadingSafeInset, 48)
        XCTAssertEqual(landscapeNotch.trailingSafeInset, 0)
        XCTAssertTrue(landscapeNotch.prefersOverlayMasterWhenExpanded)
        XCTAssertEqual(landscapeNotch.masterColumnWidth, 256)
    }

    func testUnifiedHorizontalFoldBandSupportsOcclusionAndDivisionSemantics() {
        let horizontalOcclusion = AdaptiveRect(x: 0, y: 440, width: 669, height: 28)
        let horizontalDivision = AdaptiveRect(x: 0, y: 450, width: 669, height: 12)
        let metrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 669,
                height: 951,
                hinge: .partiallyOpen(angleRadians: 1.9),
                divisionRegions: [horizontalDivision],
                occlusionRegions: [horizontalOcclusion]
            )
        )
        XCTAssertTrue(metrics.isTabletopLandscapePose)
        // Prefers physical occlusion over division when both intersect the pane.
        XCTAssertEqual(metrics.resolveHorizontalFoldBand(), horizontalOcclusion)

        // Pane-local coordinates subtract pane top/left offset cleanly.
        let localBand = metrics.resolveHorizontalFoldBand(
            paneLeftInWindow: 68,
            paneRightInWindow: 661,
            paneTopInWindow: 8,
            paneBottomInWindow: 943
        )
        XCTAssertEqual(localBand, AdaptiveRect(x: 0, y: 432, width: 593, height: 28))

        // Horizontal occlusion alone still enables tabletop pose when partially folded.
        let occlusionOnly = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 669,
                height: 951,
                hinge: .partiallyOpen(angleRadians: 1.8),
                occlusionRegions: [horizontalOcclusion]
            )
        )
        XCTAssertTrue(occlusionOnly.isTabletopLandscapePose)
        XCTAssertEqual(occlusionOnly.resolveHorizontalFoldBand(), horizontalOcclusion)
    }

    func testSingleSourceSupportsDockedInspectorByMasterDockedState() {
        // 1032pt Regular Expanded: collapsed detail width = 1032 - 8 - 8 = 1016 (>= 760 -> docks),
        // docked master (284 + 12 = 296) reduces detail width to 720 (< 760 -> does not dock).
        let pro13Portrait = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1032, height: 1376)
        )
        XCTAssertEqual(pro13Portrait.postHingeDetailWidth(masterDocked: false), 1016)
        XCTAssertEqual(pro13Portrait.postHingeDetailWidth(masterDocked: true), 720)
        XCTAssertTrue(pro13Portrait.supportsDockedInspector(masterDocked: false))
        XCTAssertFalse(pro13Portrait.supportsDockedInspector(masterDocked: true))

        // 1194pt Regular Expanded: collapsed = 1178 (>= 760), docked (308 + 12) = 858 (>= 760).
        let pro11Landscape = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1194, height: 834)
        )
        XCTAssertEqual(pro11Landscape.postHingeDetailWidth(masterDocked: false), 1178)
        XCTAssertEqual(pro11Landscape.postHingeDetailWidth(masterDocked: true), 858)
        XCTAssertTrue(pro11Landscape.supportsDockedInspector(masterDocked: false))
        XCTAssertTrue(pro11Landscape.supportsDockedInspector(masterDocked: true))

        // Regular Medium (951pt) never docks regardless of masterDocked state.
        let medium = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 951, height: 669)
        )
        XCTAssertEqual(medium.postHingeDetailWidth(masterDocked: false), 935)
        XCTAssertFalse(medium.supportsDockedInspector(masterDocked: false))
        XCTAssertFalse(medium.supportsDockedInspector(masterDocked: true))

        // Unsnapped vertical occlusion on 1100pt Expanded shrinks post-hinge detail width below 760.
        let occludedExpanded = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1100,
                height: 800,
                occlusionRegions: [AdaptiveRect(x: 520, y: 0, width: 32, height: 800)]
            )
        )
        XCTAssertEqual(occludedExpanded.tier, .regularExpanded)
        XCTAssertFalse(occludedExpanded.isMasterHingeSnapped)
        XCTAssertLessThan(occludedExpanded.postHingeDetailWidth(masterDocked: false), 760)
        XCTAssertFalse(occludedExpanded.supportsDockedInspector(masterDocked: false))
        XCTAssertFalse(occludedExpanded.supportsDockedInspector(masterDocked: true))

        // Dual-hinge 1500pt Regular Expanded: hinge 1 snaps master at [368, 392] (master=360, extraSeam=24,
        // detail starts at 404, ends at 1492 -> total 1088 >= 760), while hinge 2 splits detail at [940, 964]:
        // sub-spans are [404, 940] (536pt) and [964, 1492] (528pt). Widest contiguous span is 536 < 760,
        // so docked inspector MUST stay disabled even while master is hinge-snapped.
        let dualHingeExpanded = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1500,
                height: 900,
                divisionRegions: [
                    AdaptiveRect(x: 368, y: 0, width: 24, height: 900),
                    AdaptiveRect(x: 940, y: 0, width: 24, height: 900),
                ]
            )
        )
        XCTAssertEqual(dualHingeExpanded.tier, .regularExpanded)
        XCTAssertTrue(dualHingeExpanded.isMasterHingeSnapped)
        XCTAssertEqual(dualHingeExpanded.postHingeDetailWidth(masterDocked: true), 536)
        XCTAssertFalse(dualHingeExpanded.supportsDockedInspector(masterDocked: true))

        // Dual-hinge 1800pt Regular Expanded where the widest contiguous sub-span in detail is >= 760pt docks.
        let wideDualHinge = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1800,
                height: 900,
                divisionRegions: [
                    AdaptiveRect(x: 368, y: 0, width: 24, height: 900),
                    AdaptiveRect(x: 1000, y: 0, width: 24, height: 900),
                ]
            )
        )
        XCTAssertTrue(wideDualHinge.isMasterHingeSnapped)
        // Detail span [404, 1792] split by [1000, 1024]: [404, 1000] (596pt) vs [1024, 1792] (768pt).
        XCTAssertEqual(wideDualHinge.postHingeDetailWidth(masterDocked: true), 768)
        XCTAssertTrue(wideDualHinge.supportsDockedInspector(masterDocked: true))
    }
}
