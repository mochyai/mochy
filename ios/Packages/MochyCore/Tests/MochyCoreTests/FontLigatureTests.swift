#if canImport(CoreText)
import CoreText
import Foundation
import XCTest

final class FontLigatureTests: XCTestCase {
    private static let fontFiles = [
        "PlusJakartaSans-Variable.ttf",
        "PlusJakartaSans-Italic-Variable.ttf",
    ]

    private static let ligatureSamples = [
        "fi fl ff ffi ffl",
        "file config workflow offline difficult",
        "affinity ruffle baffle fluffy",
    ]

    func testPlusJakartaSansHasZeroLigatureSubstitution() throws {
        for fontFile in Self.fontFiles {
            let fontURL = Self.iosRootURL()
                .appendingPathComponent("App/Resources/Fonts/\(fontFile)")
            XCTAssertTrue(
                FileManager.default.fileExists(atPath: fontURL.path),
                "Missing bundled font resource at \(fontURL.path)"
            )

            let cfDescriptors = try XCTUnwrap(
                CTFontManagerCreateFontDescriptorsFromURL(fontURL as CFURL),
                "Failed to load CTFontDescriptor array from \(fontFile)"
            )
            XCTAssertGreaterThan(
                CFArrayGetCount(cfDescriptors),
                0,
                "Expected at least one font descriptor in \(fontFile)"
            )
            let rawDescriptor = try XCTUnwrap(CFArrayGetValueAtIndex(cfDescriptors, 0))
            let descriptor = Unmanaged<CTFontDescriptor>.fromOpaque(rawDescriptor).takeUnretainedValue()
            let ctFont = CTFontCreateWithFontDescriptor(descriptor, 16.0, nil)
            let familyName = CTFontCopyFamilyName(ctFont) as String
            XCTAssertEqual(
                familyName,
                "Plus Jakarta Sans",
                "Unexpected font family '\(familyName)' for \(fontFile)"
            )

            for sample in Self.ligatureSamples {
                try assertOneToOneGlyphMapping(
                    sample: sample,
                    font: ctFont,
                    fontFile: fontFile,
                    enableLigaturesAttribute: false
                )
                try assertOneToOneGlyphMapping(
                    sample: sample,
                    font: ctFont,
                    fontFile: fontFile,
                    enableLigaturesAttribute: true
                )
            }
        }
    }

    private func assertOneToOneGlyphMapping(
        sample: String,
        font: CTFont,
        fontFile: String,
        enableLigaturesAttribute: Bool
    ) throws {
        var attributes: [CFString: Any] = [
            kCTFontAttributeName: font,
        ]
        if enableLigaturesAttribute {
            attributes[kCTLigatureAttributeName] = 1
        }

        let attrString = try XCTUnwrap(
            CFAttributedStringCreate(
                kCFAllocatorDefault,
                sample as CFString,
                attributes as CFDictionary
            )
        )
        let line = CTLineCreateWithAttributedString(attrString)
        let expectedGlyphCount = sample.utf16.count
        let actualGlyphCount = CTLineGetGlyphCount(line)

        XCTAssertEqual(
            actualGlyphCount,
            expectedGlyphCount,
            "\(fontFile) substituted ligatures for '\(sample)' (kCTLigature=\(enableLigaturesAttribute)): expected \(expectedGlyphCount) glyphs, got \(actualGlyphCount)"
        )

        let cfRuns = CTLineGetGlyphRuns(line)
        let runCount = CFArrayGetCount(cfRuns)
        XCTAssertGreaterThan(runCount, 0, "Expected at least one CTRun for '\(sample)'")

        for index in 0..<runCount {
            let rawRun = try XCTUnwrap(CFArrayGetValueAtIndex(cfRuns, index))
            let run = Unmanaged<CTRun>.fromOpaque(rawRun).takeUnretainedValue()
            let runRange = CTRunGetStringRange(run)
            let runGlyphCount = CTRunGetGlyphCount(run)
            XCTAssertEqual(
                runGlyphCount,
                runRange.length,
                "\(fontFile) run glyph count mismatch for '\(sample)': range length \(runRange.length), glyph count \(runGlyphCount)"
            )

            let runAttrs = CTRunGetAttributes(run)
            let fontKey = Unmanaged.passUnretained(kCTFontAttributeName).toOpaque()
            if let rawFont = CFDictionaryGetValue(runAttrs, fontKey) {
                let runFont = Unmanaged<CTFont>.fromOpaque(rawFont).takeUnretainedValue()
                let runFamily = CTFontCopyFamilyName(runFont) as String
                XCTAssertEqual(
                    runFamily,
                    "Plus Jakarta Sans",
                    "Unexpected fallback font '\(runFamily)' while shaping '\(sample)' with \(fontFile)"
                )
            }
        }
    }

    private static func iosRootURL(filePath: StaticString = #filePath) -> URL {
        // filePath = <repo>/ios/Packages/MochyCore/Tests/MochyCoreTests/FontLigatureTests.swift
        URL(fileURLWithPath: "\(filePath)")
            .deletingLastPathComponent() // MochyCoreTests
            .deletingLastPathComponent() // Tests
            .deletingLastPathComponent() // MochyCore
            .deletingLastPathComponent() // Packages
            .deletingLastPathComponent() // ios
    }
}
#endif
