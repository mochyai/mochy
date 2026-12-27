import XCTest
@testable import MochyCore

final class VerticalHingeLayoutTests: XCTestCase {
    func testVerticalOcclusionSnapsDockedMasterInLTRAndRTL() {
        let hinge = AdaptiveRect(x: 365, y: 0, width: 30, height: 900)
        let ltr = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 760,
                height: 900,
                hinge: .partiallyOpen(angleRadians: 2.2),
                occlusionRegions: [hinge],
                isRTL: false
            )
        )
        // Leading chrome = 8 (edge, no rail); master = 365 - 8 = 357.
        XCTAssertTrue(ltr.isMasterHingeSnapped)
        XCTAssertEqual(ltr.masterColumnWidth, 357)
        XCTAssertEqual(ltr.hingeExtraSeam, 30)
        XCTAssertFalse(ltr.prefersOverlayMasterWhenExpanded)
        XCTAssertEqual(ltr.detailPaneAvoidanceInsets(masterDocked: true), .zero)
        // Detail starts at 8 + 357 + 12 + 30 = 407, ends at 760 - 8 = 752 (width 345).
        XCTAssertEqual(ltr.detailPanePhysicalBounds(masterDocked: true), AdaptiveHorizontalSpan(left: 407, right: 752))
        XCTAssertEqual(ltr.postHingeDetailWidth(masterDocked: true), 345)

        // RTL mirrors leading chrome onto the right edge: 760 - 8 - 395 = 357.
        let rtl = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 760,
                height: 900,
                hinge: .partiallyOpen(angleRadians: 2.2),
                occlusionRegions: [hinge],
                isRTL: true
            )
        )
        XCTAssertTrue(rtl.isMasterHingeSnapped)
        XCTAssertEqual(rtl.masterColumnWidth, 357)
        XCTAssertEqual(rtl.hingeExtraSeam, 30)
        XCTAssertFalse(rtl.prefersOverlayMasterWhenExpanded)
        XCTAssertEqual(rtl.detailPanePhysicalBounds(masterDocked: true), AdaptiveHorizontalSpan(left: 8, right: 353))
    }

    func testVerticalZeroThicknessDivisionSnapsWithoutExtraSeam() {
        let division = AdaptiveRect(x: 380, y: 0, width: 0, height: 900)
        let metrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 840,
                height: 900,
                hinge: .partiallyOpen(angleRadians: 2.1),
                divisionRegions: [division]
            )
        )
        XCTAssertTrue(metrics.isMasterHingeSnapped)
        XCTAssertEqual(metrics.masterColumnWidth, 372)
        XCTAssertEqual(metrics.hingeExtraSeam, 0)
        XCTAssertFalse(metrics.hasVerticalOcclusion)
    }

    func testUnsnappedDockedMasterIntersectingOcclusionFallsBackToOverlayAt700Plus() {
        // At 720pt width, leading chrome is 8pt; hinge at [180, 208] gives snappedMaster = 172 (< 220),
        // so snapping cannot activate. Default docked master [8, 264] intersects [180, 208],
        // forcing overlay fallback even though width >= 700pt.
        let hinge = AdaptiveRect(x: 180, y: 0, width: 28, height: 900)
        let metrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 720,
                height: 900,
                hinge: .fullyOpen,
                occlusionRegions: [hinge]
            )
        )
        XCTAssertFalse(metrics.isMasterHingeSnapped)
        XCTAssertTrue(metrics.prefersOverlayMasterWhenExpanded)
        XCTAssertEqual(metrics.masterColumnWidth, 256)
        // Overlay master clamps to start region before hinge: [8, 180] -> 172pt.
        XCTAssertEqual(metrics.overlayMasterWidth(), 172)
    }

    func testVerticalOcclusionAvoidanceInsetsAndOverlayClampingRespectRTL() {
        let hinge = AdaptiveRect(x: 360, y: 0, width: 32, height: 950)
        let ltr = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 900,
                height: 950,
                occlusionRegions: [hinge],
                isRTL: false
            )
        )
        // Collapsed master detail span = [8, 892]. Left span = 352, right span = 500 -> pick right.
        let ltrAvoid = ltr.detailPaneAvoidanceInsets(masterDocked: false)
        XCTAssertEqual(ltrAvoid, AdaptiveHorizontalClearInset(start: 384, end: 0))
        XCTAssertEqual(ltr.postHingeDetailWidth(masterDocked: false), 500)

        // Same physical span [8, 892] in RTL flips physical left inset to logical `end`.
        let rtlAvoidSameSpan = ltr.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: 8,
            paneEndInWindow: 892,
            includeDivision: false,
            isRTL: true
        )
        XCTAssertEqual(rtlAvoidSameSpan, AdaptiveHorizontalClearInset(start: 0, end: 384))

        // Overlay clamping in RTL clamps to start side (right of hinge): 892 - 392 = 500 -> capped at master width.
        let narrowSpan = AdaptiveHorizontalSpan(left: 100, right: 560)
        XCTAssertEqual(ltr.overlayMasterWidth(containerSpan: narrowSpan, isRTL: false), 260)
        XCTAssertEqual(ltr.overlayMasterWidth(containerSpan: narrowSpan, isRTL: true), 168)
    }

    func testRegularShellLeadingMarginMatchesAndroidDetailPlateWidth() {
        let pro13Landscape = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(isRegularHorizontalSizeClass: true, width: 1376, height: 1032)
        )
        // 1376 - 8 (leading) - 8 (trailing) = 1360 (collapsed master, no outer rail).
        XCTAssertEqual(pro13Landscape.postHingeDetailWidth(masterDocked: false), 1360)
        // With docked 308pt master + 12pt master seam: 1360 - 320 = 1040.
        XCTAssertEqual(pro13Landscape.postHingeDetailWidth(masterDocked: true), 1040)
        XCTAssertTrue(pro13Landscape.supportsDockedInspector(masterDocked: true))
    }

    func testLandscapeNonZeroSafeInsetsShiftVerticalHingeSnappingInLTRAndRTL() {
        // Landscape foldable (width 840) with 44pt camera-cutout leading safe inset and 12pt trailing inset.
        // Leading chrome = 44 + 8 = 52; hinge at [390, 418] -> snapped master = 390 - 52 = 338.
        let hinge = AdaptiveRect(x: 390, y: 0, width: 28, height: 669)
        let ltr = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 840,
                height: 669,
                hinge: .partiallyOpen(angleRadians: 2.1),
                occlusionRegions: [hinge],
                isRTL: false,
                leadingSafeInset: 44,
                trailingSafeInset: 12
            )
        )
        XCTAssertTrue(ltr.isMasterHingeSnapped)
        XCTAssertEqual(ltr.leadingSafeInset, 44)
        XCTAssertEqual(ltr.trailingSafeInset, 12)
        XCTAssertEqual(ltr.masterColumnWidth, 338)
        XCTAssertEqual(ltr.hingeExtraSeam, 28)
        // Detail left = 52 + 338 + 12 + 28 = 430; right = 840 - 12 - 8 = 820 (width 390).
        XCTAssertEqual(ltr.detailPanePhysicalBounds(masterDocked: true), AdaptiveHorizontalSpan(left: 430, right: 820))
        XCTAssertEqual(ltr.postHingeDetailWidth(masterDocked: true), 390)

        // RTL mirrors leading chrome onto physical right: (840 - 52) - 418 = 370 (still within [220, 380]).
        let rtl = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 840,
                height: 669,
                hinge: .partiallyOpen(angleRadians: 2.1),
                occlusionRegions: [hinge],
                isRTL: true,
                leadingSafeInset: 44,
                trailingSafeInset: 12
            )
        )
        XCTAssertTrue(rtl.isMasterHingeSnapped)
        XCTAssertEqual(rtl.masterColumnWidth, 370)
        XCTAssertEqual(rtl.hingeExtraSeam, 28)
        // Detail left = 12 + 8 = 20; right = 840 - (52 + 370 + 12 + 28) = 378 (width 358).
        XCTAssertEqual(rtl.detailPanePhysicalBounds(masterDocked: true), AdaptiveHorizontalSpan(left: 20, right: 378))
        XCTAssertEqual(rtl.postHingeDetailWidth(masterDocked: true), 358)
    }

    func testPositiveWidthUnsnappedDivisionAvoidanceIn669x951() {
        // 669x951 inner portrait with a 29pt physical vertical division band at [320, 349].
        // Snap fails (remaining detail = 300 < 320), so master stays overlay and detail avoids the 29pt band.
        let division = AdaptiveRect(x: 320, y: 0, width: 29, height: 951)
        let metrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 669,
                height: 951,
                hinge: .fullyOpen,
                divisionRegions: [division],
                isRTL: false
            )
        )
        XCTAssertFalse(metrics.isMasterHingeSnapped)
        XCTAssertTrue(metrics.prefersOverlayMasterWhenExpanded)

        // Detail pane span is [8, 661]; leftSpan = 312, rightSpan = 312 -> tie-break picks right side.
        let detailAvoid = metrics.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: 8,
            paneEndInWindow: 661,
            includeDivision: true,
            isRTL: false
        )
        XCTAssertEqual(detailAvoid, AdaptiveHorizontalClearInset(start: 341, end: 0))
        XCTAssertEqual(metrics.detailPaneAvoidanceInsets(masterDocked: false), detailAvoid)
        XCTAssertEqual(metrics.postHingeDetailWidth(masterDocked: false), 312)

        // RTL flips physical left inset to logical trailing inset, preserving basePad on both sides.
        let rtlWithBasePad = metrics.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: 8,
            paneEndInWindow: 661,
            includeDivision: true,
            isRTL: true,
            basePad: 20
        )
        XCTAssertEqual(rtlWithBasePad, AdaptiveHorizontalClearInset(start: 20, end: 361))

        // When division avoidance is disabled, only baseline padding is returned.
        let withoutDivision = metrics.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: 8,
            paneEndInWindow: 661,
            includeDivision: false,
            isRTL: false,
            basePad: 16
        )
        XCTAssertEqual(withoutDivision, AdaptiveHorizontalClearInset(start: 16, end: 16))
    }

    func testNarrowPhysicalOcclusionBelowMinUsableSpanStillPicksWiderSide() {
        // 600x800 window with physical vertical occlusion x=285..315.
        // Detail span = [8, 592]; leftSpan = 277, rightSpan = 277 (both < 280 default minUsableSpan).
        // Must NEVER return .zero; must steer content onto the wider/right unobstructed side (277pt).
        let occlusion = AdaptiveRect(x: 285, y: 0, width: 30, height: 800)
        let metrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 600,
                height: 800,
                hinge: .fullyOpen,
                occlusionRegions: [occlusion],
                isRTL: false
            )
        )
        XCTAssertFalse(metrics.isMasterHingeSnapped)
        let ltrAvoid = metrics.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: 8,
            paneEndInWindow: 592,
            includeDivision: false,
            isRTL: false
        )
        XCTAssertEqual(ltrAvoid, AdaptiveHorizontalClearInset(start: 307, end: 0))
        XCTAssertEqual(metrics.postHingeDetailWidth(masterDocked: false), 277)

        let rtlAvoid = metrics.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: 8,
            paneEndInWindow: 592,
            includeDivision: false,
            isRTL: true
        )
        XCTAssertEqual(rtlAvoid, AdaptiveHorizontalClearInset(start: 0, end: 307))
    }

    func testUnsnappedPositiveWidthDivisionAt800x900ForcesOverlayAndClampsMaster() {
        // 800x900 regular medium with positive-width vertical division x=200, w=12.
        // Leading chrome = 8; 200 - 8 = 192 (< 220 min snap), so snap fails.
        // Base docked master [8, 292] intersects [200, 212] -> must fall back to overlay master
        // and clamp overlay width to 192pt so the division band never bisects the master column.
        let division = AdaptiveRect(x: 200, y: 0, width: 12, height: 900)
        let metrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 800,
                height: 900,
                hinge: .fullyOpen,
                divisionRegions: [division],
                isRTL: false
            )
        )
        XCTAssertEqual(metrics.tier, .regularMedium)
        XCTAssertFalse(metrics.isMasterHingeSnapped)
        XCTAssertTrue(metrics.prefersOverlayMasterWhenExpanded)
        XCTAssertEqual(metrics.overlayMasterWidth(), 192)
        // Detail span [8, 792]: leftSpan = 192, rightSpan = 580 -> steer detail to right [212, 792].
        XCTAssertEqual(metrics.detailPaneAvoidanceInsets(masterDocked: false), AdaptiveHorizontalClearInset(start: 204, end: 0))
        XCTAssertEqual(metrics.postHingeDetailWidth(masterDocked: false), 580)
    }

    func testCompactVerticalOcclusionAndDivisionAvoidanceAt550x800() {
        let occlusion = AdaptiveRect(x: 260, y: 0, width: 30, height: 800)
        let compactOcc = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: false,
                width: 550,
                height: 800,
                hinge: .fullyOpen,
                occlusionRegions: [occlusion],
                isRTL: false
            )
        )
        XCTAssertEqual(compactOcc.tier, .compact)
        XCTAssertFalse(compactOcc.isRegularShell)
        XCTAssertEqual(compactOcc.verticalOcclusionBounds, occlusion)

        // [0, 550] split by [260, 290]: leftSpan = 260, rightSpan = 260 -> pick right side (start = 290).
        let ltr = compactOcc.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: 0,
            paneEndInWindow: 550,
            includeDivision: true,
            isRTL: false
        )
        XCTAssertEqual(ltr, AdaptiveHorizontalClearInset(start: 290, end: 0))

        let rtl = compactOcc.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: 0,
            paneEndInWindow: 550,
            includeDivision: true,
            isRTL: true
        )
        XCTAssertEqual(rtl, AdaptiveHorizontalClearInset(start: 0, end: 290))

        // Positive-width vertical division in Compact steers onto the wider left side when x=290..320.
        let asymmetricDiv = AdaptiveRect(x: 290, y: 0, width: 30, height: 800)
        let compactDiv = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: false,
                width: 550,
                height: 800,
                hinge: .fullyOpen,
                divisionRegions: [asymmetricDiv],
                isRTL: false
            )
        )
        XCTAssertNil(compactDiv.verticalOcclusionBounds)
        XCTAssertEqual(
            compactDiv.resolveVerticalHingeAvoidanceInsets(
                paneStartInWindow: 0,
                paneEndInWindow: 550,
                includeDivision: true,
                isRTL: false
            ),
            AdaptiveHorizontalClearInset(start: 0, end: 260)
        )

        // Zero-width vertical crease only triggers avoidance when includeZeroWidthDivision is true.
        let zeroWidthCrease = AdaptiveRect(x: 275, y: 0, width: 0, height: 800)
        let creaseMetrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: false,
                width: 550,
                height: 800,
                hinge: .partiallyOpen(angleRadians: 2.0),
                divisionRegions: [zeroWidthCrease]
            )
        )
        XCTAssertEqual(
            creaseMetrics.resolveVerticalHingeAvoidanceInsets(
                paneStartInWindow: 0,
                paneEndInWindow: 550,
                includeDivision: true,
                includeZeroWidthDivision: false,
                basePad: 16
            ),
            AdaptiveHorizontalClearInset(start: 16, end: 16)
        )
        XCTAssertEqual(
            creaseMetrics.resolveVerticalHingeAvoidanceInsets(
                paneStartInWindow: 0,
                paneEndInWindow: 550,
                includeDivision: true,
                includeZeroWidthDivision: true,
                basePad: 16
            ),
            AdaptiveHorizontalClearInset(start: 291, end: 16)
        )
    }

    @MainActor
    func testFilePreviewLateViewportWriteIgnoredAfterCloseAndToolSourceScrollPreserved() async {
        let store = FilePreviewStore(client: FilePreviewClient(session: APISession()))
        let fileA = PreviewFile(
            source: .cloudSpace,
            id: "pdf-1",
            name: "spec.pdf",
            path: "docs/spec.pdf",
            size: 0,
            contentType: "text/plain",
            previewKind: .text,
            previewable: true
        )
        let fileB = PreviewFile(
            source: .cloudSpace,
            id: "pdf-2",
            name: "notes.txt",
            path: "docs/notes.txt",
            size: 0,
            contentType: "text/plain",
            previewKind: .text,
            previewable: true
        )

        // Writes before open (currentFile == nil) must be ignored.
        store.updateViewportSnapshot(for: fileA) { $0.pdfPageIndex = 4; $0.pdfScaleFactor = 2.0 }
        XCTAssertEqual(store.viewportSnapshot(for: fileA), FilePreviewViewportSnapshot())

        await store.open(fileA)
        store.updateViewportSnapshot(for: fileA) {
            $0.pdfPageIndex = 3
            $0.pdfScaleFactor = 2.25
            $0.pdfPointX = 42
            $0.pdfPointY = 180
        }
        let savedA = store.viewportSnapshot(for: fileA)
        XCTAssertEqual(savedA.pdfPageIndex, 3)
        XCTAssertEqual(savedA.pdfScaleFactor, 2.25)
        XCTAssertEqual(savedA.pdfPointX, 42)
        XCTAssertEqual(savedA.pdfPointY, 180)

        // Closing clears fileA's snapshot; late onDisappear writes must NOT re-insert it.
        store.close()
        XCTAssertEqual(store.viewportSnapshot(for: fileA), FilePreviewViewportSnapshot())
        store.updateViewportSnapshot(for: fileA) {
            $0.pdfPageIndex = 7
            $0.pdfScaleFactor = 3.5
            $0.imageScale = 4.0
        }
        XCTAssertEqual(store.viewportSnapshot(for: fileA), FilePreviewViewportSnapshot())

        // Opening fileB rejects late writes targeting fileA while accepting writes for fileB.
        await store.open(fileB)
        store.updateViewportSnapshot(for: fileA) { $0.lineAnchor = 99 }
        XCTAssertEqual(store.viewportSnapshot(for: fileA), FilePreviewViewportSnapshot())
        store.updateViewportSnapshot(for: fileB) { $0.lineAnchor = 15 }
        XCTAssertEqual(store.viewportSnapshot(for: fileB).lineAnchor, 15)

        // ToolSourceViewportSnapshot preserves activeIndex, legendOpen, and scrollOffsetY.
        let call1 = ToolCallItem(id: "tc-1", name: "read_file", status: .completed)
        let call2 = ToolCallItem(id: "tc-2", name: "run_shell", status: .completed)
        let key = FilePreviewStore.toolSourceKey(for: [call1, call2])
        XCTAssertEqual(key, "tc-1|tc-2")
        let expected = ToolSourceViewportSnapshot(activeIndex: 1, legendOpen: true, scrollOffsetY: 364.5)
        store.setToolSourceViewport(expected, for: key)
        XCTAssertEqual(store.toolSourceViewport(for: key), expected)
        store.clearToolSourceViewport(for: key)
        XCTAssertNil(store.toolSourceViewport(for: key))
    }

    @MainActor
    func testCloudSpaceActivePickerIntentContinuityAndReset() {
        let store = CloudSpaceStore(client: CloudSpaceClient(session: APISession()))
        XCTAssertNil(store.activePickerIntent)

        store.presentUploadPicker(.files, targetDirectory: "/docs/specs/")
        XCTAssertEqual(
            store.activePickerIntent,
            FileSpaceActivePickerIntent(kind: .files, targetDirectory: "docs/specs")
        )

        // Mismatched kind dismissal does not clear active files picker.
        store.dismissUploadPicker(ifMatching: .photos)
        XCTAssertEqual(store.activePickerIntent?.kind, .files)

        // Switching intent updates kind and target directory cleanly.
        store.presentUploadPicker(.photos, targetDirectory: "media")
        XCTAssertEqual(
            store.activePickerIntent,
            FileSpaceActivePickerIntent(kind: .photos, targetDirectory: "media")
        )

        // Scope reset clears picker intent cleanly.
        store.resetForScopeChange()
        XCTAssertNil(store.activePickerIntent)
    }

    func testOverlayMasterPlacementShiftsPastStartEdgeDivisionInLTRAndRTL() {
        // 800x600 LTR with positive-width vertical division starting right at spanLeft (x=8..20).
        let ltrDivision = AdaptiveRect(x: 8, y: 0, width: 12, height: 600)
        let ltr = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 800,
                height: 600,
                hinge: .fullyOpen,
                divisionRegions: [ltrDivision],
                isRTL: false
            )
        )
        XCTAssertEqual(ltr.tier, .regularMedium)
        XCTAssertFalse(ltr.isMasterHingeSnapped)
        XCTAssertTrue(ltr.prefersOverlayMasterWhenExpanded)
        let ltrPlacement = ltr.overlayMasterPlacement()
        XCTAssertEqual(ltrPlacement.leadingOffset, 12)
        XCTAssertEqual(ltrPlacement.width, 284)
        XCTAssertEqual(ltr.overlayMasterWidth(), 284)

        // With non-zero basePad, leadingOffset shifts past band.maxX + basePad.
        let ltrPadded = ltr.overlayMasterPlacement(basePad: 8)
        XCTAssertEqual(ltrPadded.leadingOffset, 20)
        XCTAssertEqual(ltrPadded.width, 284)

        // Clamps width when unobstructed clear span after the start-edge band is narrower than masterColumnWidth.
        let ltrNarrow = ltr.overlayMasterPlacement(
            containerSpan: AdaptiveHorizontalSpan(left: 8, right: 140),
            isRTL: false
        )
        XCTAssertEqual(ltrNarrow.leadingOffset, 12)
        XCTAssertEqual(ltrNarrow.width, 120)

        // Band straddling spanLeft (x=4..20) also shifts leadingOffset past x=20.
        let straddling = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 800,
                height: 600,
                hinge: .fullyOpen,
                occlusionRegions: [AdaptiveRect(x: 4, y: 0, width: 16, height: 600)],
                isRTL: false
            )
        )
        let straddlePlacement = straddling.overlayMasterPlacement()
        XCTAssertEqual(straddlePlacement.leadingOffset, 12)
        XCTAssertEqual(straddlePlacement.width, 284)

        // Mirrored 800x600 RTL: detail span is [8, 792]; start-edge division is x=780..792.
        let rtlDivision = AdaptiveRect(x: 780, y: 0, width: 12, height: 600)
        let rtl = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 800,
                height: 600,
                hinge: .fullyOpen,
                divisionRegions: [rtlDivision],
                isRTL: true
            )
        )
        XCTAssertFalse(rtl.isMasterHingeSnapped)
        XCTAssertTrue(rtl.prefersOverlayMasterWhenExpanded)
        let rtlPlacement = rtl.overlayMasterPlacement()
        XCTAssertEqual(rtlPlacement.leadingOffset, 12)
        XCTAssertEqual(rtlPlacement.width, 284)
        XCTAssertEqual(rtl.overlayMasterWidth(), 284)

        let rtlPadded = rtl.overlayMasterPlacement(basePad: 8)
        XCTAssertEqual(rtlPadded.leadingOffset, 20)
        XCTAssertEqual(rtlPadded.width, 284)

        let rtlNarrow = rtl.overlayMasterPlacement(
            containerSpan: AdaptiveHorizontalSpan(left: 660, right: 792),
            isRTL: true
        )
        XCTAssertEqual(rtlNarrow.leadingOffset, 12)
        XCTAssertEqual(rtlNarrow.width, 120)
    }

    func testDualHingeSnappedMasterStillAvoidsSecondHingeInDetailPaneLTRAndRTL() {
        // LTR 1300x900: leadingChrome = 8; hinge 1 [368, 392] snaps master (360pt + 24pt seam),
        // detail physical span is [404, 1292] (888pt). Hinge 2 [880, 904] splits detail into
        // [404, 880] (476pt) and [904, 1292] (388pt) -> picks wider left span [404, 880].
        let ltr = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1300,
                height: 900,
                divisionRegions: [
                    AdaptiveRect(x: 368, y: 0, width: 24, height: 900),
                    AdaptiveRect(x: 880, y: 0, width: 24, height: 900),
                ],
                isRTL: false
            )
        )
        XCTAssertTrue(ltr.isMasterHingeSnapped)
        XCTAssertEqual(ltr.detailPanePhysicalBounds(masterDocked: true), AdaptiveHorizontalSpan(left: 404, right: 1292))
        XCTAssertEqual(ltr.detailPaneAvoidanceInsets(masterDocked: true), AdaptiveHorizontalClearInset(start: 0, end: 412))
        XCTAssertEqual(ltr.postHingeDetailWidth(masterDocked: true), 476)

        // RTL 1300x900: hinge 1 at [908, 932] snaps master on right ((1300 - 8) - 932 = 360),
        // detail physical span is [8, 896]. Hinge 2 [400, 424] splits detail into [8, 400] (392pt)
        // and [424, 896] (472pt) -> picks wider right span [424, 896] (physical left inset 416 -> RTL end 416).
        let rtl = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1300,
                height: 900,
                divisionRegions: [AdaptiveRect(x: 400, y: 0, width: 24, height: 900)],
                occlusionRegions: [AdaptiveRect(x: 908, y: 0, width: 24, height: 900)],
                isRTL: true
            )
        )
        XCTAssertTrue(rtl.isMasterHingeSnapped)
        XCTAssertEqual(rtl.detailPanePhysicalBounds(masterDocked: true), AdaptiveHorizontalSpan(left: 8, right: 896))
        XCTAssertEqual(rtl.detailPaneAvoidanceInsets(masterDocked: true), AdaptiveHorizontalClearInset(start: 0, end: 416))
        XCTAssertEqual(rtl.postHingeDetailWidth(masterDocked: true), 472)
    }

    func testDualHingeWidestContiguousMiddleSpanAndEqualWidthTieBreak() {
        // Detail span [8, 1200] (width 1192) with occlusion [360, 390] and positive-width division [800, 830]:
        // unobstructed sub-spans are [8, 360] (352pt), [390, 800] (410pt), [830, 1200] (370pt).
        // Widest is middle span [390, 800], yielding BOTH start (382) and end (400) insets.
        let triFold = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1208,
                height: 900,
                divisionRegions: [AdaptiveRect(x: 800, y: 0, width: 30, height: 900)],
                occlusionRegions: [AdaptiveRect(x: 360, y: 0, width: 30, height: 900)],
                isRTL: false
            )
        )
        XCTAssertEqual(triFold.detailPaneAvoidanceInsets(masterDocked: false), AdaptiveHorizontalClearInset(start: 382, end: 400))
        XCTAssertEqual(triFold.postHingeDetailWidth(masterDocked: false), 410)
        XCTAssertFalse(triFold.supportsDockedInspector(masterDocked: false))

        // Exact equal-width tie across three 300pt sub-spans [0, 300], [315, 615], [630, 930]
        // preserves the right/trailing span tie-break convention.
        let equalTri = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: false,
                width: 930,
                height: 800,
                occlusionRegions: [
                    AdaptiveRect(x: 300, y: 0, width: 15, height: 800),
                    AdaptiveRect(x: 615, y: 0, width: 15, height: 800),
                ]
            )
        )
        XCTAssertEqual(
            equalTri.resolveVerticalHingeAvoidanceInsets(paneStartInWindow: 0, paneEndInWindow: 930, isRTL: false),
            AdaptiveHorizontalClearInset(start: 630, end: 0)
        )
        XCTAssertEqual(
            equalTri.resolveVerticalHingeAvoidanceInsets(paneStartInWindow: 0, paneEndInWindow: 930, isRTL: true),
            AdaptiveHorizontalClearInset(start: 0, end: 630)
        )
    }

    func testEarlierPhysicalBandBlocksLaterMasterSnapInLTRAndRTL() {
        // LTR 1300x900: leadingChrome = 8. Later occlusion [360, 384] would yield snappedMaster = 352,
        // but an earlier positive-width division [140, 160] intersects [8, 360). Neither band can
        // validly snap (140 - 8 = 132 < 220), so layout must fall back to overlay master.
        let ltrBlocked = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1300,
                height: 900,
                divisionRegions: [AdaptiveRect(x: 140, y: 0, width: 20, height: 900)],
                occlusionRegions: [AdaptiveRect(x: 360, y: 0, width: 24, height: 900)],
                isRTL: false
            )
        )
        XCTAssertFalse(ltrBlocked.isMasterHingeSnapped)
        XCTAssertTrue(ltrBlocked.prefersOverlayMasterWhenExpanded)
        XCTAssertEqual(ltrBlocked.overlayMasterWidth(), 132)

        // LTR 1300x900: earlier positive-width division [240, 260] (snappedMaster = 232) blocks the
        // later occlusion [360, 384] (which would span over [240, 260]), so master snaps to [240, 260]
        // and the detail pane still avoids the later occlusion [360, 384].
        let ltrSnapsEarlier = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1300,
                height: 900,
                divisionRegions: [AdaptiveRect(x: 240, y: 0, width: 20, height: 900)],
                occlusionRegions: [AdaptiveRect(x: 360, y: 0, width: 24, height: 900)],
                isRTL: false
            )
        )
        XCTAssertTrue(ltrSnapsEarlier.isMasterHingeSnapped)
        XCTAssertEqual(ltrSnapsEarlier.masterColumnWidth, 232)
        XCTAssertEqual(ltrSnapsEarlier.hingeExtraSeam, 20)
        // Detail span starts at 8 + 232 + 12 + 20 = 272, ends at 1292; occlusion [360, 384] splits into
        // [272, 360] (88pt) and [384, 1292] (908pt) -> start inset 384 - 272 = 112.
        XCTAssertEqual(ltrSnapsEarlier.detailPaneAvoidanceInsets(masterDocked: true), AdaptiveHorizontalClearInset(start: 112, end: 0))

        // RTL 1300x900: leadingChrome = 8 (physical right edge of master = 1292).
        // Further-left occlusion [920, 944] would yield snappedMaster = 348 over (944, 1292],
        // but earlier physical occlusion [1110, 1134] (snappedMaster = 158 < 220) intersects (944, 1292].
        let rtlBlocked = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1300,
                height: 900,
                occlusionRegions: [
                    AdaptiveRect(x: 920, y: 0, width: 24, height: 900),
                    AdaptiveRect(x: 1110, y: 0, width: 24, height: 900),
                ],
                isRTL: true
            )
        )
        XCTAssertFalse(rtlBlocked.isMasterHingeSnapped)
        XCTAssertTrue(rtlBlocked.prefersOverlayMasterWhenExpanded)
        XCTAssertEqual(rtlBlocked.overlayMasterWidth(), 158)

        // Zero-width flexible OLED crease inside master span does NOT act as a physical blocker
        // and keeps detail avoidance untouched (`width > 0` only).
        let zeroWidthCrease = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: true,
                width: 1300,
                height: 900,
                divisionRegions: [
                    AdaptiveRect(x: 200, y: 0, width: 0, height: 900),
                    AdaptiveRect(x: 800, y: 0, width: 0, height: 900),
                ],
                occlusionRegions: [AdaptiveRect(x: 360, y: 0, width: 24, height: 900)],
                isRTL: false
            )
        )
        XCTAssertTrue(zeroWidthCrease.isMasterHingeSnapped)
        XCTAssertEqual(zeroWidthCrease.masterColumnWidth, 352)
        XCTAssertEqual(zeroWidthCrease.detailPaneAvoidanceInsets(masterDocked: true), .zero)
    }
}
