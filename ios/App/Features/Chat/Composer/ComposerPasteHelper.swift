import CoreGraphics
import ImageIO
import MochyCore
import os
import SwiftUI
import UIKit
import UniformTypeIdentifiers

struct ClipboardImagePayload: Sendable {
    let data: Data
    let filename: String
    let mimeType: String
    let utTypeId: String
}

/// Reads clipboard image availability without triggering the system paste banner
/// (`hasImages` only queries UTI metadata); image bytes are only fetched on explicit user tap.
@MainActor
enum ClipboardImageReader {
    nonisolated private static let logger = Logger(subsystem: "ai.mochy.ios", category: "ClipboardImageReader")
    nonisolated static let maxPasteImagePixelDimension = 2048

    private struct RawCandidate: Sendable {
        let utTypeId: String
        let ext: String
        let mimeType: String
    }

    nonisolated private static let rawCandidates: [RawCandidate] = [
        RawCandidate(utTypeId: UTType.png.identifier, ext: "png", mimeType: "image/png"),
        RawCandidate(utTypeId: UTType.jpeg.identifier, ext: "jpg", mimeType: "image/jpeg"),
        RawCandidate(utTypeId: UTType.heic.identifier, ext: "heic", mimeType: "image/heic"),
        RawCandidate(utTypeId: UTType.tiff.identifier, ext: "tiff", mimeType: "image/tiff"),
    ]

    static var hasImage: Bool {
        UIPasteboard.general.hasImages
    }

    static func readFirstImage() async -> ClipboardImagePayload? {
        let pasteboard = UIPasteboard.general
        guard pasteboard.hasImages else { return nil }
        let timestamp = Int(Date().timeIntervalSince1970)
        guard let (data, candidate) = readPrioritizedImageBytes(from: pasteboard) else {
            return nil
        }
        let rawFilename = "pasted_\(timestamp).\(candidate.ext)"
        return await Task.detached(priority: .userInitiated) {
            normalize(data: data, filename: rawFilename, candidate: candidate)
        }.value
    }

    private static func readPrioritizedImageBytes(from pasteboard: UIPasteboard) -> (Data, RawCandidate)? {
        for candidate in rawCandidates {
            guard pasteboard.contains(pasteboardTypes: [candidate.utTypeId]) else { continue }
            if let data = pasteboard.data(forPasteboardType: candidate.utTypeId), !data.isEmpty {
                return (data, candidate)
            }
        }
        guard let image = pasteboard.image else { return nil }
        let hasAlpha = image.cgImage.map(imageHasAlphaChannel) ?? false
        if !hasAlpha, let jpeg = image.jpegData(compressionQuality: 0.92) {
            return (jpeg, RawCandidate(utTypeId: UTType.jpeg.identifier, ext: "jpg", mimeType: "image/jpeg"))
        }
        if hasAlpha, let png = image.pngData() {
            return (png, RawCandidate(utTypeId: UTType.png.identifier, ext: "png", mimeType: "image/png"))
        }
        if let jpeg = image.jpegData(compressionQuality: 0.92) {
            return (jpeg, RawCandidate(utTypeId: UTType.jpeg.identifier, ext: "jpg", mimeType: "image/jpeg"))
        }
        return nil
    }

    nonisolated private static func normalize(
        data: Data,
        filename: String,
        candidate: RawCandidate
    ) -> ClipboardImagePayload? {
        do {
            if candidate.utTypeId == UTType.tiff.identifier {
                let jpegData = try transcodeTIFFToJPEG(
                    data: data,
                    maxPixelDimension: maxPasteImagePixelDimension,
                    quality: 0.92
                )
                let jpegName = filename.replacingOccurrences(of: ".tiff", with: ".jpg")
                return ClipboardImagePayload(
                    data: jpegData,
                    filename: jpegName,
                    mimeType: "image/jpeg",
                    utTypeId: UTType.jpeg.identifier
                )
            }
            let normalized = try ChatImageNormalizer.normalize(
                data: data,
                filename: filename,
                mimeType: candidate.mimeType,
                utTypeIdentifier: candidate.utTypeId,
                maxPixelDimension: maxPasteImagePixelDimension
            )
            let resolvedUTType = normalized.mimeType == "image/png"
                ? UTType.png.identifier
                : UTType.jpeg.identifier
            return ClipboardImagePayload(
                data: normalized.data,
                filename: normalized.filename,
                mimeType: normalized.mimeType,
                utTypeId: resolvedUTType
            )
        } catch {
            logger.debug("Failed to normalize clipboard image (\(candidate.utTypeId)): \(error.localizedDescription)")
            return nil
        }
    }

    nonisolated private static func transcodeTIFFToJPEG(
        data: Data,
        maxPixelDimension: Int,
        quality: CGFloat
    ) throws -> Data {
        guard let source = CGImageSourceCreateWithData(data as CFData, nil) else {
            throw ChatImageError.transcodeFailed
        }
        let props = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any]
        let width = (props?[kCGImagePropertyPixelWidth] as? NSNumber)?.intValue ?? 0
        let height = (props?[kCGImagePropertyPixelHeight] as? NSNumber)?.intValue ?? 0
        guard max(width, height) > maxPixelDimension else {
            return try ChatImageNormalizer.transcodeToJPEG(data: data, quality: quality)
        }
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceShouldCacheImmediately: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: maxPixelDimension,
        ]
        guard let cgImage = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary) else {
            throw ChatImageError.transcodeFailed
        }
        let output = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(
            output as CFMutableData,
            UTType.jpeg.identifier as CFString,
            1,
            nil
        ) else {
            throw ChatImageError.transcodeFailed
        }
        let destProps: [CFString: Any] = [
            kCGImageDestinationLossyCompressionQuality: max(0.1, min(1.0, quality)),
        ]
        CGImageDestinationAddImage(destination, cgImage, destProps as CFDictionary)
        guard CGImageDestinationFinalize(destination) else {
            throw ChatImageError.transcodeFailed
        }
        return output as Data
    }

    private static func imageHasAlphaChannel(_ cgImage: CGImage) -> Bool {
        switch cgImage.alphaInfo {
        case .first, .last, .premultipliedFirst, .premultipliedLast, .alphaOnly:
            return true
        case .none, .noneSkipFirst, .noneSkipLast:
            return false
        @unknown default:
            return false
        }
    }
}

struct ComposerPasteImageChipView: View {
    let onPaste: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        Button(action: onPaste) {
            HStack(spacing: 4) {
                MochyHugeicon(.image, size: 12)
                Text("粘贴图片")
                    .font(MochyFont.metaMedium)
                    .lineLimit(1)
            }
            .foregroundStyle(tokens.accentInk)
            .padding(.horizontal, 8)
            .frame(minHeight: 28)
            .background(tokens.accentFill1, in: Capsule())
            .frame(minWidth: 44, minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel("粘贴剪贴板图片")
        .accessibilityIdentifier("composer.pasteImageButton")
    }
}
