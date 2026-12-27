import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers
import XCTest
@testable import MochyCore

final class ChatImageNormalizerTests: XCTestCase {
    func testSupportedTypesMatchSharedFixture() throws {
        let data = try FixtureLoader.loadData("internal/files/domain/testdata/chat-image-types.json")
        let expected = try JSONDecoder().decode([String].self, from: data)
        XCTAssertEqual(ChatImageNormalizer.supportedMIMETypes, expected)

        for mime in expected {
            XCTAssertEqual(ChatImageNormalizer.acceptedMIME(mime), mime)
            XCTAssertEqual(ChatImageNormalizer.acceptedMIME("\(mime.uppercased()); charset=binary"), mime)
        }
        XCTAssertNil(ChatImageNormalizer.acceptedMIME("image/bmp"))
        XCTAssertNil(ChatImageNormalizer.acceptedMIME("image/svg+xml"))
        XCTAssertNil(ChatImageNormalizer.acceptedMIME("application/pdf"))
    }

    func testPassthroughForSupportedImages() throws {
        let sample = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A])
        let normalized = try ChatImageNormalizer.normalize(
            data: sample,
            filename: "diagram.png",
            mimeType: "image/png"
        )
        XCTAssertEqual(normalized.mimeType, "image/png")
        XCTAssertEqual(normalized.filename, "diagram.png")
        XCTAssertEqual(normalized.data, sample)
        XCTAssertFalse(normalized.wasTranscoded)
    }

    func testHEICTranscodesToValidJPEGInMemory() throws {
        let heicData = try makeSyntheticImage(utType: UTType.heic.identifier)
        let normalized = try ChatImageNormalizer.normalize(
            data: heicData,
            filename: "IMG_1234.HEIC",
            mimeType: "image/heic",
            utTypeIdentifier: UTType.heic.identifier,
            jpegQuality: 0.9
        )

        XCTAssertTrue(normalized.wasTranscoded)
        XCTAssertEqual(normalized.mimeType, "image/jpeg")
        XCTAssertEqual(normalized.filename, "IMG_1234.jpg")
        // Verify JPEG SOI header FF D8 FF.
        XCTAssertGreaterThan(normalized.data.count, 10)
        XCTAssertEqual(normalized.data[0], 0xFF)
        XCTAssertEqual(normalized.data[1], 0xD8)
        XCTAssertEqual(normalized.data[2], 0xFF)

        // Verify ImageIO decodes the transcoded output as JPEG.
        let source = try XCTUnwrap(CGImageSourceCreateWithData(normalized.data as CFData, nil))
        XCTAssertEqual(CGImageSourceGetType(source) as String?, UTType.jpeg.identifier)
        let cgImage = try XCTUnwrap(CGImageSourceCreateImageAtIndex(source, 0, nil))
        XCTAssertEqual(cgImage.width, 16)
        XCTAssertEqual(cgImage.height, 16)
    }

    func testUntypedHEICBlobAutoDetectsAndTranscodes() throws {
        let heicData = try makeSyntheticImage(utType: UTType.heic.identifier)
        let normalized = try ChatImageNormalizer.normalize(
            data: heicData,
            filename: "photo",
            mimeType: nil
        )
        XCTAssertTrue(normalized.wasTranscoded)
        XCTAssertEqual(normalized.mimeType, "image/jpeg")
        XCTAssertEqual(normalized.filename, "photo.jpg")
    }

    func testRejectsUnsupportedAndEmptyImages() {
        XCTAssertThrowsError(
            try ChatImageNormalizer.normalize(data: Data(), filename: "empty.png", mimeType: "image/png")
        ) { error in
            XCTAssertEqual(error as? ChatImageError, .emptyData)
        }

        XCTAssertThrowsError(
            try ChatImageNormalizer.normalize(data: Data([1, 2, 3]), filename: "icon.svg", mimeType: "image/svg+xml")
        ) { error in
            guard case .unsupportedType = error as? ChatImageError else {
                return XCTFail("Expected unsupportedType, got \(error)")
            }
        }
    }

    func testMaxPixelDimensionPreservesSmallImagesAndAnimatedGIFsWhileDownsamplingOversized() throws {
        // Small PNG & JPEG remain untouched when within maxPixelDimension.
        let smallPNG = try makeSyntheticImage(utType: UTType.png.identifier, width: 32, height: 24, hasAlpha: true)
        let keptPNG = try ChatImageNormalizer.normalize(
            data: smallPNG,
            filename: "small.png",
            mimeType: "image/png",
            maxPixelDimension: 2048
        )
        XCTAssertFalse(keptPNG.wasTranscoded)
        XCTAssertEqual(keptPNG.data, smallPNG)
        XCTAssertEqual(keptPNG.mimeType, "image/png")

        let smallJPEG = try makeSyntheticImage(utType: UTType.jpeg.identifier, width: 32, height: 24, hasAlpha: false)
        let keptJPEG = try ChatImageNormalizer.normalize(
            data: smallJPEG,
            filename: "small.jpg",
            mimeType: "image/jpeg",
            maxPixelDimension: 2048
        )
        XCTAssertFalse(keptJPEG.wasTranscoded)
        XCTAssertEqual(keptJPEG.data, smallJPEG)

        // Multi-frame animated GIF is preserved untouched even when larger than maxPixelDimension.
        let animatedGIF = try makeSyntheticAnimatedGIF(width: 64, height: 48, frames: 2)
        let keptGIF = try ChatImageNormalizer.normalize(
            data: animatedGIF,
            filename: "anim.gif",
            mimeType: "image/gif",
            maxPixelDimension: 32
        )
        XCTAssertFalse(keptGIF.wasTranscoded)
        XCTAssertEqual(keptGIF.mimeType, "image/gif")
        XCTAssertEqual(keptGIF.data, animatedGIF)

        // Oversized opaque JPEG is downsampled to <= 2048px as JPEG.
        let largeJPEG = try makeSyntheticImage(utType: UTType.jpeg.identifier, width: 2400, height: 1200, hasAlpha: false)
        let shrunkJPEG = try ChatImageNormalizer.normalize(
            data: largeJPEG,
            filename: "wide.jpg",
            mimeType: "image/jpeg",
            maxPixelDimension: 2048
        )
        XCTAssertTrue(shrunkJPEG.wasTranscoded)
        XCTAssertEqual(shrunkJPEG.mimeType, "image/jpeg")
        XCTAssertEqual(shrunkJPEG.filename, "wide.jpg")
        let jpegSource = try XCTUnwrap(CGImageSourceCreateWithData(shrunkJPEG.data as CFData, nil))
        let jpegImage = try XCTUnwrap(CGImageSourceCreateImageAtIndex(jpegSource, 0, nil))
        XCTAssertEqual(max(jpegImage.width, jpegImage.height), 2048)

        // Oversized PNG with alpha is downsampled to <= 2048px while preserving PNG format.
        let largeAlphaPNG = try makeSyntheticImage(utType: UTType.png.identifier, width: 2200, height: 1100, hasAlpha: true)
        let shrunkPNG = try ChatImageNormalizer.normalize(
            data: largeAlphaPNG,
            filename: "overlay.png",
            mimeType: "image/png",
            maxPixelDimension: 2048
        )
        XCTAssertTrue(shrunkPNG.wasTranscoded)
        XCTAssertEqual(shrunkPNG.mimeType, "image/png")
        XCTAssertEqual(shrunkPNG.filename, "overlay.png")
        let pngSource = try XCTUnwrap(CGImageSourceCreateWithData(shrunkPNG.data as CFData, nil))
        let pngImage = try XCTUnwrap(CGImageSourceCreateImageAtIndex(pngSource, 0, nil))
        XCTAssertEqual(max(pngImage.width, pngImage.height), 2048)
    }

    private func makeSyntheticImage(
        utType: String,
        width: Int = 16,
        height: Int = 16,
        hasAlpha: Bool = true
    ) throws -> Data {
        let colorSpace = CGColorSpaceCreateDeviceRGB()
        let bitmapInfo = (hasAlpha ? CGImageAlphaInfo.premultipliedLast : CGImageAlphaInfo.noneSkipLast).rawValue
        let ctx = try XCTUnwrap(
            CGContext(
                data: nil,
                width: width,
                height: height,
                bitsPerComponent: 8,
                bytesPerRow: width * 4,
                space: colorSpace,
                bitmapInfo: bitmapInfo
            )
        )
        ctx.setFillColor(red: 0.45, green: 0.25, blue: 0.85, alpha: hasAlpha ? 0.5 : 1.0)
        ctx.fill(CGRect(x: 0, y: 0, width: width, height: height))
        let image = try XCTUnwrap(ctx.makeImage())

        let out = NSMutableData()
        let dest = try XCTUnwrap(
            CGImageDestinationCreateWithData(out as CFMutableData, utType as CFString, 1, nil)
        )
        CGImageDestinationAddImage(dest, image, nil)
        XCTAssertTrue(CGImageDestinationFinalize(dest))
        return out as Data
    }

    private func makeSyntheticAnimatedGIF(width: Int, height: Int, frames: Int) throws -> Data {
        let colorSpace = CGColorSpaceCreateDeviceRGB()
        let out = NSMutableData()
        let dest = try XCTUnwrap(
            CGImageDestinationCreateWithData(out as CFMutableData, UTType.gif.identifier as CFString, frames, nil)
        )
        let frameProps = [kCGImagePropertyGIFDictionary: [kCGImagePropertyGIFDelayTime: 0.1]] as CFDictionary
        for idx in 0..<frames {
            let ctx = try XCTUnwrap(
                CGContext(
                    data: nil,
                    width: width,
                    height: height,
                    bitsPerComponent: 8,
                    bytesPerRow: width * 4,
                    space: colorSpace,
                    bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
                )
            )
            ctx.setFillColor(red: idx == 0 ? 0.9 : 0.2, green: 0.3, blue: 0.7, alpha: 1.0)
            ctx.fill(CGRect(x: 0, y: 0, width: width, height: height))
            let img = try XCTUnwrap(ctx.makeImage())
            CGImageDestinationAddImage(dest, img, frameProps)
        }
        XCTAssertTrue(CGImageDestinationFinalize(dest))
        return out as Data
    }
}
